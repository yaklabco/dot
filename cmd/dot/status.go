package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yaklabco/dot/pkg/dot"
)

// newStatusCommand creates the status command with configuration from global flags.
func newStatusCommand() *cobra.Command {
	cmd := NewStatusCommand(&dot.Config{})

	// Override RunE to build config from global flags
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := buildConfigWithCmd(cmd)
		if err != nil {
			return err
		}

		return runStatus(cmd, args, cfg)
	}
	return cmd
}

func runStatus(cmd *cobra.Command, args []string, cfg dot.Config) error {
	output, err := resolveQueryOutput(cmd, cfg)
	if err != nil {
		return err
	}
	client, err := dot.NewClient(cfg)
	if err != nil {
		return formatError(err)
	}

	// Get status
	status, err := client.Status(cmd.Context(), args...)
	if err != nil {
		return formatError(err)
	}

	if err := output.reportStatus(cmd, cfg, status); err != nil {
		return err
	}
	if len(status.NotFound) == 0 {
		return nil
	}
	if !output.human() {
		return fmt.Errorf("package not found, see not_found in the report")
	}
	return fmt.Errorf("package not found: %s", strings.Join(status.NotFound, ", "))
}

func (o queryOutput) reportStatus(cmd *cobra.Command, cfg dot.Config, status dot.Status) error {
	if !o.human() {
		return o.renderStatus(cmd.OutOrStdout(), status)
	}
	if len(status.Packages) == 0 && len(status.NotFound) > 0 {
		return nil
	}
	if cfg.Quiet && !hasLinkErrors(status.Packages) {
		return nil
	}
	// The human-readable error lists missing packages once.
	status.NotFound = nil
	if err := o.renderStatus(cmd.OutOrStdout(), status); err != nil {
		return err
	}
	if len(status.Packages) == 0 && !cfg.Batch {
		printEmptyQuery(cmd.OutOrStdout(), cfg)
	}
	return nil
}

// NewStatusCommand creates the status command.
func NewStatusCommand(cfg *dot.Config) *cobra.Command {
	var format string
	var color string

	cmd := &cobra.Command{
		Use:   "status [PACKAGE...]",
		Short: "Show installation status for packages",
		Long: `Display the current installation state for specified packages.

If no packages are specified, shows status for all installed packages.
The status includes installation timestamp, number of links, and link paths.`,
		Example: `  # Show status for all packages
  dot status

  # Show status for specific packages
  dot status vim tmux

  # Show status in JSON format
  dot status --format=json

  # Show status with colors disabled
  dot status --color=never`,
		ValidArgsFunction: packageCompletion(true), // Complete with installed packages
		RunE:              func(cmd *cobra.Command, args []string) error { return runStatus(cmd, args, *cfg) },
	}

	cmd.Flags().StringVarP(&format, "format", "f", "text", "Output format (text, json, yaml, table)")
	cmd.Flags().StringVar(&color, "color", "auto", "Colorize output (auto, always, never)")

	return cmd
}
