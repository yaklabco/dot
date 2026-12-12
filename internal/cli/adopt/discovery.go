// Package adopt provides interactive file adoption.
//
// This file contains discovery logic for the interactive adopt workflow that is
// tightly coupled to the interactive UI and filesystem operations. It is excluded
// from coverage requirements as it requires integration testing.
package adopt

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/ignore"
	"github.com/yaklabco/dot/pkg/dot"
)

// DefaultScanDirs returns the default directories to scan for dotfiles.
func DefaultScanDirs(homeDir string) []string {
	return []string{
		homeDir,
		filepath.Join(homeDir, ".config"),
	}
}

// DefaultExcludeDirs returns commonly excluded directories.
func DefaultExcludeDirs() []string {
	return []string{
		".git",
		".svn",
		".hg",
		"node_modules",
		".cache",
		".cargo",
		".rustup",
		".npm",
		".yarn",
		".gradle",
		".m2",
		"Library",
		"Applications",
		"Documents",
		"Downloads",
		"Desktop",
		"Pictures",
		"Music",
		"Videos",
		"Movies",
		"Public",
		".Trash",
		"bin",
		"opt",
		"tmp",
		".local",
		".mozilla",
		".thunderbird",
	}
}

// DiscoverDotfiles scans directories for adoptable dotfiles.
// Returns candidates excluding already-managed files.
func DiscoverDotfiles(
	ctx context.Context,
	fs domain.FS,
	opts DiscoveryOptions,
	client *dot.Client,
	targetDir string,
) ([]DotfileCandidate, error) {
	var candidates []DotfileCandidate
	excludeDirs := makeExcludeMap(append(DefaultExcludeDirs(), opts.ExcludeDirs...))
	configDir := dot.GetConfigPath("dot")
	excludeDirs[configDir] = struct{}{}
	excludeDirs[filepath.Join(targetDir, ".config", "dot")] = struct{}{}
	excludeDirs[client.Config().PackageDir] = struct{}{}
	ignored, err := discoveryIgnores(ctx, fs, configDir, opts.IgnorePatterns)
	if err != nil {
		return nil, err
	}
	// Get managed paths from client
	managedPaths, err := getManagedPaths(ctx, client, targetDir)
	if err != nil {
		// Log warning but continue - we'll just not filter managed paths
		managedPaths = make(map[string]struct{})
	}

	dirs, err := scanRoots(ctx, fs, targetDir, opts.ScanDirs, excludeDirs)
	if err != nil {
		return nil, err
	}
	for _, scanDir := range dirs {
		isHomeDir := scanDir == targetDir
		isConfigDir := filepath.Base(scanDir) == ".config"
		if opts.progress != nil {
			opts.progress(scanDir)
		}
		entries, err := fs.ReadDir(ctx, scanDir)
		if err != nil {
			continue // Skip inaccessible directories
		}

		for _, entry := range entries {
			name := entry.Name()
			fullPath := filepath.Join(scanDir, name)

			// Skip files that shouldn't be discovered
			if shouldSkipFile(name, fullPath, isHomeDir, isConfigDir, managedPaths, excludeDirs) {
				continue
			}

			rel, _ := filepath.Rel(targetDir, fullPath)
			if ignored.ShouldIgnore(rel) {
				continue
			}

			// Get file info
			info, err := fs.Stat(ctx, fullPath)
			if err != nil {
				continue
			}

			// Calculate actual size (including directory contents)
			actualSize := info.Size()
			if entry.IsDir() {
				actualSize = calculateDirectorySize(ctx, fs, fullPath)
			}

			// Skip if over size limit
			if opts.MaxFileSize > 0 && actualSize > opts.MaxFileSize {
				continue
			}

			// Create candidate with actual size
			candidate := createCandidateWithSize(name, fullPath, targetDir, info, entry.IsDir(), actualSize)
			candidates = append(candidates, candidate)
		}
	}

	return candidates, nil
}

func discoveryIgnores(ctx context.Context, fs domain.FS, configDir string, patternsFromFlags []string) (*ignore.IgnoreSet, error) {
	patterns, err := ignore.LoadDotignoreFile(ctx, fs, filepath.Join(configDir, ".dotignore"))
	if err != nil {
		return nil, err
	}
	ignored := ignore.NewIgnoreSet()
	for _, pattern := range append(patterns, patternsFromFlags...) {
		if err := ignored.Add(pattern); err != nil {
			return nil, err
		}
	}

	return ignored, nil
}

func scanRoots(ctx context.Context, fs domain.FS, targetDir string, additional []string, excluded map[string]struct{}) ([]string, error) {
	seen := make(map[string]bool)
	dirs := make([]string, 0, len(additional)+2)
	for _, dir := range append(DefaultScanDirs(targetDir), additional...) {
		path, err := filepath.Abs(dir)
		if err != nil {
			return nil, fmt.Errorf("scan directory %q: %w", dir, err)
		}
		if _, skip := excluded[path]; skip {
			continue
		}
		for !seen[path] {
			seen[path] = true
			target, err := fs.ReadLink(ctx, path)
			if err != nil {
				_, skipDir := excluded[path]
				_, skipName := excluded[filepath.Base(path)]
				if !skipDir && (!skipName || path == targetDir) {
					dirs = append(dirs, path)
				}
				break
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(path), target)
			}
			path = filepath.Clean(target)
		}
	}
	return dirs, nil
}

// getManagedPaths retrieves all paths currently managed by dot.
func getManagedPaths(ctx context.Context, client *dot.Client, targetDir string) (map[string]struct{}, error) {
	status, err := client.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("get status: %w", err)
	}

	managedPaths := make(map[string]struct{})
	for _, pkg := range status.Packages {
		for _, link := range pkg.Links {
			absPath := filepath.Join(targetDir, link)
			managedPaths[absPath] = struct{}{}
		}
	}

	return managedPaths, nil
}

// shouldSkipFile determines if a file should be skipped during discovery.
func shouldSkipFile(name, fullPath string, isHomeDir, isConfigDir bool, managedPaths, excludeDirs map[string]struct{}) bool {
	// Skip if already managed
	if _, managed := managedPaths[fullPath]; managed {
		return true
	}

	if _, excluded := excludeDirs[fullPath]; excluded {
		return true
	}

	// Skip excluded directories
	if _, excluded := excludeDirs[name]; excluded {
		return true
	}

	// Skip .config directory itself when scanning $HOME
	if isHomeDir && name == ".config" {
		return true
	}

	// Skip .dot-manifest.json (dot's own manifest file)
	if name == ".dot-manifest.json" {
		return true
	}

	// For $HOME: only include dotfiles (starting with .)
	if !isConfigDir && !strings.HasPrefix(name, ".") {
		return true
	}

	return false
}

// createCandidate creates a DotfileCandidate from file information.
func createCandidate(name, fullPath, targetDir string, info domain.FileInfo, isDir bool) DotfileCandidate {
	return createCandidateWithSize(name, fullPath, targetDir, info, isDir, info.Size())
}

// createCandidateWithSize creates a DotfileCandidate with a specific size.
func createCandidateWithSize(name, fullPath, targetDir string, info domain.FileInfo, isDir bool, actualSize int64) DotfileCandidate {
	relPath := strings.TrimPrefix(fullPath, targetDir+string(filepath.Separator))

	candidate := DotfileCandidate{
		Path:    fullPath,
		RelPath: relPath,
		Size:    actualSize,
		ModTime: info.ModTime(),
		IsDir:   isDir,
	}

	// Categorize and suggest package name
	candidate.Category = categorizeFile(name)
	candidate.SuggestedPkg = suggestPackageName(name, candidate.Category)

	return candidate
}

// calculateDirectorySize recursively calculates the total size of a directory.
func calculateDirectorySize(ctx context.Context, fs domain.FS, dirPath string) int64 {
	var totalSize int64

	entries, err := fs.ReadDir(ctx, dirPath)
	if err != nil {
		return 0
	}

	for _, entry := range entries {
		fullPath := filepath.Join(dirPath, entry.Name())

		info, err := fs.Stat(ctx, fullPath)
		if err != nil {
			continue
		}

		if entry.IsDir() {
			// Recursively calculate subdirectory size
			totalSize += calculateDirectorySize(ctx, fs, fullPath)
		} else {
			totalSize += info.Size()
		}
	}

	return totalSize
}

// makeExcludeMap converts slice to map for O(1) lookup.
func makeExcludeMap(excludeDirs []string) map[string]struct{} {
	m := make(map[string]struct{}, len(excludeDirs))
	for _, dir := range excludeDirs {
		m[filepath.Clean(dir)] = struct{}{}
		if filepath.Base(dir) != dir && !filepath.IsAbs(dir) {
			if abs, err := filepath.Abs(dir); err == nil {
				m[abs] = struct{}{}
			}
		}
	}
	return m
}
