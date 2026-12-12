package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yaklabco/dot/internal/cli/output"
	"github.com/yaklabco/dot/internal/cli/renderer"
	"github.com/yaklabco/dot/pkg/dot"
)

// newManageCommand creates the manage command.
func newManageCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "manage PACKAGE [PACKAGE...]",
		Short: "Install packages by creating symlinks",
		Long: `Install one or more packages by creating symlinks from the package
directory to the target directory.

Path mapping rules:
  Package name  The package name becomes a subdirectory in the target.
                If the name starts with "dot-", it is translated to a
                leading "." (e.g., package "dot-ssh" -> ~/.ssh/).
                A plain name is kept as-is (e.g., package "vim" -> ~/vim/).

  File names    Files prefixed with "dot-" are translated to dotfiles
                (e.g., dot-vimrc -> .vimrc, dot-config -> .config).

Filtering rules:
  The last matching rule wins. Rules run in this order, defaults, config,
  --ignore and then .dotignore. Use --no-dotignore with --ignore to enforce
  a one-time exclusion. Run with -nv to inspect the deciding rule.
  Defaults exclude .env, .env.* and their dot-encoded equivalents.
  Blocked plans return an error in both dry-run and execution modes.

Examples:
  packages/dot-ssh/config       -> ~/.ssh/config
  packages/dot-vim/dot-vimrc    -> ~/.vim/.vimrc
  packages/vim/dot-vimrc        -> ~/vim/.vimrc
  packages/scripts/hello.sh     -> ~/scripts/hello.sh`,
		Args:              argsWithUsage(cobra.MinimumNArgs(1)),
		RunE:              runManage,
		ValidArgsFunction: packageCompletion(false), // Complete with available packages
	}

	return cmd
}

func runManage(cmd *cobra.Command, args []string) error {
	cfg, err := buildConfigWithCmd(cmd)
	if err != nil {
		return err
	}
	client, err := dot.NewClient(cfg)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	plan, err := client.ManageWithResult(ctx, args...)
	var unchanged dot.ErrNoChanges
	if err != nil && !errors.As(err, &unchanged) {
		printCommandError(cmd, err)
		return err
	}
	if cfg.Quiet {
		return nil
	}
	reportReservedPackages(cmd, plan)
	reportScan(cmd, cfg, plan)
	if cfg.DryRun {
		rend, err := renderer.NewRenderer("text", shouldUseColor(), cfg.Settings.Output.TableStyle)
		if err != nil {
			return err
		}
		return rend.RenderPlan(cmd.OutOrStdout(), plan)
	}
	if cfg.Batch || err != nil {
		return nil
	}
	formatter := output.NewFormatter(cmd.OutOrStdout(), shouldUseColor())
	formatter.Success("managed", len(plan.Metadata.ChangedPackages), "package", "packages")
	formatter.BlankLine()
	return nil
}

func reportScan(cmd *cobra.Command, cfg dot.Config, plan dot.Plan) {
	counts := make(map[string]int)
	var excluded, included []string
	for _, decision := range plan.Metadata.Decisions {
		if decision.Outcome != "included" {
			counts[decision.Outcome]++
			excluded = append(excluded, decision.Path)
		}
		if cfg.Verbosity > 0 {
			fmt.Fprint(cmd.OutOrStdout(), decision.Outcome, " ", decision.Path)
			if decision.Pattern != "" {
				fmt.Fprintf(cmd.OutOrStdout(), " by %q from %s", decision.Pattern, decision.Source)
			} else if decision.Source != "" {
				fmt.Fprint(cmd.OutOrStdout(), "  ", decision.Source)
			}
			fmt.Fprintln(cmd.OutOrStdout())
		}
	}
	for _, op := range plan.Operations {
		if link, ok := op.(dot.LinkCreate); ok {
			included = append(included, link.Target.String())
		}
	}
	for _, paths := range plan.PackageSkippedLinks {
		counts["already correct"] += len(paths)
		included = append(included, paths...)
	}
	reportPotentialSecrets(cmd, excluded, included)
	if !plan.Metadata.Refresh && len(plan.Metadata.ChangedPackages) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "0 packages installed")
	}
	labels := []struct{ key, singular, plural string }{
		{"empty", "empty package", "empty packages"},
		{"ignored", "ignored entry", "ignored entries"},
		{"unsupported", "unsupported symlink", "unsupported symlinks"},
		{"oversized", "oversized file", "oversized files"},
		{"already correct", "link already correct", "links already correct"},
	}
	for _, label := range labels {
		if count := counts[label.key]; count > 0 {
			fmt.Fprintln(cmd.OutOrStdout(), formatCount(count, label.singular, label.plural))
		}
	}
}

func reportPotentialSecrets(cmd *cobra.Command, excluded, included []string) {
	for _, group := range []struct {
		action string
		paths  []string
	}{{"excluded", excluded}, {"included", included}} {
		slices.Sort(group.paths)
		for _, path := range group.paths {
			check := path
			if name := filepath.Base(path); name == "dot-env" || strings.HasPrefix(name, "dot-env.") {
				check = filepath.Join(filepath.Dir(path), "."+strings.TrimPrefix(name, "dot-"))
			}
			if warnings := checkFilesForSecrets([]string{check}); len(warnings) > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "Potential secret %s  %s (%s). See 'dot manage --help' for exclusion rules.\n", group.action, path, warnings[0].Reason)
			}
		}
	}
}

func reportReservedPackages(cmd *cobra.Command, plan dot.Plan) {
	for _, name := range plan.Metadata.SkippedPackages {
		fmt.Fprintf(cmd.ErrOrStderr(), "Skipped %q, reserved for dot's internal use.\n", name)
	}
}
