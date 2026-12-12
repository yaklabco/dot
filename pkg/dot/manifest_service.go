package dot

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/manifest"
)

// ManifestService manages manifest operations.
type ManifestService struct {
	fs     FS
	logger Logger
	store  manifest.ManifestStore
}

// newManifestService creates a new manifest service.
func newManifestService(fs FS, logger Logger, store manifest.ManifestStore) *ManifestService {
	return &ManifestService{
		fs:     fs,
		logger: logger,
		store:  store,
	}
}

// Load loads the manifest from the target directory.
func (s *ManifestService) Load(ctx context.Context, targetPath TargetPath) domain.Result[manifest.Manifest] {
	return s.store.Load(ctx, targetPath)
}

// Save saves the manifest to the target directory.
func (s *ManifestService) Save(ctx context.Context, targetPath TargetPath, m manifest.Manifest) error {
	return s.store.Save(ctx, targetPath, m)
}

// Update updates the manifest with package information from a plan.
func (s *ManifestService) Update(ctx context.Context, targetPath TargetPath, packageDir string, packages []string, plan Plan) error {
	return s.UpdateWithSource(ctx, targetPath, packageDir, packages, plan, manifest.SourceManaged)
}

// UpdateWithSource updates the manifest with package information and source type.
func (s *ManifestService) UpdateWithSource(ctx context.Context, targetPath TargetPath, packageDir string, packages []string, plan Plan, source manifest.PackageSource) error {
	return s.update(ctx, targetPath, packageDir, packages, plan, source, nil)
}

func (s *ManifestService) update(ctx context.Context, targetPath TargetPath, packageDir string, packages []string, plan Plan, source manifest.PackageSource, mutate func(*manifest.Manifest) error) error {
	// Load existing manifest (Load returns new manifest for not found case)
	manifestResult := s.Load(ctx, targetPath)
	if !manifestResult.IsOk() {
		// Propagate non-not-found errors (Load already handles not found by returning new manifest)
		return manifestResult.UnwrapErr()
	}
	m := manifestResult.Unwrap()

	// Update package entries
	hasher := manifest.NewContentHasher(s.fs)

	// If packages slice is empty, populate from plan
	packagesToUpdate := packages
	if len(packagesToUpdate) == 0 && plan.PackageOperations != nil {
		packagesToUpdate = plan.PackageNames()
	}

	for _, pkg := range packagesToUpdate {
		info := s.packageInfo(m, pkg, packageDir, targetPath, plan, source)
		if plan.Metadata.Refresh && len(info.Links) == 0 && len(info.Backups) == 0 {
			m.RemovePackage(pkg)
			continue
		}
		if err := s.recordMembers(ctx, info, plan.OperationsForPackage(pkg), plan.SkippedLinksForPackage(pkg)); err != nil {
			return err
		}
		m.AddPackage(info)

		// Compute and store package hash
		pkgPathStr := filepath.Join(packageDir, pkg)
		pkgPathResult := NewPackagePath(pkgPathStr)
		if pkgPathResult.IsOk() {
			pkgPath := pkgPathResult.Unwrap()
			hash, err := hasher.HashPackage(ctx, pkgPath)
			if err != nil {
				s.logger.Warn(ctx, "failed_to_compute_hash", "package", pkg, "error", err)
			} else {
				m.SetHash(pkg, hash)
			}
		}
	}

	if mutate != nil {
		if err := mutate(&m); err != nil {
			return err
		}
	}
	return s.Save(ctx, targetPath, m)
}

func (s *ManifestService) packageInfo(m manifest.Manifest, pkg, packageDir string, targetPath TargetPath, plan Plan, source manifest.PackageSource) manifest.PackageInfo {
	// Extract links and backups from package operations
	ops := plan.OperationsForPackage(pkg)
	newLinks := s.extractLinksFromOperations(ops, targetPath.String())
	deletedLinks := s.extractDeletedLinksFromOperations(ops, targetPath.String())
	backups := s.extractBackupsFromOperations(ops)

	// Links that already existed correctly produce no operations but are
	// part of the managed state; record them alongside created links.
	newLinks = append(newLinks, s.relativeLinkPaths(plan.SkippedLinksForPackage(pkg), targetPath.String())...)

	// Merge with existing links: start from existing, remove deleted, add new
	links := s.mergeLinks(m, pkg, newLinks, deletedLinks)

	previous, installed := m.GetPackage(pkg)
	prior := previous.PriorBackups
	for target, path := range previous.Backups {
		if latest, replaced := backups[target]; !replaced {
			backups[target] = path
		} else if latest != path {
			if prior == nil {
				prior = make(map[string][]string)
			}
			prior[target] = append(prior[target], path)
		}
	}
	installedAt := previous.InstalledAt
	recovered := previous.Recovered
	if installedAt.IsZero() {
		installedAt = time.Now()
		recovered = len(ops) == 0 && len(newLinks) > 0
	}
	packageSource := source
	if installed && source == manifest.SourceManaged && previous.Source != "" {
		packageSource = previous.Source
	}
	if slices.Contains(plan.Metadata.AdoptedPackages, pkg) {
		packageSource = manifest.SourceAdopted
	}
	members := previous.Members
	if plan.Metadata.Refresh {
		links = newLinks
		members = nil
	}
	if members == nil {
		members = make(map[string]manifest.Member)
	}
	for _, deleted := range deletedLinks {
		delete(members, deleted)
	}
	return manifest.PackageInfo{
		Members:      members,
		Name:         pkg,
		InstalledAt:  installedAt,
		Recovered:    recovered,
		LinkCount:    len(links),
		Links:        links,
		Backups:      backups,
		PriorBackups: prior,
		Source:       packageSource,
		TargetDir:    targetPath.String(),
		PackageDir:   filepath.Join(packageDir, pkg),
	}
}

func (s *ManifestService) recordMembers(ctx context.Context, info manifest.PackageInfo, ops []Operation, skipped []string) error {
	root := info.PackageDir
	for _, op := range ops {
		if link, ok := op.(LinkCreate); ok {
			path, _ := filepath.Rel(info.TargetDir, link.Target.String())
			member, err := s.member(ctx, root, link.Source.String(), info.Source)
			if err != nil {
				return err
			}
			info.Members[path] = member
		}
	}
	for _, target := range skipped {
		path, _ := filepath.Rel(info.TargetDir, target)
		dest, err := s.fs.ReadLink(ctx, target)
		if err != nil {
			return err
		}
		member, err := s.member(ctx, root, domain.LinkDestination(s.fs, target, dest), info.Source)
		if err != nil {
			return err
		}
		info.Members[path] = member
	}
	return nil
}

func (s *ManifestService) member(ctx context.Context, root, dest string, source manifest.PackageSource) (manifest.Member, error) {
	rel, err := filepath.Rel(root, dest)
	if err != nil || !filepath.IsLocal(rel) {
		return manifest.Member{}, fmt.Errorf("link destination %q is outside package %q", dest, root)
	}
	member := manifest.Member{Path: rel, Adopted: source == manifest.SourceAdopted}
	if fi, err := s.fs.Lstat(ctx, dest); err == nil {
		member.Directory = fi.IsDir()
		member.Symlink = fi.Mode()&os.ModeSymlink != 0
	}
	return member, nil
}

// RemovePackage removes a package from the manifest.
func (s *ManifestService) RemovePackage(ctx context.Context, targetPath TargetPath, pkg string) error {
	return s.RemovePackages(ctx, targetPath, []string{pkg})
}

// RemovePackages removes multiple packages from the manifest in a single load-save cycle.
func (s *ManifestService) RemovePackages(ctx context.Context, targetPath TargetPath, pkgs []string) error {
	manifestResult := s.Load(ctx, targetPath)
	if !manifestResult.IsOk() {
		return manifestResult.UnwrapErr()
	}

	m := manifestResult.Unwrap()
	for _, pkg := range pkgs {
		m.RemovePackage(pkg)
	}

	return s.Save(ctx, targetPath, m)
}

// extractLinksFromOperations extracts link paths from LinkCreate operations.
func (s *ManifestService) extractLinksFromOperations(ops []Operation, targetDir string) []string {
	links := make([]string, 0, len(ops))
	for _, op := range ops {
		if linkOp, ok := op.(LinkCreate); ok {
			targetPath := linkOp.Target.String()
			relPath, err := filepath.Rel(targetDir, targetPath)
			if err != nil {
				relPath = targetPath
			}
			links = append(links, relPath)
		}
	}
	return links
}

// relativeLinkPaths converts absolute target link paths to paths relative to
// the target directory, matching the manifest's link representation.
func (s *ManifestService) relativeLinkPaths(paths []string, targetDir string) []string {
	if len(paths) == 0 {
		return nil
	}
	links := make([]string, 0, len(paths))
	for _, p := range paths {
		relPath, err := filepath.Rel(targetDir, p)
		if err != nil {
			relPath = p
		}
		links = append(links, relPath)
	}
	return links
}

// extractDeletedLinksFromOperations extracts link paths from LinkDelete operations.
func (s *ManifestService) extractDeletedLinksFromOperations(ops []Operation, targetDir string) []string {
	var links []string
	for _, op := range ops {
		if linkOp, ok := op.(LinkDelete); ok {
			targetPath := linkOp.Target.String()
			relPath, err := filepath.Rel(targetDir, targetPath)
			if err != nil {
				relPath = targetPath
			}
			links = append(links, relPath)
		}
	}
	return links
}

// mergeLinks merges existing manifest links with plan deltas.
// It starts from existing links, removes deleted ones, and adds new ones.
func (s *ManifestService) mergeLinks(m manifest.Manifest, pkg string, newLinks, deletedLinks []string) []string {
	existing, hasExisting := m.GetPackage(pkg)
	if !hasExisting {
		// No existing entry — just use new links
		return newLinks
	}

	// Build set of deleted links
	deletedSet := make(map[string]struct{}, len(deletedLinks))
	for _, l := range deletedLinks {
		deletedSet[l] = struct{}{}
	}

	// Build set of new links for dedup
	newSet := make(map[string]struct{}, len(newLinks))
	for _, l := range newLinks {
		newSet[l] = struct{}{}
	}

	// Start with existing links, removing deleted ones
	merged := make([]string, 0, len(existing.Links)+len(newLinks))
	for _, l := range existing.Links {
		if _, isDeleted := deletedSet[l]; isDeleted {
			continue
		}
		if _, isNew := newSet[l]; isNew {
			continue // Will be added from newLinks
		}
		merged = append(merged, l)
	}

	// Add new links
	merged = append(merged, newLinks...)
	return merged
}

func (s *ManifestService) extractBackupsFromOperations(ops []Operation) map[string]string {
	backups := make(map[string]string)
	for _, op := range ops {
		if backupOp, ok := op.(FileBackup); ok {
			// Map source (original file location) to backup location
			backups[backupOp.Source.String()] = backupOp.Backup.String()
		}
	}
	return backups
}
