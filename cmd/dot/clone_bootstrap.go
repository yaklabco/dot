package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/yaklabco/dot/internal/bootstrap"
	"github.com/yaklabco/dot/internal/scanner"
	"github.com/yaklabco/dot/pkg/dot"
)

// newCloneBootstrapCommand creates the clone bootstrap subcommand.
func newCloneBootstrapCommand() *cobra.Command {
	var (
		outputPath     string
		fromManifest   bool
		conflictPolicy string
		force          bool
	)

	cmd := &cobra.Command{
		Use:   "bootstrap",
		Short: "Generate bootstrap configuration from installation",
		Long: `Generate a .dotbootstrap.yaml configuration file from current dotfiles installation.

This command analyzes the packages in your package directory and creates a
bootstrap configuration file that can be committed to your repository. The
generated configuration allows others to clone your dotfiles with predefined
package selections and profiles.

The command discovers all packages in the package directory and creates
a bootstrap configuration with sensible defaults. You should review and
customize the generated file before committing it.

Output:
  The generated configuration includes:
  - All discovered packages with required: false
  - Default conflict resolution policy
  - Example profile structures
  - Helpful comments for customization

Repository layout:
  If package contents are stored as real dotfile paths (for example
  nvim/.config/nvim) rather than under dot- prefixed names, the command
  also writes .config/dot/config.yaml in the package directory with
  dotfile.package_name_mapping set to false. An existing file at that
  path is left untouched.

Examples:
  # Generate bootstrap config in package directory
  dot clone bootstrap

  # Specify custom output location
  dot clone bootstrap --output ~/dotfiles/.dotbootstrap.yaml

  # Preview without writing file
  dot clone bootstrap --dry-run

  # Only include packages from manifest
  dot clone bootstrap --from-manifest

  # Set default conflict policy
  dot clone bootstrap --conflict-policy backup

  # Overwrite existing file
  dot clone bootstrap --force`,
		Args: argsWithUsage(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCloneBootstrap(cmd, outputPath, fromManifest, conflictPolicy, force)
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}

	cmd.Flags().StringVarP(&outputPath, "output", "o", "", "output file path (default: .dotbootstrap.yaml in package dir)")
	cmd.Flags().BoolVar(&fromManifest, "from-manifest", false, "only include packages from manifest")
	cmd.Flags().StringVar(&conflictPolicy, "conflict-policy", "", "default conflict policy (backup, fail, overwrite, skip)")
	cmd.Flags().String("layout", "auto", "package layout (auto, prefixed, full-tree)")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite existing bootstrap file")

	return cmd
}

// runCloneBootstrap executes the bootstrap generation command.
func runCloneBootstrap(cmd *cobra.Command, outputPath string, fromManifest bool, conflictPolicy string, force bool) error {
	// Build config
	cfg, err := buildConfigWithCmd(cmd)
	if err != nil {
		return formatError(err)
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	layout, _ := cmd.Flags().GetString("layout")
	plan, err := planBootstrapLayout(ctx, cmd, cfg, layout)
	if err != nil {
		return err
	}

	// Create client
	client, err := dot.NewClient(cfg)
	if err != nil {
		return formatError(err)
	}

	// Build generation options
	opts := dot.GenerateBootstrapOptions{
		FromManifest:    fromManifest,
		ConflictPolicy:  conflictPolicy,
		IncludeComments: true, // Always include helpful comments
		Force:           force,
	}

	// Generate bootstrap configuration
	result, err := client.GenerateBootstrap(ctx, opts)
	if err != nil {
		return formatBootstrapError(err)
	}

	if previewLayout(cfg) {
		names := make([]string, 0, result.PackageCount)
		for _, pkg := range result.Config.Packages {
			names = append(names, pkg.Name)
		}
		cmd.PrintErrf("Packages (%d): %s\n", len(names), strings.Join(names, ", "))
	}
	// Dry run mode - print to command output
	if cfg.DryRun {
		if _, err := cmd.OutOrStdout().Write(result.YAML); err != nil {
			return fmt.Errorf("write bootstrap preview: %w", err)
		}
		return nil
	}

	return saveBootstrap(ctx, cmd, client, cfg, result, outputPath, plan, force)
}

func saveBootstrap(ctx context.Context, cmd *cobra.Command, client *dot.Client, cfg dot.Config, result dot.BootstrapResult, outputPath, plan string, force bool) error {
	// Determine output path
	if outputPath == "" {
		outputPath = filepath.Join(cfg.PackageDir, ".dotbootstrap.yaml")
	}

	if force && cfg.FS.Exists(ctx, outputPath) {
		if err := replaceBootstrap(outputPath, result.YAML); err != nil {
			return err
		}
	} else if err := client.WriteBootstrap(ctx, result.YAML, outputPath); err != nil {
		return formatBootstrapError(err)
	}

	// Full-tree repositories need package name mapping turned off. The
	// bootstrap file is already written at this point, so a failure here is
	// reported and the command still succeeds.
	if plan != "" {
		err := cfg.FS.MkdirAll(ctx, filepath.Dir(plan), 0755)
		if err == nil {
			err = cfg.FS.WriteFile(ctx, plan, bootstrap.RepoConfigYAML(), 0644)
		}
		if err != nil {
			cmd.PrintErrf("Warning: could not write repository config: %v\n", err)
		} else if !cfg.Quiet && !cfg.Batch {
			cmd.Printf("Repository configuration written to: %s\n", plan)
		}
	}
	if cfg.Quiet || cfg.Batch {
		return nil
	}
	// Success message
	cmd.Printf("Bootstrap configuration written to: %s\n", outputPath)
	cmd.Printf("  Packages: %d\n", result.PackageCount)
	if result.InstalledCount > 0 {
		cmd.Printf("  Installed: %d\n", result.InstalledCount)
	}
	cmd.Println("\nReview and customize the configuration before committing.")

	return nil
}

// Replace only after the complete new document is on disk.
func replaceBootstrap(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".bootstrap-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

type layoutScan struct {
	detected        bootstrap.Layout
	example, source string
	adoptedTarget   string
	excluded        []string
}

func scanLayout(ctx context.Context, cfg dot.Config) (layoutScan, error) {
	entries, err := cfg.FS.ReadDir(ctx, cfg.PackageDir)
	if err != nil {
		return layoutScan{}, fmt.Errorf("read package directory: %w", err)
	}
	packages := make(map[string][]string)
	var scan layoutScan
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() {
			continue
		}
		if !scanner.IsPackageDirectory(name) {
			if !strings.HasPrefix(name, ".") || scanner.IsReservedPackageName(name) {
				scan.excluded = append(scan.excluded, name)
			}
			continue
		}
		root := filepath.Join(cfg.PackageDir, name)
		adopted, err := dot.AdoptionPaths(ctx, cfg.FS, root)
		if err != nil {
			return layoutScan{}, err
		}
		if len(adopted) > 0 {
			if scan.example == "" {
				scan.adoptedTarget = slices.Sorted(maps.Keys(adopted))[0]
				scan.example, scan.source = name, adopted[scan.adoptedTarget]
			}
			continue
		}
		items, err := cfg.FS.ReadDir(ctx, root)
		if err != nil {
			return layoutScan{}, fmt.Errorf("read package %s: %w", name, err)
		}
		packages[name] = nil
		for _, item := range items {
			if item.Name() == ".dot-adopt.json" || item.Name() == ".dotignore" {
				continue
			}
			packages[name] = append(packages[name], item.Name())
			if scan.example == "" {
				scan.example, scan.source = name, item.Name()
			}
		}
	}
	scan.detected = bootstrap.DetectLayout(packages)
	return scan, nil
}

func (l layoutScan) printExample(cmd *cobra.Command, cfg dot.Config, mapping bool) {
	if l.example == "" {
		return
	}
	if l.adoptedTarget != "" {
		cmd.PrintErrf("Example: %s -> %s (adopted)\n", filepath.Join(l.example, l.source), filepath.Join(cfg.TargetDir, l.adoptedTarget))
		return
	}
	target := cfg.TargetDir
	if mapping {
		target = filepath.Join(target, scanner.TranslatePackageName(l.example))
	}
	translated := l.source
	if cfg.Translate == nil || *cfg.Translate {
		translated = scanner.TranslatePathPrefix(l.source, cfg.Settings.Dotfile.Prefix)
	}
	cmd.PrintErrf("Example: %s -> %s\n", filepath.Join(l.example, l.source), filepath.Join(target, translated))
}

// planBootstrapLayout reports the same decision on preview and write. A
// returned path is the additional settings file to create after bootstrap.
func planBootstrapLayout(ctx context.Context, cmd *cobra.Command, cfg dot.Config, choice string) (string, error) {
	if choice != "" && choice != "auto" && choice != "prefixed" && choice != "full-tree" {
		return "", fmt.Errorf("invalid --layout %q, expected auto, prefixed or full-tree", choice)
	}
	scan, err := scanLayout(ctx, cfg)
	if err != nil {
		return "", err
	}
	if len(scan.excluded) > 0 && (previewLayout(cfg)) {
		cmd.PrintErrf("Excluded dependencies or reserved names: %s\n", strings.Join(scan.excluded, ", "))
	}
	return scan.plan(ctx, cmd, cfg, choice)
}

func (l layoutScan) plan(ctx context.Context, cmd *cobra.Command, cfg dot.Config, choice string) (string, error) {
	detected := l.detected
	layout := detected
	explicit := choice != "" && choice != "auto"
	if explicit {
		layout = bootstrap.Layout(choice)
	}
	path, err := discoverSettings(filepath.Join(cfg.PackageDir, ".config", "dot"))
	if err != nil {
		return "", err
	}
	existing := cfg.FS.Exists(ctx, path)
	create := layout == bootstrap.LayoutFullTree && !existing
	mapping := cfg.PackageNameMapping && !create
	if explicit && mapping != (layout == bootstrap.LayoutPrefixed) {
		return "", fmt.Errorf("--layout %s conflicts with current settings, set dotfile.package_name_mapping to %t with dot config set --scope repo", layout, !mapping)
	}
	if previewLayout(cfg) {
		effective := bootstrap.LayoutFullTree
		if mapping {
			effective = bootstrap.LayoutPrefixed
		}
		cmd.PrintErrf("Detected %s layout. Using %s (package_name_mapping=%t).\n", detected, effective, mapping)
		l.printExample(cmd, cfg, mapping)
		if create {
			cmd.PrintErrf("Would create %s with dotfile.package_name_mapping=false\n", path)
		} else if existing {
			cmd.PrintErrf("Keeping existing settings in %s\n", path)
		}
	}
	if create {
		return path, nil
	}
	return "", nil
}

// formatBootstrapError formats bootstrap-specific errors with helpful messages.
func formatBootstrapError(err error) error {
	var bootstrapExists dot.ErrBootstrapExists
	if errors.As(err, &bootstrapExists) {
		return fmt.Errorf("%w\n\nUse --force to overwrite the existing file", bootstrapExists)
	}

	var pkgNotFound dot.ErrPackageNotFound
	if errors.As(err, &pkgNotFound) {
		return fmt.Errorf("%w\n\nEnsure packages exist in the package directory", pkgNotFound)
	}

	return err
}

func previewLayout(cfg dot.Config) bool { return cfg.DryRun || (!cfg.Quiet && !cfg.Batch) }
