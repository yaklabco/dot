package main

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/pkg/dot"
)

// CLIFlags holds parsed command-line flag values.
// This struct is populated during flag parsing and passed explicitly to functions
// that need flag values, eliminating global mutable state.
type CLIFlags struct {
	packageDir     string
	targetDir      string
	backupDir      string
	dryRun         bool
	verbose        int
	quiet          bool
	logJSON        bool
	noColor        bool
	cpuProfile     string
	memProfile     string
	pprofAddr      string
	ignorePatterns []string
	maxFileSize    string
	noDefaults     bool
	noDotignore    bool
	batch          bool
	process        bool
	settings       *settings
}

// cliFlags is the package-level flags instance used during command execution.
// This is initialized by NewRootCommand and stored in context via PersistentPreRunE.
// For test isolation, use WithCLIFlags to set flags in context instead of mutating this directly.
var cliFlags CLIFlags

// cliContext holds the root context with CLI flags for use by GetCLIFlags.
// This is set during command execution and provides backward compatibility.
var cliContext context.Context

// GetCLIFlags returns a pointer to the CLI flags.
// This function makes the dependency on flags explicit and supports both
// context-based access (preferred) and direct access (for backward compatibility).
func GetCLIFlags() *CLIFlags {
	// Try context first (preferred path)
	if cliContext != nil {
		if flags := CLIFlagsFromContext(cliContext); flags != nil {
			return flags
		}
	}
	// Fall back to package-level variable
	return &cliFlags
}

// getPackageLevelCLIFlags returns a direct pointer to the package-level cliFlags.
// This is used as a fallback when context doesn't have flags (e.g., in tests).
// It bypasses context lookup to avoid contextcheck linter issues.
func getPackageLevelCLIFlags() *CLIFlags {
	return &cliFlags
}

// NewRootCommand creates the root cobra command.
// Returns the command and a pointer to the CLI flags for use by main.go.
func NewRootCommand(version, commit, date string) *cobra.Command {
	// Reset flags for clean initialization (important for tests)
	cliFlags = CLIFlags{}
	rootCmd := &cobra.Command{
		Use:   "dot",
		Args:  argsWithUsage(cobra.NoArgs),
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
		Short: "Modern symlink manager for dotfiles",
		Long: `dot is a type-safe dotfile manager written in Go.

dot manages dotfiles by creating symlinks from a source directory
(package directory) to a target directory. It provides atomic operations,
comprehensive conflict detection, and incremental updates.`,
		Version:       fmt.Sprintf("%s (commit: %s, built: %s)", version, commit, date),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Store flags in context for commands to access
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			ctx = WithCLIFlags(ctx, &cliFlags)
			cmd.SetContext(ctx)

			// Update package-level context for GetCLIFlags() backward compatibility
			cliContext = ctx

			return prepareSettings(cmd, args, version)
		},
	}

	rootCmd.SetFlagErrorFunc(usageError)

	// Global flags
	rootCmd.PersistentFlags().StringVarP(&cliFlags.packageDir, "dir", "d", ".",
		"Source directory containing packages")

	// Compute cross-platform home directory default
	defaultTarget, err := os.UserHomeDir()
	if err != nil || defaultTarget == "" {
		// Fall back to current working directory
		defaultTarget, err = os.Getwd()
		if err != nil || defaultTarget == "" {
			defaultTarget = "."
		}
	}

	rootCmd.PersistentFlags().StringVarP(&cliFlags.targetDir, "target", "t", defaultTarget,
		"Target directory for symlinks")
	rootCmd.PersistentFlags().StringVar(&cliFlags.backupDir, "backup-dir", "",
		"Directory for backup files (default: <target>/.dot-backup)")
	rootCmd.PersistentFlags().BoolVarP(&cliFlags.dryRun, "dry-run", "n", false,
		"Show what would be done without applying changes")
	rootCmd.PersistentFlags().CountVarP(&cliFlags.verbose, "verbose", "v",
		"Increase verbosity: -v (info), -vv (debug), -vvv (trace)")
	rootCmd.PersistentFlags().BoolVarP(&cliFlags.quiet, "quiet", "q", false,
		"Suppress routine messages and keep requested data")
	rootCmd.PersistentFlags().BoolVar(&cliFlags.logJSON, "log-json", false,
		"Write diagnostics and errors as one JSON object per line to stderr")
	rootCmd.PersistentFlags().BoolVar(&cliFlags.noColor, "no-color", false,
		"Disable color output")
	rootCmd.PersistentFlags().StringVar(&cliFlags.cpuProfile, "cpu-profile", "",
		"Write CPU profile to file (for diagnostics)")
	rootCmd.PersistentFlags().StringVar(&cliFlags.memProfile, "mem-profile", "",
		"Write memory profile to file (for diagnostics)")
	rootCmd.PersistentFlags().StringVar(&cliFlags.pprofAddr, "pprof", "",
		"Enable pprof HTTP server on address (e.g. :6060)")
	rootCmd.PersistentFlags().BoolVar(&cliFlags.batch, "batch", false,
		"Disable prompts, paging and routine success messages. Keep requested data")
	rootCmd.PersistentFlags().StringSliceVar(&cliFlags.ignorePatterns, "ignore", []string{},
		"Additional ignore patterns (glob format, supports !negation)")
	rootCmd.PersistentFlags().StringVar(&cliFlags.maxFileSize, "max-file-size", "",
		"Maximum file size to include (e.g. 100MB, 1GB). 0 or empty = no limit")
	rootCmd.PersistentFlags().BoolVar(&cliFlags.noDefaults, "no-defaults", false,
		"Disable default ignore patterns (.git, .DS_Store, etc.)")
	rootCmd.PersistentFlags().BoolVar(&cliFlags.noDotignore, "no-dotignore", false,
		"Disable reading per-package .dotignore files")

	// Add subcommands
	rootCmd.AddCommand(
		newManageCommand(),
		newUnmanageCommand(),
		newRemanageCommand(),
		newAdoptCommand(),
		newStatusCommand(),
		newListCommand(),
		newDoctorCommand(),
		newConfigCommand(),
		newCloneCommand(),
		newSyncCommand(),
		newUpgradeCommand(version),
	)
	registerOptionCompletions(rootCmd)
	// Cobra captures its output writer at registration. Resolve the actual
	// stream at execution so embedders can still replace it with SetOut.
	rootCmd.SetOut(completionOutput{rootCmd})
	rootCmd.InitDefaultCompletionCmd()
	rootCmd.SetOut(nil)
	for _, sub := range rootCmd.Commands() {
		if sub.Name() == "completion" {
			sub.Args = argsWithUsage(cobra.NoArgs)
			sub.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
		}
	}

	return rootCmd
}

type completionOutput struct{ root *cobra.Command }

func (w completionOutput) Write(p []byte) (int, error) {
	return w.root.OutOrStdout().Write(p)
}

func prepareSettings(cmd *cobra.Command, args []string, version string) error {
	if cmd.Name() == "help" {
		topic, remaining, err := cmd.Root().Find(args)
		if err != nil {
			return err
		}
		return argsWithUsage(cobra.NoArgs)(topic, remaining)
	}
	if cmd.Name() == "__complete" || cmd.Name() == "__completeNoDesc" ||
		cmd.Name() == "completion" || (cmd.Parent() != nil && cmd.Parent().Name() == "completion") {
		return nil
	}
	s, err := commandSettings(cmd)
	if err != nil {
		return err
	}
	cliFlags.settings = s
	cliFlags.dryRun = s.cfg.Operations.DryRun
	configureDiagnostics(cmd, s)
	startupNotification(cmd, version, s)
	return nil
}

func configureDiagnostics(cmd *cobra.Command, s *settings) {
	if !changed(cmd, "verbose") {
		cliFlags.verbose = max(0, s.cfg.Output.Verbosity-1)
	}
	if !changed(cmd, "quiet") && s.cfg.Output.Verbosity == 0 {
		cliFlags.quiet = true
	}
	if !changed(cmd, "log-json") {
		cliFlags.logJSON = s.cfg.Logging.Format == "json"
	}
	if cliFlags.logJSON && cmd != cmd.Root() {
		cmd.SetErr(jsonDiagnostics{slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil))})
	}
	if cliFlags.verbose > 0 && !cliFlags.quiet {
		createLoggerWithFlags(&cliFlags).Info(cmd.Context(), "Resolved configuration",
			"package", s.cfg.Directories.Package, "package_source", s.origin("directories.package"),
			"target", s.cfg.Directories.Target, "target_source", s.origin("directories.target"),
			"user_config", s.user, "repo_config", s.repo)
	}
}

// buildConfig creates a dot.Config from CLI flags and adapters.
// Precedence: flags (if set) > config file > defaults
func buildConfig() (dot.Config, error) {
	return buildConfigWithFlags(GetCLIFlags(), nil)
}

// parseFileSize parses a human-readable file size string (e.g., "100MB", "1GB")
// and returns the size in bytes. Returns 0 for empty string or "0".
func parseFileSize(sizeStr string) (int64, error) {
	return parseByteSize(sizeStr, false)
}

func parseByteSize(sizeStr string, allowBare bool) (int64, error) {
	if sizeStr == "" || sizeStr == "0" {
		return 0, nil
	}

	numeric := strings.TrimRight(sizeStr, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	unit := sizeStr[len(numeric):]
	value, err := strconv.ParseFloat(numeric, 64)
	if err != nil || value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("invalid file size %q, use 0 or a non-negative size like 100MB", sizeStr)
	}
	if allowBare && unit == "" {
		unit = "B"
	}

	// Convert to bytes based on unit
	multiplier, ok := map[string]int64{
		"B": 1, "KB": 1 << 10, "MB": 1 << 20, "GB": 1 << 30, "TB": 1 << 40,
		"K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40,
	}[strings.ToUpper(unit)]
	if !ok {
		return 0, fmt.Errorf("unknown size unit %q: use B, KB, MB, GB, or TB", unit)
	}

	n := value * float64(multiplier)
	if n >= math.MaxInt64 || (value > 0 && n < 1) {
		return 0, fmt.Errorf("file size %q is outside the supported byte range", sizeStr)
	}
	return int64(n), nil
}

// buildConfigWithFlags creates config from CLI flags and extended configuration.
// This is the internal implementation used by buildConfig and command handlers.
func buildConfigWithFlags(flags *CLIFlags, cmd *cobra.Command) (dot.Config, error) {
	resolved, err := resolveSettings(flags, cmd, getConfigFilePath())
	if err != nil {
		return dot.Config{}, fmt.Errorf("load configuration: %w", err)
	}
	extCfg := resolved.cfg
	linkMode := dot.LinkRelative
	if extCfg.Symlinks.Mode == "absolute" {
		linkMode = dot.LinkAbsolute
	}

	cfg := dot.Config{
		Settings:                 extCfg,
		Quiet:                    flags.quiet,
		Batch:                    flags.batch,
		PackageDir:               extCfg.Directories.Package,
		TargetDir:                extCfg.Directories.Target,
		LinkMode:                 linkMode,
		BackupDir:                extCfg.Symlinks.BackupDir,
		Backup:                   extCfg.Symlinks.Backup,
		Overwrite:                extCfg.Symlinks.Overwrite,
		ManifestDir:              extCfg.Directories.Manifest,
		DryRun:                   extCfg.Operations.DryRun,
		Verbosity:                flags.verbose,
		Translate:                translateConfig(extCfg),
		PackageNameMapping:       packageNameMapping(extCfg),
		UseDefaultIgnorePatterns: extCfg.Ignore.UseDefaults,
		IgnorePatterns:           extCfg.Ignore.Patterns,
		CommandLineIgnoreCount:   len(flags.ignorePatterns),
		PerPackageIgnore:         extCfg.Ignore.PerPackageIgnore,
		MaxFileSize:              extCfg.Ignore.MaxFileSize,
		InteractiveLargeFiles:    extCfg.Ignore.InteractiveLargeFiles,
		FS:                       dot.NewOSFilesystem(),
		Logger:                   createLoggerWithFlags(flags),
	}
	if cmd != nil {
		cfg.Stderr = cmd.ErrOrStderr()
	}

	return cfg.WithDefaults(), nil
}

// buildConfigWithCmd is a bridge function for compatibility with existing command handlers.
// It passes the current CLI flags to buildConfigWithFlags.
func buildConfigWithCmd(cmd *cobra.Command) (dot.Config, error) {
	return buildConfigWithFlags(GetCLIFlags(), cmd)
}

// createLogger creates appropriate logger based on CLI flags (legacy wrapper).
func createLogger() dot.Logger {
	return createLoggerWithFlags(GetCLIFlags())
}

// createLoggerWithFlags creates appropriate logger from explicit CLI flags.
func createLoggerWithFlags(flags *CLIFlags) dot.Logger {
	if flags.quiet {
		return dot.NewNoopLogger()
	}

	level := verbosityToLevel(flags.verbose)

	if flags.logJSON {
		return dot.NewJSONLogger(os.Stderr, level)
	}

	return dot.NewTextLogger(os.Stderr, level)
}

// verbosityToLevel converts verbosity count to log level.
// Level mapping:
//   - 0 (no flag): ERROR only - suppress all logs, show only user messages
//   - 1 (-v): INFO - show high-level progress
//   - 2 (-vv): DEBUG - show detailed operation info
//   - 3+ (-vvv): More verbose DEBUG levels
func verbosityToLevel(v int) slog.Level {
	switch {
	case v == 0:
		return slog.Level(math.MaxInt) // Suppress all structured logs in default mode
	case v == 1:
		return slog.LevelInfo // Show high-level progress
	case v == 2:
		return slog.LevelDebug // Show detailed operations
	default:
		// Even more verbose
		return slog.LevelDebug - slog.Level(v-2)
	}
}

// formatError converts domain errors to user-friendly messages.
func formatError(err error) error {
	// For now, just return the error
	// In the future, this can be enhanced to provide better error messages
	return err
}

// argsWithUsage gives one correction and leaves full help available on request.
func argsWithUsage(validator cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := validator(cmd, args); err != nil {
			if len(args) > 0 && cmd.HasSubCommands() {
				cmd.SuggestionsMinimumDistance = 2
				if suggestions := cmd.SuggestionsFor(args[0]); len(suggestions) > 0 {
					err = fmt.Errorf("%w. Did you mean %s %s?", err, cmd.CommandPath(), suggestions[0])
				}
			}
			return usageError(cmd, err)
		}
		return nil
	}
}

// shouldUseColor determines if color should be enabled based on CLI flags and terminal detection.
func shouldUseColor() bool {
	return shouldUseColorWithFlags(GetCLIFlags())
}

// shouldUseColorWithFlags determines color usage from explicit CLI flags.
func shouldUseColorWithFlags(flags *CLIFlags) bool {
	// Check --no-color flag first (highest precedence)
	if flags.noColor {
		return false
	}

	// Respect NO_COLOR environment variable (https://no-color.org/)
	if os.Getenv("NO_COLOR") != "" {
		return false
	}

	// Check if stdout is a terminal
	return term.IsTerminal(terminal.FdInt(os.Stdout.Fd()))
}

// shouldColorize determines if output should be colorized based on the color flag.
// Precedence: --no-color flag > NO_COLOR env > --color flag > auto
func shouldColorize(color string) bool {
	return shouldColorizeWithFlags(GetCLIFlags(), color)
}

// shouldColorizeWithFlags determines colorization from explicit CLI flags and color preference.
func shouldColorizeWithFlags(flags *CLIFlags, color string) bool {
	// Check --no-color flag first (highest precedence)
	if flags.noColor {
		return false
	}

	// Respect NO_COLOR environment variable (https://no-color.org/)
	if os.Getenv("NO_COLOR") != "" {
		return false
	}

	// Check --color flag value
	switch color {
	case "always":
		return true
	case "never":
		return false
	case "auto":
		// Check if stdout is a terminal using portable detection
		return term.IsTerminal(terminal.FdInt(os.Stdout.Fd()))
	default:
		// Default to auto behavior
		return term.IsTerminal(terminal.FdInt(os.Stdout.Fd()))
	}
}

// translateConfig returns the translate setting from config.
// Returns nil when extCfg is nil (no config file), which defaults to true.
func translateConfig(extCfg *dot.ExtendedConfig) *bool {
	if extCfg == nil {
		return nil
	}
	v := extCfg.Dotfile.Translate
	return &v
}

// packageNameMapping returns the package_name_mapping setting from config,
// defaulting to true when extCfg is nil (no config file).
func packageNameMapping(extCfg *dot.ExtendedConfig) bool {
	if extCfg == nil {
		return true
	}
	return extCfg.Dotfile.PackageNameMapping
}

// Startup notices belong on interactive stderr only, never in command data.
func startupNotification(cmd *cobra.Command, version string, s *settings) {
	flags := GetCLIFlags()
	if version == "dev" || flags.quiet || flags.batch || flags.dryRun || flags.logJSON {
		return
	}
	for c := cmd; c != nil; c = c.Parent() {
		switch c.Name() {
		case "upgrade", "completion", "__complete", "__completeNoDesc", "help", "config":
			return
		}
	}
	diagnostics, ok := cmd.ErrOrStderr().(*os.File)
	if !ok || !term.IsTerminal(terminal.FdInt(diagnostics.Fd())) {
		return
	}
	if !s.cfg.Update.CheckOnStartup {
		return
	}
	format := s.cfg.Output.Format
	if changed(cmd, "format") {
		format, _ = cmd.Flags().GetString("format")
	}
	if format == "json" || format == "yaml" {
		return
	}
	dot.NewStartupChecker(version, s.cfg, filepath.Dir(s.user), diagnostics).NotifyAndRefresh()
}

func usageError(cmd *cobra.Command, err error) error {
	example := map[string]string{
		"dot manage":     "dot manage dot-vim",
		"dot remanage":   "dot remanage dot-vim",
		"dot unmanage":   "dot unmanage dot-vim",
		"dot config":     "dot config list",
		"dot config get": "dot config get output.format",
		"dot config set": "dot config set output.format json",
		"dot completion": "dot completion bash",
		"dot clone":      "dot clone https://github.com/user/dotfiles",
	}[cmd.CommandPath()]
	if example == "" {
		example = cmd.CommandPath() + " --help"
	}
	if flag, ok := strings.CutPrefix(err.Error(), "unknown flag: --"); ok {
		choices := &cobra.Command{SuggestionsMinimumDistance: 2}
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			choices.AddCommand(&cobra.Command{Use: f.Name, Run: func(*cobra.Command, []string) {}})
		})
		if names := choices.SuggestionsFor(flag); len(names) > 0 {
			example = cmd.CommandPath() + " --" + names[0] + " --help"
		}
	}
	err = fmt.Errorf("%w\nUsage: %s\nTry %s", err, cmd.UseLine(), example)
	if !GetCLIFlags().process {
		fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", err)
	}
	return err
}
