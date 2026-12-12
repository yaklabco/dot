package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/internal/updater"
	"github.com/yaklabco/dot/pkg/dot"
)

// newUpgradeCommand creates the upgrade command.
func newUpgradeCommand(version string) *cobra.Command {
	var yes bool
	var checkOnly bool

	cmd := &cobra.Command{
		Use:   "upgrade",
		Args:  argsWithUsage(cobra.NoArgs),
		Short: "Upgrade dot to the latest version",
		Long: `Upgrade dot to the latest version using the configured package manager.

Check GitHub for a new release. Preview the exact command with --dry-run.
Automatic detection and Pacman show manual instructions only. To run a
package manager, configure the one that installed this copy of dot.

Configuration (in ~/.config/dot/config.yaml):
  update:
    package_manager: auto    # auto, brew, apt, yum, pacman, dnf, zypper, manual
    repository: yaklabco/dot
    include_prerelease: false`,
		Example: `  # Check for and install updates
  dot upgrade

  # Check for updates without installing
  dot upgrade --check-only

  # Skip confirmation prompt
  dot upgrade --yes`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUpgrade(cmd, version, yes, checkOnly)
		},
	}

	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip confirmation prompt")
	cmd.Flags().BoolVar(&checkOnly, "check-only", false, "Check for updates without installing")

	return cmd
}

// checkRelease is the network boundary for explicit upgrades.
var checkRelease = func(cfg *dot.ExtendedConfig, version string) (*dot.GitHubRelease, bool, error) {
	return updater.NewVersionCheckerWithConfig(cfg.Update.Repository, &cfg.Network).CheckForUpdate(version, cfg.Update.IncludePrerelease)
}

// runUpgrade resolves and displays a complete plan before handling confirmation.
func runUpgrade(cmd *cobra.Command, currentVersion string, yes, checkOnly bool) error {
	resolved, err := commandSettings(cmd)
	if err != nil {
		return err
	}
	cfg := resolved.cfg
	out := cmd.OutOrStdout()
	if mutationQuiet(cmd) && !checkOnly && !cfg.Operations.DryRun {
		out = io.Discard
	}
	release, available, err := checkRelease(cfg, currentVersion)
	if err != nil {
		return releaseFailure(err, GetCLIFlags().verbose > 0)
	}
	if !available {
		fmt.Fprintf(out, "You are already running the latest version (%s)\n", currentVersion)
		return nil
	}
	showRelease(out, currentVersion, release)
	if checkOnly {
		fmt.Fprintln(out, "Run dot upgrade to upgrade.")
		return nil
	}
	return upgradeWithManager(cmd, out, cfg, release.HTMLURL, yes)
}

func releaseFailure(err error, verbose bool) error {
	var networkErr *url.Error
	message := "The release service returned an unexpected response. Check update.repository and try again later"
	switch {
	case errors.Is(err, updater.ErrDevelopmentVersion):
		message = "Update checks require a release version. Rebuild this development build from source or install a published release"
	case errors.Is(err, updater.ErrNoRelease):
		message = "No matching release was found. Check update.repository and update.include_prerelease"
	case errors.As(err, &networkErr):
		message = "Could not reach the release service. Check your connection or proxy and try again"
	}
	if verbose {
		return fmt.Errorf("%s: %w", message, err)
	}
	return errors.New(message)
}

func showRelease(out io.Writer, currentVersion string, release *dot.GitHubRelease) {
	fmt.Fprintf(out, "A new version is available!\nCurrent version: %s\nLatest version: %s\nRelease URL: %s\n", currentVersion, release.TagName, release.HTMLURL)
	if release.Body != "" {
		fmt.Fprintln(out, "Release Notes:")
		for i, line := range strings.Split(release.Body, "\n") {
			if i == 10 {
				fmt.Fprintln(out, "  ...")
				break
			}
			fmt.Fprintf(out, "  %s\n", line)
		}
	}
}

func upgradeWithManager(cmd *cobra.Command, out io.Writer, cfg *dot.ExtendedConfig, releaseURL string, yes bool) error {
	mgr, err := dot.ResolvePackageManager(cfg.Update.PackageManager)
	if err != nil {
		return fmt.Errorf("%w. Install manually from %s", err, releaseURL)
	}
	if err := mgr.Validate(); err != nil {
		return fmt.Errorf("package manager validation failed: %w", err)
	}
	if mgr.Name() == "manual" {
		fmt.Fprintf(cmd.OutOrStdout(), "Download and install dot manually from %s\n", releaseURL)
		return nil
	}
	argv := mgr.UpgradeCommand()
	var scope string
	switch mgr.Name() {
	case "pacman":
		scope = "This command refreshes package databases and performs a full system upgrade as root."
	case "brew":
		scope = "Homebrew may also update dependencies."
	default:
		scope = "This command runs as root and may also update dependencies."
	}
	plan := fmt.Sprintf("Package manager: %s\nUpgrade command: %s\n%s\n", mgr.Name(), strings.Join(argv, " "), scope)
	// An available executable does not establish ownership of the dot binary.
	// A full system upgrade likewise requires an independent manual decision.
	if cfg.Update.PackageManager == "auto" || mgr.Name() == "pacman" {
		fmt.Fprint(cmd.OutOrStdout(), plan)
		fmt.Fprintf(cmd.OutOrStdout(), "Verify that %s installed this copy of dot before running the command manually. Download the release at %s\n", mgr.Name(), releaseURL)
		return nil
	}
	if cfg.Operations.DryRun {
		fmt.Fprint(out, plan, "Dry run. No package manager was run.\n")
		return nil
	}
	if yes {
		fmt.Fprint(out, plan)
	} else if GetCLIFlags().batch {
		return fmt.Errorf("upgrade requires --yes in batch mode. Use --dry-run to inspect the command")
	} else if !confirmUpgrade(cmd, plan) {
		fmt.Fprintln(out, "Upgrade cancelled.")
		return nil
	}
	return executeUpgrade(cmd, out, argv, mgr.Name(), releaseURL)
}

func confirmUpgrade(cmd *cobra.Command, plan string) bool {
	fmt.Fprint(cmd.ErrOrStderr(), plan, "Verify this manager installed dot. Continue? [y/N] ")
	input, cleanup := terminal.InterruptibleInput(cmd.Context(), cmd.InOrStdin())
	defer cleanup()
	var reply string
	_, err := fmt.Fscanln(input, &reply)
	return err == nil && (strings.EqualFold(reply, "y") || strings.EqualFold(reply, "yes"))
}

func executeUpgrade(cmd *cobra.Command, out io.Writer, argv []string, manager, releaseURL string) error {
	// #nosec G204 -- only fixed command arrays from validated package managers.
	upgrade := exec.CommandContext(cmd.Context(), argv[0], argv[1:]...)
	upgrade.Stdout, upgrade.Stderr = out, cmd.ErrOrStderr()
	if !GetCLIFlags().batch {
		upgrade.Stdin = cmd.InOrStdin()
	}
	if err := upgrade.Run(); err != nil {
		return fmt.Errorf("%s upgrade failed: %w. Check the package manager output or install from %s", manager, err, releaseURL)
	}
	fmt.Fprintln(out, "Upgrade completed. Run dot --version to verify.")
	return nil
}
