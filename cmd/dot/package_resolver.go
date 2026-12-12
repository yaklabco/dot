package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/yaklabco/dot/internal/config"
	"github.com/yaklabco/dot/pkg/dot"
)

// isDotfilesRepo checks if the given directory is a dotfiles repository
// by looking for .dotbootstrap.yaml file.
func isDotfilesRepo(dir string) bool {
	bootstrapPath := filepath.Join(dir, ".dotbootstrap.yaml")
	_, err := os.Stat(bootstrapPath)
	return err == nil
}

// findDotfilesRepo searches parent directories for a dotfiles repository.
// It stops at the home directory or root.
func findDotfilesRepo(startDir string) string {
	homeDir, _ := os.UserHomeDir()
	dir := startDir

	for {
		if isDotfilesRepo(dir) {
			return dir
		}

		parent := filepath.Dir(dir)
		// Stop at root, home, or when parent == dir (reached root)
		if parent == dir || dir == homeDir {
			break
		}
		dir = parent
	}

	return ""
}

// settings records both the resolved invocation and the origins visible
// through config list, config get and config path.
type settings struct {
	cfg                  *dot.ExtendedConfig
	source               map[string]string
	user, repo, writable string
	dirFlag              string
}

func changed(cmd *cobra.Command, name string) bool {
	return cmd != nil && cmd.Flags().Changed(name)
}

// Resolve the package root before reading repository settings. A file inside
// that root cannot redirect the operation to another package directory.
func resolveSettings(flags *CLIFlags, cmd *cobra.Command, user string) (*settings, error) {
	if s := flags.settings; s != nil && s.dirFlag == flags.packageDir {
		return s, nil
	}
	if user == "" {
		var err error
		user, err = discoverSettings(dot.GetConfigPath("dot"))
		if err != nil {
			return nil, err
		}
	}
	loader := config.NewLoader("dot", user)
	cfg, sources, err := loader.LoadSources()
	if err != nil {
		return nil, err
	}
	root, origin, err := selectPackageDirectory(flags.explicitRoot(cmd), cfg.Directories.Package, sources["directories.package"])
	if err != nil {
		return nil, err
	}
	// A checkout can describe its layout, but clone must keep its original
	// target even when resuming from a partially installed repository.
	var repo string
	if cmd == nil || cmd.Name() != "clone" {
		repo, err = discoverSettings(filepath.Join(root, ".config", "dot"))
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(repo); err == nil && repo != user {
			cfg, sources, err = loader.LoadSources(repo)
			if err != nil {
				return nil, err
			}
		}
	}
	cfg.Directories.Package = root
	sources["directories.package"] = origin
	s := &settings{cfg: cfg, source: sources, user: user, repo: repo, dirFlag: flags.packageDir}
	if err := s.applyInvocation(flags, cmd); err != nil {
		return nil, err
	}
	return s, nil
}

func (flags *CLIFlags) explicitRoot(cmd *cobra.Command) string {
	if flags.packageDir == "." && !changed(cmd, "dir") {
		return ""
	}
	return flags.packageDir
}

func (s *settings) applyInvocation(flags *CLIFlags, cmd *cobra.Command) error {
	cfg, sources := s.cfg, s.source
	home, _ := os.UserHomeDir()
	if changed(cmd, "target") || (flags.targetDir != "" && flags.targetDir != home) {
		cfg.Directories.Target = flags.targetDir
		sources["directories.target"] = "--target"
	}
	target, err := filepath.Abs(cfg.Directories.Target)
	if err != nil {
		return err
	}
	cfg.Directories.Target = target
	if flags.backupDir != "" {
		cfg.Symlinks.BackupDir = flags.backupDir
		sources["symlinks.backup_dir"] = "--backup-dir"
	}
	if (flags.settings == nil && flags.dryRun) || changed(cmd, "dry-run") {
		cfg.Operations.DryRun = flags.dryRun
		sources["operations.dry_run"] = "--dry-run"
	}
	s.applyOutput(flags, cmd)
	return s.applyIgnore(flags, cmd)
}

func (s *settings) applyOutput(flags *CLIFlags, cmd *cobra.Command) {
	cfg, sources := s.cfg, s.source
	if (cmd == nil && flags.verbose != 0) || changed(cmd, "verbose") {
		cfg.Output.Verbosity = min(3, flags.verbose+1)
		sources["output.verbosity"] = "--verbose"
	}
	if (cmd == nil && flags.logJSON) || changed(cmd, "log-json") {
		cfg.Logging.Format = "json"
		if !flags.logJSON {
			cfg.Logging.Format = "text"
		}
		sources["logging.format"] = "--log-json"
	}
	if flags.noColor {
		cfg.Output.Color = "never"
		sources["output.color"] = "--no-color"
	}
}

func (s *settings) applyIgnore(flags *CLIFlags, cmd *cobra.Command) error {
	cfg, sources := s.cfg, s.source
	if flags.noDefaults || changed(cmd, "no-defaults") {
		cfg.Ignore.UseDefaults = !flags.noDefaults
		sources["ignore.use_defaults"] = "--no-defaults"
	}
	if flags.noDotignore || changed(cmd, "no-dotignore") {
		cfg.Ignore.PerPackageIgnore = !flags.noDotignore
		sources["ignore.per_package_ignore"] = "--no-dotignore"
	}
	if flags.batch {
		cfg.Ignore.InteractiveLargeFiles = false
		sources["ignore.interactive_large_files"] = "--batch"
	}
	if len(flags.ignorePatterns) > 0 {
		cfg.Ignore.Patterns = append(cfg.Ignore.Patterns, flags.ignorePatterns...)
		sources["ignore.patterns"] = "--ignore"
	}
	if flags.maxFileSize != "" || changed(cmd, "max-file-size") {
		size, err := parseFileSize(flags.maxFileSize)
		if err != nil {
			return fmt.Errorf("invalid --max-file-size %q: %w", flags.maxFileSize, err)
		}
		cfg.Ignore.MaxFileSize = size
		sources["ignore.max_file_size"] = "--max-file-size"
	}
	return nil
}

func selectPackageDirectory(explicit, configured, source string) (string, string, error) {
	dir, origin := configured, source
	switch {
	case explicit != "":
		dir, origin = explicit, "--dir"
	case os.Getenv("DOT_PACKAGE_DIR") != "":
		dir, origin = os.Getenv("DOT_PACKAGE_DIR"), "DOT_PACKAGE_DIR"
	default:
		if cwd, err := os.Getwd(); err == nil {
			if repo := findDotfilesRepo(cwd); repo != "" {
				return repo, filepath.Join(repo, ".dotbootstrap.yaml"), nil
			}
		}
		if source == "" {
			origin = "current directory (default)"
		}
	}
	abs, err := filepath.Abs(dir)
	return abs, origin, err
}

func resolvePackageDirectory(explicitDir string) (string, error) {
	cfg, sources, err := config.NewLoader("dot", getConfigFilePath()).LoadSources()
	if err != nil {
		return "", err
	}
	dir, _, err := selectPackageDirectory(explicitDir, cfg.Directories.Package, sources["directories.package"])
	return dir, err
}

func commandSettings(cmd *cobra.Command) (*settings, error) {
	flags := CLIFlagsFromContext(cmd.Context())
	if flags == nil {
		flags = &CLIFlags{}
	}
	resolved, err := resolveSettings(flags, cmd, getConfigFilePath())
	if err != nil {
		return nil, err
	}
	scope, _ := cmd.Flags().GetString("scope")
	switch scope {
	case "", "user":
		resolved.writable = resolved.user
	case "repo":
		resolved.writable = resolved.repo
	default:
		return nil, fmt.Errorf("invalid --scope %q, use user or repo", scope)
	}
	return resolved, nil
}

func mutationQuiet(cmd *cobra.Command) bool {
	flags := CLIFlagsFromContext(cmd.Context())
	return flags != nil && (flags.batch || flags.quiet)
}
