package dot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yaklabco/dot/internal/config"

	"github.com/yaklabco/dot/internal/adapters"
	"github.com/yaklabco/dot/internal/bootstrap"
	"github.com/yaklabco/dot/internal/cli/selector"
	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/internal/manifest"
	"github.com/yaklabco/dot/internal/planner"
	"github.com/yaklabco/dot/internal/scanner"
)

// CloneService handles repository cloning and package installation.
type CloneService struct {
	fs            FS
	logger        Logger
	manageSvc     *ManageService
	cloner        adapters.GitCloner
	selector      selector.PackageSelector
	packageDir    string
	targetDir     string
	dryRun        bool
	batch, quiet  bool
	output        io.Writer
	prefix        string
	defaultPolicy planner.ResolutionPolicy

	// manifestStore is the store repository info is written to. It is the
	// same store every other command reads from.
	manifestStore *manifest.FSManifestStore

	// hostname reports the machine hostname for machines resolution.
	// Defaults to os.Hostname; tests substitute their own.
	hostname func() (string, error)

	// rebuildManageSvc rebuilds the manage service with dotfile options taken
	// from the just-cloned repository's .config/dot/config.yaml, so a repo
	// that commits its own layout settings installs correctly in the same
	// clone invocation, before any user-level config exists. A nil value for
	// either option means "keep the pre-clone configuration". Wired by the
	// client; nil disables the reload.
	rebuildManageSvc func(packageNameMapping *bool, translate *bool) *ManageService
}

// newCloneService creates a new clone service.
func newCloneService(
	fs FS,
	logger Logger,
	manageSvc *ManageService,
	cloner adapters.GitCloner,
	sel selector.PackageSelector,
	manifestStore *manifest.FSManifestStore,
	packageDir string,
	targetDir string,
	dryRun bool,
) *CloneService {
	return &CloneService{
		fs:            fs,
		logger:        logger,
		manageSvc:     manageSvc,
		cloner:        cloner,
		selector:      sel,
		manifestStore: manifestStore,
		packageDir:    packageDir,
		targetDir:     targetDir,
		dryRun:        dryRun,
		hostname:      os.Hostname,
		output:        os.Stdout,
	}
}

// CloneOptions configures repository cloning behavior.
type CloneOptions struct {
	// Resume installs from a matching local origin without fetching.
	Resume bool
	// CheckoutOnly leaves the installation for a later invocation.
	CheckoutOnly bool
	// AllowOverwrite grants permission to honor a destructive bootstrap policy.
	AllowOverwrite bool
	// Profile specifies which bootstrap profile to use.
	// If empty, uses default profile or interactive selection.
	Profile string

	// Interactive forces interactive package selection.
	// If false, uses profile or installs all packages.
	Interactive bool

	// Force allows cloning into non-empty packageDir.
	Force bool

	// Branch specifies which branch to clone.
	// If empty, clones default branch.
	Branch string
}

// CloneResult distinguishes a retained checkout from a completed installation.
type CloneResult struct {
	Checkout  bool
	Profile   string
	Installed int
}

// CloneWithResult reports the checkout even when subsequent selection fails.
func (c *Client) CloneWithResult(ctx context.Context, repoURL string, opts CloneOptions) (CloneResult, error) {
	var result CloneResult
	err := c.cloneSvc.run(ctx, repoURL, opts, &result)
	return result, err
}

func (s *CloneService) Clone(ctx context.Context, repoURL string, opts CloneOptions) error {
	return s.run(ctx, repoURL, opts, &CloneResult{})
}

// Use a copy because reloading repository settings is local to this invocation.
func (s CloneService) run(ctx context.Context, repoURL string, opts CloneOptions, result *CloneResult) error {
	if err := opts.validate(s.batch); err != nil {
		return err
	}
	if err := s.checkout(ctx, repoURL, opts); err != nil {
		return err
	}
	if s.dryRun && !opts.Resume {
		return nil
	}
	result.Checkout = true
	if opts.CheckoutOnly {
		return nil
	}
	if err := s.applyRepoDotfileConfig(ctx); err != nil {
		return err
	}
	cfg, hasBootstrap, err := loadBootstrapConfig(ctx, s.fs, s.packageDir)
	if err != nil {
		return err
	}
	return s.installSelection(ctx, repoURL, opts, cfg, hasBootstrap, result)
}

func (opts CloneOptions) validate(batch bool) error {
	switch {
	case opts.Interactive && opts.Profile != "":
		return errors.New("--interactive and --profile cannot be used together")
	case opts.Interactive && batch:
		return errors.New("--interactive is unavailable in --batch, choose --profile or --checkout-only")
	case opts.CheckoutOnly && (opts.Profile != "" || opts.Interactive || opts.Resume):
		return errors.New("--checkout-only cannot be combined with --profile, --interactive or --resume")
	}
	return nil
}

func (s *CloneService) checkout(ctx context.Context, repoURL string, opts CloneOptions) error {
	if opts.Resume {
		return adapters.CheckCheckout(s.packageDir, repoURL, opts.Branch)
	}
	if err := validatePackageDir(ctx, s.fs, s.packageDir, opts.Force); err != nil {
		return err
	}
	if s.dryRun {
		fmt.Fprintf(s.output, "Would clone into %s", s.packageDir)
		if !opts.CheckoutOnly {
			if opts.Profile != "" {
				fmt.Fprintf(s.output, " with profile %q", opts.Profile)
			}
			fmt.Fprint(s.output, ". Selection cannot be verified until checkout. Use --checkout-only then --resume --dry-run to preview packages")
		}
		fmt.Fprintln(s.output)
		return nil
	}
	auth, err := adapters.ResolveAuth(ctx, repoURL)
	if err != nil {
		return ErrAuthFailed{Cause: err}
	}
	s.logger.Debug(ctx, "authentication_resolved", "method", getAuthMethodName(auth))
	if err := s.cloner.Clone(ctx, repoURL, s.packageDir, adapters.CloneOptions{Auth: auth, Branch: opts.Branch, Depth: 1}); err != nil {
		return ErrCloneFailed{URL: repoURL, Cause: err}
	}
	return nil
}

func (s *CloneService) installSelection(ctx context.Context, repoURL string, opts CloneOptions, cfg bootstrap.Config, hasBootstrap bool, result *CloneResult) error {
	var err error
	source := "automatic"
	switch {
	case opts.Profile != "":
		if !hasBootstrap {
			return ErrProfileNotFound{Profile: opts.Profile}
		}
		source = "--profile"
	case opts.Interactive:
		source = "interactive"
	default:
		if profile := s.profileFromMachines(ctx, cfg, opts); profile != "" {
			opts.Profile = profile
			source = "machines"
		} else if cfg.Defaults.Profile != "" {
			source = "defaults.profile"
		} else if !s.batch && terminal.IsInteractive() {
			source = "interactive"
		}
	}
	var packages []string
	if hasBootstrap {
		packages, err = s.selectPackagesWithBootstrap(ctx, cfg, opts)
	} else {
		packages, err = s.selectPackagesWithoutBootstrap(ctx, opts)
	}
	if err != nil {
		return err
	}
	result.Profile = selectedProfileName(cfg, opts, hasBootstrap)
	if err := s.describeSelection(ctx, cfg, packages, source, result.Profile); err != nil {
		return err
	}
	policies, err := s.packagePolicies(cfg, packages, opts.AllowOverwrite)
	if err != nil {
		return err
	}
	if len(packages) == 0 {
		return nil
	}
	return s.install(ctx, repoURL, opts, packages, policies, result)
}

func (s *CloneService) install(ctx context.Context, repoURL string, opts CloneOptions, packages []string, policies map[string]planner.ResolutionPolicy, result *CloneResult) error {
	manage := *s.manageSvc
	manage.managePipe = manage.managePipe.WithBootstrap(policies, s.prefix)
	plan, err := manage.install(ctx, false, packages)
	var unchanged ErrNoChanges
	if err != nil && !errors.As(err, &unchanged) {
		return fmt.Errorf("install packages: %w", err)
	}
	for _, warning := range plan.Metadata.Warnings {
		fmt.Fprintln(s.output, warning.Message)
	}
	if s.dryRun {
		for _, op := range plan.Operations {
			fmt.Fprintf(s.output, "Would %s\n", op)
		}
		return nil
	}
	for _, pkg := range packages {
		if len(plan.SkippedLinksForPackage(pkg)) > 0 || slices.ContainsFunc(plan.OperationsForPackage(pkg), func(op Operation) bool { return op.Kind() == OpKindLinkCreate }) {
			result.Installed++
		}
	}
	if result.Installed > 0 {
		s.updateRepoManifest(ctx, repoURL, opts.Branch, result.Profile)
	}
	return nil
}

func (s *CloneService) describeSelection(ctx context.Context, cfg bootstrap.Config, packages []string, source, profile string) error {
	show := !s.quiet || s.dryRun
	if show {
		fmt.Fprintf(s.output, "Selection: %s", source)
		if profile != "" {
			fmt.Fprintf(s.output, " %q", profile)
		}
		fmt.Fprintln(s.output)
		entries, err := s.fs.ReadDir(ctx, s.packageDir)
		if err != nil {
			return err
		}
		var skipped []string
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() && !strings.HasPrefix(name, ".") && !slices.Contains(packages, name) {
				skipped = append(skipped, name)
			}
		}
		for _, pkg := range cfg.Packages {
			if !slices.Contains(packages, pkg.Name) && !slices.Contains(skipped, pkg.Name) {
				skipped = append(skipped, pkg.Name)
			}
		}
		if len(skipped) > 0 {
			fmt.Fprintf(s.output, "Excluded (selection, platform or discovery): %s\n", strings.Join(skipped, ", "))
		}
	}
	return nil
}

func (s *CloneService) packagePolicies(cfg bootstrap.Config, packages []string, allowOverwrite bool) (map[string]planner.ResolutionPolicy, error) {
	overrides := make(map[string]string)
	for _, spec := range cfg.Packages {
		if spec.ConflictPolicy != "" {
			overrides[spec.Name] = spec.ConflictPolicy
		}
	}
	policies := make(map[string]planner.ResolutionPolicy, len(packages))
	for _, pkg := range packages {
		policy := cfg.Defaults.ConflictPolicy
		if value := overrides[pkg]; value != "" {
			policy = value
		}
		if policy == "" {
			policy = s.defaultPolicy.String()
		}
		if !s.quiet || s.dryRun {
			fmt.Fprintf(s.output, "  %s (on_conflict=%s)\n", pkg, policy)
		}
		switch policy {
		case "fail":
			policies[pkg] = planner.PolicyFail
		case "backup":
			policies[pkg] = planner.PolicyBackup
		case "skip":
			policies[pkg] = planner.PolicySkip
		case "overwrite":
			if !allowOverwrite && !s.dryRun {
				return nil, fmt.Errorf("package %q requests overwrite. Review the preview and pass --allow-overwrite to replace local files", pkg)
			}
			policies[pkg] = planner.PolicyOverwrite
		default:
			return nil, fmt.Errorf("unsupported conflict policy %q", policy)
		}
	}
	return policies, nil
}

// Only layout settings from the new checkout apply to this installation.
// A remote repository cannot change the chosen target or backup directory.
func (s *CloneService) applyRepoDotfileConfig(ctx context.Context) error {
	var path string
	for _, ext := range []string{"yaml", "yml", "json", "toml"} {
		candidate := filepath.Join(s.packageDir, ".config", "dot", "config."+ext)
		if !s.fs.Exists(ctx, candidate) {
			continue
		}
		if path != "" {
			return fmt.Errorf("multiple configuration files: %s and %s", path, candidate)
		}
		path = candidate
	}
	if path == "" {
		return nil
	}
	data, err := s.fs.ReadFile(ctx, path)
	if err != nil {
		return fmt.Errorf("read repository config %s: %w", path, err)
	}
	settings, err := config.ReadCloneLayout(path, data)
	if err != nil {
		return fmt.Errorf("parse repository config %s: %w", path, err)
	}
	s.prefix = settings.Prefix
	if s.rebuildManageSvc != nil {
		s.manageSvc = s.rebuildManageSvc(settings.Mapping, settings.Translate)
		if settings.Mode != "" {
			s.manageSvc.executor = s.manageSvc.executor.WithRelativeLinks(settings.Mode == "relative")
		}
	}
	return nil
}

// profileFromMachines resolves a profile for the current host from the
// machines section of the bootstrap config.
//
// It returns an empty string, meaning "no opinion", when the caller named a
// profile explicitly, when interactive selection was requested, when the
// config has no machines section, or when no entry matches this host. Entries
// are evaluated in file order and the first match wins.
func (s *CloneService) profileFromMachines(ctx context.Context, config bootstrap.Config, opts CloneOptions) string {
	if opts.Profile != "" || opts.Interactive || len(config.Machines) == 0 {
		return ""
	}

	hostname, err := s.hostname()
	if err != nil {
		s.logger.Warn(ctx, "hostname_lookup_failed", "error", err)
		return ""
	}

	rule, matched := bootstrap.ResolveMachineProfile(config.Machines, hostname)
	if !matched {
		s.logger.Info(ctx, "no_machine_entry_matched", "hostname", hostname, "entries", len(config.Machines))
		return ""
	}

	s.logger.Info(ctx, "machine_profile_resolved", "hostname", hostname, "host_pattern", rule.Host, "profile", rule.Profile)
	if !s.quiet {
		fmt.Fprintf(s.output, "Host %s matches machines entry %q, using profile %q\n", hostname, rule.Host, rule.Profile)
	}

	return rule.Profile
}

// selectedProfileName reports the profile that drove package selection.
//
// This is the profile recorded in the manifest. Interactive selection and
// installs without a bootstrap config record nothing.
func selectedProfileName(config bootstrap.Config, opts CloneOptions, hasBootstrap bool) string {
	if !hasBootstrap {
		return ""
	}
	if opts.Profile != "" {
		return opts.Profile
	}
	if opts.Interactive {
		return ""
	}
	return config.Defaults.Profile
}

// selectPackagesWithBootstrap selects packages using bootstrap configuration.
func (s *CloneService) selectPackagesWithBootstrap(ctx context.Context, config bootstrap.Config, opts CloneOptions) ([]string, error) {
	// Filter packages by platform
	s.logger.Debug(ctx, "filtering_packages_by_platform", "platform", runtime.GOOS, "total_packages", len(config.Packages))
	filtered := bootstrap.FilterPackagesByPlatform(config.Packages, runtime.GOOS)
	allPackages := extractPackageNames(filtered)
	s.logger.Debug(ctx, "platform_filtered_packages", "count", len(allPackages), "packages", allPackages)

	// Filter out reserved packages with warning
	validPackages := make([]string, 0, len(allPackages))
	skipped := []string{}

	for _, pkg := range allPackages {
		if scanner.IsReservedPackageName(pkg) {
			skipped = append(skipped, pkg)
			continue
		}
		validPackages = append(validPackages, pkg)
	}

	// Show warning if any were skipped
	if len(skipped) > 0 {
		s.logger.Warn(ctx, "skipped_reserved_packages", "packages", skipped)
		fmt.Fprintf(s.output,
			"\nWarning: Skipped %d reserved package(s): %s\n"+
				"Dot cannot manage its own configuration and state files.\n\n",
			len(skipped), strings.Join(skipped, ", "))
	}

	allPackages = validPackages

	// If profile specified, use it
	if opts.Profile != "" {
		s.logger.Info(ctx, "using_specified_profile", "profile", opts.Profile)
		profilePackages, err := selectPackagesFromProfile(config, opts.Profile)
		if err != nil {
			s.logger.Error(ctx, "profile_selection_failed", "profile", opts.Profile, "error", err)
			return nil, err
		}
		result := intersectPackages(profilePackages, allPackages)
		s.logger.Debug(ctx, "profile_packages_selected", "count", len(result))
		return result, nil
	}

	// If interactive flag explicitly set, prompt user
	if opts.Interactive {
		s.logger.Info(ctx, "interactive_mode", "available_packages", len(allPackages))
		return s.selector.Select(ctx, allPackages)
	}

	// Use default profile if configured
	if config.Defaults.Profile != "" {
		s.logger.Info(ctx, "using_default_profile", "profile", config.Defaults.Profile)
		profilePackages, err := selectPackagesFromProfile(config, config.Defaults.Profile)
		if err != nil {
			s.logger.Error(ctx, "default_profile_selection_failed", "profile", config.Defaults.Profile, "error", err)
			return nil, err
		}
		result := intersectPackages(profilePackages, allPackages)
		s.logger.Debug(ctx, "default_profile_packages_selected", "count", len(result))
		return result, nil
	}

	// If terminal is interactive (and no default profile), prompt user
	if !s.batch && terminal.IsInteractive() {
		s.logger.Info(ctx, "terminal_interactive_detected", "prompting_user", true)
		return s.selector.Select(ctx, allPackages)
	}

	// Install all packages (non-interactive mode with no profile)
	s.logger.Info(ctx, "non_interactive_mode", "installing_all_packages", len(allPackages))
	return allPackages, nil
}

// selectPackagesWithoutBootstrap selects packages when no bootstrap config exists.
func (s *CloneService) selectPackagesWithoutBootstrap(ctx context.Context, opts CloneOptions) ([]string, error) {
	// Discover packages in directory
	s.logger.Debug(ctx, "discovering_packages", "directory", s.packageDir)
	packages, err := discoverPackages(ctx, s.fs, s.packageDir)
	if err != nil {
		s.logger.Error(ctx, "package_discovery_failed", "error", err)
		return nil, fmt.Errorf("discover packages: %w", err)
	}

	s.logger.Debug(ctx, "packages_discovered", "count", len(packages), "packages", packages)
	if len(packages) == 0 {
		s.logger.Warn(ctx, "no_packages_found", "packageDir", s.packageDir)
		return []string{}, nil
	}

	// If interactive flag or terminal is interactive, prompt user
	if opts.Interactive || (!s.batch && terminal.IsInteractive()) {
		s.logger.Info(ctx, "interactive_selection", "available_packages", len(packages))
		return s.selector.Select(ctx, packages)
	}

	// Install all discovered packages
	s.logger.Info(ctx, "auto_selecting_all_packages", "count", len(packages))
	return packages, nil
}

// updateManifestRepository updates the manifest with repository information.
func (s *CloneService) updateManifestRepository(ctx context.Context, info manifest.RepositoryInfo) error {
	targetPathResult := NewTargetPath(s.targetDir)
	if !targetPathResult.IsOk() {
		return targetPathResult.UnwrapErr()
	}

	// Load existing manifest from the same store the rest of dot reads
	manifestStore := s.manifestStore
	manifestResult := manifestStore.Load(ctx, targetPathResult.Unwrap())
	if !manifestResult.IsOk() {
		return manifestResult.UnwrapErr()
	}

	// Update repository info
	m := manifestResult.Unwrap()
	m.SetRepository(info)

	// Save manifest
	return manifestStore.Save(ctx, targetPathResult.Unwrap(), m)
}

// validatePackageDir checks if the package directory is suitable for cloning.
func validatePackageDir(ctx context.Context, fs FS, path string, force bool) error {
	// Check if directory exists
	exists := fs.Exists(ctx, path)
	if !exists {
		return nil // Non-existent directory is fine
	}

	// Check if it's a directory
	isDir, err := fs.IsDir(ctx, path)
	if err != nil {
		return fmt.Errorf("check packageDir: %w", err)
	}
	if !isDir {
		return ErrPackageDirNotEmpty{Path: path, Cause: fmt.Errorf("path exists but is not a directory")}
	}

	// If force flag is set, allow non-empty directory
	if force {
		return nil
	}

	// Check if directory is empty
	entries, err := fs.ReadDir(ctx, path)
	if err != nil {
		return fmt.Errorf("read packageDir: %w", err)
	}

	if len(entries) > 0 {
		return ErrPackageDirNotEmpty{Path: path}
	}

	return nil
}

// loadBootstrapConfig loads the bootstrap configuration if it exists.
func loadBootstrapConfig(ctx context.Context, fs FS, packageDir string) (bootstrap.Config, bool, error) {
	bootstrapPath := filepath.Join(packageDir, ".dotbootstrap.yaml")

	// Check if bootstrap file exists
	if !fs.Exists(ctx, bootstrapPath) {
		return bootstrap.Config{}, false, nil
	}

	// Load and parse bootstrap config
	config, err := bootstrap.Load(ctx, fs, bootstrapPath)
	if err != nil {
		return bootstrap.Config{}, false, ErrInvalidBootstrap{
			Reason: "failed to parse bootstrap configuration",
			Cause:  err,
		}
	}

	return config, true, nil
}

// selectPackagesFromProfile selects packages from a named profile.
func selectPackagesFromProfile(config bootstrap.Config, profileName string) ([]string, error) {
	packages, err := bootstrap.GetProfile(config, profileName)
	if err != nil {
		return nil, ErrProfileNotFound{Profile: profileName}
	}
	return packages, nil
}

// discoverPackages discovers package directories in the package directory.
func discoverPackages(ctx context.Context, fs FS, packageDir string) ([]string, error) {
	entries, err := fs.ReadDir(ctx, packageDir)
	if err != nil {
		return nil, fmt.Errorf("read packageDir: %w", err)
	}

	packages := make([]string, 0)
	for _, entry := range entries {
		// Only include directories, skip files and hidden directories
		if entry.IsDir() && scanner.IsPackageDirectory(entry.Name()) {
			packages = append(packages, entry.Name())
		}
	}

	return packages, nil
}

// extractPackageNames extracts package names from package specs.
func extractPackageNames(packages []bootstrap.PackageSpec) []string {
	names := make([]string, len(packages))
	for i, pkg := range packages {
		names[i] = pkg.Name
	}
	return names
}

// intersectPackages returns packages present in both lists, preserving order from first list.
func intersectPackages(packages, allowed []string) []string {
	// Build a set of allowed packages for O(1) lookup
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, pkg := range allowed {
		allowedSet[pkg] = struct{}{}
	}

	// Filter packages to only those in allowed set
	result := make([]string, 0, len(packages))
	for _, pkg := range packages {
		if _, allowed := allowedSet[pkg]; allowed {
			result = append(result, pkg)
		}
	}
	return result
}

// buildRepositoryInfo constructs repository information.
func buildRepositoryInfo(url, branch, commitSHA, profile string) manifest.RepositoryInfo {
	return manifest.RepositoryInfo{
		URL:       url,
		Branch:    branch,
		ClonedAt:  time.Now(),
		CommitSHA: commitSHA,
		Profile:   profile,
	}
}

// getCurrentBranch reads the current branch name from a git repository.
// Returns an error if HEAD is detached or cannot be read.
func getCurrentBranch(repoPath string) (string, error) {
	headPath := filepath.Join(repoPath, ".git", "HEAD")
	headData, err := os.ReadFile(headPath)
	if err != nil {
		return "", fmt.Errorf("read HEAD file: %w", err)
	}

	headRef := strings.TrimSpace(string(headData))

	// Parse "ref: refs/heads/branch-name" format
	const refPrefix = "ref: refs/heads/"
	if !strings.HasPrefix(headRef, refPrefix) {
		// Detached HEAD or unexpected format
		return "", fmt.Errorf("detached HEAD or unexpected format")
	}

	// Extract branch name after "ref: refs/heads/"
	branch := headRef[len(refPrefix):]
	if branch == "" {
		return "", fmt.Errorf("empty branch name in HEAD")
	}

	return branch, nil
}

// getCommitSHA attempts to get the current commit SHA from a git repository.
// Returns empty string if unable to determine (best effort).
func getCommitSHA(repoPath string) (string, error) {
	// Read the HEAD file to get current ref
	headPath := filepath.Join(repoPath, ".git", "HEAD")
	headData, err := os.ReadFile(headPath)
	if err != nil {
		return "", err
	}

	headRef := strings.TrimSpace(string(headData))

	// If HEAD contains a ref like "ref: refs/heads/main", extract the ref
	const refPrefix = "ref: "
	if strings.HasPrefix(headRef, refPrefix) {
		refPath := strings.TrimSpace(headRef[len(refPrefix):])
		if refPath == "" {
			return "", fmt.Errorf("empty ref path in HEAD")
		}

		// Build full path to ref file
		fullRefPath := filepath.Join(repoPath, ".git", refPath)
		shaData, err := os.ReadFile(fullRefPath)
		if err != nil {
			return "", err
		}

		sha := strings.TrimSpace(string(shaData))
		if len(sha) < 40 {
			return "", fmt.Errorf("invalid SHA length: got %d, expected 40", len(sha))
		}
		return sha[:40], nil
	}

	// HEAD directly contains SHA (detached HEAD)
	if len(headRef) < 40 {
		return "", fmt.Errorf("invalid SHA length in detached HEAD: got %d, expected 40", len(headRef))
	}

	return headRef[:40], nil
}

// getAuthMethodName returns a human-readable name for the authentication method.
func getAuthMethodName(auth adapters.AuthMethod) string {
	if auth == nil {
		return "none"
	}

	switch auth.(type) {
	case adapters.NoAuth:
		return "none"
	case adapters.TokenAuth:
		return "token"
	case adapters.SSHAuth:
		return "ssh"
	default:
		return "unknown"
	}
}

// updateRepoManifest updates the manifest with repository information.
func (s *CloneService) updateRepoManifest(ctx context.Context, repoURL, branchOpt, profile string) {
	s.logger.Debug(ctx, "updating_manifest_with_repository_info")
	branch := branchOpt
	if branch == "" {
		// Read actual branch from repository HEAD
		detectedBranch, err := getCurrentBranch(s.packageDir)
		if err != nil {
			// If we can't detect the branch (detached HEAD, IO error, etc.),
			// fall back to "main" as a sensible default
			s.logger.Warn(ctx, "failed_to_detect_branch", "error", err, "fallback", "main")
			branch = "main"
		} else {
			s.logger.Debug(ctx, "detected_branch", "branch", detectedBranch)
			branch = detectedBranch
		}
	}

	commitSHA, err := getCommitSHA(s.packageDir)
	if err != nil {
		s.logger.Debug(ctx, "failed_to_get_commit_sha", "error", err)
	} else {
		s.logger.Debug(ctx, "detected_commit_sha", "sha", commitSHA)
	}

	repoInfo := buildRepositoryInfo(repoURL, branch, commitSHA, profile)

	if err := s.updateManifestRepository(ctx, repoInfo); err != nil {
		s.logger.Warn(ctx, "failed_to_update_manifest_repository", "error", err)
	} else {
		s.logger.Debug(ctx, "manifest_updated_with_repository_info")
	}
}
