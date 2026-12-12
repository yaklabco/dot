package main

import (
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/yaklabco/dot/internal/cli/pretty"

	"github.com/yaklabco/dot/internal/cli/render"
	"github.com/yaklabco/dot/pkg/dot"
)

// newListCommand creates the list command with configuration from global flags.
func newListCommand() *cobra.Command {
	cmd := NewListCommand(&dot.Config{})

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := buildConfigWithCmd(cmd)
		if err != nil {
			return err
		}
		return runList(cmd, cfg)
	}
	return cmd
}

func runList(cmd *cobra.Command, cfg dot.Config) error {
	output, err := resolveQueryOutput(cmd, cfg)
	if err != nil {
		return err
	}
	sortBy, _ := cmd.Flags().GetString("sort")
	if cfg.Settings != nil && !changed(cmd, "sort") {
		sortBy = cfg.Settings.Packages.SortBy
	}
	switch sortBy {
	case "name", "links", "date":
	default:
		return fmt.Errorf("invalid --sort %q, use name, links or date", sortBy)
	}

	client, err := dot.NewClient(cfg)
	if err != nil {
		return formatError(err)
	}
	packages, err := client.List(cmd.Context())
	if err != nil {
		return formatError(err)
	}
	if output.human() && cfg.Quiet && !hasLinkErrors(packages) {
		return nil
	}

	sortPackages(packages, sortBy)
	return output.renderList(cmd, cfg, packages)
}

func (o queryOutput) renderList(cmd *cobra.Command, cfg dot.Config, packages []dot.PackageInfo) error {
	out := cmd.OutOrStdout()
	width := o.width
	if width == 0 || (pretty.IsInteractive() && width > pretty.GetTerminalWidth()) {
		width = pretty.GetTerminalWidth()
	}
	if o.format == "text" {
		showTarget, _ := cmd.Flags().GetBool("show-target")
		renderListAtWidth(out, packages, cfg.PackageDir, showTarget, shouldColorize(o.color), width)
	} else {
		if o.format == "table" {
			dir := cfg.ManifestDir
			if dir == "" {
				dir = cfg.TargetDir
			}
			for _, line := range []string{"Package directory: " + cfg.PackageDir, "Target directory:  " + cfg.TargetDir, "Manifest:          " + filepath.Join(dir, ".dot-manifest.json")} {
				fmt.Fprintln(out, ansi.Hardwrap(line, width, true))
			}
			fmt.Fprintln(out)
		}
		if err := o.renderStatus(out, dot.Status{Packages: packages}); err != nil {
			return err
		}
	}
	if o.human() && len(packages) == 0 && !cfg.Batch && !cfg.Quiet {
		printEmptyQuery(out, cfg)
	}
	return nil
}

// NewListCommand creates the list command.
func NewListCommand(cfg *dot.Config) *cobra.Command {
	var format string
	var color string
	var sortBy string
	var showTarget bool

	cmd := &cobra.Command{
		Use:   "list",
		Args:  cobra.NoArgs,
		Short: "List all installed packages with health status",
		Long: `Display information about all installed packages with health indicators.

Shows package name, health status, link count, and installation timestamp for all
packages currently managed by dot. Each package is checked for health by verifying
that all managed symlinks exist and point to their correct targets.

Health indicators:
  ✓ (green) - All symlinks are valid
  ✗ (red)   - Package has issues (broken links, wrong target, or missing links)

The list can be sorted by various fields and displayed in multiple output formats.`,
		Example: `  # List all packages with health status
  dot list

  # List packages sorted by link count
  dot list --sort=links

  # Show target directory
  dot list --show-target

  # List packages in JSON format (includes health status)
  dot list --format=json

  # List packages without colors
  dot list --color=never`,
		RunE: func(cmd *cobra.Command, args []string) error { return runList(cmd, *cfg) },
	}

	cmd.Flags().StringVarP(&format, "format", "f", "text", "Output format (text, json, yaml, table)")
	cmd.Flags().StringVar(&color, "color", "auto", "Colorize output (auto, always, never)")
	cmd.Flags().StringVar(&sortBy, "sort", "name", "Sort by field (name, links, date)")
	cmd.Flags().BoolVar(&showTarget, "show-target", false, "Show target directory in output")

	return cmd
}

// listColumnWidths holds calculated column widths for alignment.
type listColumnWidths struct {
	name      int
	linkText  int
	target    int
	issueType int
}

// listHealthStats holds health statistics.
type listHealthStats struct {
	healthy   int
	unhealthy int
}

// calculateListLayout computes column widths and health statistics.
func calculateListLayout(packages []dot.PackageInfo, showTarget bool) (listColumnWidths, listHealthStats) {
	widths := listColumnWidths{}
	stats := listHealthStats{}

	for _, pkg := range packages {
		if ansi.StringWidth(pkg.Name) > widths.name {
			widths.name = ansi.StringWidth(pkg.Name)
		}

		linkText := formatLinkText(pkg.LinkCount)
		if ansi.StringWidth(linkText) > widths.linkText {
			widths.linkText = ansi.StringWidth(linkText)
		}

		if showTarget && ansi.StringWidth(pkg.TargetDir) > widths.target {
			widths.target = ansi.StringWidth(pkg.TargetDir)
		}

		if !pkg.IsHealthy && ansi.StringWidth(pkg.IssueType) > widths.issueType {
			widths.issueType = ansi.StringWidth(pkg.IssueType)
		}

		if pkg.IsHealthy {
			stats.healthy++
		} else {
			stats.unhealthy++
		}
	}

	return widths, stats
}

// formatLinkText formats the link count text.
func formatLinkText(count int) string {
	linkText := fmt.Sprintf("(%d link", count)
	if count != 1 {
		linkText += "s"
	}
	return linkText + ")"
}

// renderPackageLine renders a single package line with health status.
func renderPackageLine(w io.Writer, pkg dot.PackageInfo, widths listColumnWidths, showTarget bool, colorizer *render.Colorizer) {
	// Health indicator
	if pkg.IsHealthy {
		fmt.Fprintf(w, "%s  ", colorizer.Success("✓"))
	} else {
		fmt.Fprintf(w, "%s  ", colorizer.Error("✗"))
	}

	// Package name
	fmt.Fprintf(w, "%s  ",
		colorizer.Accent(padListCell(pkg.Name, widths.name)))

	// Link count
	linkText := formatLinkText(pkg.LinkCount)
	fmt.Fprintf(w, "%s  ",
		colorizer.Dim(padListCell(linkText, widths.linkText)))

	// Issue type if unhealthy
	if !pkg.IsHealthy {
		fmt.Fprintf(w, "%s  ",
			colorizer.Dim(padListCell(pkg.IssueType, widths.issueType)))
	} else if widths.issueType > 0 {
		fmt.Fprintf(w, "%s  ", fmt.Sprintf("%-*s", widths.issueType, ""))
	}

	// Target directory if requested
	if showTarget {
		targetText := pkg.TargetDir
		if targetText == "" {
			targetText = "(default)"
		}
		fmt.Fprintf(w, "%s  ",
			colorizer.Dim("→ "+padListCell(targetText, widths.target)))
	}

	// Installation time
	if pkg.Recovered {
		fmt.Fprintln(w, colorizer.Dim("installation date unknown (recovered)"))
		return
	}
	timeAgo := formatTimeAgo(pkg.InstalledAt)
	fmt.Fprintf(w, "%s\n",
		colorizer.Dim("installed "+timeAgo))
}

func padListCell(value string, width int) string {
	return value + strings.Repeat(" ", max(0, width-ansi.StringWidth(value)))
}

// renderCleanList renders a clean, minimalist package list with subtle colorization.
func renderCleanList(w io.Writer, packages []dot.PackageInfo, packageDir string, showTarget, colorize bool) {
	renderListAtWidth(w, packages, packageDir, showTarget, colorize, pretty.GetTerminalWidth())
}

func renderListAtWidth(out io.Writer, packages []dot.PackageInfo, packageDir string, showTarget, colorize bool, width int) {
	var buf strings.Builder
	w := &buf
	defer func() { fmt.Fprint(out, ansi.Hardwrap(buf.String(), width, true)) }()
	if len(packages) == 0 {
		fmt.Fprintf(w, "No packages installed\n")
		return
	}

	colorizer := render.NewColorizer(colorize)

	// Header
	pluralS := ""
	if len(packages) != 1 {
		pluralS = "s"
	}
	fmt.Fprintf(w, "Packages: %d package%s in %s\n\n", len(packages), pluralS, packageDir)

	// Calculate layout
	widths, stats := calculateListLayout(packages, showTarget)

	// Render each package
	for _, pkg := range packages {
		var line strings.Builder
		renderPackageLine(&line, pkg, widths, showTarget, colorizer)
		if ansi.StringWidth(line.String()) > width {
			single, _ := calculateListLayout([]dot.PackageInfo{pkg}, showTarget)
			line.Reset()
			renderPackageLine(&line, pkg, single, showTarget, colorizer)
		}
		fmt.Fprint(w, line.String())
		for _, issue := range pkg.LinkIssues {
			if issue.Expected != "" {
				fmt.Fprintf(w, "   %s: %s\n", issue.Path, issue.Message)
			}
		}
	}

	// Print statistics summary
	fmt.Fprintln(w)
	if stats.unhealthy == 0 {
		fmt.Fprintf(w, "%d healthy\n", stats.healthy)
	} else {
		fmt.Fprintf(w, "%d healthy, %d unhealthy\n", stats.healthy, stats.unhealthy)
	}
}

// formatTimeAgo formats a time as a human-readable "time ago" string.
func formatTimeAgo(t time.Time) string {
	duration := time.Since(t)

	switch {
	case duration < time.Minute:
		return "just now"
	case duration < time.Hour:
		minutes := int(duration.Minutes())
		if minutes == 1 {
			return "1 minute ago"
		}
		return fmt.Sprintf("%d minutes ago", minutes)
	case duration < 24*time.Hour:
		hours := int(duration.Hours())
		if hours == 1 {
			return "1 hour ago"
		}
		return fmt.Sprintf("%d hours ago", hours)
	case duration < 7*24*time.Hour:
		days := int(duration.Hours() / 24)
		if days == 1 {
			return "1 day ago"
		}
		return fmt.Sprintf("%d days ago", days)
	case duration < 30*24*time.Hour:
		weeks := int(duration.Hours() / 24 / 7)
		if weeks == 1 {
			return "1 week ago"
		}
		return fmt.Sprintf("%d weeks ago", weeks)
	case duration < 365*24*time.Hour:
		months := int(duration.Hours() / 24 / 30)
		if months == 1 {
			return "1 month ago"
		}
		return fmt.Sprintf("%d months ago", months)
	default:
		years := int(duration.Hours() / 24 / 365)
		if years == 1 {
			return "1 year ago"
		}
		return fmt.Sprintf("%d years ago", years)
	}
}

// sortPackages sorts packages by the specified field.
func sortPackages(packages []dot.PackageInfo, sortBy string) {
	switch sortBy {
	case "name":
		sort.Slice(packages, func(i, j int) bool {
			return packages[i].Name < packages[j].Name
		})
	case "links":
		sort.Slice(packages, func(i, j int) bool {
			return packages[i].LinkCount > packages[j].LinkCount // Descending
		})
	case "date":
		sort.Slice(packages, func(i, j int) bool {
			return packages[i].InstalledAt.After(packages[j].InstalledAt) // Most recent first
		})
	default:
		// Default to name sorting
		sort.Slice(packages, func(i, j int) bool {
			return packages[i].Name < packages[j].Name
		})
	}
}
