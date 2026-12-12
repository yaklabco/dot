package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/yaklabco/dot/internal/adapters"
	"github.com/yaklabco/dot/internal/cli/shellquote"
	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/internal/config"
	"github.com/yaklabco/dot/pkg/dot"
)

// newCloneCommand creates the clone command.
func newCloneCommand() *cobra.Command {
	var (
		cloneProfile     string
		cloneInteractive bool
		cloneForce       bool
		cloneBranch      string
	)

	cmd := &cobra.Command{
		Use:   "clone <repository-url>",
		Short: "Clone dotfiles repository and install packages",
		Long: `Clone a dotfiles repository and install packages.

Like git clone, the repository is cloned into a subdirectory named after the
repository. Use --dir to specify a different target directory.

WORKFLOW:
  1. Clone repository to target directory
  2. Load optional .dotbootstrap.yaml configuration
  3. Select packages (via profile, interactive, or all)
  4. Filter by current platform
  5. Install selected packages
  6. Track repository in manifest

REPOSITORY CONFIGURATION:
  If repository contains .config/dot/config.yaml, it will be
  automatically used for all subsequent dot commands.

AUTHENTICATION:
  Automatic resolution order:
  1. GITHUB_TOKEN environment variable
  2. GIT_TOKEN environment variable
  3. SSH keys (~/.ssh/)
  4. GitHub CLI (gh) authenticated session
  5. No authentication (public repos)

BOOTSTRAP CONFIGURATION:
  Optional .dotbootstrap.yaml defines installation profiles,
  platform requirements, and package metadata. Profiles may inherit
  from a parent profile with extends.

MACHINE PROFILES:
  If .dotbootstrap.yaml has a machines section, the profile for this
  host is resolved from its hostname when --profile is not given. The
  entries are an ordered list and the first matching host pattern wins.
  An explicit --profile always overrides the mapping; --interactive
  skips it. With no match, selection falls back to defaults.profile or
  an interactive prompt.

Examples:
  # Clone and install all packages (creates ./dotfiles directory)
  dot clone https://github.com/user/dotfiles

  # Clone creates ./my-dotfiles directory
  dot clone https://github.com/user/my-dotfiles

  # Clone specific branch
  dot clone https://github.com/user/dotfiles --branch develop

  # Use named profile from bootstrap config
  dot clone https://github.com/user/dotfiles --profile minimal

  # Force interactive selection
  dot clone https://github.com/user/dotfiles --interactive

  # Clone to specific directory (overrides default)
  dot clone --dir ~/packages https://github.com/user/dotfiles

  # Inspect before installing. Resume reuses the checkout with local edits.
  dot clone --checkout-only https://github.com/user/dotfiles
  dot clone --resume --dry-run https://github.com/user/dotfiles
  dot clone --resume --save https://github.com/user/dotfiles

  # Clone via SSH
  dot clone git@github.com:user/dotfiles.git`,
		Args: argsWithUsage(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runClone(cmd, args, cloneProfile, cloneInteractive, cloneForce, cloneBranch)
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}

	cmd.Flags().StringVar(&cloneProfile, "profile", "", "installation profile from bootstrap config")
	cmd.Flags().BoolVar(&cloneInteractive, "interactive", false, "interactively select packages")
	cmd.Flags().BoolVar(&cloneForce, "force", false, "resume only a matching checkout (prefer --resume)")
	cmd.Flags().Bool("resume", false, "install from a matching local checkout without fetching")
	cmd.Flags().Bool("checkout-only", false, "clone without installing packages")
	cmd.Flags().Bool("save", false, "save the destination to user settings after success")
	cmd.Flags().Bool("allow-overwrite", false, "honor overwrite conflict policies that replace local files")
	cmd.Flags().StringVar(&cloneBranch, "branch", "", "branch to clone (defaults to repository default)")

	// Add bootstrap subcommand
	cmd.AddCommand(newCloneBootstrapCommand())

	return cmd
}

// runClone handles the clone command execution.
func runClone(cmd *cobra.Command, args []string, profile string, interactive bool, force bool, branch string) error {
	repoURL := args[0]
	cfg, err := cloneConfig(cmd, repoURL)
	if err != nil {
		return formatError(err)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	cfg.Stdout = cmd.OutOrStdout()
	input, closeInput := terminal.InterruptibleInput(ctx, cmd.InOrStdin())
	defer closeInput()
	cfg.Stdin = input
	client, err := dot.NewClient(cfg)
	if err != nil {
		return formatError(err)
	}
	opts := cloneOptions(cmd, cfg, profile, interactive, force, branch)
	result, err := client.CloneWithResult(ctx, repoURL, opts)
	retry := cloneRetryCommand(cfg, repoURL, branch)
	if err != nil {
		var populated dot.ErrPackageDirNotEmpty
		if errors.As(err, &populated) && adapters.CheckCheckout(cfg.PackageDir, repoURL, branch) == nil {
			return fmt.Errorf("%w. Matching checkout found. Resume with %s", err, retry)
		}
		if result.Checkout {
			return fmt.Errorf("%w\nCheckout retained in %s. Review selection before resuming with %s", formatCloneError(err), cfg.PackageDir, retry)
		}
		return formatCloneError(err)
	}
	if cfg.DryRun {
		return nil
	}
	if !cfg.Quiet && !cfg.Batch {
		reportClone(cmd, cfg, result, retry)
	}
	return saveCloneDirectory(cmd, cfg, result)
}

func cloneConfig(cmd *cobra.Command, repoURL string) (dot.Config, error) {
	flags := *GetCLIFlags()
	if !changed(cmd, "dir") {
		name := extractRepoName(repoURL)
		if name == "" || name == "." || name == ".." {
			return dot.Config{}, errors.New("cannot derive a checkout directory, specify --dir")
		}
		dest, err := filepath.Abs(name)
		if err != nil {
			return dot.Config{}, err
		}
		flags.packageDir = dest
	}
	return buildConfigWithFlags(&flags, cmd)
}
func cloneOptions(cmd *cobra.Command, cfg dot.Config, profile string, interactive, force bool, branch string) dot.CloneOptions {
	resume, _ := cmd.Flags().GetBool("resume")
	checkoutOnly, _ := cmd.Flags().GetBool("checkout-only")

	allowOverwrite, _ := cmd.Flags().GetBool("allow-overwrite")
	if force {
		if files, err := os.ReadDir(cfg.PackageDir); err == nil && len(files) > 0 {
			resume = true
		}
	}
	return dot.CloneOptions{Profile: profile, Interactive: interactive, Branch: branch, Resume: resume, CheckoutOnly: checkoutOnly, AllowOverwrite: allowOverwrite}
}
func reportClone(cmd *cobra.Command, cfg dot.Config, result dot.CloneResult, retry string) {
	if result.Installed == 0 {
		cmd.Printf("Checkout retained in %s. Installed 0 packages. Resume with %s\n", cfg.PackageDir, retry)
	} else {
		cmd.Printf("Installed %s from %s", formatCount(result.Installed, "package", "packages"), cfg.PackageDir)
		if result.Profile != "" {
			cmd.Printf(" (profile %q)", result.Profile)
		}
		cmd.Println()
		cmd.Printf("Next: %s\n", shellquote.Join("dot", "--dir", cfg.PackageDir, "--target", cfg.TargetDir, "list"))
	}
}
func saveCloneDirectory(cmd *cobra.Command, cfg dot.Config, result dot.CloneResult) error {
	save, _ := cmd.Flags().GetBool("save")
	if !cmd.Flags().Changed("save") && !cfg.Batch && !cfg.Quiet && result.Installed > 0 && terminal.IsInteractive() {
		cmd.Printf("Save %s as your default package directory? [y/N] ", cfg.PackageDir)
		response, err := bufio.NewReader(cfg.Stdin).ReadString('\n')
		if err == nil {
			answer := strings.TrimSpace(response)
			save = strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")
		}
	}
	if save {
		if err := config.NewWriter(getConfigFilePath()).Update("directories.package", cfg.PackageDir); err != nil {
			return fmt.Errorf("checkout complete, could not save default directory: %w", err)
		}
		if !cfg.Quiet && !cfg.Batch {
			cmd.Printf("Saved package directory in %s\n", getConfigFilePath())
		}
	}
	return nil
}

func cloneRetryCommand(cfg dot.Config, repoURL, branch string) string {
	if u, err := url.Parse(repoURL); err == nil && u.Scheme != "" && (u.User != nil || u.RawQuery != "") {
		repoURL = "<original-repository-url>"
	}
	args := []string{"dot", "clone", "--dir", cfg.PackageDir, "--target", cfg.TargetDir, "--resume", "--dry-run"}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	return shellquote.Join(append(args, repoURL)...)
}

// formatCloneError formats clone-specific errors with helpful messages.
func formatCloneError(err error) error {
	var packageDirNotEmpty dot.ErrPackageDirNotEmpty
	if errors.As(err, &packageDirNotEmpty) {
		return fmt.Errorf("%w\n\nChoose an empty --dir. --force cannot replace unrelated files", packageDirNotEmpty)
	}

	var bootstrapNotFound dot.ErrBootstrapNotFound
	if errors.As(err, &bootstrapNotFound) {
		return fmt.Errorf("%w\n\nThe repository may not have been properly cloned", bootstrapNotFound)
	}

	var invalidBootstrap dot.ErrInvalidBootstrap
	if errors.As(err, &invalidBootstrap) {
		return fmt.Errorf("%w\n\nCheck the .dotbootstrap.yaml syntax and validation rules", invalidBootstrap)
	}

	var authFailed dot.ErrAuthFailed
	if errors.As(err, &authFailed) {
		return fmt.Errorf("%w\n\nTry:\n  - Setting GITHUB_TOKEN environment variable\n  - Setting GIT_TOKEN environment variable\n  - Configuring SSH keys in ~/.ssh/", authFailed)
	}

	var cloneFailed dot.ErrCloneFailed
	if errors.As(err, &cloneFailed) {
		return fmt.Errorf("%w\n\nEnsure:\n  - URL is correct\n  - Repository is accessible\n  - Network connection is available\n  - Authentication is configured (for private repos)", cloneFailed)
	}

	var profileNotFound dot.ErrProfileNotFound
	if errors.As(err, &profileNotFound) {
		return fmt.Errorf("%w\n\nCheck profiles in .dotbootstrap.yaml. Without a bootstrap file, omit --profile to select all discovered packages in --batch", profileNotFound)
	}

	// Cloned repositories can carry packages that overlap; those collisions
	// come with their own remediation guidance.
	return withRemediation(err)
}

// extractRepoName extracts the repository name from a URL.
// It handles various URL formats:
//   - HTTPS: https://github.com/user/my-dotfiles.git -> my-dotfiles
//   - SSH: git@github.com:user/my-dotfiles.git -> my-dotfiles
//   - Simple paths: my-dotfiles -> my-dotfiles
//
// Returns "dotfiles" as a fallback if extraction fails.
func extractRepoName(repoURL string) string {
	if repoURL == "" {
		return "dotfiles"
	}

	// Remove query parameters if present (e.g., ?ref=main)
	if idx := strings.Index(repoURL, "?"); idx != -1 {
		repoURL = repoURL[:idx]
	}

	// Handle SSH URLs: git@github.com:user/repo -> user/repo
	if strings.Contains(repoURL, ":") && strings.Contains(repoURL, "@") {
		parts := strings.Split(repoURL, ":")
		if len(parts) >= 2 {
			repoURL = parts[len(parts)-1]
		}
	}

	// Extract last path component
	parts := strings.Split(repoURL, "/")
	if len(parts) > 0 {
		name := parts[len(parts)-1]
		if name != "" {
			// Remove .git suffix if present
			name = strings.TrimSuffix(name, ".git")
			return name
		}
	}

	return "dotfiles" // fallback
}
