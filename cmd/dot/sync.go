package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yaklabco/dot/internal/cli/output"
	"github.com/yaklabco/dot/internal/cli/shellquote"
	"github.com/yaklabco/dot/internal/gitsync"
	"github.com/yaklabco/dot/pkg/dot"
)

// maxListedCommits caps how many pulled commit subjects are printed.
const maxListedCommits = 10

// newSyncCommand creates the sync command.
func newSyncCommand() *cobra.Command {
	var push, staged, requireHealthy bool

	cmd := &cobra.Command{
		Use:          "sync",
		SilenceUsage: true,
		Short:        "Reconcile this machine with the dotfiles repository",
		Long: `Reconcile this machine with the dotfiles repository.

sync is the single verb for multi-machine work. In the package directory,
which must be a git repository, it:

  1. Pulls with rebase and autostash, reporting the commits gained
  2. Remanages every package recorded in the manifest, so files added or
     removed upstream are linked or unlinked
  3. Prints how many packages are healthy
  4. Warns about uncommitted local edits, grouped by package

Edits made through a symlink land in the package directory, which leaves the
repository dirty. --push commits every change in the Git working tree,
including untracked files outside managed packages, then pushes pending commits.
Use --push --staged to commit only the current index before pulling. The push
also includes local commits that have not reached the upstream branch.

If the rebase stops with conflicts, sync prints the conflicted paths and
exits non-zero without attempting to resolve them. Resolve them in the
package directory, stage the resolutions and finish git rebase --continue
before running dot sync again. See git status for the current operation.`,
		Example: `  # Pull, relink, and report local state
  dot sync

  # Also commit and push local edits
  dot sync --push

  # Preview without touching git
  dot --dry-run sync`,
		Args: argsWithUsage(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if staged && !push {
				return errors.New("--staged requires --push")
			}
			return runSync(cmd, push, staged, requireHealthy)
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}

	cmd.Flags().BoolVar(&push, "push", false, "commit all working-tree changes and push pending commits")
	cmd.Flags().BoolVar(&staged, "staged", false, "with --push, commit only staged changes before pulling")
	cmd.Flags().BoolVar(&requireHealthy, "require-healthy", false, "return an error before pushing if packages are missing or unhealthy")

	return cmd
}

// runSync handles the sync command execution.
func runSync(cmd *cobra.Command, push, staged, requireHealthy bool) error {
	cfg, err := buildConfigWithCmd(cmd)
	if err != nil {
		return err
	}

	repo, err := gitsync.Open(cfg.PackageDir)
	if err != nil {
		return err
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	if err := repo.EnsureRepository(ctx); err != nil {
		return err
	}

	client, err := dot.NewClient(cfg)
	if err != nil {
		return err
	}

	colorize := shouldUseColor()
	w := cmd.OutOrStdout()
	if (cfg.Quiet || cfg.Batch) && !cfg.DryRun {
		w = io.Discard
	}
	formatter := output.NewFormatter(w, colorize)
	if staged {
		if err := commitIndex(ctx, formatter, repo, cfg.DryRun); err != nil {
			return err
		}
	}
	if err := syncPull(ctx, formatter, repo, cfg.DryRun); err != nil {
		return err
	}

	installed, err := client.List(ctx)
	if err != nil {
		return err
	}
	if err := syncRelink(ctx, formatter, client, installed, requireHealthy); err != nil {
		return err
	}

	return syncWorkingTree(ctx, formatter, repo, installed, cfg.DryRun, push, staged)
}

// Git can restore the autostash without the original staging information.
// Commit the actual index first so even a partially staged file is preserved.
func commitIndex(ctx context.Context, f *output.Formatter, repo *gitsync.Repo, dry bool) error {
	if err := repo.CheckReady(ctx); err != nil {
		return err
	}
	if _, _, err := repo.Divergence(ctx); err != nil {
		return err
	}
	entries, err := repo.Status(ctx)
	if err != nil {
		return err
	}
	var staged []gitsync.StatusEntry
	for _, entry := range entries {
		if entry.Index != ' ' && entry.Index != '?' {
			staged = append(staged, entry)
		}
	}
	if len(staged) == 0 {
		f.Info("Nothing staged. Only existing local commits can be pushed.")
		return nil
	}
	f.Info("Only staged changes will be committed before pull")
	for _, entry := range staged {
		f.Bullet(entry.Path)
	}
	if dry {
		return nil
	}
	return repo.CommitStaged(ctx, gitsync.CommitMessage(currentHostname(), gitsync.GroupByPackage(staged)))
}

// syncPull pulls with rebase and reports the commits gained.
func syncPull(ctx context.Context, formatter *output.Formatter, repo *gitsync.Repo, dryRun bool) error {
	if dryRun {
		formatter.Info(fmt.Sprintf("Dry run: skipping git pull in %s", repo.Dir()))
		return repo.CheckReady(ctx)
	}

	result, err := repo.Pull(ctx)
	if err != nil {
		return err
	}

	reportPull(formatter, result)
	return nil
}

// reportPull prints the outcome of a pull.
func reportPull(formatter *output.Formatter, result gitsync.PullResult) {
	if result.UpToDate() {
		formatter.Info("Already up to date")
		return
	}

	formatter.Success("pulled", len(result.Commits), "commit", "commits")
	if len(result.Commits) > maxListedCommits {
		return
	}
	for _, commit := range result.Commits {
		formatter.Bullet(fmt.Sprintf("%s %s", commit.Hash, commit.Subject))
	}
}

// syncRelink remanages every manifest package that still exists in the package
// directory and reports package health. A run with nothing to do stays silent
// apart from the health summary.
func syncRelink(ctx context.Context, formatter *output.Formatter, client *dot.Client, installed []dot.PackageInfo, requireHealthy bool) error {
	cfg := client.Config()

	names := make([]string, 0, len(installed))
	missing := make([]string, 0)
	for _, pkg := range installed {
		if packageExists(cfg.PackageDir, pkg.Name) {
			names = append(names, pkg.Name)
			continue
		}
		missing = append(missing, pkg.Name)
	}
	slices.Sort(names)
	slices.Sort(missing)

	// A package deleted upstream must not abort the sync: report it and carry
	// on, so the health summary and the dirty-tree warning still run.
	reportMissingPackages(formatter, missing, cfg)

	var changed []string
	if len(names) > 0 {
		var err error
		changed, err = client.RemanageWithResult(ctx, names...)
		var noChanges dot.ErrNoChanges
		if err != nil && !errors.As(err, &noChanges) {
			return err
		}
		if len(changed) > 0 {
			reportRelinked(formatter, len(changed), cfg.DryRun)
			formatter.Indent(1, strings.Join(changed, ", "))
		}
	}
	formatter.Info(fmt.Sprintf("%d unchanged, %d skipped", len(names)-len(changed), len(missing)))
	return reportHealth(ctx, formatter, client, missing, requireHealthy)
}

// packageExists reports whether a manifest package still has a directory in
// the package directory.
func packageExists(packageDir, name string) bool {
	info, err := os.Stat(filepath.Join(packageDir, name))
	return err == nil && info.IsDir()
}

// reportMissingPackages warns about manifest packages whose directory is gone,
// which is what a package deleted on another machine looks like after a pull.
func reportMissingPackages(formatter *output.Formatter, missing []string, cfg dot.Config) {
	if len(missing) == 0 {
		return
	}

	formatter.Warning(fmt.Sprintf("%s in the manifest missing from the package directory",
		formatCount(len(missing), "package", "packages")))
	for _, name := range missing {
		formatter.Indent(1, name)
	}
	args := []string{"dot", "unmanage", "--dry-run", "--dir", cfg.PackageDir, "--target", cfg.TargetDir, "--"}
	formatter.Indent(1, "Review leftover links with "+shellquote.Join(slices.Concat(args, missing)...))
}

// reportRelinked prints the outcome of the remanage step. A dry run never
// claims work it did not do.
func reportRelinked(formatter *output.Formatter, count int, dryRun bool) {
	if dryRun {
		formatter.Info(fmt.Sprintf("Dry run: %s would be remanaged",
			formatCount(count, "package", "packages")))
		return
	}
	formatter.Success("remanaged", count, "package", "packages")
}

// reportHealth prints the healthy-package summary line.
func reportHealth(ctx context.Context, formatter *output.Formatter, client *dot.Client, missing []string, requireHealthy bool) error {
	status, err := client.Status(ctx)
	if err != nil {
		return err
	}

	healthy := 0
	for _, pkg := range status.Packages {
		if pkg.IsHealthy && !slices.Contains(missing, pkg.Name) {
			healthy++
			continue
		}
		if len(pkg.LinkIssues) == 0 {
			formatter.Warning(fmt.Sprintf("Check %s (%s)", pkg.Name, strings.Join(pkg.Links, ", ")))
		}
		for _, issue := range pkg.LinkIssues {
			formatter.Warning(fmt.Sprintf("%s: %s (%s)", pkg.Name, issue.Path, issue.Message))
		}
	}

	unhealthy := len(status.Packages) - healthy
	formatter.Info(fmt.Sprintf("Packages: %d/%d healthy, %d unhealthy", healthy, len(status.Packages), unhealthy))
	if unhealthy > 0 {
		cfg := client.Config()
		repair := shellquote.Join("dot", "doctor", "--detailed", "--dir", cfg.PackageDir, "--target", cfg.TargetDir)
		if requireHealthy {
			return fmt.Errorf("%s. Run %s", formatCount(unhealthy, "unhealthy package", "unhealthy packages"), repair)
		}
		formatter.Indent(1, "Run "+repair+" to inspect the affected links.")
	}
	return nil
}

// syncWorkingTree reports uncommitted local edits and, when push is set,
// commits and pushes them.
func syncWorkingTree(ctx context.Context, formatter *output.Formatter, repo *gitsync.Repo, installed []dot.PackageInfo, dryRun, push, staged bool) error {
	entries, err := repo.Status(ctx)
	if err != nil {
		return err
	}

	groups := gitsync.GroupByPackage(entries)
	if len(groups) > 0 && !staged {
		reportDirty(formatter, repo.Dir(), groups, installed, push)
	}
	if !push {
		return nil
	}
	ahead, behind, err := repo.Divergence(ctx)
	if err != nil {
		return err
	}
	if ahead > 0 || behind > 0 {
		formatter.Info(fmt.Sprintf("Local branch is %d ahead, %d behind upstream", ahead, behind))
	}
	if staged && dryRun {
		formatter.Info("Dry run: skipping commit and push")
		return nil
	}
	if len(groups) == 0 || staged {
		if ahead == 0 {
			formatter.Info("Nothing to commit. No pending commits to push.")
			return nil
		}
		return publish(ctx, formatter, repo, dryRun)
	}

	if dryRun {
		formatter.Info("Dry run: skipping commit and push")
		return nil
	}

	message := gitsync.CommitMessage(currentHostname(), groups)
	if err := repo.CommitAll(ctx, message); err != nil {
		return err
	}
	formatter.SuccessSimple(fmt.Sprintf("Committed %s: %s",
		formatCount(len(entries), "path", "paths"), message))

	return publish(ctx, formatter, repo, false)
}

func publish(ctx context.Context, formatter *output.Formatter, repo *gitsync.Repo, dryRun bool) error {
	if dryRun {
		formatter.Info("Dry run: would push pending commits")
		return nil
	}
	if err := repo.Push(ctx); err != nil {
		return fmt.Errorf("push failed. Pending commits remain local. Retry dot sync --push after resolving the error: %w", err)
	}
	ahead, behind, err := repo.Divergence(ctx)
	if err != nil {
		return err
	}
	if ahead != 0 || behind != 0 {
		return fmt.Errorf("after push the local branch is %d ahead, %d behind upstream", ahead, behind)
	}
	formatter.SuccessSimple("Pushed to remote")

	return nil
}

// reportDirty prints the uncommitted changes grouped by package.
func reportDirty(formatter *output.Formatter, dir string, groups []gitsync.PackageGroup, installed []dot.PackageInfo, push bool) {
	formatter.Warning(fmt.Sprintf("Uncommitted changes in %s", dir))
	if push {
		formatter.Indent(1, "--push includes all changes, even outside managed packages. Add --staged to commit only the index.")
	}
	for _, group := range groups {
		label := ""
		for _, entry := range group.Entries {
			heading := changeHeading(entry.Path, group, installed)
			if label != heading {
				formatter.Indent(1, heading)
				label = heading
			}
			path := entry.Path
			if entry.OrigPath != "" {
				path = entry.OrigPath + " -> " + path
			}
			formatter.Indent(2, fmt.Sprintf("%s %s", entry.Code(), path))
		}
	}
	if !push {
		formatter.Indent(1, "Run 'dot sync --push' to commit and push, or commit manually.")
	}
}

func changeHeading(path string, group gitsync.PackageGroup, installed []dot.PackageInfo) string {
	if group.Package == "" {
		return group.Label()
	}
	for _, pkg := range installed {
		if strings.HasPrefix(path, filepath.ToSlash(pkg.Name)+"/") {
			return "Managed package: " + pkg.Name
		}
	}
	return "Other files: " + group.Label()
}

// currentHostname returns this machine's hostname, or an empty string when it
// cannot be determined.
func currentHostname() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}
