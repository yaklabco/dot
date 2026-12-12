package dot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaklabco/dot/internal/cli/shellquote"
	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/executor"
	"github.com/yaklabco/dot/internal/manifest"
	"github.com/yaklabco/dot/internal/pipeline"
)

// ManageService handles package installation (manage and remanage operations).
type ManageService struct {
	fs          FS
	logger      Logger
	managePipe  *pipeline.ManagePipeline
	executor    *executor.Executor
	manifestSvc *ManifestService
	unmanageSvc *UnmanageService
	packageDir  string
	targetDir   string
	dryRun      bool
}

// newManageService creates a new manage service.
func newManageService(
	fs FS,
	logger Logger,
	managePipe *pipeline.ManagePipeline,
	exec *executor.Executor,
	manifestSvc *ManifestService,
	unmanageSvc *UnmanageService,
	packageDir string,
	targetDir string,
	dryRun bool,
) *ManageService {
	return &ManageService{
		fs:          fs,
		logger:      logger,
		managePipe:  managePipe,
		executor:    exec,
		manifestSvc: manifestSvc,
		unmanageSvc: unmanageSvc,
		packageDir:  packageDir,
		targetDir:   targetDir,
		dryRun:      dryRun,
	}
}

// Manage installs the specified packages by creating symlinks.
func (s *ManageService) Manage(ctx context.Context, packages ...string) error {
	_, err := s.install(ctx, false, packages)
	return err
}

// ManageWithResult returns the actual plan including skipped packages.
func (c *Client) ManageWithResult(ctx context.Context, packages ...string) (Plan, error) {
	return c.manageSvc.install(ctx, false, packages)
}

// Remanage reconciles links and refreshes recorded content hashes.
func (s *ManageService) Remanage(ctx context.Context, packages ...string) error {
	_, err := s.install(ctx, true, packages)
	return err
}

// RemanageWithResult returns the packages whose links or metadata changed.
func (c *Client) RemanageWithResult(ctx context.Context, packages ...string) ([]string, error) {
	plan, err := c.manageSvc.install(ctx, true, packages)
	if err != nil {
		return nil, err
	}
	return plan.Metadata.ChangedPackages, nil
}

func (s *ManageService) install(ctx context.Context, refresh bool, packages []string) (Plan, error) {
	plan, err := s.plan(ctx, refresh, packages)
	if err != nil {
		return plan, err
	}
	if err := checkPlanConflicts(plan); err != nil {
		return plan, err
	}
	changed := plan.Metadata.ChangedPackages
	if len(changed) == 0 {
		return plan, ErrNoChanges{Packages: packages}
	}
	if s.dryRun {
		return plan, nil
	}
	target := NewTargetPath(s.targetDir).Unwrap()
	commit := func() error {
		if err := s.manifestSvc.Update(ctx, target, s.packageDir, changed, plan); err != nil {
			return fmt.Errorf("manifest update failed: %w", err)
		}
		return nil
	}
	if len(plan.Operations) == 0 {
		return plan, commit()
	}
	return plan, executeWithStaging(ctx, s.executor, s.fs, plan, commit)
}

func checkPlanConflicts(plan Plan) error {
	if len(plan.Metadata.Conflicts) == 0 {
		return nil
	}
	var reason strings.Builder
	fmt.Fprintf(&reason, "cannot manage packages: %d conflict(s) detected", len(plan.Metadata.Conflicts))
	for _, conflict := range plan.Metadata.Conflicts {
		fmt.Fprintf(&reason, "\n  - %s at %s: %s", conflict.Type, conflict.Path, conflict.Details)
	}
	reason.WriteString("\nMove the obstruction or choose another target. Set symlinks.backup to retain a conflicting file.")
	return ErrConflict{Path: plan.Metadata.Conflicts[0].Path, Reason: reason.String()}
}

// PlanManage computes a plan without applying changes.
func (s *ManageService) PlanManage(ctx context.Context, packages ...string) (Plan, error) {
	return s.plan(ctx, false, packages)
}

// PlanRemanage computes a read-only incremental plan across all packages.
func (s *ManageService) PlanRemanage(ctx context.Context, packages ...string) (Plan, error) {
	if len(packages) == 0 {
		return Plan{}, nil
	}
	return s.plan(ctx, true, packages)
}

func (s *ManageService) plan(ctx context.Context, refresh bool, names []string) (Plan, error) {
	packages, skipped, err := normalizePackages(names)
	if err != nil {
		return Plan{}, err
	}
	root := NewPackagePath(s.packageDir)
	if root.IsErr() {
		return Plan{}, fmt.Errorf("invalid package directory: %w", root.UnwrapErr())
	}
	target := NewTargetPath(s.targetDir)
	if target.IsErr() {
		return Plan{}, fmt.Errorf("invalid target directory: %w", target.UnwrapErr())
	}
	if err := s.validateTarget(ctx); err != nil {
		return Plan{}, err
	}
	state := s.manifestSvc.Load(ctx, target.Unwrap())
	if state.IsErr() {
		return Plan{}, fmt.Errorf("failed to load manifest: %w", state.UnwrapErr())
	}
	m := state.Unwrap()
	input := pipeline.ManageInput{PackageDir: root.Unwrap(), TargetDir: target.Unwrap(), Packages: packages}
	adopted, err := s.loadPlacements(ctx, &input, m)
	if err != nil {
		return Plan{}, err
	}
	var owned map[string]string
	if refresh {
		owned, err = s.verifyLinks(ctx, &input, m)
		if err != nil {
			return Plan{}, err
		}
	}
	result := s.managePipe.Execute(ctx, input)
	if result.IsErr() {
		return Plan{}, result.UnwrapErr()
	}
	plan := result.Unwrap()
	plan.Metadata.SkippedPackages = skipped
	plan.Metadata.AdoptedPackages = adopted
	plan.Metadata.Refresh = refresh
	if len(plan.Metadata.Conflicts) != 0 {
		if refresh {
			return plan, checkPlanConflicts(plan)
		}
		return plan, nil
	}
	if err := s.trackChanges(ctx, &plan, packages, m, owned); err != nil {
		return Plan{}, err
	}
	if err := s.executor.Preflight(ctx, plan); err != nil {
		return Plan{}, fmt.Errorf("blocked plan: %w. Check the path and parent directory permissions or choose another target", err)
	}
	return plan, nil
}

func (s *ManageService) validateTarget(ctx context.Context) error {
	info, err := s.fs.Stat(ctx, s.targetDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("target directory %q is missing. Create it with %s", s.targetDir, shellquote.Join("mkdir", "-p", s.targetDir))
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("target %q must be a directory", s.targetDir)
	}
	return nil
}

func (s *ManageService) loadPlacements(ctx context.Context, input *pipeline.ManageInput, m manifest.Manifest) ([]string, error) {
	input.Placements = make(map[string]map[string]string)
	var adopted []string
	for _, name := range input.Packages {
		placements, err := s.packagePlacements(ctx, name, m)
		if err != nil {
			return nil, err
		}
		if len(placements) != 0 {
			adopted = append(adopted, name)
			input.Placements[name] = placements
		}
	}
	return adopted, nil
}

func (s *ManageService) packagePlacements(ctx context.Context, name string, m manifest.Manifest) (map[string]string, error) {
	if err := checkDirectories(ctx, s.fs, s.packageDir, name); err != nil {
		return nil, err
	}
	pkgRoot := filepath.Join(s.packageDir, name)
	layout, _, err := readLayout(ctx, s.fs, pkgRoot)
	if err != nil {
		return nil, err
	}
	if len(layout.Members) == 0 {
		if previous, ok := m.GetPackage(name); ok && previous.Source == manifest.SourceAdopted {
			layout.Members = previous.Members
		}
	}
	placements := make(map[string]string, len(layout.Members))
	for path, member := range layout.Members {
		if !localMember(path) || !filepath.IsLocal(member.Path) {
			return nil, fmt.Errorf("invalid adoption member in %q", name)
		}
		if err := checkDirectories(ctx, s.fs, pkgRoot, filepath.Dir(member.Path)); err != nil {
			return nil, err
		}
		fi, err := s.fs.Lstat(ctx, filepath.Join(pkgRoot, member.Path))
		if err != nil {
			return nil, err
		}
		if fi.IsDir() != member.Directory || (fi.Mode()&os.ModeSymlink != 0) != member.Symlink {
			return nil, fmt.Errorf("adopted member %q changed type", path)
		}
		placements[path] = member.Path
	}
	return placements, nil
}

func (s *ManageService) verifyLinks(ctx context.Context, input *pipeline.ManageInput, m manifest.Manifest) (map[string]string, error) {
	owned := make(map[string]string)
	input.OwnedLinks = make(map[string]string)
	for _, name := range input.Packages {
		info, _ := m.GetPackage(name)
		for _, link := range info.Links {
			path := filepath.Join(s.targetDir, link)
			dest, found, err := s.unmanageSvc.ownedLink(ctx, info, link)
			if err != nil {
				return nil, err
			}
			if found {
				owned[path] = dest
				input.OwnedLinks[path] = domain.LinkDestination(s.fs, path, dest)
			}
		}
	}
	return owned, nil
}

func (s *ManageService) trackChanges(ctx context.Context, plan *Plan, packages []string, m manifest.Manifest, owned map[string]string) error {
	// Only links absent from the new desired set need unlinking. Keeping
	// working links in place also preserves their identity on content edits.
	var removals []Operation
	hasher := manifest.NewContentHasher(s.fs)
	for _, name := range packages {
		previous, installed := m.GetPackage(name)
		ops := plan.OperationsForPackage(name)
		existing := plan.SkippedLinksForPackage(name)
		changed := len(ops) != 0
		for _, path := range existing {
			relative, _ := filepath.Rel(s.targetDir, path)
			if !slices.Contains(previous.Links, relative) {
				changed = true
			}
		}
		if plan.Metadata.Refresh && installed {
			retired, obsolete := s.reconcileLinks(plan, name, previous, owned)
			removals = append(removals, obsolete...)
			changed = changed || retired
			previousHash, _ := m.GetHash(name)
			pkg := NewPackagePath(filepath.Join(s.packageDir, name)).Unwrap()
			hash, err := hasher.HashPackage(ctx, pkg)
			if err != nil {
				return fmt.Errorf("hash package %s: %w", name, err)
			}
			if hash != previousHash {
				changed = true
				plan.Metadata.ContentChanges = append(plan.Metadata.ContentChanges, name)
			}
		}
		if changed {
			plan.Metadata.ChangedPackages = append(plan.Metadata.ChangedPackages, name)
		}
	}
	plan.Operations = append(removals, plan.Operations...)
	plan.Metadata.OperationCount = len(plan.Operations)
	return nil
}

func (s *ManageService) reconcileLinks(plan *Plan, name string, previous manifest.PackageInfo, owned map[string]string) (bool, []Operation) {
	existing := plan.SkippedLinksForPackage(name)
	ops := plan.OperationsForPackage(name)
	var removals []Operation
	retired := false
	for _, link := range previous.Links {
		path := filepath.Join(s.targetDir, link)
		if slices.Contains(existing, path) {
			continue
		}
		retired = true
		if dest, found := owned[path]; found {
			op := NewLinkDeleteWithDestination(OperationID("retire-"+link), NewTargetPath(path).Unwrap(), dest)
			removals = append(removals, op)
			plan.PackageOperations[name] = append(plan.PackageOperations[name], op.ID())
		}
	}
	for _, op := range ops {
		if link, ok := op.(LinkCreate); ok {
			rel, _ := filepath.Rel(s.targetDir, link.Target.String())
			if slices.Contains(previous.Links, rel) {
				plan.Metadata.RepairedLinks = append(plan.Metadata.RepairedLinks, link.Target.String())
			}
		}
	}
	return retired, removals
}

func normalizePackages(names []string) ([]string, []string, error) {
	var accepted, skipped []string
	seen := make(map[string]bool)
	for _, name := range names {
		if name == "" {
			return nil, nil, fmt.Errorf("package name cannot be empty")
		}
		if !validPackagePath(name) {
			return nil, nil, fmt.Errorf("invalid package name %q", name)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		if isReservedPackageName(name) {
			skipped = append(skipped, name)
			continue
		}
		accepted = append(accepted, name)
	}
	if len(accepted) == 0 {
		if len(skipped) == 1 {
			return nil, nil, fmt.Errorf("package %q is reserved for dot's internal use", skipped[0])
		}
		if len(skipped) > 1 {
			return nil, nil, fmt.Errorf("all specified packages are reserved for dot's internal use")
		}
		return nil, nil, fmt.Errorf("no valid packages to manage")
	}
	return accepted, skipped, nil
}
