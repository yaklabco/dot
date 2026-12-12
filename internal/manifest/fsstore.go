package manifest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yaklabco/dot/internal/domain"
)

const manifestFileName = ".dot-manifest.json"

// FSManifestStore implements ManifestStore using filesystem
type FSManifestStore struct {
	fs          domain.FS
	manifestDir string // Directory to store manifest (empty means use target directory)
	packageDir  string
}

// WithPackageDir selects the installation for this repository and target.
func (s *FSManifestStore) WithPackageDir(packageDir string) *FSManifestStore {
	s.packageDir = packageDir
	return s
}

// Keep the original installation at the top level so existing manifests and
// readers remain compatible. Other roots have independent package and hash maps.
type storedManifest struct {
	Manifest
	Scope string              `json:"scope,omitempty"`
	Other map[string]Manifest `json:"other_installations,omitempty"`
}

func canonicalRoot(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

func (s *FSManifestStore) scope(target domain.TargetPath) string {
	if s.packageDir == "" {
		return ""
	}
	return hashString(canonicalRoot(s.packageDir) + "\x00" + canonicalRoot(target.String()))
}

func (s *FSManifestStore) read(ctx context.Context, target domain.TargetPath) (storedManifest, error) {
	data, err := s.fs.ReadFile(ctx, s.getManifestPath(target))
	if errors.Is(err, os.ErrNotExist) {
		return storedManifest{Manifest: New()}, nil
	}
	if err != nil {
		return storedManifest{}, fmt.Errorf("failed to read manifest: %w", err)
	}
	var file storedManifest
	if err := json.Unmarshal(data, &file); err != nil {
		return storedManifest{}, fmt.Errorf("failed to parse manifest: %w", err)
	}
	if file.Packages == nil {
		return storedManifest{}, fmt.Errorf("invalid manifest: missing packages")
	}
	if file.Scope == "" && s.packageDir != "" {
		scope, err := legacyScope(file.Packages)
		if err != nil {
			return storedManifest{}, err
		}
		file.Scope = scope
	}
	return file, nil
}

// Older manifests store each package's full path. Strip the whole package
// name, including category components such as editors/vim.
func legacyScope(packages map[string]PackageInfo) (string, error) {
	var scope string
	for name, pkg := range packages {
		if pkg.PackageDir == "" || pkg.TargetDir == "" {
			continue
		}
		root := filepath.Clean(pkg.PackageDir)
		for range strings.SplitSeq(name, string(filepath.Separator)) {
			root = filepath.Dir(root)
		}
		if filepath.Join(root, name) != filepath.Clean(pkg.PackageDir) {
			return "", fmt.Errorf("invalid manifest package path %q for %q", pkg.PackageDir, name)
		}
		key := hashString(canonicalRoot(root) + "\x00" + canonicalRoot(pkg.TargetDir))
		if scope != "" && scope != key {
			return "", fmt.Errorf("legacy manifest combines different source or target directories. Separate the installation records before continuing")
		}
		scope = key
	}
	return scope, nil
}

// NewFSManifestStore creates filesystem-based manifest store.
// Manifest is stored in the target directory for backward compatibility.
func NewFSManifestStore(fs domain.FS) *FSManifestStore {
	return &FSManifestStore{
		fs:          fs,
		manifestDir: "", // Empty means use target directory
	}
}

// NewFSManifestStoreWithDir creates filesystem-based manifest store with custom directory.
// Manifest is stored in the specified manifestDir instead of target directory.
func NewFSManifestStoreWithDir(fs domain.FS, manifestDir string) *FSManifestStore {
	return &FSManifestStore{
		fs:          fs,
		manifestDir: manifestDir,
	}
}

// Load retrieves manifest from configured directory
func (s *FSManifestStore) Load(ctx context.Context, targetDir domain.TargetPath) domain.Result[Manifest] {
	if ctx.Err() != nil {
		return domain.Err[Manifest](ctx.Err())
	}

	file, err := s.read(ctx, targetDir)
	if err != nil {
		return domain.Err[Manifest](err)
	}
	m := file.Manifest
	if scope := s.scope(targetDir); scope != "" && file.Scope != "" && file.Scope != scope {
		var ok bool
		m, ok = file.Other[scope]
		if !ok {
			return domain.Ok(New())
		}
	}
	if m.Packages == nil {
		return domain.Err[Manifest](fmt.Errorf("invalid manifest: missing packages"))
	}
	if m.Hashes == nil {
		m.Hashes = make(map[string]string)
	}

	return domain.Ok(m)
}

// getManifestPath returns the full path to the manifest file.
// Uses manifestDir if configured, otherwise falls back to targetDir.
func (s *FSManifestStore) getManifestPath(targetDir domain.TargetPath) string {
	if s.manifestDir != "" {
		return filepath.Join(s.manifestDir, manifestFileName)
	}
	return filepath.Join(targetDir.String(), manifestFileName)
}

// Save persists manifest to configured directory.
// Uses advisory file locking to prevent concurrent write corruption.
func (s *FSManifestStore) Save(ctx context.Context, targetDir domain.TargetPath, manifest Manifest) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	// Update timestamp
	manifest.UpdatedAt = time.Now()

	manifestPath := s.getManifestPath(targetDir)

	// Ensure manifest directory exists
	manifestDir := filepath.Dir(manifestPath)
	if !s.fs.Exists(ctx, manifestDir) {
		if err := s.fs.MkdirAll(ctx, manifestDir, 0755); err != nil {
			return fmt.Errorf("failed to create manifest directory: %w", err)
		}
	}

	// Acquire advisory lock to prevent concurrent manifest corruption.
	// Best-effort: if locking fails (e.g., MemFS in tests), proceed without lock.
	lock := NewFileLock(manifestDir)
	lockErr := lock.Lock(5 * time.Second)
	if lockErr == nil {
		defer lock.Unlock()
	}

	file, err := s.read(ctx, targetDir)
	if err != nil {
		return err
	}
	scope := s.scope(targetDir)
	if scope == "" || file.Scope == "" || file.Scope == scope {
		file.Manifest = manifest
		if scope != "" {
			file.Scope = scope
		}
	} else {
		if file.Other == nil {
			file.Other = make(map[string]Manifest)
		}
		file.Other[scope] = manifest
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal manifest: %w", err)
	}

	// Atomic write via temp file and rename
	tempPath := manifestPath + ".tmp"

	// Write to temp file
	if err := s.fs.WriteFile(ctx, tempPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write temp manifest: %w", err)
	}

	// Atomic rename
	if err := s.fs.Rename(ctx, tempPath, manifestPath); err != nil {
		// Ignore cleanup error: best-effort during error recovery.
		// Temp file (.dot-manifest.json.tmp) is harmless and will be
		// overwritten on next successful write operation.
		_ = s.fs.Remove(ctx, tempPath)
		return fmt.Errorf("failed to rename manifest: %w", err)
	}

	return nil
}

// OtherTarget reports a separate package whose source tree overlaps the
// selected package. A package may itself contain a nested package.
func (s *FSManifestStore) OtherTarget(ctx context.Context, target domain.TargetPath, name string) (string, error) {
	if s.packageDir == "" {
		return "", nil
	}
	file, err := s.read(ctx, target)
	if err != nil {
		return "", err
	}
	scope := s.scope(target)
	if file.Other == nil {
		file.Other = make(map[string]Manifest)
	}
	file.Other[file.Scope] = file.Manifest
	root := canonicalRoot(filepath.Join(s.packageDir, name))
	for key, state := range file.Other {
		for pkg, info := range state.Packages {
			if (key == scope && pkg == name) || info.PackageDir == "" {
				continue
			}
			other := canonicalRoot(info.PackageDir)
			if containsPackagePath(root, other) || containsPackagePath(other, root) {
				return info.TargetDir, nil
			}
		}
	}
	return "", nil
}

func containsPackagePath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && filepath.IsLocal(rel)
}
