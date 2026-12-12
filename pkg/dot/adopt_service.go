package dot

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaklabco/dot/internal/executor"
	"github.com/yaklabco/dot/internal/manifest"
	"github.com/yaklabco/dot/internal/scanner"
)

// AdoptService handles file adoption operations.
type AdoptService struct {
	fs          FS
	logger      Logger
	executor    *executor.Executor
	manifestSvc *ManifestService
	packageDir  string
	targetDir   string
	dryRun      bool
}

// newAdoptService creates a new adopt service.
func newAdoptService(
	fs FS,
	logger Logger,
	exec *executor.Executor,
	manifestSvc *ManifestService,
	packageDir string,
	targetDir string,
	dryRun bool,
) *AdoptService {
	return &AdoptService{
		fs:          fs,
		logger:      logger,
		executor:    exec,
		manifestSvc: manifestSvc,
		packageDir:  packageDir,
		targetDir:   targetDir,
		dryRun:      dryRun,
	}
}

// GetManagedPaths returns a map of all paths currently managed by dot.
// The map keys are absolute paths that are already symlinked.
// This is useful for filtering out already-managed files during discovery.
func (s *AdoptService) GetManagedPaths(ctx context.Context) (map[string]struct{}, error) {
	// Load manifest
	targetPath := NewTargetPath(s.targetDir)
	if targetPath.IsErr() {
		return nil, targetPath.UnwrapErr()
	}

	result := s.manifestSvc.Load(ctx, targetPath.Unwrap())
	if result.IsErr() {
		err := result.UnwrapErr()
		// If manifest doesn't exist, return empty map
		if os.IsNotExist(err) {
			return make(map[string]struct{}), nil
		}
		return nil, fmt.Errorf("load manifest: %w", err)
	}

	m := result.Unwrap()

	// Extract all managed paths
	managedPaths := make(map[string]struct{})
	for _, pkg := range m.Packages {
		for _, link := range pkg.Links {
			// Convert relative link to absolute path
			absPath := filepath.Join(s.targetDir, link)
			managedPaths[absPath] = struct{}{}
		}
	}

	return managedPaths, nil
}

// resolveAdoptPath resolves a file path for adoption based on context.
// Resolution rules:
//   - Absolute paths (starting with / or ~): used as-is
//   - Relative paths starting with ./: resolved from current working directory
//   - Bare paths: resolved from target directory (default behavior)
func (s *AdoptService) resolveAdoptPath(ctx context.Context, file string) (string, error) {
	// Already absolute path
	if filepath.IsAbs(file) {
		return file, nil
	}

	// Tilde expansion
	if strings.HasPrefix(file, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot expand ~: %w", err)
		}
		if file == "~" {
			return home, nil
		}
		if strings.HasPrefix(file, "~/") {
			return filepath.Join(home, file[2:]), nil
		}
		// Reject malformed tilde paths like ~user/path or ~abc
		return "", fmt.Errorf("unsupported tilde expansion: %s (only ~ and ~/ are supported)", file)
	}

	// Explicit relative path from pwd (starts with ./ or ../)
	if strings.HasPrefix(file, "./") || strings.HasPrefix(file, "../") {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("cannot get working directory: %w", err)
		}
		absPath, err := filepath.Abs(filepath.Join(cwd, file))
		if err != nil {
			return "", fmt.Errorf("cannot resolve path: %w", err)
		}
		return absPath, nil
	}

	// Bare path: resolve from target directory (backward compatible default)
	return filepath.Join(s.targetDir, file), nil
}

// Adopt moves existing files from target into package then creates symlinks.
func (s *AdoptService) Adopt(ctx context.Context, files []string, pkg string) error {
	return s.adoptBatch(ctx, map[string][]string{pkg: files}, nil)
}

// AdoptBatch validates all selected packages before moving any files.
func (c *Client) AdoptBatch(ctx context.Context, filesByPackage map[string][]string) error {
	return c.adoptSvc.adoptBatch(ctx, filesByPackage, nil)
}

// PlanAdoptBatch validates all selections together, including overlapping paths
// in different packages. The returned plan contains no applied changes.
func (c *Client) PlanAdoptBatch(ctx context.Context, filesByPackage map[string][]string) (Plan, error) {
	return c.adoptSvc.PlanAdoptBatch(ctx, filesByPackage)
}

// PlanAdoptBatch builds the complete plan used by preview and execution.
func (s *AdoptService) PlanAdoptBatch(ctx context.Context, groups map[string][]string) (Plan, error) {
	target := NewTargetPath(s.targetDir)
	if target.IsErr() {
		return Plan{}, target.UnwrapErr()
	}
	if state := s.manifestSvc.Load(ctx, target.Unwrap()); state.IsErr() {
		return Plan{}, fmt.Errorf("load manifest: %w", state.UnwrapErr())
	}
	plan := Plan{PackageOperations: make(map[string][]OperationID)}
	names := slices.Sorted(maps.Keys(groups))
	for _, pkg := range names {
		next, err := s.PlanAdopt(ctx, groups[pkg], pkg)
		if err != nil {
			return Plan{}, err
		}
		plan.Operations = append(plan.Operations, next.Operations...)
		plan.PackageOperations[pkg] = next.PackageOperations[pkg]
	}
	if err := validateAdoptionTargets(plan.Operations); err != nil {
		return Plan{}, err
	}
	if err := s.executor.Preflight(ctx, plan); err != nil {
		return Plan{}, fmt.Errorf("blocked adoption plan: %w. Check that the package directory exists and is writable", err)
	}
	plan.Metadata.PackageCount = len(names)
	plan.Metadata.OperationCount = len(plan.Operations)
	return plan, nil
}

func (s *AdoptService) adoptBatch(ctx context.Context, groups map[string][]string, mutate func(*manifest.Manifest) error) error {
	plan, err := s.PlanAdoptBatch(ctx, groups)
	if err != nil {
		return err
	}
	if s.dryRun {
		return nil
	}
	target := NewTargetPath(s.targetDir).Unwrap()
	names := slices.Sorted(maps.Keys(plan.PackageOperations))
	commit := func() error {
		return s.manifestSvc.update(ctx, target, s.packageDir, names, plan, manifest.SourceAdopted, mutate)
	}
	if len(plan.Operations) == 0 {
		if mutate != nil {
			return commit()
		}
		return nil
	}
	result := s.executor.ExecuteWithCommit(ctx, plan, commit)
	if result.IsErr() {
		return result.UnwrapErr()
	}
	return nil
}

func (s *AdoptService) validatePackage(ctx context.Context, pkg string) error {
	if !validPackagePath(pkg) || filepath.Base(pkg) != pkg {
		return fmt.Errorf("invalid package name %q", pkg)
	}
	if isReservedPackageName(pkg) {
		return fmt.Errorf("package %q is reserved for dot's internal use. Choose another name, for example 'dot adopt config-files .config'", pkg)
	}
	packagePathResult := NewPackagePath(s.packageDir)
	if !packagePathResult.IsOk() {
		return packagePathResult.UnwrapErr()
	}
	targetPathResult := NewTargetPath(s.targetDir)
	if !targetPathResult.IsOk() {
		return targetPathResult.UnwrapErr()
	}
	if s.manifestSvc != nil {
		state := s.manifestSvc.Load(ctx, targetPathResult.Unwrap())
		if state.IsErr() {
			return state.UnwrapErr()
		}
		m := state.Unwrap()
		if previous, exists := m.GetPackage(pkg); exists && previous.Source != manifest.SourceAdopted {
			return fmt.Errorf("package %q already contains managed links. Adopt into a separate package", pkg)
		}
	}
	return checkDirectories(ctx, s.fs, s.packageDir, pkg)
}

// Portable adoption metadata controls every installation of this package.
// Adding it to an ordinary tree would hide its existing members on refresh,
// even on machines that do not share our manifest.
func (s *AdoptService) checkExistingLayout(ctx context.Context, pkg string) error {
	root := filepath.Join(s.packageDir, pkg)
	entries, err := s.fs.ReadDir(ctx, root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	layout, _, err := readLayout(ctx, s.fs, root)
	if err != nil || len(layout.Members) != 0 {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("package %q already exists with ordinary files. Adopt into a separate package", pkg)
	}
	if s.manifestSvc != nil {
		if store, ok := s.manifestSvc.store.(*manifest.FSManifestStore); ok {
			other, err := store.OtherTarget(ctx, NewTargetPath(s.targetDir).Unwrap(), pkg)
			if err != nil {
				return err
			}
			if other != "" {
				return fmt.Errorf("package %q overlaps an installation in %q. Adopt into a separate package", pkg, other)
			}
		}
	}
	return nil
}

func (s *AdoptService) needsPackageDir(ctx context.Context, pkgPath string, files []string) (bool, error) {
	if len(files) == 0 || s.fs.Exists(ctx, pkgPath) {
		return false, nil
	}
	if len(files) == 1 {
		path, err := s.resolveAdoptPath(ctx, files[0])
		if err != nil {
			return false, err
		}
		if fi, err := s.fs.Lstat(ctx, path); err == nil && fi.IsDir() {
			return false, nil
		}
	}
	return true, nil
}

// PlanAdopt computes the execution plan for adopting files.
func (s *AdoptService) PlanAdopt(ctx context.Context, files []string, pkg string) (Plan, error) {
	if err := s.validatePackage(ctx, pkg); err != nil {
		return Plan{}, err
	}
	pkgPath := filepath.Join(s.packageDir, pkg)
	operations := make([]Operation, 0, len(files)*2+1)
	createDir, err := s.needsPackageDir(ctx, pkgPath, files)
	if err != nil {
		return Plan{}, err
	}
	if createDir {
		// Add operation to create package directory
		pkgPathResult := NewFilePath(pkgPath)
		if pkgPathResult.IsErr() {
			return Plan{}, fmt.Errorf("invalid package path %s: %w", pkgPath, pkgPathResult.UnwrapErr())
		}
		dirID := OperationID(fmt.Sprintf("adopt-create-pkg-%s", pkg))
		operations = append(operations, NewDirCreate(dirID, pkgPathResult.Unwrap()))
	}

	dirs := make(map[OperationID]bool)
	for _, file := range files {
		fileOps, err := s.planAdoptFile(ctx, file, pkgPath, len(files) == 1)
		if err != nil {
			return Plan{}, err
		}
		for _, op := range fileOps {
			if _, ok := op.(DirCreate); ok {
				if dirs[op.ID()] {
					continue
				}
				dirs[op.ID()] = true
			}
			operations = append(operations, op)
		}
	}

	if err := validateAdoptionTargets(operations); err != nil {
		return Plan{}, err
	}
	if len(operations) != 0 {
		if err := s.checkExistingLayout(ctx, pkg); err != nil {
			return Plan{}, err
		}
		layout, err := s.planLayout(ctx, pkgPath, operations)
		if err != nil {
			return Plan{}, err
		}
		operations = append(operations, layout)
	}
	// Build PackageOperations map for manifest tracking
	packageOps := make(map[string][]OperationID)
	opIDs := make([]OperationID, 0, len(operations))
	for _, op := range operations {
		opIDs = append(opIDs, op.ID())
	}
	packageOps[pkg] = opIDs

	return Plan{
		Operations:        operations,
		PackageOperations: packageOps,
		Metadata: PlanMetadata{
			PackageCount:   1,
			OperationCount: len(operations),
		},
	}, nil
}

func validateAdoptionTargets(ops []Operation) error {
	var paths []string
	for _, op := range ops {
		if link, ok := op.(LinkCreate); ok {
			paths = append(paths, link.Target.String(), link.Source.String())
		}
	}
	claimed := make(map[string]bool)
	for _, path := range paths {
		if claimed[path] {
			return fmt.Errorf("duplicate adoption path %q", path)
		}
		claimed[path] = true
	}
	for _, path := range paths {
		for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if claimed[dir] {
				return fmt.Errorf("overlapping adoption paths %q and %q", dir, path)
			}
		}
	}
	return nil
}

// planAdoptFile plans the operations for adopting a single file or directory.
func (s *AdoptService) planAdoptFile(ctx context.Context, file, pkgPath string, single bool) ([]Operation, error) {
	sourceFile, err := s.resolveAdoptPath(ctx, file)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve path %s: %w", file, err)
	}

	if !s.fs.Exists(ctx, sourceFile) {
		return nil, ErrSourceNotFound{Path: sourceFile}
	}

	if err := s.validateAdoptSource(ctx, file, sourceFile); err != nil {
		return nil, err
	}

	info, err := s.fs.Lstat(ctx, sourceFile)
	if err != nil {
		return nil, fmt.Errorf("failed to check if directory: %w", err)
	}

	adoptedRelPath, err := s.packageMember(ctx, file, sourceFile, pkgPath, info.IsDir() && single)
	if err != nil {
		return nil, err
	}
	destFile := filepath.Join(pkgPath, adoptedRelPath)
	operations := s.planIntermediateDirs(ctx, adoptedRelPath, pkgPath)

	sourceLinkPathResult := NewTargetPath(sourceFile)
	if !sourceLinkPathResult.IsOk() {
		return nil, sourceLinkPathResult.UnwrapErr()
	}
	destPathResult := NewFilePath(destFile)
	if !destPathResult.IsOk() {
		return nil, destPathResult.UnwrapErr()
	}

	moveID := OperationID(fmt.Sprintf("adopt-move-%s", file))
	linkID := OperationID(fmt.Sprintf("adopt-link-%s", file))

	var move Operation = NewFileMove(moveID, sourceLinkPathResult.Unwrap(), destPathResult.Unwrap())
	if _, err := s.fs.Lstat(ctx, destFile); err == nil {
		relink := relinkFile{NewFileDeleteWithBackup(moveID, NewFilePath(sourceFile).Unwrap(), destPathResult.Unwrap())}
		if err := relink.compare(ctx, s.fs); err != nil {
			return nil, err
		}
		move = relink
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	operations = append(operations, move,
		NewLinkCreate(linkID, destPathResult.Unwrap(), sourceLinkPathResult.Unwrap()),
	)
	return operations, nil
}

func (s *AdoptService) packageMember(ctx context.Context, file, sourceFile, pkgPath string, wholeDir bool) (string, error) {
	// Compute relative path from target dir to preserve nested directory structure.
	// For a file at .config/nvim/init.vim, we translate each path component
	// (e.g., .config -> dot-config) and use the full relative path in the package.
	relPath, err := filepath.Rel(s.targetDir, sourceFile)
	if err != nil || !filepath.IsLocal(relPath) || relPath == "." {
		return "", fmt.Errorf("cannot adopt %q outside the target %q", file, s.targetDir)
	}
	if err := checkDirectories(ctx, s.fs, s.targetDir, filepath.Dir(relPath)); err != nil {
		return "", err
	}
	adoptedRelPath := translatePathComponents(relPath)
	// A linked directory is exposed verbatim. Move it as one unit to retain
	// every child name, mode and empty subdirectory.
	if wholeDir {
		adoptedRelPath = "."
	}
	if err := checkDirectories(ctx, s.fs, pkgPath, filepath.Dir(adoptedRelPath)); err != nil {
		return "", err
	}

	return adoptedRelPath, nil
}

// relinkFile only discards a restored copy after rechecking it against the
// retained file. Rollback can recover the original from that same copy.
type relinkFile struct{ FileDelete }

func (op relinkFile) compare(ctx context.Context, fs FS) error {
	src, dest := op.Path.String(), op.Backup.String()
	conflict := fmt.Errorf("%q already exists in the package. Compare it with %q or choose another package", dest, src)
	var mode os.FileMode
	for i, path := range []string{src, dest} {
		info, err := fs.Lstat(ctx, path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || (i > 0 && info.Mode() != mode) {
			return conflict
		}
		mode = info.Mode()
	}
	a, err := fs.ReadFile(ctx, src)
	if err != nil {
		return err
	}
	b, err := fs.ReadFile(ctx, dest)
	if err != nil {
		return err
	}
	if !bytes.Equal(a, b) {
		return conflict
	}
	return nil
}

func (op relinkFile) Execute(ctx context.Context, fs FS) error {
	if err := op.compare(ctx, fs); err != nil {
		return err
	}
	return op.FileDelete.Execute(ctx, fs)
}

func (op relinkFile) String() string {
	return fmt.Sprintf("Relink identical copy %s to %s", op.Path.String(), op.Backup.String())
}

// planIntermediateDirs creates DirCreate operations for all missing intermediate
// directories between pkgPath and the file's parent directory.
func (s *AdoptService) planIntermediateDirs(ctx context.Context, adoptedRelPath, pkgPath string) []Operation {
	relDir := filepath.Dir(adoptedRelPath)
	if relDir == "." {
		return nil
	}

	// Collect directories from shallowest to deepest
	var dirsToCreate []string
	cur := relDir
	for cur != "." && cur != "" {
		dirPath := filepath.Join(pkgPath, cur)
		if !s.fs.Exists(ctx, dirPath) {
			dirsToCreate = append([]string{cur}, dirsToCreate...)
		}
		cur = filepath.Dir(cur)
	}

	var ops []Operation
	for _, dir := range dirsToCreate {
		dirFullPath := filepath.Join(pkgPath, dir)
		dirResult := NewFilePath(dirFullPath)
		if dirResult.IsOk() {
			dirID := OperationID(fmt.Sprintf("adopt-create-dir-%s", dirFullPath))
			ops = append(ops, NewDirCreate(dirID, dirResult.Unwrap()))
		}
	}
	return ops
}

// translatePathComponents applies dotfile translation to each component of a path.
// ".cache/data" → "dot-cache/data"
// "regular/.hidden" → "regular/dot-hidden"
func translatePathComponents(path string) string {
	if path == "" || path == "." {
		return path
	}

	components := splitPath(path)

	for i, comp := range components {
		components[i] = scanner.UntranslateDotfile(comp)
	}

	return filepath.Join(components...)
}

// splitPath splits a file path into components.
func splitPath(path string) []string {
	var components []string
	for {
		dir, file := filepath.Split(path)
		if file != "" {
			components = append([]string{file}, components...)
		}
		if dir == "" || dir == "/" {
			break
		}
		path = filepath.Clean(dir)
	}
	return components
}

// validateAdoptSource validates that the source file can be adopted.
// Checks if it's a symlink and handles accordingly.
func (s *AdoptService) validateAdoptSource(ctx context.Context, originalPath, resolvedPath string) error {
	// Check if source is a symlink (after existence check to avoid lstat errors)
	isSymlink, symlinkTarget, err := s.checkIfSymlink(ctx, resolvedPath)
	if err != nil {
		return fmt.Errorf("failed to check symlink status: %w", err)
	}

	if isSymlink {
		// Check if it points to our package directory
		// Normalize paths to avoid false positives with similar directory names
		pkgRoot := filepath.Clean(s.packageDir)
		target := filepath.Clean(symlinkTarget)

		if target == pkgRoot || strings.HasPrefix(target, pkgRoot+string(os.PathSeparator)) {
			return fmt.Errorf("cannot adopt %s: already managed by dot (symlink to %s)", originalPath, symlinkTarget)
		}
		raw, err := s.fs.ReadLink(ctx, resolvedPath)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(raw) {
			return fmt.Errorf("cannot adopt %s: moving the relative symlink to %q would change its destination. Adopt the referenced file instead", originalPath, raw)
		}
		// Warn if symlink to other location
		s.logger.Warn(ctx, "adopting_symlink", "path", originalPath, "target", symlinkTarget)
	}

	return nil
}

// checkIfSymlink checks if path is a symlink and returns its target.
// Returns (isSymlink, target, error).
func (s *AdoptService) checkIfSymlink(ctx context.Context, path string) (bool, string, error) {
	info, err := s.fs.Lstat(ctx, path)
	if err != nil {
		return false, "", err
	}

	if info.Mode()&os.ModeSymlink == 0 {
		return false, "", nil
	}

	target, err := s.fs.ReadLink(ctx, path)
	if err != nil {
		return true, "", err
	}

	// Resolve relative paths
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}

	return true, target, nil
}
