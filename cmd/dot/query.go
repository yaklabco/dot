package main

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/yaklabco/dot/internal/cli/renderer"
	"github.com/yaklabco/dot/internal/cli/shellquote"
	"github.com/yaklabco/dot/pkg/dot"
)

// Query commands share the resolved defaults. An explicitly set flag wins
// even if its value equals Cobra's built-in default.
type queryOutput struct {
	format, color, tableStyle string
	width                     int
}

func resolveQueryOutput(cmd *cobra.Command, cfg dot.Config) (queryOutput, error) {
	format, _ := cmd.Flags().GetString("format")
	color, _ := cmd.Flags().GetString("color")
	var output queryOutput
	if cfg.Settings != nil {
		settings := cfg.Settings.Output
		output.width, output.tableStyle = settings.Width, settings.TableStyle
		if !changed(cmd, "format") && settings.Format != "" {
			format = settings.Format
		}
		if !changed(cmd, "color") && settings.Color != "" {
			color = settings.Color
		}
	}
	switch format {
	case "text", "table", "json", "yaml":
	default:
		return output, fmt.Errorf("invalid --format %q, use text, table, json or yaml", format)
	}
	switch color {
	case "auto", "always", "never":
	default:
		return output, fmt.Errorf("invalid --color %q, use auto, always or never", color)
	}
	output.format, output.color = format, color
	return output, nil
}

func (o queryOutput) human() bool { return o.format == "text" || o.format == "table" }

func (o queryOutput) renderStatus(out io.Writer, status dot.Status) error {
	r, err := renderer.NewRendererWithWidth(o.format, shouldColorize(o.color), o.tableStyle, o.width)
	if err != nil {
		return fmt.Errorf("invalid format: %w", err)
	}
	if err := r.RenderStatus(out, status); err != nil {
		return fmt.Errorf("render failed: %w", err)
	}
	if o.human() {
		fmt.Fprintln(out)
	}
	return nil
}

func hasLinkErrors(packages []dot.PackageInfo) bool {
	for _, pkg := range packages {
		if !pkg.IsHealthy {
			return true
		}
	}
	return false
}

func printEmptyQuery(w io.Writer, cfg dot.Config) {
	fmt.Fprintf(w, "No links tracked from %s. Preview adoption with %s\n", cfg.PackageDir, shellquote.Join("dot", "adopt", "--dry-run", "--dir", cfg.PackageDir, "--target", cfg.TargetDir))
}
