package dot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/yaklabco/dot/internal/cli/shellquote"
	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/executor"
	"github.com/yaklabco/dot/internal/manifest"
	"github.com/yaklabco/dot/internal/scanner"
)

// UnmanageOptions configures unmanage behavior.
type UnmanageOptions struct {
	// Forget drops only the manifest records, preserving all files and links.
	Forget bool
	// Purge deletes the package directory instead of restoring files
	Purge bool
	// Restore moves adopted files back to target directory (default for adopted packages)
	Restore bool
	// Cleanup removes orphaned manifest entries (packages with no links or missing directories)
	Cleanup bool
}

// DefaultUnmanageOptions returns default unmanage options.
func DefaultUnmanageOptions() UnmanageOptions {
	return UnmanageOptions{
		Purge:   false,
		Restore: true,  // Restore adopted packages by default
		Cleanup: false, // Manual opt-in for cleanup
	}
}

// UnmanageService handles package removal (unmanage operations).
type UnmanageService struct {
	fs          FS
	logger      Logger
	executor    *executor.Executor
	manifestSvc *ManifestService
	packageDir  string
	targetDir   string
	dryRun      bool
}

// newUnmanageService creates a new UnmanageService instance.
func newUnmanageService(
	fs FS,
	logger Logger,
	exec *executor.Executor,
	manifestSvc *ManifestService,
	packageDir string,
	targetDir string,
	dryRun bool,
) *UnmanageService {
	return &UnmanageService{
		fs:          fs,
		logger:      logger,
		executor:    exec,
		manifestSvc: manifestSvc,
		packageDir:  packageDir,
		targetDir:   targetDir,
		dryRun:      dryRun,
	}
}

// Unmanage removes the specified packages by deleting symlinks.
// Uses default options (restore adopted packages, don't purge).
func (s *UnmanageService) Unmanage(ctx context.Context, packages ...string) error {
	return s.UnmanageWithOptions(ctx, DefaultUnmanageOptions(), packages...)
}

// UnmanageWithOptions removes packages with specified options.
func (s *UnmanageService) UnmanageWithOptions(ctx context.Context, opts UnmanageOptions, packages ...string) error {
	_, err := s.run(ctx, opts, packages, false, s.dryRun)
	return err
}

// UnmanageAll removes all installed packages and counts only affected entries.
func (s *UnmanageService) UnmanageAll(ctx context.Context, opts UnmanageOptions) (int, error) {
	plan, err := s.run(ctx, opts, nil, true, s.dryRun)
	if err != nil {
		return 0, err
	}
	return len(plan.Metadata.ChangedPackages), nil
}

// PlanUnmanage computes the default removal plan.
func (s *UnmanageService) PlanUnmanage(ctx context.Context, packages ...string) (Plan, error) {
	return s.run(ctx, DefaultUnmanageOptions(), packages, false, true)
}

// PlanUnmanageWithOptions previews removals, restorations and manifest-only changes.
func (c *Client) PlanUnmanageWithOptions(ctx context.Context, opts UnmanageOptions, packages ...string) (Plan, error) {
	return c.unmanageSvc.run(ctx, opts, packages, false, true)
}

// UnmanageWithResult returns the plan actually executed, including skipped entries.
func (c *Client) UnmanageWithResult(ctx context.Context, opts UnmanageOptions, packages ...string) (Plan, error) {
	return c.unmanageSvc.run(ctx, opts, packages, false, c.config.DryRun)
}

func (s *UnmanageService) run(ctx context.Context, opts UnmanageOptions, names []string, all, preview bool) (Plan, error) {
	if (opts.Purge && (opts.Cleanup || opts.Forget || opts.Restore)) || (opts.Cleanup && opts.Forget) {
		return Plan{}, fmt.Errorf("purge, cleanup, forget and restore are incompatible")
	}
	if len(names) == 0 && !all {
		return Plan{}, fmt.Errorf("no packages specified")
	}
	target := NewTargetPath(s.targetDir)
	if target.IsErr() {
		return Plan{}, target.UnwrapErr()
	}
	result := s.manifestSvc.Load(ctx, target.Unwrap())
	if result.IsErr() {
		return Plan{}, result.UnwrapErr()
	}
	m := result.Unwrap()
	if all {
		names = slices.Sorted(maps.Keys(m.Packages))
	} else {
		names = slices.Clone(names)
		slices.Sort(names)
		names = slices.Compact(names)
	}
	plan, err := s.planUnmanageWithOptions(ctx, m, names, opts)
	if err != nil || preview || len(plan.Metadata.ChangedPackages) == 0 {
		return plan, err
	}
	return s.applyRemoval(ctx, m, target.Unwrap(), plan)
}

func (s *UnmanageService) applyRemoval(ctx context.Context, m manifest.Manifest, target TargetPath, plan Plan) (Plan, error) {
	commit := func() error {
		return s.manifestSvc.RemovePackages(ctx, target, plan.Metadata.ChangedPackages)
	}
	if len(plan.Operations) == 0 {
		return plan, commit()
	}

	if err := executeWithStaging(ctx, s.executor, s.fs, plan, commit); err != nil {
		return Plan{}, err
	}
	s.cleanEmptyParentDirs(ctx, m, plan.Metadata.ChangedPackages)
	return plan, nil
}

func (s *UnmanageService) planUnmanageWithOptions(ctx context.Context, m manifest.Manifest, packages []string, opts UnmanageOptions) (Plan, error) {
	plan := Plan{PackageOperations: make(map[string][]OperationID)}
	plan.Metadata.PackageCount = len(packages)
	for _, pkg := range packages {
		info, exists := m.GetPackage(pkg)
		if !exists {
			return Plan{}, domain.ErrPackageNotFound{Package: pkg}
		}
		if !validPackagePath(pkg) || pkg != info.Name {
			return Plan{}, fmt.Errorf("invalid manifest package %q", pkg)
		}
		if opts.Cleanup && !s.isPackageOrphaned(ctx, pkg, info) {
			plan.Metadata.SkippedPackages = append(plan.Metadata.SkippedPackages, pkg)
			continue
		}
		plan.Metadata.ChangedPackages = append(plan.Metadata.ChangedPackages, pkg)
		for _, path := range info.Backups {
			plan.Metadata.RetainedBackups = append(plan.Metadata.RetainedBackups, path)
		}
		for _, paths := range info.PriorBackups {
			plan.Metadata.RetainedBackups = append(plan.Metadata.RetainedBackups, paths...)
		}
		if opts.Cleanup || opts.Forget {
			continue
		}
		ops, err := s.removalOperations(ctx, info, opts)
		if err != nil {
			return Plan{}, err
		}
		for _, op := range ops {
			plan.PackageOperations[pkg] = append(plan.PackageOperations[pkg], op.ID())
		}
		plan.Operations = append(plan.Operations, ops...)
	}
	slices.Sort(plan.Metadata.RetainedBackups)
	plan.Metadata.OperationCount = len(plan.Operations)
	return plan, nil
}

func (s *UnmanageService) removalOperations(ctx context.Context, info manifest.PackageInfo, opts UnmanageOptions) ([]Operation, error) {
	pkg := info.Name
	if err := checkDirectories(ctx, s.fs, s.packageDir, pkg); err != nil {
		return nil, err
	}
	var ops []Operation
	for _, link := range info.Links {
		dest, found, err := s.ownedLink(ctx, info, link)
		if err != nil {
			return nil, err
		}
		if found {
			target := NewTargetPath(filepath.Join(s.targetDir, link)).Unwrap()
			ops = append(ops, NewLinkDeleteWithDestination(OperationID("unmanage-link-"+link), target, dest))
		}
	}
	if info.Source == manifest.SourceAdopted && opts.Restore {
		restore, err := s.createRestoreOperations(ctx, info)
		if err != nil {
			return nil, fmt.Errorf("cannot restore %s: %w", pkg, err)
		}
		ops = append(ops, restore...)
	}
	if opts.Purge {
		purge, err := s.purgeOperations(ctx, info)
		if err != nil {
			return nil, err
		}
		ops = append(ops, purge...)
	}
	return ops, nil
}

func (s *UnmanageService) purgeOperations(ctx context.Context, info manifest.PackageInfo) ([]Operation, error) {
	pkg := info.Name
	var ops []Operation
	if store, ok := s.manifestSvc.store.(*manifest.FSManifestStore); ok {
		other, err := store.OtherTarget(ctx, NewTargetPath(s.targetDir).Unwrap(), pkg)
		if err != nil {
			return nil, err
		}
		if other != "" {
			return nil, fmt.Errorf("cannot purge %q while its source overlaps another package installed in %q", pkg, other)
		}
	}
	path := filepath.Join(s.packageDir, pkg)
	if s.fs.Exists(ctx, path) {
		ops = append(ops, NewDirRemoveAll(OperationID("purge-"+pkg), NewFilePath(path).Unwrap()))
	}
	layout := layoutPath(path, true)
	if info.Source == manifest.SourceAdopted && s.fs.Exists(ctx, layout) {
		if _, _, err := readLayout(ctx, s.fs, path); err != nil {
			return nil, err
		}
		ops = append(ops, NewDirRemoveAll(OperationID("purge-layout-"+pkg), NewFilePath(layout).Unwrap()))
	}
	return ops, nil
}

func (s *UnmanageService) ownedLink(ctx context.Context, info manifest.PackageInfo, link string) (string, bool, error) {
	if !localMember(link) {
		return "", false, fmt.Errorf("invalid manifest link %q", link)
	}
	if err := checkDirectories(ctx, s.fs, s.targetDir, filepath.Dir(link)); err != nil {
		return "", false, err
	}
	path := filepath.Join(s.targetDir, link)
	fi, err := s.fs.Lstat(ctx, path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return "", false, ErrConflict{Path: path, Reason: "expected a symlink but found a regular file or directory"}
	}
	dest, err := s.fs.ReadLink(ctx, path)
	if err != nil {
		return "", false, err
	}
	return dest, true, s.checkOwnership(info, link, dest)
}

func (s *UnmanageService) checkOwnership(info manifest.PackageInfo, link, dest string) error {
	target := filepath.Join(s.targetDir, link)
	root := filepath.Join(s.packageDir, info.Name)
	actual := domain.LinkDestination(s.fs, target, dest)
	expected := root
	if member, ok := info.Members[link]; ok {
		expected = filepath.Join(root, member.Path)
		if filepath.IsLocal(member.Path) && actual == expected {
			return nil
		}
	} else if rel, err := filepath.Rel(root, actual); err == nil && legacyLinkMatches(info, link, rel) {
		return nil
	} else {
		expected = filepath.Join(root, translatePathComponents(link))
	}
	command := shellquote.Join("dot", "--dir", s.packageDir, "--target", s.targetDir, "unmanage", "--forget", "--", info.Name)
	return ErrConflict{Path: target, Reason: fmt.Sprintf("link points to %q, expected %q. Use %s to drop stale ownership without deleting files", actual, expected, command)}
}

// Without an exact member record, only accept destinations that map back
// to this target in a supported legacy layout.
func legacyLinkMatches(info manifest.PackageInfo, link, member string) bool {
	if !filepath.IsLocal(member) {
		return false
	}
	if member == "." {
		return info.Source == manifest.SourceAdopted && len(info.Links) == 1
	}
	for _, relative := range []string{member, scanner.TranslatePathAll(member)} {
		if link == relative || link == filepath.Join(scanner.TranslatePackageName(info.Name), relative) {
			return true
		}
	}
	return false
}

// cleanEmptyParentDirs removes empty directories left behind after symlink deletion.
// It walks parent directories bottom-up for each deleted link until reaching targetDir.
func (s *UnmanageService) cleanEmptyParentDirs(ctx context.Context, m manifest.Manifest, packages []string) {
	// Collect all parent directories from deleted links, deepest first
	dirs := make(map[string]struct{})
	for _, pkg := range packages {
		pkgInfo, exists := m.GetPackage(pkg)
		if !exists {
			continue
		}
		for _, link := range pkgInfo.Links {
			// Walk up from parent of the link to targetDir
			dir := filepath.Dir(filepath.Join(s.targetDir, link))
			for dir != s.targetDir && strings.HasPrefix(dir, s.targetDir) {
				dirs[dir] = struct{}{}
				dir = filepath.Dir(dir)
			}
		}
	}

	// Sort deepest first (longest path first)
	sorted := make([]string, 0, len(dirs))
	for d := range dirs {
		sorted = append(sorted, d)
	}
	sort.Slice(sorted, func(i, j int) bool {
		return strings.Count(sorted[i], string(filepath.Separator)) >
			strings.Count(sorted[j], string(filepath.Separator))
	})

	// Try to remove each directory if empty
	for _, dir := range sorted {
		entries, err := s.fs.ReadDir(ctx, dir)
		if err != nil {
			continue
		}
		if len(entries) == 0 {
			if err := s.fs.Remove(ctx, dir); err != nil {
				s.logger.Debug(ctx, "failed_to_remove_empty_dir", "dir", dir, "error", err)
			} else {
				s.logger.Debug(ctx, "removed_empty_directory", "dir", dir)
			}
		}
	}
}

// isPackageOrphaned checks if a package is orphaned (has no valid links or missing package directory).
func (s *UnmanageService) isPackageOrphaned(ctx context.Context, pkg string, pkgInfo manifest.PackageInfo) bool {
	// Check if package directory exists
	pkgPath := filepath.Join(s.packageDir, pkg)
	if !s.fs.Exists(ctx, pkgPath) {
		s.logger.Debug(ctx, "package_directory_missing", "package", pkg)
		return true
	}

	// Check if any symlinks actually exist
	hasValidLinks := false
	for _, link := range pkgInfo.Links {
		linkPath := filepath.Join(s.targetDir, link)
		if s.fs.Exists(ctx, linkPath) {
			hasValidLinks = true
			break
		}
	}

	if !hasValidLinks && len(pkgInfo.Links) > 0 {
		s.logger.Debug(ctx, "no_valid_links_found", "package", pkg)
		return true
	}

	return false
}

// createDirectoryRestoreOperations handles restoration of directory packages.
// Detects and handles corrupted nested structures.
func (s *UnmanageService) createDirectoryRestoreOperations(ctx context.Context, pkg, link, pkgRootPath, targetFilePath string) []Operation {
	// Improved detection: check what actually exists in package
	linkBase := filepath.Base(link)
	translatedName := scanner.UntranslateDotfile(linkBase)
	fileInPackage := filepath.Join(pkgRootPath, translatedName)

	// Check if fileInPackage exists AND is a file (not directory)
	if s.fs.Exists(ctx, fileInPackage) {
		fileInfo, err := s.fs.Stat(ctx, fileInPackage)
		if err == nil && !fileInfo.IsDir() {
			// Single file adoption - restore the file
			s.logger.Info(ctx, "restoring_adopted_file", "package", pkg, "file", translatedName)

			sourceResult := NewFilePath(fileInPackage)
			if !sourceResult.IsOk() {
				return nil
			}

			destResult := NewFilePath(targetFilePath)
			if !destResult.IsOk() {
				return nil
			}

			id := OperationID(fmt.Sprintf("restore-file-%s", link))
			return []Operation{NewFileBackup(id, sourceResult.Unwrap(), destResult.Unwrap())}
		}

		// If fileInPackage is a directory, it's likely corruption
		if err == nil && fileInfo.IsDir() {
			s.logger.Warn(ctx, "detected_nested_structure", "package", pkg, "nested_dir", translatedName)
			return s.createCorruptedStructureRepair(ctx, pkg, fileInPackage, targetFilePath)
		}
	}

	// Standard directory adoption - package root IS the adopted directory
	s.logger.Info(ctx, "restoring_adopted_directory", "package", pkg, "link", link)

	sourceResult := NewFilePath(pkgRootPath)
	if !sourceResult.IsOk() {
		return nil
	}

	destResult := NewFilePath(targetFilePath)
	if !destResult.IsOk() {
		return nil
	}

	id := OperationID(fmt.Sprintf("restore-dir-%s", pkg))
	return []Operation{NewDirCopy(id, sourceResult.Unwrap(), destResult.Unwrap())}
}

// createCorruptedStructureRepair attempts to repair a nested directory structure.
// This handles the case where a package has a corrupted nested structure like dot-ssh/dot-ssh/files.
func (s *UnmanageService) createCorruptedStructureRepair(ctx context.Context, pkg, nestedPath, targetPath string) []Operation {
	// Copy from the nested incorrect location
	sourceResult := NewFilePath(nestedPath)
	if !sourceResult.IsOk() {
		return nil
	}

	destResult := NewFilePath(targetPath)
	if !destResult.IsOk() {
		return nil
	}

	s.logger.Info(ctx, "repairing_corrupted_structure", "package", pkg, "nested", nestedPath)

	id := OperationID(fmt.Sprintf("repair-nested-%s", pkg))
	return []Operation{NewDirCopy(id, sourceResult.Unwrap(), destResult.Unwrap())}
}

// createRestoreOperations restores each adopted member to its original path.
// Legacy packages lack a mapping, so first try the encoded nested filename.
func (s *UnmanageService) createRestoreOperations(ctx context.Context, info manifest.PackageInfo) ([]Operation, error) {
	root := filepath.Join(s.packageDir, info.Name)
	ops := make([]Operation, 0, len(info.Links))
	for _, link := range info.Links {
		target := filepath.Join(s.targetDir, link)
		member, recorded := info.Members[link]
		if !recorded {
			member.Path = translatePathComponents(link)
			if !s.fs.Exists(ctx, filepath.Join(root, member.Path)) {
				ops = append(ops, s.createDirectoryRestoreOperations(ctx, info.Name, link, root, target)...)
				continue
			}
		} else if !member.Adopted {
			continue
		}
		if !filepath.IsLocal(member.Path) {
			return nil, fmt.Errorf("invalid package member %q", member.Path)
		}
		if err := checkDirectories(ctx, s.fs, root, filepath.Dir(member.Path)); err != nil {
			return nil, err
		}
		path := filepath.Join(root, member.Path)
		fi, err := s.fs.Lstat(ctx, path)
		if err != nil {
			return nil, err
		}
		if fi.IsDir() != member.Directory || (fi.Mode()&os.ModeSymlink != 0) != member.Symlink {
			return nil, fmt.Errorf("package member %q changed type", path)
		}
		src := NewFilePath(path).Unwrap()
		dest := NewFilePath(target).Unwrap()
		id := OperationID("restore-" + link)
		if member.Directory {
			ops = append(ops, NewDirCopy(id, src, dest))
		} else {
			ops = append(ops, NewFileBackup(id, src, dest))
		}
	}
	return ops, nil
}
