package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yaklabco/dot/internal/cli/adopt"
	"github.com/yaklabco/dot/internal/cli/output"
	"github.com/yaklabco/dot/internal/cli/render"
	"github.com/yaklabco/dot/internal/cli/shellquote"
	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/pkg/dot"
)

// newAdoptCommand creates the adopt command.
func newAdoptCommand() *cobra.Command {
	var scanDirs []string
	var excludeDirs []string
	var maxSize string

	cmd := &cobra.Command{
		Use:   "adopt [PACKAGE] FILE [FILE...]",
		Short: "Move existing files into package then link",
		Long: `Move existing files into a package and create symlinks.

With no arguments, dot discovers files and suggests editable names.
For example, the interactive picker suggests "vim" for .vimrc.

A single path uses its basename. A leading dot becomes "dot-".
  dot adopt .vimrc            # Package dot-vimrc, file dot-vimrc/dot-vimrc
  dot unmanage dot-vimrc      # Restore .vimrc

The names dot, .dot and dot-config are reserved. A single .config or
dot-config path uses config-files. A single .dot or dot path uses dot-files.

With multiple arguments, the first is the package name.
  dot adopt vim .vimrc        # Package vim, file vim/dot-vimrc
  dot adopt bash .bashrc .bash_profile

Use --dry-run to preview moves and symlinks. In --batch mode supply paths.

Path Resolution:
  ./file or ../file  → Resolved from current directory
  file or .config/x  → Resolved from target directory ($HOME)
  /abs or ~/file     → Used as absolute path

Interactive Mode Options:
  --scan-dirs       Additional directories to scan
  --exclude-dirs    Directories to exclude from discovery
  --max-size        Maximum file size (default: 10M)

For shell glob expansion, specify package name:
  dot adopt git .git*         # Package "git" with all .git* files`,
		Args: cobra.ArbitraryArgs, // Accept 0 or more arguments
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAdoptCommand(cmd, args, scanDirs, excludeDirs, maxSize)
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			// For auto-naming mode, complete with files
			// For explicit mode, first arg is package, rest are files
			if len(args) == 0 {
				// Could be package name or file - suggest both packages and files
				return getAvailablePackages(), cobra.ShellCompDirectiveDefault
			}
			// Subsequent arguments: complete with files
			return nil, cobra.ShellCompDirectiveDefault
		},
	}

	// Interactive mode options (only used when no arguments provided)
	cmd.Flags().StringSliceVar(&scanDirs, "scan-dirs", nil,
		"additional directories to scan (interactive mode)")
	cmd.Flags().StringSliceVar(&excludeDirs, "exclude-dirs", nil,
		"directories to exclude from discovery (interactive mode)")
	cmd.Flags().StringVar(&maxSize, "max-size", "10M",
		"maximum file size to adopt (interactive mode)")

	return cmd
}

// runAdoptCommand routes to interactive or traditional mode based on arguments.
func runAdoptCommand(cmd *cobra.Command, args []string, scanDirs, excludeDirs []string, maxSizeStr string) error {
	if _, err := parseSize(maxSizeStr); err != nil {
		return fmt.Errorf("invalid --max-size %q: %w", maxSizeStr, err)
	}
	// No arguments → Interactive mode
	if len(args) == 0 {
		return runAdoptInteractive(cmd, scanDirs, excludeDirs, maxSizeStr)
	}

	// Has arguments → Traditional mode
	return runAdoptTraditional(cmd, args)
}

// runAdoptInteractive handles interactive discovery and adoption.
func runAdoptInteractive(cmd *cobra.Command, scanDirs, excludeDirs []string, maxSizeStr string) error {
	// Build config
	cfg, err := buildConfigWithCmd(cmd)
	if err != nil {
		return formatError(err)
	}

	if cfg.Batch {
		return fmt.Errorf("--batch requires a path, use dot adopt FILE or dot adopt PACKAGE FILE [FILE...]")
	}

	// Check if we're in a TTY (interactive terminal)
	if !terminal.IsInteractive() {
		// Silence usage on this error since it's not a usage problem
		cmd.SilenceUsage = true
		return fmt.Errorf("interactive mode requires a terminal (TTY). Use dot adopt FILE or dot adopt PACKAGE FILE [FILE...]")
	}

	// Parse max size
	maxSize, err := parseSize(maxSizeStr)
	if err != nil {
		return fmt.Errorf("invalid max-size: %w", err)
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	// Create client
	client, err := dot.NewClient(cfg)
	if err != nil {
		return formatError(err)
	}

	// Build DiscoveryOptions
	opts := adopt.DiscoveryOptions{
		ScanDirs:       scanDirs,
		ExcludeDirs:    excludeDirs,
		MaxFileSize:    maxSize,
		IgnorePatterns: cfg.IgnorePatterns,
	}

	// Discover dotfiles with progress spinner
	candidates, err := adopt.ScanWithProgress(ctx, cfg.FS, opts, client, cfg.TargetDir)
	if err != nil {
		return formatError(err)
	}

	// Handle no candidates found
	if len(candidates) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "No adoptable dotfiles found.")
		fmt.Fprintln(cmd.OutOrStdout(), "")
		fmt.Fprintln(cmd.OutOrStdout(), "Tip: Use flags to customize discovery:")
		fmt.Fprintln(cmd.OutOrStdout(), "  --scan-dirs      Scan additional directories")
		fmt.Fprintln(cmd.OutOrStdout(), "  --exclude-dirs   Exclude specific directories")
		fmt.Fprintln(cmd.OutOrStdout(), "  --max-size       Change maximum file size")
		return nil
	}

	// Run interactive session
	colorize := shouldUseColor()
	configDir := dot.GetConfigPath("dot")
	adopter := adopt.NewInteractiveAdopter(
		cmd.InOrStdin(),
		cmd.OutOrStdout(),
		colorize,
		cfg.FS,
		configDir,
	).WithClient(client)

	groups, err := adopter.Run(ctx, candidates)
	if err != nil {
		return formatError(err)
	}

	if len(groups) == 0 {
		return nil // User cancelled or nothing selected
	}

	filesByPackage := make(map[string][]string, len(groups))
	for _, group := range groups {
		displaySecretsWarning(cmd.ErrOrStderr(), group.Files)
		filesByPackage[group.PackageName] = group.Files
	}
	if err := client.AdoptBatch(ctx, filesByPackage); err != nil {
		return formatError(err)
	}
	if cfg.Quiet {
		return nil
	}

	colorizer := render.NewColorizer(colorize)
	formatter := output.NewFormatter(cmd.OutOrStdout(), colorize)

	totalFiles := 0
	for _, group := range groups {
		totalFiles += len(group.Files)
		fmt.Fprintf(cmd.OutOrStdout(), "%s Adopted %s into %s\n",
			colorizer.Success("✓"),
			formatCount(len(group.Files), "file", "files"),
			colorizer.Accent(group.PackageName))
		printAdoptionUndo(cmd, cfg, group.PackageName)
	}

	formatter.BlankLine()
	fmt.Fprintf(cmd.OutOrStdout(), "Total: %s into %s\n",
		colorizer.Accent(formatCount(totalFiles, "file", "files")),
		colorizer.Accent(formatCount(len(groups), "package", "packages")))

	return nil
}

// runAdoptTraditional handles the traditional file-based adoption.
func runAdoptTraditional(cmd *cobra.Command, args []string) error {
	cfg, err := buildConfigWithCmd(cmd)
	if err != nil {
		return formatError(err)
	}

	client, err := dot.NewClient(cfg)
	if err != nil {
		return formatError(err)
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	var pkg string
	var files []string

	if len(args) == 1 {
		// Auto-naming: derive package from single file
		files = []string{args[0]}
		pkg = derivePackageName(args[0])
		if pkg == "" {
			return fmt.Errorf("cannot derive package name from: %s", args[0])
		}
		// Apply dotfile translation to package name
		// ".ssh" → "dot-ssh", "README.md" → "README.md"
		pkg = dot.UntranslateDotfile(adopt.AvailableName(pkg))
	} else {
		// Explicit mode: first arg is package name
		pkg = args[0]
		files = args[1:]
	}

	// Check for potential secrets before adopting
	displaySecretsWarning(cmd.ErrOrStderr(), files)

	if cfg.DryRun {
		return adopt.RenderPreview(ctx, cmd.OutOrStdout(), client, []adopt.AdoptGroup{{PackageName: pkg, Files: files}})
	}

	if err := client.Adopt(ctx, files, pkg); err != nil {
		return formatError(err)
	}

	if !cfg.Quiet && !cfg.Batch {
		// Determine colorization from global flag
		colorize := shouldUseColor()

		// Create formatter for consistent output
		formatter := output.NewFormatter(cmd.OutOrStdout(), colorize)
		colorizer := render.NewColorizer(colorize)

		// Print success message
		if len(files) == 1 {
			fmt.Fprintf(cmd.OutOrStdout(), "%s Adopted %s into %s\n",
				colorizer.Success("✓"),
				files[0],
				colorizer.Accent(pkg))
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "%s Adopted %d files into %s\n",
				colorizer.Success("✓"),
				len(files),
				colorizer.Accent(pkg))
		}
		printAdoptionUndo(cmd, cfg, pkg)
		formatter.BlankLine()
	}

	return nil
}

func printAdoptionUndo(cmd *cobra.Command, cfg dot.Config, pkg string) {
	fmt.Fprintf(cmd.OutOrStdout(), "Restore this package with %s\n", shellquote.PackageCommand("unmanage", pkg, cfg.PackageDir, cfg.TargetDir))
}

// parseSize parses human-readable size strings into bytes.
// Supports formats like "10M", "1.5G", "500K", "100B"
func parseSize(s string) (int64, error) {
	return parseByteSize(strings.TrimSpace(s), true)
}

// displaySecretsWarning checks files for potential secrets and displays warnings.
func displaySecretsWarning(w interface{ Write([]byte) (int, error) }, files []string) {
	warnings := checkFilesForSecrets(files)
	if len(warnings) == 0 {
		return
	}

	fmt.Fprintf(w, "\nWarning: Files may contain secrets:\n")
	for _, warning := range warnings {
		fmt.Fprintf(w, "  - %s (%s)\n", warning.Path, warning.Reason)
	}
	fmt.Fprintf(w, "\nConsider using dedicated secrets management. See 'dot help secrets'.\n\n")
}
