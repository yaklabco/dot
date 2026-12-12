package dot

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/yaklabco/dot/internal/adapters"
	"github.com/yaklabco/dot/internal/cli/selector"
	"github.com/yaklabco/dot/internal/executor"
	"github.com/yaklabco/dot/internal/ignore"
	"github.com/yaklabco/dot/internal/manifest"
	"github.com/yaklabco/dot/internal/pipeline"
	"github.com/yaklabco/dot/internal/planner"
	"github.com/yaklabco/dot/internal/scanner"
)

// Client provides the high-level API for dot operations.
//
// Client acts as a facade that delegates operations to specialized services.
// This design provides clean separation of concerns while maintaining a simple
// public API.
//
// All operations are safe for concurrent use from multiple goroutines.
type Client struct {
	config       Config
	manageSvc    *ManageService
	unmanageSvc  *UnmanageService
	statusSvc    *StatusService
	doctorSvc    *DoctorService
	adoptSvc     *AdoptService
	cloneSvc     *CloneService
	bootstrapSvc *BootstrapService

	// manifestStore is the store every command reads the manifest from.
	manifestStore *manifest.FSManifestStore
}

// NewClient creates a new Client with the given configuration.
//
// Returns an error if:
//   - Configuration is invalid (see Config.Validate)
//   - Required dependencies are missing (FS, Logger)
//
// The returned Client is safe for concurrent use from multiple goroutines.
func NewClient(cfg Config) (*Client, error) {
	// Validate configuration
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	// Apply defaults
	cfg = cfg.WithDefaults()

	// Build ignore set from configuration
	ignoreSet := ignore.NewIgnoreSet()

	// Add default patterns if enabled
	if cfg.UseDefaultIgnorePatterns {
		for _, pattern := range ignore.DefaultIgnorePatterns() {
			if err := ignoreSet.AddFrom(pattern, "defaults"); err != nil {
				return nil, fmt.Errorf("add default pattern %q: %w", pattern, err)
			}
		}
	}

	// Add user-specified patterns
	for i, pattern := range cfg.IgnorePatterns {
		source := "configuration"
		if i >= len(cfg.IgnorePatterns)-cfg.CommandLineIgnoreCount {
			source = "--ignore"
		}
		if err := ignoreSet.AddFrom(pattern, source); err != nil {
			return nil, fmt.Errorf("add ignore pattern %q: %w", pattern, err)
		}
	}

	// Build scanner configuration
	scanConfig := scanner.ScanConfig{
		PerPackageIgnore: cfg.PerPackageIgnore,
		MaxFileSize:      cfg.MaxFileSize,
		Interactive:      cfg.InteractiveLargeFiles,
		PromptOutput:     cfg.Stderr,
	}

	// Determine resolution policy from config
	// Priority: Overwrite > Backup > Fail (safe default)
	fileExistsPolicy := planner.PolicyFail
	if cfg.Overwrite {
		fileExistsPolicy = planner.PolicyOverwrite
	} else if cfg.Backup {
		fileExistsPolicy = planner.PolicyBackup
	}

	// Create resolution policies
	policies := planner.ResolutionPolicies{
		OnFileExists: fileExistsPolicy,
	}

	// Create manage pipeline
	var prefix string
	if cfg.Settings != nil {
		prefix = cfg.Settings.Dotfile.Prefix
	}
	managePipe := pipeline.NewManagePipeline(pipeline.ManagePipelineOpts{
		Prefix:             prefix,
		FS:                 cfg.FS,
		IgnoreSet:          ignoreSet,
		ScanConfig:         scanConfig,
		Policies:           policies,
		BackupDir:          cfg.BackupDir,
		PackageNameMapping: cfg.PackageNameMapping,
		Translate:          cfg.Translate,
	})

	// Create executor
	exec := executor.New(executor.Opts{
		RelativeLinks: cfg.LinkMode == LinkRelative,
		FS:            cfg.FS,
		Logger:        cfg.Logger,
		Tracer:        cfg.Tracer,
		Concurrency:   cfg.Concurrency,
	})

	// Create manifest store and service
	var manifestStore *manifest.FSManifestStore
	if cfg.ManifestDir != "" {
		manifestStore = manifest.NewFSManifestStoreWithDir(cfg.FS, cfg.ManifestDir)
	} else {
		manifestStore = manifest.NewFSManifestStore(cfg.FS)
	}
	manifestStore.WithPackageDir(cfg.PackageDir)
	manifestSvc := newManifestService(cfg.FS, cfg.Logger, manifestStore)

	// Create specialized services (unmanageSvc first since manageSvc depends on it)
	unmanageSvc := newUnmanageService(cfg.FS, cfg.Logger, exec, manifestSvc, cfg.PackageDir, cfg.TargetDir, cfg.DryRun)
	manageSvc := newManageService(cfg.FS, cfg.Logger, managePipe, exec, manifestSvc, unmanageSvc, cfg.PackageDir, cfg.TargetDir, cfg.DryRun)
	statusSvc := newStatusService(cfg.FS, cfg.Logger, manifestSvc, cfg.TargetDir)
	adoptSvc := newAdoptService(cfg.FS, cfg.Logger, exec, manifestSvc, cfg.PackageDir, cfg.TargetDir, cfg.DryRun)
	doctorSvc := newDoctorServiceWithAdopt(cfg.FS, cfg.Logger, manifestSvc, adoptSvc, cfg.PackageDir, cfg.TargetDir)
	doctorSvc.config = cfg

	// Create git cloner and package selector for clone service
	gitCloner := adapters.NewGoGitCloner()
	packageSelector := selector.NewInteractiveSelector(cfg.GetStdin(), cfg.GetStdout())
	// Repository info must land in the manifest every other command reads.
	cloneSvc := newCloneService(cfg.FS, cfg.Logger, manageSvc, gitCloner, packageSelector, manifestStore, cfg.PackageDir, cfg.TargetDir, cfg.DryRun)
	cloneSvc.output = cfg.GetStdout()
	cloneSvc.batch = cfg.Batch
	cloneSvc.quiet = cfg.Quiet
	cloneSvc.defaultPolicy = fileExistsPolicy

	// A cloned repository may commit its own dotfile options in
	// .config/dot/config.yaml; the clone service rebuilds its manage service
	// from them so the first install already uses the repo's layout.
	cloneSvc.rebuildManageSvc = func(mapping *bool, translate *bool) *ManageService {
		m := cfg.PackageNameMapping
		if mapping != nil {
			m = *mapping
		}
		tr := cfg.Translate
		if translate != nil {
			tr = translate
		}
		pipe := pipeline.NewManagePipeline(pipeline.ManagePipelineOpts{
			Prefix:             prefix,
			FS:                 cfg.FS,
			IgnoreSet:          ignoreSet,
			ScanConfig:         scanConfig,
			Policies:           policies,
			BackupDir:          cfg.BackupDir,
			PackageNameMapping: m,
			Translate:          tr,
		})
		return newManageService(cfg.FS, cfg.Logger, pipe, exec, manifestSvc, unmanageSvc, cfg.PackageDir, cfg.TargetDir, cfg.DryRun)
	}

	// Create bootstrap service
	bootstrapSvc := newBootstrapService(cfg.FS, cfg.Logger, cfg.PackageDir, cfg.TargetDir, manifestStore)

	return &Client{
		config:        cfg,
		manageSvc:     manageSvc,
		unmanageSvc:   unmanageSvc,
		statusSvc:     statusSvc,
		doctorSvc:     doctorSvc,
		adoptSvc:      adoptSvc,
		cloneSvc:      cloneSvc,
		bootstrapSvc:  bootstrapSvc,
		manifestStore: manifestStore,
	}, nil
}

// Config returns the client's configuration.
func (c *Client) Config() Config {
	return c.config
}

// === Methods from manage.go ===

// Manage installs the specified packages by creating symlinks.
func (c *Client) Manage(ctx context.Context, packages ...string) error {
	return c.manageSvc.Manage(ctx, packages...)
}

// PlanManage computes the execution plan for managing packages without applying changes.
func (c *Client) PlanManage(ctx context.Context, packages ...string) (Plan, error) {
	return c.manageSvc.PlanManage(ctx, packages...)
}

// === Methods from unmanage.go ===

// Unmanage removes the specified packages by deleting symlinks.
// Adopted packages are automatically restored unless disabled.
func (c *Client) Unmanage(ctx context.Context, packages ...string) error {
	return c.unmanageSvc.Unmanage(ctx, packages...)
}

// UnmanageWithOptions removes packages with specified options.
func (c *Client) UnmanageWithOptions(ctx context.Context, opts UnmanageOptions, packages ...string) error {
	return c.unmanageSvc.UnmanageWithOptions(ctx, opts, packages...)
}

// UnmanageAll removes all installed packages with specified options.
// Returns the count of packages unmanaged.
func (c *Client) UnmanageAll(ctx context.Context, opts UnmanageOptions) (int, error) {
	return c.unmanageSvc.UnmanageAll(ctx, opts)
}

// PlanUnmanage computes the execution plan for unmanaging packages.
func (c *Client) PlanUnmanage(ctx context.Context, packages ...string) (Plan, error) {
	return c.unmanageSvc.PlanUnmanage(ctx, packages...)
}

// === Methods from remanage.go ===

// Remanage reinstalls packages using incremental hash-based change detection.
func (c *Client) Remanage(ctx context.Context, packages ...string) error {
	return c.manageSvc.Remanage(ctx, packages...)
}

// PlanRemanage computes incremental execution plan using hash-based change detection.
func (c *Client) PlanRemanage(ctx context.Context, packages ...string) (Plan, error) {
	return c.manageSvc.PlanRemanage(ctx, packages...)
}

// === Methods from adopt.go ===

// Adopt moves existing files from target into package then creates symlinks.
func (c *Client) Adopt(ctx context.Context, files []string, pkg string) error {
	return c.adoptSvc.Adopt(ctx, files, pkg)
}

// PlanAdopt computes the execution plan for adopting files.
func (c *Client) PlanAdopt(ctx context.Context, files []string, pkg string) (Plan, error) {
	return c.PlanAdoptBatch(ctx, map[string][]string{pkg: files})
}

// === Methods from status.go ===

// Status reports the current installation state for packages.
func (c *Client) Status(ctx context.Context, packages ...string) (Status, error) {
	return c.statusSvc.Status(ctx, packages...)
}

// List returns all installed packages from the manifest.
func (c *Client) List(ctx context.Context) ([]PackageInfo, error) {
	return c.statusSvc.List(ctx)
}

// === Methods from doctor.go ===

// Doctor performs health checks with default scan configuration.
func (c *Client) Doctor(ctx context.Context) (DiagnosticReport, error) {
	return c.doctorSvc.Doctor(ctx)
}

// DoctorWithScan performs health checks with explicit scan configuration.
func (c *Client) DoctorWithScan(ctx context.Context, scanCfg ScanConfig) (DiagnosticReport, error) {
	return c.doctorSvc.DoctorWithScan(ctx, scanCfg)
}

// DoctorWithMode performs health checks with explicit mode and scan configuration.
func (c *Client) DoctorWithMode(ctx context.Context, mode DiagnosticMode, scanCfg ScanConfig) (DiagnosticReport, error) {
	return c.doctorSvc.DoctorWithMode(ctx, mode, scanCfg)
}

// Triage performs interactive triage of orphaned symlinks.
func (c *Client) Triage(ctx context.Context, scanCfg ScanConfig, opts TriageOptions) (TriageResult, error) {
	return c.doctorSvc.Triage(ctx, scanCfg, opts)
}

// DoctorIgnoreLink adds a target-relative symlink path to the doctor ignore list.
func (c *Client) DoctorIgnoreLink(ctx context.Context, linkPath, reason string) error {
	return c.doctorSvc.IgnoreLink(ctx, linkPath, reason)
}

// DoctorIgnorePattern adds a glob pattern to the doctor ignore list.
func (c *Client) DoctorIgnorePattern(ctx context.Context, pattern string) error {
	return c.doctorSvc.IgnorePattern(ctx, pattern)
}

// DoctorUnignoreLink removes a symlink path from the doctor ignore list.
func (c *Client) DoctorUnignoreLink(ctx context.Context, linkPath string) error {
	return c.doctorSvc.UnignoreLink(ctx, linkPath)
}

// DoctorUnignorePattern removes a glob pattern from the doctor ignore list.
func (c *Client) DoctorUnignorePattern(ctx context.Context, pattern string) error {
	return c.doctorSvc.UnignorePattern(ctx, pattern)
}

// DoctorListIgnored returns the doctor ignore list: ignored links keyed by
// target-relative path, and ignored glob patterns.
func (c *Client) DoctorListIgnored(ctx context.Context) (map[string]IgnoredLink, []string, error) {
	return c.doctorSvc.ListIgnored(ctx)
}

// Clone clones a dotfiles repository and installs packages.
//
// Workflow:
//  1. Validates package directory is empty (unless Force=true)
//  2. Clones repository to package directory
//  3. Loads optional bootstrap configuration
//  4. Selects packages (via profile, interactive, or all)
//  5. Filters packages by current platform
//  6. Installs selected packages
//  7. Updates manifest with repository tracking
//
// Returns an error if:
//   - Package directory is not empty (and Force=false)
//   - Authentication fails
//   - Clone operation fails
//   - Bootstrap config is invalid
//   - Package installation fails
func (c *Client) Clone(ctx context.Context, repoURL string, opts CloneOptions) error {
	return c.cloneSvc.Clone(ctx, repoURL, opts)
}

// RepositoryInfo is the repository provenance recorded at clone time.
type RepositoryInfo = manifest.RepositoryInfo

// RepositoryInfo returns the repository information recorded in the manifest,
// covering the clone URL, branch, commit and selected profile.
//
// The boolean result reports whether any repository information is recorded:
// installations that were never cloned, and manifests written before the
// field existed, report false. Reading the manifest uses the same store as
// every other command, so the configured manifest directory is honoured.
func (c *Client) RepositoryInfo(ctx context.Context) (RepositoryInfo, bool, error) {
	targetPath := NewTargetPath(c.config.TargetDir)
	if !targetPath.IsOk() {
		return RepositoryInfo{}, false, targetPath.UnwrapErr()
	}

	result := c.manifestStore.Load(ctx, targetPath.Unwrap())
	if !result.IsOk() {
		return RepositoryInfo{}, false, result.UnwrapErr()
	}

	loaded := result.Unwrap()
	info, exists := loaded.GetRepository()

	return info, exists, nil
}

// GenerateBootstrap creates a bootstrap configuration from current installation.
//
// Workflow:
//  1. Discovers packages in package directory
//  2. Reads manifest to identify installed packages (optional)
//  3. Generates bootstrap configuration with defaults
//  4. Marshals configuration to YAML
//
// Returns bootstrap result containing configuration and YAML, or an error if:
//   - No packages found
//   - Configuration generation fails
//   - YAML marshaling fails
func (c *Client) GenerateBootstrap(ctx context.Context, opts GenerateBootstrapOptions) (BootstrapResult, error) {
	return c.bootstrapSvc.GenerateBootstrap(ctx, opts)
}

// WriteBootstrap writes bootstrap configuration to a file.
//
// Returns an error if:
//   - File already exists
//   - Parent directory cannot be created
//   - File cannot be written
func (c *Client) WriteBootstrap(ctx context.Context, data []byte, outputPath string) error {
	return c.bootstrapSvc.WriteBootstrap(ctx, data, outputPath)
}

// === Methods from helpers.go ===

// isManifestNotFoundError checks if an error represents a missing manifest file.
func isManifestNotFoundError(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
