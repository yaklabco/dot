package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/yaklabco/dot/internal/bootstrap"
	"github.com/yaklabco/dot/internal/cli/pretty"
	"github.com/yaklabco/dot/internal/cli/render"
	"github.com/yaklabco/dot/internal/cli/terminal"

	"github.com/yaklabco/dot/pkg/dot"
)

// DoctorExitCode returns the exit code for a given health status.
func DoctorExitCode(status dot.HealthStatus) int {
	switch status {
	case dot.HealthOK:
		return 0
	case dot.HealthWarnings:
		return 1
	case dot.HealthErrors:
		return 2
	default:
		return 0
	}
}

// doctorFlags holds parsed flags.
type doctorFlags struct {
	format, color, scanMode, mode string
	maxDepth                      int
	triage, autoIgnore, detailed  bool
}

// parseDoctorFlags extracts flags from command.
func parseDoctorFlags(cmd *cobra.Command) doctorFlags {
	format, _ := cmd.Flags().GetString("format")
	color, _ := cmd.Flags().GetString("color")
	scanMode, _ := cmd.Flags().GetString("scan-mode")
	maxDepth, _ := cmd.Flags().GetInt("max-depth")
	triage, _ := cmd.Flags().GetBool("triage")
	autoIgnore, _ := cmd.Flags().GetBool("auto-ignore")
	mode, _ := cmd.Flags().GetString("mode")
	detailed, _ := cmd.Flags().GetBool("detailed")
	return doctorFlags{format, color, scanMode, mode, maxDepth, triage, autoIgnore, detailed}
}

// buildScanConfig creates scan configuration from flags.
func buildScanConfig(scanMode string, maxDepth int) (dot.ScanConfig, error) {
	if maxDepth < 0 {
		return dot.ScanConfig{}, fmt.Errorf("--max-depth must be zero or positive, got %d", maxDepth)
	}
	switch scanMode {
	case "off":
		return dot.ScanConfig{
			Mode:         dot.ScanOff,
			MaxDepth:     10,
			ScopeToDirs:  nil,
			SkipPatterns: []string{".git", "node_modules", ".cache", ".npm", ".cargo", ".rustup"},
		}, nil
	case "scoped", "":
		return dot.ScopedScanConfig(), nil
	case "deep":
		return dot.DeepScanConfig(maxDepth), nil
	default:
		return dot.ScanConfig{}, fmt.Errorf("invalid --scan-mode: %s (must be off, scoped, or deep)", scanMode)
	}
}

// parseDoctorMode converts mode string to DiagnosticMode.
func parseDoctorMode(mode string) (dot.DiagnosticMode, error) {
	switch mode {
	case "fast", "":
		return dot.DiagnosticFast, nil
	case "deep":
		return dot.DiagnosticDeep, nil
	default:
		return dot.DiagnosticFast, fmt.Errorf("invalid --mode: %s (must be fast or deep)", mode)
	}
}

// renderDoctorOutput renders the report.
func renderDoctorOutput(cmd *cobra.Command, report dot.DiagnosticReport, flags doctorFlags, cfg dot.Config, scan dot.ScanConfig) error {
	switch flags.format {
	case "json":
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	case "yaml":
		return yaml.NewEncoder(cmd.OutOrStdout()).Encode(report)
	}
	if cfg.Quiet && report.OverallHealth == dot.HealthOK {
		return nil
	}
	var buf bytes.Buffer
	colorize := shouldColorize(flags.color)
	if flags.detailed {
		renderVerboseDiagnostics(&buf, report, colorize)
	} else {
		renderSuccinctDiagnostics(&buf, report, colorize, "")
	}
	printDoctorScope(&buf, flags, scan, cfg, report)
	if cfg.Batch || cfg.Quiet {
		_, err := io.Copy(cmd.OutOrStdout(), &buf)
		return err
	}
	width := 0
	if cfg.Settings != nil {
		width = cfg.Settings.Output.Width
	}
	return pretty.NewPager(pretty.PagerConfig{Output: cmd.OutOrStdout(), Width: width}).PageLines(strings.Split(buf.String(), "\n"))
}

func printDoctorScope(w io.Writer, flags doctorFlags, scan dot.ScanConfig, cfg dot.Config, report dot.DiagnosticReport) {
	checkedLinks := cfg.Settings == nil || cfg.Settings.Doctor.CheckBrokenLinks
	noTrackedLinks := checkedLinks && report.Statistics.ManagedLinks == 0
	printDoctorCoverage(w, flags, scan, cfg, noTrackedLinks)
	if checkedLinks && report.Statistics.TotalLinks == 0 && len(report.Issues) == 0 && !cfg.Quiet && !cfg.Batch {
		printEmptyQuery(w, cfg)
	}
}

func printDoctorCoverage(w io.Writer, flags doctorFlags, scan dot.ScanConfig, cfg dot.Config, noTrackedLinks bool) {
	if cfg.Settings != nil {
		if !cfg.Settings.Doctor.CheckManifest {
			fmt.Fprintln(w, "Skipped manifest consistency checks.")
		}
		if !cfg.Settings.Doctor.CheckBrokenLinks {
			fmt.Fprintln(w, "Skipped managed link checks.")
		}
	}
	if flags.detailed {
		fmt.Fprintf(w, "Checks: %s", flags.mode)
		if flags.mode == "fast" {
			fmt.Fprint(w, " (platform compatibility skipped)")
		}
		fmt.Fprintln(w)
	}
	if flags.detailed || scan.Mode != dot.ScanDeep {
		fmt.Fprintf(w, "Orphan scan: %s (%s)\n", scan.Mode, orphanCoverage(scan, noTrackedLinks))
	}
	if flags.detailed && scan.Mode != dot.ScanDeep {
		fmt.Fprintln(w, "--max-depth applies only to deep orphan scans.")
	}
	if flags.detailed && scan.Mode != dot.ScanOff && !(scan.Mode == dot.ScanScoped && noTrackedLinks) {
		fmt.Fprintf(w, "Skipped directories: %s\n", strings.Join(scan.SkipPatterns, ", "))
	}
}

func orphanCoverage(scan dot.ScanConfig, noTrackedLinks bool) string {
	switch scan.Mode {
	case dot.ScanScoped:
		if noTrackedLinks {
			return "skipped, no tracked links. Use --scan-mode deep to search the target"
		}
		return fmt.Sprintf("target root and parents of tracked links, depth %d", scan.MaxDepth)
	case dot.ScanDeep:
		return fmt.Sprintf("target tree, depth %d", scan.MaxDepth)
	default:
		return "unmanaged links skipped"
	}
}

// storeDoctorStatus stores the health status in the context for exit code determination.
// The result is stored in the DoctorResultHolder from the context.
func storeDoctorStatus(cmd *cobra.Command, report dot.DiagnosticReport) {
	if holder := DoctorResultHolderFromContext(cmd.Context()); holder != nil {
		holder.Executed = true
		holder.Status = report.OverallHealth
	}
}

// newDoctorCommand creates the doctor command with configuration from global flags.
func newDoctorCommand() *cobra.Command {
	cmd := NewDoctorCommand(&dot.Config{})
	cmd.AddCommand(newDoctorIgnoreCommand(), newDoctorUnignoreCommand(), newDoctorIgnoresCommand())

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := buildConfigWithCmd(cmd)
		if err != nil {
			return err
		}

		flags := parseDoctorFlags(cmd)
		output, err := resolveQueryOutput(cmd, cfg)
		if err != nil {
			return err
		}
		flags.format, flags.color = output.format, output.color
		if cfg.Settings != nil && !cfg.Settings.Doctor.CheckOrphaned && !changed(cmd, "scan-mode") {
			flags.scanMode = "off"
		}
		if flags.triage {
			input, closeInput := terminal.InterruptibleInput(cmd.Context(), cmd.InOrStdin())
			defer closeInput()
			cfg.Stdin, cfg.Stdout = input, cmd.OutOrStdout()
		}
		client, err := dot.NewClient(cfg)
		if err != nil {
			return formatError(err)
		}

		scanCfg, err := buildScanConfig(flags.scanMode, flags.maxDepth)
		if err != nil {
			return err
		}

		doctorMode, err := parseDoctorMode(flags.mode)
		if err != nil {
			return err
		}
		if err := flags.validateTriage(cfg, scanCfg); err != nil {
			return err
		}
		if flags.triage {
			return runTriage(cmd, client, scanCfg, flags.autoIgnore, doctorMode)
		}

		report, err := client.DoctorWithMode(cmd.Context(), doctorMode, scanCfg)
		if err != nil {
			return formatError(err)
		}

		if err := renderDoctorOutput(cmd, report, flags, cfg, scanCfg); err != nil {
			return err
		}

		// Advisory only: never affects the exit code or the report.
		if !cfg.Quiet {
			printMachineProfileDrift(cmd, cfg, client)
		}

		// Store health status for exit code determination (no error for warnings/errors)
		storeDoctorStatus(cmd, report)
		return nil
	}

	return cmd
}

func (f doctorFlags) validateTriage(cfg dot.Config, scan dot.ScanConfig) error {
	if !f.triage {
		if f.autoIgnore {
			return fmt.Errorf("--auto-ignore requires --triage")
		}
		return nil
	}
	if f.format != "text" {
		return fmt.Errorf("--triage requires --format text")
	}
	if scan.Mode == dot.ScanOff {
		return fmt.Errorf("--triage requires --scan-mode scoped or deep")
	}
	if cfg.Batch && !(cfg.DryRun && f.autoIgnore) {
		return fmt.Errorf("--batch cannot prompt for triage. Use --dry-run --triage --auto-ignore to preview category rules")
	}
	return nil
}

// printMachineProfileDrift writes the advisory drift note, if any, to stderr.
//
// Failures to read the hostname leave the note unwritten: the check is a
// courtesy, not a diagnostic.
func printMachineProfileDrift(cmd *cobra.Command, cfg dot.Config, client *dot.Client) {
	hostname, err := os.Hostname()
	if err != nil {
		return
	}

	if message := machineProfileDrift(cmd.Context(), cfg, client, hostname); message != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), message)
	}
}

// machineProfileDrift reports when the bootstrap machines section maps this
// host to a profile other than the one recorded at clone time.
//
// The check is advisory: it returns a message to print alongside the report,
// never an error, and never changes the health status or exit code. It stays
// silent when there is no bootstrap config, no machines section, no matching
// entry, or no profile recorded in the manifest.
func machineProfileDrift(ctx context.Context, cfg dot.Config, client *dot.Client, hostname string) string {
	bootstrapPath := filepath.Join(cfg.PackageDir, ".dotbootstrap.yaml")
	if cfg.FS == nil || !cfg.FS.Exists(ctx, bootstrapPath) {
		return ""
	}

	bootstrapCfg, err := bootstrap.Load(ctx, cfg.FS, bootstrapPath)
	if err != nil || len(bootstrapCfg.Machines) == 0 {
		return ""
	}

	rule, matched := bootstrap.ResolveMachineProfile(bootstrapCfg.Machines, hostname)
	if !matched {
		return ""
	}

	recorded := recordedProfile(ctx, client)
	if recorded == "" || recorded == rule.Profile {
		return ""
	}

	return fmt.Sprintf(
		"Note: machines entry %q maps host %s to profile %q, but this installation was cloned with profile %q.",
		rule.Host, hostname, rule.Profile, recorded,
	)
}

// recordedProfile returns the profile recorded in the manifest repository
// section, or an empty string when none is recorded.
func recordedProfile(ctx context.Context, client *dot.Client) string {
	if client == nil {
		return ""
	}

	info, exists, err := client.RepositoryInfo(ctx)
	if err != nil || !exists {
		return ""
	}

	return info.Profile
}

// renderVerboseDiagnostics outputs detailed diagnostics with all issue information.
func renderVerboseDiagnostics(w io.Writer, report dot.DiagnosticReport, colorize bool) {
	c := render.NewColorizer(colorize)

	// Health status header
	healthIcon, healthText, healthColor := getHealthDisplay(report.OverallHealth, c)
	fmt.Fprintf(w, "%s %s\n", healthIcon, healthColor(healthText))
	fmt.Fprintf(w, "%s\n\n", strings.Repeat("=", 60))

	// Detailed statistics
	if report.Statistics.TotalLinks > 0 {
		fmt.Fprintf(w, "Statistics:\n")
		fmt.Fprintf(w, "  Total links: %d\n", report.Statistics.TotalLinks)
		fmt.Fprintf(w, "  Managed links: %d\n", report.Statistics.ManagedLinks)
		fmt.Fprintf(w, "  Broken links: %d\n", report.Statistics.BrokenLinks)
		fmt.Fprintf(w, "  Orphaned links: %d\n", report.Statistics.OrphanedLinks)
		fmt.Fprintf(w, "\n")
	}

	if report.Statistics.IgnoredLinks > 0 {
		fmt.Fprintf(w, "  Ignored links: %d\n", report.Statistics.IgnoredLinks)
	}

	// Issues grouped by severity
	errors := filterIssuesBySeverity(report.Issues, dot.SeverityError)
	warnings := filterIssuesBySeverity(report.Issues, dot.SeverityWarning)
	infos := filterIssuesBySeverity(report.Issues, dot.SeverityInfo)

	if len(errors) > 0 {
		fmt.Fprintf(w, "%s Errors (%d):\n", c.Error("✗"), len(errors))
		renderDetailedIssueList(w, errors, c)
		fmt.Fprintf(w, "\n")
	}

	if len(warnings) > 0 {
		fmt.Fprintf(w, "%s Warnings (%d):\n", c.Warning("⚠"), len(warnings))
		renderDetailedIssueList(w, warnings, c)
		fmt.Fprintf(w, "\n")
	}

	if len(infos) > 0 {
		fmt.Fprintf(w, "%s Info (%d):\n", c.Info("ℹ"), len(infos))
		renderDetailedIssueList(w, infos, c)
		fmt.Fprintf(w, "\n")
	}

	// Clean summary if no issues
	if len(report.Issues) == 0 {
		fmt.Fprintf(w, "%s\n", c.Success("No issues found"))
	}

	fmt.Fprintf(w, "%s\n", strings.Repeat("-", 60))
	fmt.Fprintf(w, "Summary: %d total issues\n", len(report.Issues))
}

// renderDetailedIssueList renders issues with full details including suggestions.
func renderDetailedIssueList(w io.Writer, issues []dot.Issue, c *render.Colorizer) {
	for _, issue := range issues {
		severityIcon := getSeverityIcon(issue.Severity, c)
		fmt.Fprintf(w, "\n  %s [%s] %s\n", severityIcon, issue.Type, issue.Message)
		if issue.Path != "" {
			fmt.Fprintf(w, "     Path: %s\n", c.Dim(issue.Path))
		}
		if issue.Suggestion != "" {
			fmt.Fprintf(w, "     Suggestion: %s\n", c.Info(issue.Suggestion))
		}
	}
}

// getSeverityIcon returns the icon for an issue severity.
func getSeverityIcon(severity dot.IssueSeverity, c *render.Colorizer) string {
	switch severity {
	case dot.SeverityError:
		return c.Error("✗")
	case dot.SeverityWarning:
		return c.Warning("!")
	case dot.SeverityInfo:
		return c.Info("ℹ")
	default:
		return "?"
	}
}

// renderSuccinctDiagnostics outputs diagnostics in a succinct, colorized format.
func renderSuccinctDiagnostics(w io.Writer, report dot.DiagnosticReport, colorize bool, tableStyle string) {
	c := render.NewColorizer(colorize)

	// Health status header
	healthIcon, healthText, healthColor := getHealthDisplay(report.OverallHealth, c)
	fmt.Fprintf(w, "%s %s\n",
		healthIcon,
		healthColor(healthText),
	)

	if report.Statistics.IgnoredLinks > 0 {
		fmt.Fprintf(w, "  Ignored links: %d\n", report.Statistics.IgnoredLinks)
	}

	// Statistics summary if available
	if report.Statistics.TotalLinks > 0 {
		fmt.Fprintf(w, "  %s %s\n",
			c.Dim("•"),
			c.Dim(fmt.Sprintf("%d total links (%d managed, %d broken, %d orphaned)",
				report.Statistics.TotalLinks,
				report.Statistics.ManagedLinks,
				report.Statistics.BrokenLinks,
				report.Statistics.OrphanedLinks)),
		)
	}

	// Issues grouped by severity
	errors := filterIssuesBySeverity(report.Issues, dot.SeverityError)
	warnings := filterIssuesBySeverity(report.Issues, dot.SeverityWarning)
	infos := filterIssuesBySeverity(report.Issues, dot.SeverityInfo)

	if len(errors) > 0 {
		fmt.Fprintf(w, "\n%s %s\n", c.Error("✗"), c.Error(fmt.Sprintf("%d errors:", len(errors))))
		renderIssueList(w, errors, c)
	}

	if len(warnings) > 0 {
		fmt.Fprintf(w, "\n%s %s\n", c.Warning("⚠"), c.Warning(fmt.Sprintf("%d warnings:", len(warnings))))
		renderIssueList(w, warnings, c)
	}

	if len(infos) > 0 {
		fmt.Fprintf(w, "\n%s %s\n", c.Info("ℹ"), c.Info(fmt.Sprintf("%d info:", len(infos))))
		renderIssueList(w, infos, c)
	}

	// Clean summary if no issues
	if len(report.Issues) == 0 {
		fmt.Fprintf(w, "  %s\n", c.Success("No issues found"))
	}
}

// getHealthDisplay returns icon, text, and color for health status
func getHealthDisplay(health dot.HealthStatus, c *render.Colorizer) (string, string, func(string) string) {
	switch health {
	case dot.HealthOK:
		return c.Success("✓"), "Healthy", c.Success
	case dot.HealthWarnings:
		return c.Warning("⚠"), "Warnings detected", c.Warning
	case dot.HealthErrors:
		return c.Error("✗"), "Errors detected", c.Error
	default:
		return c.Dim("?"), "Unknown status", c.Dim
	}
}

// filterIssuesBySeverity returns issues matching the given severity
func filterIssuesBySeverity(issues []dot.Issue, severity dot.IssueSeverity) []dot.Issue {
	var filtered []dot.Issue
	for _, issue := range issues {
		if issue.Severity == severity {
			filtered = append(filtered, issue)
		}
	}
	return filtered
}

// renderIssueList renders a list of issues succinctly
func renderIssueList(w io.Writer, issues []dot.Issue, c *render.Colorizer) {
	for _, issue := range issues {
		fmt.Fprintf(w, "  %s %s",
			c.Dim("•"),
			c.Bold(issue.Path),
		)
		if issue.Message != "" {
			fmt.Fprintf(w, " %s %s",
				c.Dim("·"),
				c.Dim(issue.Message),
			)
		}
		if issue.Suggestion != "" {
			fmt.Fprintf(w, "\n    %s %s",
				c.Dim("└─"),
				c.Accent("Fix: "+issue.Suggestion),
			)
		}
		fmt.Fprintln(w)
	}
}

// runTriage preserves doctor exit codes for outstanding findings.
func runTriage(cmd *cobra.Command, client *dot.Client, scanCfg dot.ScanConfig, autoIgnore bool, mode dot.DiagnosticMode) error {
	result, err := client.Triage(cmd.Context(), scanCfg, dot.TriageOptions{
		AutoIgnoreHighConfidence: autoIgnore,
		DryRun:                   client.Config().DryRun,
		Mode:                     mode,
	})
	if err != nil {
		return formatError(err)
	}
	renderTriageResults(cmd.OutOrStdout(), result)
	storeDoctorStatus(cmd, dot.DiagnosticReport{OverallHealth: result.Health})
	return nil
}

func renderTriageResults(w io.Writer, result dot.TriageResult) {
	switch {
	case result.Found == 0:
		fmt.Fprintln(w, "No orphaned links found to triage")
		return
	case result.Cancelled:
		fmt.Fprintf(w, "\nTriage cancelled. Discarded %d pending changes.\n", result.Pending)
	case result.Preview:
		fmt.Fprintf(w, "\n[DRY RUN] %d proposed changes. No changes made.\n", result.Pending)
	case result.Committed:
		fmt.Fprintf(w, "\nChanges saved. %d adopted, %d ignored, %d patterns added.\n", len(result.Adopted), result.Suppressed, len(result.Patterns))
	default:
		fmt.Fprintln(w, "\nNo changes made.")
	}
	fmt.Fprintf(w, "%d skipped, %d outstanding orphaned links.\n", len(result.Skipped), result.Remaining)
}

// NewDoctorCommand creates the doctor command.
func NewDoctorCommand(cfg *dot.Config) *cobra.Command {
	var format string
	var color string

	cmd := &cobra.Command{
		Use:   "doctor",
		Args:  cobra.NoArgs,
		Short: "Perform health checks on the installation",
		Long: `Run comprehensive health checks on the dot installation.

Checks for:
  - Broken symlinks in managed packages (links pointing to non-existent targets)
  - Orphaned symlinks not in manifest (unmanaged links in target directory)
  - Broken unmanaged symlinks (orphaned links with non-existent targets)
  - Missing, inaccessible or redirected managed links
  - Manifest inconsistencies

Orphan Detection:
  With tracked links, the default scoped scan checks the target root and
  the directories leading to managed links, up to three levels deep.
  With no tracked links, use --scan-mode=deep to search for unmanaged links.

  Use --scan-mode=off to disable orphan detection for faster checks.
  Use --scan-mode=deep for thorough scanning of entire target directory.

Triage Mode:
  Use --triage to interactively process orphaned symlinks. Triage mode groups
  orphaned links by category and allows you to ignore, adopt, or handle them
  individually. This is useful for cleaning up after uninstalling packages or
  managing symlinks created by other tools. Triage requires text output.
  Lost input cancels all pending changes. --auto-ignore proposes category
  rules and still requires approval to save. Use --dry-run to preview them.
  After cancellation, preview or a skip, remaining issues set the exit code.

Machine Profiles:
  If the repository has a .dotbootstrap.yaml with a machines section and
  it maps this host to a profile other than the one recorded at clone
  time, doctor prints an advisory note. The note is informational and
  does not affect the health status or the exit code.

Exit codes:
  0 - Healthy (no issues found)
  1 - Warnings detected (e.g., orphaned links)
  2 - Errors detected (e.g., broken links)`,
		Example: `  # Run health check with default scoped scanning
  dot doctor

  # Run health check without orphan detection (faster)
  dot doctor --scan-mode=off

  # Run thorough scan of entire home directory
  dot doctor --scan-mode=deep

  # Interactive triage mode for orphaned symlinks
  dot doctor --triage

  # Run health check with JSON output
  dot doctor --format=json

  # Run health check without colors
  dot doctor --color=never`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Placeholder - will be overridden by newDoctorCommand
			return nil
		},
	}

	cmd.Flags().StringVarP(&format, "format", "f", "text", "Output format (text, json, yaml, table is an alias for text)")
	cmd.Flags().StringVar(&color, "color", "auto", "Colorize output (auto, always, never)")
	cmd.Flags().String("scan-mode", "scoped", "Orphan detection mode (off, scoped, deep)")
	cmd.Flags().Int("max-depth", 10, "Maximum recursion depth for deep scan")
	cmd.Flags().Bool("triage", false, "Interactive triage mode for orphaned symlinks")
	cmd.Flags().Bool("auto-ignore", false, "Propose high-confidence category rules in triage mode")
	cmd.Flags().String("mode", "fast", "Diagnostic mode (fast, deep)")
	cmd.Flags().Bool("detailed", false, "Show detailed diagnostic output")

	return cmd
}
