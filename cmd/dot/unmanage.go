package main

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/yaklabco/dot/internal/cli/render"
	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/pkg/dot"
)

// newUnmanageCommand creates the unmanage command.
func newUnmanageCommand() *cobra.Command {
	var purge, forget bool
	var noRestore bool
	var cleanup bool
	var all bool
	var yes bool

	cmd := &cobra.Command{
		Use:   "unmanage PACKAGE [PACKAGE...]",
		Short: "Remove packages by deleting symlinks",
		Long: `Remove one or more packages by deleting their symlinks from 
the target directory.

By default, adopted packages (created via 'dot adopt') are restored to 
their original locations. Managed packages only have their symlinks removed.

Cleanup mode removes orphaned packages from the manifest without modifying 
the filesystem - useful when packages no longer exist.

Use --all to remove all managed packages. Both --purge and --all require confirmation
unless --yes or --force is specified.`,
		Example: `  # Remove package and restore adopted files
  dot unmanage ssh

  # Remove package and delete package directory
  dot unmanage ssh --purge

  # Remove package without restoring (leave in package dir)
  dot unmanage ssh --no-restore

  # Clean up orphaned manifest entry (no filesystem changes)
  dot unmanage old-package --cleanup

  # Remove all packages (with confirmation)
  dot unmanage --all

  # Remove all packages without confirmation
  dot unmanage --all --yes

  # Preview removing all packages without changes
  dot unmanage --all --dry-run`,
		Args: argsWithUsage(func(cmd *cobra.Command, args []string) error {
			allFlag, _ := cmd.Flags().GetBool("all")
			if allFlag && len(args) > 0 {
				return fmt.Errorf("cannot specify package names with --all flag")
			}
			if !allFlag && len(args) == 0 {
				return fmt.Errorf("requires at least 1 package name or --all flag")
			}
			return nil
		}),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := dot.UnmanageOptions{Purge: purge, Restore: !noRestore && !purge && !cleanup && !forget, Cleanup: cleanup, Forget: forget}
			return runUnmanage(cmd, args, opts, all, yes)
		},
		ValidArgsFunction: packageCompletion(true), // Complete with installed packages
	}

	cmd.Flags().BoolVar(&purge, "purge", false, "Delete package directory instead of restoring files")
	cmd.Flags().BoolVar(&noRestore, "no-restore", false, "Don't restore adopted files (leave in package directory)")
	cmd.Flags().BoolVar(&cleanup, "cleanup", false, "Remove orphaned manifest entries (packages with missing links/directories)")
	cmd.Flags().BoolVar(&forget, "forget", false, "Forget ownership in the manifest without changing any files or links")
	cmd.MarkFlagsMutuallyExclusive("cleanup", "purge", "no-restore", "forget")
	cmd.Flags().BoolVar(&all, "all", false, "Remove all managed packages")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip confirmation prompt")
	cmd.Flags().BoolVar(&yes, "force", false, "Skip confirmation prompt (alias for --yes)")

	return cmd
}

func runUnmanage(cmd *cobra.Command, args []string, opts dot.UnmanageOptions, all, yes bool) error {
	cfg, err := buildConfigWithCmd(cmd)
	if err != nil {
		return err
	}
	client, err := dot.NewClient(cfg)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	if all {
		args, err = installedPackageNames(cmd, cfg, client)
		if err != nil || len(args) == 0 {
			return err
		}
	}
	if cfg.DryRun || (all || opts.Purge) && !yes {
		proceed, err := previewRemoval(cmd, cfg, client, args, opts, all)
		if !proceed || err != nil {
			return err
		}
	}
	plan, err := client.UnmanageWithResult(ctx, opts, args...)
	if err != nil {
		return err
	}
	if !cfg.Quiet && !cfg.Batch {
		renderRemoval(cmd.OutOrStdout(), plan, opts, false, cfg.Verbosity > 0)
	}
	return nil
}

func installedPackageNames(cmd *cobra.Command, cfg dot.Config, client *dot.Client) ([]string, error) {
	list, err := client.List(cmd.Context())
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(list))
	for _, info := range list {
		names = append(names, info.Name)
	}
	if len(names) == 0 && !cfg.Quiet {
		fmt.Fprintln(cmd.OutOrStdout(), "No packages to unmanage")
	}
	return names, nil
}

func previewRemoval(cmd *cobra.Command, cfg dot.Config, client *dot.Client, args []string, opts dot.UnmanageOptions, all bool) (bool, error) {
	ctx := cmd.Context()
	plan, err := client.PlanUnmanageWithOptions(ctx, opts, args...)
	if err != nil {
		return false, err
	}
	if !cfg.Quiet || !cfg.DryRun {
		renderRemoval(cmd.OutOrStdout(), plan, opts, true, !all || cfg.Verbosity > 0)
	}
	if cfg.DryRun || len(plan.Metadata.ChangedPackages) == 0 {
		return false, nil
	}
	if cfg.Batch || !isTerminal(cmd) {
		return false, fmt.Errorf("confirmation requires a terminal. Review --dry-run and pass --yes to confirm")
	}
	prompt := "Proceed with unmanaging all selected packages?"
	if opts.Purge {
		prompt = "Permanently delete the listed package sources?"
	}
	if !confirmAction(cmd, prompt) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Operation cancelled")
		return false, nil
	}
	return true, nil
}

func renderRemoval(w io.Writer, plan dot.Plan, opts dot.UnmanageOptions, preview, details bool) {
	meta := plan.Metadata
	verb := "Unmanaged"
	if opts.Cleanup || opts.Forget {
		verb = "Removed from manifest"
	}
	if preview {
		verb = "Would unmanage"
		if opts.Cleanup || opts.Forget {
			verb = "Would remove from manifest"
		}
	}
	fmt.Fprintln(w, verb, formatCount(len(meta.ChangedPackages), "package", "packages"))
	actions := groupRemovals(plan)
	for _, action := range slices.Sorted(maps.Keys(actions)) {
		renderRemovalAction(w, action, actions[action], preview, details)
	}
	if n := len(meta.SkippedPackages); n > 0 {
		fmt.Fprintln(w, "Skipped", formatCount(n, "healthy package", "healthy packages"), formatLinkList(meta.SkippedPackages))
	}
	if preview && !details && len(plan.Operations) > 0 {
		fmt.Fprintln(w, "Use --verbose for all paths.")
	}
	for _, path := range meta.RetainedBackups {
		fmt.Fprintln(w, "Retained backup", path)
	}
}

func groupRemovals(plan dot.Plan) map[string]map[string][]string {
	actions := make(map[string]map[string][]string)
	add := func(action, pkg, path string) {
		if actions[action] == nil {
			actions[action] = make(map[string][]string)
		}
		actions[action][pkg] = append(actions[action][pkg], path)
	}
	for _, pkg := range plan.Metadata.ChangedPackages {
		ops := plan.OperationsForPackage(pkg)
		if len(ops) == 0 {
			add("Forget ownership", pkg, "")
		}
		for _, op := range ops {
			switch typed := op.(type) {
			case dot.LinkDelete:
				add("Unlink", pkg, typed.Target.String())
			case dot.FileBackup:
				add("Restore", pkg, typed.Source.String()+" -> "+typed.Backup.String())
			case dot.DirCopy:
				add("Restore", pkg, typed.Source.String()+" -> "+typed.Dest.String())
			case dot.DirRemoveAll:
				add("Delete source", pkg, typed.Path.String())
			}
		}
	}
	return actions
}

func renderRemovalAction(w io.Writer, action string, names map[string][]string, preview, details bool) {
	count := 0
	for _, paths := range names {
		count += len(paths)
	}
	singular, plural := "path", "paths"
	if action == "Unlink" {
		singular, plural = "link", "links"
	}
	if action == "Forget ownership" {
		singular, plural = "package", "packages"
	}
	label := action
	if !preview {
		label = map[string]string{"Delete source": "Purged", "Restore": "Restored", "Unlink": "Unlinked", "Forget ownership": "Forgot ownership"}[action]
	}
	fmt.Fprintln(w, getOperationColor(action)(label), formatCount(count, singular, plural))
	if !preview && !details {
		return
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		paths := names[name]
		slices.Sort(paths)
		if action == "Forget ownership" {
			fmt.Fprintln(w, " ", name)
			continue
		}
		fmt.Fprintf(w, "  %s  %s\n", name, formatCount(len(paths), singular, plural))
		if details || action == "Delete source" {
			for _, path := range paths {
				fmt.Fprintln(w, "   ", path)
			}
		}
	}
}

// getOperationColor returns the appropriate color function for an operation.
func getOperationColor(operation string) func(string) string {
	return getOperationColorWithFlags(operation, GetCLIFlags())
}

// getOperationColorWithFlags returns the appropriate color function for an operation using explicit flags.
func getOperationColorWithFlags(operation string, flags *CLIFlags) func(string) string {
	colorize := shouldUseColorWithFlags(flags)
	c := render.NewColorizer(colorize)

	switch operation {
	case "purge", "Delete source", "Purged":
		return c.Error
	case "restore", "Restore", "Restored":
		return c.Info
	default:
		return c.Accent
	}
}

// formatLinkList joins links with commas, showing all if few, or truncating if many.
func formatLinkList(links []string) string {
	if len(links) == 0 {
		return "none"
	}
	if len(links) <= 3 {
		return strings.Join(links, ", ")
	}
	return strings.Join(links[:3], ", ") + fmt.Sprintf("... (%d more)", len(links)-3)
}

// isTerminal checks if the command's input stream is a terminal.
func isTerminal(cmd *cobra.Command) bool {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok {
		return term.IsTerminal(terminal.FdInt(f.Fd()))
	}
	return false
}

// confirmAction prompts the user for confirmation using the command's input stream.
func confirmAction(cmd *cobra.Command, prompt string) bool {
	fmt.Fprintf(cmd.OutOrStdout(), "%s [y/N] ", prompt)
	input, cleanup := terminal.InterruptibleInput(cmd.Context(), cmd.InOrStdin())
	defer cleanup()
	reader := bufio.NewReader(input)
	response, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	response = strings.ToLower(strings.TrimSpace(response))
	return response == "y" || response == "yes"
}
