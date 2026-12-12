// Package adopt provides interactive file adoption.
//
// This file contains interactive workflow logic that is tightly coupled to
// Bubble Tea UI components and cannot be reliably unit tested. It is excluded
// from coverage requirements.
package adopt

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/scanner"
	"github.com/yaklabco/dot/pkg/dot"
)

// InteractiveAdopter manages the interactive adoption workflow.
type InteractiveAdopter struct {
	input      io.Reader
	output     io.Writer
	candidates []DotfileCandidate
	colorize   bool
	fs         domain.FS
	configDir  string
	client     *dot.Client
	scanner    *bufio.Scanner
}

// NewInteractiveAdopter creates a new interactive adopter.
func NewInteractiveAdopter(input io.Reader, output io.Writer, colorize bool, fs domain.FS, configDir string) *InteractiveAdopter {
	return &InteractiveAdopter{
		input:     input,
		output:    output,
		colorize:  colorize,
		fs:        fs,
		configDir: configDir,
	}
}

// WithClient supplies the installation used to plan and preview changes.
func (ia *InteractiveAdopter) WithClient(client *dot.Client) *InteractiveAdopter {
	ia.client = client
	return ia
}

// Run executes the interactive adoption workflow.
// Returns selected groups ready for adoption.
func (ia *InteractiveAdopter) Run(ctx context.Context, candidates []DotfileCandidate) ([]AdoptGroup, error) {
	ia.candidates = candidates

	if len(candidates) == 0 {
		fmt.Fprintln(ia.output, "No adoptable dotfiles found.")
		return nil, nil
	}

	// Step 1: Display and select files
	selectedIndices, err := ia.selectFiles(ctx)
	if err == errSelectionCancelled {
		fmt.Fprintln(ia.output, "Adoption cancelled.")
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if len(selectedIndices) == 0 {
		fmt.Fprintln(ia.output, "No files selected.")
		return nil, nil
	}

	return ia.Review(ctx, candidates, selectedIndices)
}

// Review groups the selected paths, edits the package names and previews changes.
func (ia *InteractiveAdopter) Review(ctx context.Context, candidates []DotfileCandidate, selectedIndices []int) ([]AdoptGroup, error) {
	ia.candidates = candidates
	// Bubble Tea needs direct access to the terminal during selection.
	// Only wrap input for the line prompts that follow.
	input, closeInput := terminal.InterruptibleInput(ctx, ia.input)
	defer closeInput()
	ia.scanner = bufio.NewScanner(input)
	// Step 2: Group and review package names
	groups, err := ia.organizeIntoPackages(selectedIndices)
	if err != nil {
		return nil, err
	}

	if len(groups) == 0 {
		fmt.Fprintln(ia.output, "No packages created.")
		return nil, nil
	}

	if err := RenderPreview(ctx, ia.output, ia.client, groups); err != nil {
		return nil, err
	}
	if ia.client != nil && ia.client.Config().DryRun {
		return nil, nil
	}
	if !ia.confirmAdoption() {
		fmt.Fprintln(ia.output, "Adoption cancelled.")
		return nil, nil
	}

	return groups, nil
}

// selectFiles displays candidates and prompts for selection using arrow keys.
func (ia *InteractiveAdopter) selectFiles(ctx context.Context) ([]int, error) {
	// Use arrow-key selector
	sel := NewArrowSelector(ia.input, ia.output, ia.fs, ia.configDir)
	sel.dryRun = ia.client != nil && ia.client.Config().DryRun

	// Format candidates as display strings
	displayItems := make([]string, len(ia.candidates))
	for i, c := range ia.candidates {
		sizeStr := formatSize(c.Size)
		typeStr := ""
		if c.IsDir {
			typeStr = " (dir)"
		}

		// Format: "~/.bashrc                 [shell]  2.3KB"
		displayItems[i] = fmt.Sprintf("%-35s [%-6s] %s%s",
			c.RelPath,
			c.Category,
			sizeStr,
			typeStr,
		)
	}

	// Get selection using arrow-key interface
	indices, err := sel.selectMultiple(ctx, displayItems, ia.candidates)
	if err != nil {
		return nil, err
	}

	return indices, nil
}

// organizeIntoPackages groups selections and prompts for package names.
func (ia *InteractiveAdopter) organizeIntoPackages(selections []int) ([]AdoptGroup, error) {
	// Auto-group by suggested package name
	groups := GroupByCategory(ia.candidates, selections)

	// Display groups and allow editing
	headerStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("110")).Bold(true)
	promptStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("109"))

	fmt.Fprintln(ia.output, "")
	fmt.Fprintln(ia.output, headerStyle.Render("Package Organization"))
	fmt.Fprintln(ia.output, strings.Repeat("─", 60))

	finalGroups := make([]AdoptGroup, 0, len(groups))
	indices := make(map[string]int)

	// Sort group names for consistent display
	groupNames := make([]string, 0, len(groups))
	for name := range groups {
		groupNames = append(groupNames, name)
	}
	sort.Strings(groupNames)

	for _, pkgName := range groupNames {
		candidates := groups[pkgName]

		fmt.Fprintf(ia.output, "\nPackage: %s (%s)\n",
			headerStyle.Render(pkgName), countLabel(len(candidates), "file"))

		for _, c := range candidates {
			fmt.Fprintf(ia.output, "  • %s\n", c.RelPath)
		}

		finalPkgName, err := ia.packageName(pkgName, promptStyle.Render("❯"))
		if err != nil {
			return nil, err
		}
		if finalPkgName == "" {
			continue
		}

		// Build group
		files := make([]string, len(candidates))
		for i, c := range candidates {
			files[i] = c.Path
		}

		if index, exists := indices[finalPkgName]; exists {
			finalGroups[index].Files = append(finalGroups[index].Files, files...)
			continue
		}
		indices[finalPkgName] = len(finalGroups)
		finalGroups = append(finalGroups, AdoptGroup{
			PackageName: finalPkgName,
			Files:       files,
			Category:    candidates[0].Category,
		})
	}

	return finalGroups, nil
}

func (ia *InteractiveAdopter) readLine() (string, error) {
	if ia.scanner == nil {
		ia.scanner = bufio.NewScanner(ia.input)
	}
	if ia.scanner.Scan() {
		return strings.TrimSpace(ia.scanner.Text()), nil
	}
	if err := ia.scanner.Err(); err != nil {
		return "", fmt.Errorf("read input: %w", err)
	}
	return "", io.EOF
}

func (ia *InteractiveAdopter) packageName(suggested, prompt string) (string, error) {
	for {
		fmt.Fprint(ia.output, prompt+" Accept package name? [Y/n/edit]: ")
		response, err := ia.readLine()
		if err != nil {
			return "", err
		}
		switch strings.ToLower(response) {
		case "", "y", "yes":
			return suggested, nil
		case "n", "no":
			return "", nil
		case "e", "edit":
			fmt.Fprint(ia.output, prompt+" Enter package name: ")
			name, err := ia.readLine()
			if err != nil {
				return "", err
			}
			if scanner.IsReservedPackageName(name) {
				fmt.Fprintf(ia.output, "%q is reserved. Choose another name.\n", name)
				continue
			}
			if name != "" && name != "." && name != ".." && filepath.Base(name) == name && !filepath.IsAbs(name) {
				return name, nil
			}
			fmt.Fprintln(ia.output, "Enter a package name without path separators.")
		default:
			fmt.Fprintln(ia.output, "Invalid choice. Enter y, n or edit.")
		}
	}
}

func countLabel(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

// RenderPreview uses the adoption planner for both command-line and interactive input.
func RenderPreview(ctx context.Context, out io.Writer, client *dot.Client, groups []AdoptGroup) error {
	var plan dot.Plan
	if client != nil {
		files := make(map[string][]string, len(groups))
		for _, group := range groups {
			files[group.PackageName] = group.Files
		}
		var err error
		plan, err = client.PlanAdoptBatch(ctx, files)
		if err != nil {
			return err
		}
	}
	var summary strings.Builder
	total := 0
	for _, group := range groups {
		total += len(group.Files)
		fmt.Fprintf(&summary, "\nPackage: %s\n", group.PackageName)
		if client == nil {
			for _, file := range group.Files {
				fmt.Fprintf(&summary, "  %s\n", file)
			}
			continue
		}
		for _, op := range plan.OperationsForPackage(group.PackageName) {
			fmt.Fprintf(&summary, "  %s\n", op.String())
		}
	}
	if client != nil && client.Config().DryRun {
		fmt.Fprint(out, "[DRY RUN] ")
	}
	fmt.Fprintln(out, "Adoption Preview")
	fmt.Fprint(out, summary.String())
	fmt.Fprintf(out, "\nTotal: %s into %s\n", countLabel(total, "file"), countLabel(len(groups), "package"))
	return nil
}

func (ia *InteractiveAdopter) confirmAdoption() bool {
	fmt.Fprintln(ia.output, "Files will be moved and symlinks created.")
	fmt.Fprint(ia.output, "Proceed with adoption? [y/N]: ")

	response, err := ia.readLine()
	return err == nil && (strings.EqualFold(response, "y") || strings.EqualFold(response, "yes"))
}

// formatSize formats bytes into human-readable size.
func formatSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%dB", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
