package dot

import (
	"context"
	"maps"
	"slices"
)

// StatusService handles status and listing operations.
type StatusService struct {
	fs            FS
	logger        Logger
	manifestSvc   *ManifestService
	targetDir     string
	healthChecker *HealthChecker
}

// newStatusService creates a new status service.
func newStatusService(fs FS, logger Logger, manifestSvc *ManifestService, targetDir string) *StatusService {
	return &StatusService{
		fs:            fs,
		logger:        logger,
		manifestSvc:   manifestSvc,
		targetDir:     targetDir,
		healthChecker: newHealthChecker(fs, targetDir),
	}
}

// Status reports the current installation state for packages.
func (s *StatusService) Status(ctx context.Context, packages ...string) (Status, error) {
	seen := make(map[string]bool, len(packages))
	requested := make([]string, 0, len(packages))
	for _, pkg := range packages {
		if !seen[pkg] {
			requested = append(requested, pkg)
			seen[pkg] = true
		}
	}
	packages = requested
	targetPathResult := NewTargetPath(s.targetDir)
	if !targetPathResult.IsOk() {
		return Status{}, targetPathResult.UnwrapErr()
	}
	targetPath := targetPathResult.Unwrap()

	// Load manifest
	manifestResult := s.manifestSvc.Load(ctx, targetPath)
	if !manifestResult.IsOk() {
		err := manifestResult.UnwrapErr()
		if isManifestNotFoundError(err) {
			// No manifest means nothing installed
			return Status{
				Packages: []PackageInfo{},
				NotFound: packages,
			}, nil
		}
		return Status{}, err
	}

	m := manifestResult.Unwrap()

	if len(packages) == 0 {
		packages = slices.Sorted(maps.Keys(m.Packages))
	}
	pkgInfos := make([]PackageInfo, 0, len(packages))
	var notFound []string
	for _, pkg := range packages {
		info, ok := m.GetPackage(pkg)
		if !ok {
			notFound = append(notFound, pkg)
			continue
		}
		issues, reason := s.healthChecker.inspectPackage(ctx, pkg, info.Links, info.PackageDir, info.Members)
		pkgInfos = append(pkgInfos, PackageInfo{
			Name: info.Name, Source: string(info.Source), InstalledAt: info.InstalledAt, Recovered: info.Recovered,
			LinkCount: info.LinkCount, Links: info.Links, TargetDir: info.TargetDir, PackageDir: info.PackageDir,
			IsHealthy: len(issues) == 0, IssueType: reason, LinkIssues: issues,
		})
	}
	return Status{
		Packages: pkgInfos,
		NotFound: notFound,
	}, nil
}

// List returns all installed packages from the manifest.
func (s *StatusService) List(ctx context.Context) ([]PackageInfo, error) {
	status, err := s.Status(ctx)
	if err != nil {
		return nil, err
	}
	return status.Packages, nil
}

// checkPackageHealth validates all symlinks for a package.
// Returns healthy status and issue type if problems are found.
func (s *StatusService) checkPackageHealth(ctx context.Context, pkgName string, links []string, packageDir string) (bool, string) {
	return s.healthChecker.CheckPackage(ctx, pkgName, links, packageDir)
}
