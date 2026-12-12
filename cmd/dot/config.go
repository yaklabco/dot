package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/yaklabco/dot/internal/cli/render"
	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/internal/config"
	"github.com/yaklabco/dot/pkg/dot"
)

// newConfigCommand creates the config command.
func newConfigCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "config",
		Args:    argsWithUsage(cobra.NoArgs),
		Aliases: []string{"cfg"},
		Short:   "Manage dot configuration",
		Long: `View and modify dot configuration settings.

Configuration is loaded from multiple sources in order of precedence:
  1. Command-line flags (highest)
  2. Environment variables (DOT_* prefix)
  3. Repository .config/dot/config.yaml, .yml, .json or .toml
  4. User configuration in the XDG config directory or DOT_CONFIG
  5. Built-in defaults (lowest)

Use --scope repo to edit repository settings. Use config list --file-only
to see just the selected file. Unsupported settings are marked in the text
listing. Directory folding is deprecated and has no effect.`,
		Example: `  # Show current configuration
  dot config list

  # Initialize configuration file
  dot config init

  # Get specific value
  dot config get directories.package

  # Set configuration value
  dot config set directories.package ~/dotfiles

  # Show configuration file path
  dot config path`,
		RunE: runConfigList,
	}

	cmd.PersistentFlags().String("scope", "user", "Select the file to edit or inspect (user, repo)")
	cmd.AddCommand(
		newConfigInitCommand(),
		newConfigGetCommand(),
		newConfigSetCommand(),
		newConfigListCommand(),
		newConfigPathCommand(),
		newConfigUpgradeCommand(),
	)
	for _, sub := range cmd.Commands() {
		if sub.Name() == "get" || sub.Name() == "list" {
			sub.Flags().Bool("file-only", false, "Show the selected file without defaults or overrides")
			sub.Flags().Bool("show-origin", false, "Include the winning source of each resolved value")
		}
	}

	return cmd
}

// runConfigList is the default action (list config).
func runConfigList(cmd *cobra.Command, args []string) error {
	return runConfigListCmd(cmd, args)
}

// getConfigFilePath returns the configuration file path for the app.
func getConfigFilePath() string {
	if path := os.Getenv("DOT_CONFIG"); path != "" {
		return path
	}
	path, _ := discoverSettings(dot.GetConfigPath("dot"))
	return path
}

func discoverSettings(dir string) (string, error) {
	var matches []string
	for _, ext := range []string{"yaml", "yml", "json", "toml"} {
		path := filepath.Join(dir, "config."+ext)
		if _, err := os.Stat(path); err == nil {
			matches = append(matches, path)
		} else if !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTDIR) {
			return "", err
		}
	}
	switch len(matches) {
	case 0:
		return filepath.Join(dir, "config.yaml"), nil
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("multiple configuration files in %s: %s. Select a user file with DOT_CONFIG or keep one file", dir, strings.Join(matches, ", "))
	}
}

// newConfigInitCommand creates the init subcommand.
func newConfigInitCommand() *cobra.Command {
	var force bool
	var format string

	cmd := &cobra.Command{
		Use:   "init",
		Args:  argsWithUsage(cobra.NoArgs),
		Short: "Create initial configuration file",
		Long: `Create a new configuration file with default values.

The configuration file is created in the XDG config directory:
  ~/.config/dot/config.yaml (default)

Use --force to overwrite existing configuration.`,
		Example: `  # Create config with defaults
  dot config init

  # Force overwrite existing config
  dot config init --force

  # Create in JSON format
  dot config init --format json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfigInit(cmd, force, format)
		},
	}

	cmd.Flags().BoolVarP(&force, "force", "f", false, "Overwrite existing config")
	cmd.Flags().BoolVarP(&force, "yes", "y", false, "Overwrite existing config (alias for --force)")
	cmd.Flags().StringVar(&format, "format", "yaml", "Config format (yaml, json, toml)")

	return cmd
}

// runConfigInit handles the init subcommand.
func runConfigInit(cmd *cobra.Command, force bool, format string) error {
	resolved, err := commandSettings(cmd)
	if err != nil {
		return err
	}
	path := resolved.writable
	ext := filepath.Ext(path)
	exists := false
	if _, err := os.Stat(path); err == nil {
		exists = true
	} else if !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTDIR) {
		return err
	}
	detected := config.NewWriter(path).DetectFormat()
	if !changed(cmd, "format") {
		format = detected
	}
	switch format {
	case "yaml", "json", "toml":
	default:
		return fmt.Errorf("invalid --format %q, use yaml, json or toml", format)
	}
	if detected != format {
		if exists || path == os.Getenv("DOT_CONFIG") {
			return fmt.Errorf("--format %s conflicts with %s. Choose a matching file with DOT_CONFIG", format, path)
		}
		path = strings.TrimSuffix(path, ext) + "." + format
	}
	if exists && !force {
		return fmt.Errorf("config file already exists: %s (use --force to overwrite)", path)
	}
	if resolved.cfg.Operations.DryRun {
		fmt.Fprintf(cmd.OutOrStdout(), "Would write default %s configuration to %s\n", format, path)
		return nil
	}
	if err := dot.NewConfigWriter(path).WriteDefault(dot.WriteOptions{Format: format}); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	if !mutationQuiet(cmd) {
		fmt.Fprintf(cmd.OutOrStdout(), "Configuration file created: %s\n", path)
	}
	return nil
}

// newConfigGetCommand creates the get subcommand.
func newConfigGetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <key>",
		Short: "Get configuration value",
		Long: `Retrieve configuration value by key path.

Keys use dot notation: section.field
For example: directories.package, logging.level`,
		Example: `  # Get package directory
  dot config get directories.package

  # Get logging level
  dot config get logging.level`,
		Args: argsWithUsage(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfigGet(cmd, args[0])
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			// Only complete the first argument (key)
			if len(args) == 0 {
				return getValidConfigKeys(), cobra.ShellCompDirectiveNoFileComp
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}

	return cmd
}

// getValidConfigKeys returns all valid configuration keys for completion.
func getValidConfigKeys() []string { return config.Keys() }

func getConfigValue(cfg *dot.ExtendedConfig, key string) (string, error) {
	value, err := cfg.Value(key)
	if err != nil {
		return "", err
	}
	if items, ok := value.([]string); ok {
		return strings.Join(items, ","), nil
	}
	return fmt.Sprint(value), nil
}

// newConfigSetCommand creates the set subcommand.
func newConfigSetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set configuration value",
		Long: `Set configuration value by key path.

Keys use dot notation: section.field
Values are automatically type-converted based on the field.`,
		Example: `  # Set package directory
  dot config set directories.package ~/dotfiles

  # Set logging level
  dot config set logging.level DEBUG

  # Set symlink mode
  dot config set symlinks.mode absolute`,
		Args: argsWithUsage(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfigSet(cmd, args[0], args[1])
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			// Only complete the first argument (key)
			if len(args) == 0 {
				return getValidConfigKeys(), cobra.ShellCompDirectiveNoFileComp
			}
			if len(args) == 1 {
				return config.Choices(args[0]), cobra.ShellCompDirectiveNoFileComp
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}

	return cmd
}

// runConfigSet handles the set subcommand.
func runConfigSet(cmd *cobra.Command, key, value string) error {
	resolved, err := commandSettings(cmd)
	if err != nil {
		return err
	}
	path := resolved.writable
	writer := config.NewWriter(path)
	if resolved.cfg.Operations.DryRun {
		if err := writer.ValidateUpdate(key, value); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Would set %s to %q in %s\n", key, value, path)
		return nil
	}
	if err := writer.Update(key, value); err != nil {
		return fmt.Errorf("update config: %w", err)
	}
	origin := resolved.source[key]
	if key == "directories.package" && path == resolved.repo && path != resolved.user {
		fmt.Fprintln(cmd.ErrOrStderr(), "Warning: directories.package in the repository cannot redirect its own root. Set it with --scope user.")
	} else if origin != "" && origin != path && origin != resolved.user && origin != "current directory (default)" {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s still overrides %s in %s. Check config get %s --show-origin.\n", origin, key, path, key)
	}
	if note := config.SettingNote(key); note != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s is %s.\n", key, note)
	}
	if !mutationQuiet(cmd) {
		fmt.Fprintf(cmd.OutOrStdout(), "Updated configuration: %s\n  %s: %s\n", path, key, value)
	}
	return nil
}

// newConfigListCommand creates the list subcommand.
func newConfigListCommand() *cobra.Command {
	var format string

	cmd := &cobra.Command{
		Use:     "list",
		Args:    argsWithUsage(cobra.NoArgs),
		Aliases: []string{"show", "ls"},
		Short:   "List all configuration settings",
		Long: `Display all configuration settings with their current values.

Shows the final merged configuration from all sources.`,
		Example: `  # List all settings
  dot config list

  # List in JSON format
  dot config list --format json`,
		RunE: runConfigListCmd,
	}

	cmd.Flags().StringVarP(&format, "format", "f", "text", "Output format (text, json, yaml)")

	return cmd
}

// formatBool formats a boolean value for display.
func formatBool(b bool, c *render.Colorizer) string {
	if b {
		return c.Success("true")
	}
	return c.Dim("false")
}

// formatSlice formats a string slice for display.
func formatSlice(s []string, c *render.Colorizer) string {
	if len(s) == 0 {
		return c.Dim("(none)")
	}
	if len(s) <= 3 {
		return strings.Join(s, ", ")
	}
	return strings.Join(s[:3], ", ") + c.Dim(fmt.Sprintf(" (+%d more)", len(s)-3))
}

// newConfigPathCommand creates the path subcommand.
func newConfigPathCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "path",
		Args:  argsWithUsage(cobra.NoArgs),
		Short: "Show configuration file path",
		Long:  `Display the path to the configuration file.`,
		Example: `  # Show config path
  dot config path`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfigPath(cmd)
		},
	}

	return cmd
}

// newConfigUpgradeCommand creates the upgrade subcommand.
func newConfigUpgradeCommand() *cobra.Command {
	var force bool
	var yes bool

	cmd := &cobra.Command{
		Use:   "upgrade",
		Args:  argsWithUsage(cobra.NoArgs),
		Short: "Upgrade configuration to latest format",
		Long: `Upgrade configuration file to latest format.

Creates a timestamped backup before upgrading and merges your
existing configuration with new defaults. Your customizations
are preserved while new fields are added.

Deprecated fields are automatically migrated to their new format.
For example, ignore.overrides patterns are converted to negation
patterns (with ! prefix) in ignore.patterns.

Backups are stored in ~/.config/dot/backups/ and the last 5
backups are automatically retained.`,
		Example: `  # Upgrade config with confirmation prompt
  dot config upgrade

  # Skip confirmation prompt
  dot config upgrade --force
  dot config upgrade --yes`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfigUpgrade(cmd, force || yes)
		},
	}

	cmd.Flags().BoolVarP(&force, "force", "f", false,
		"Skip confirmation prompt")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false,
		"Skip confirmation prompt (alias for --force)")

	return cmd
}

// runConfigUpgrade handles the upgrade subcommand.
func runConfigUpgrade(cmd *cobra.Command, force bool) error {
	resolved, err := commandSettings(cmd)
	if err != nil {
		return err
	}
	path := resolved.writable
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return fmt.Errorf("config file does not exist: %s\nRun 'dot config init' to create one", path)
	} else if err != nil {
		return err
	}
	if resolved.cfg.Operations.DryRun {
		fmt.Fprintf(cmd.OutOrStdout(), "Would back up and upgrade %s, add defaults and migrate ignore overrides.\n", path)
		return nil
	}
	if !force {
		if flags := CLIFlagsFromContext(cmd.Context()); flags != nil && flags.batch {
			return fmt.Errorf("config upgrade requires --yes in batch mode")
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "Back up and upgrade %s? Comments and unrecognized settings may be removed. [y/N] ", path)
		var response string
		input, cleanup := terminal.InterruptibleInput(cmd.Context(), cmd.InOrStdin())
		defer cleanup()
		if _, err := fmt.Fscanln(input, &response); err != nil {
			return fmt.Errorf("read response: %w", err)
		}
		if !strings.EqualFold(response, "y") && !strings.EqualFold(response, "yes") {
			return nil
		}
	}
	backup, err := dot.UpgradeConfig(path, force)
	if err != nil {
		return fmt.Errorf("upgrade failed: %w", err)
	}
	if !mutationQuiet(cmd) {
		fmt.Fprintf(cmd.OutOrStdout(), "Configuration upgraded: %s\nBackup saved to: %s\n", path, backup)
	}
	return nil
}

func (s *settings) origin(key string) string {
	if origin := s.source[key]; origin != "" {
		return origin
	}
	return "default"
}

func (s *settings) describe(out io.Writer) {
	fmt.Fprintln(out, "Active settings: built-in defaults")
	for _, path := range []string{s.user, s.repo} {
		if _, err := os.Stat(path); err == nil {
			fmt.Fprintf(out, "  %s\n", path)
		}
	}
	fmt.Fprintf(out, "Writable file: %s\n", s.writable)
}

func runConfigPath(cmd *cobra.Command) error {
	s, err := commandSettings(cmd)
	if err != nil {
		return err
	}
	s.describe(cmd.OutOrStdout())
	fmt.Fprintln(cmd.OutOrStdout(), "Use DOT_CONFIG to select the user file or --scope repo to edit repository settings.")
	return nil
}

func runConfigGet(cmd *cobra.Command, key string) error {
	s, err := commandSettings(cmd)
	if err != nil {
		return err
	}
	value, err := getConfigValue(s.cfg, key)
	if err != nil {
		return err
	}
	origin := s.origin(key)
	if fileOnly, _ := cmd.Flags().GetBool("file-only"); fileOnly {
		doc, err := config.FileValues(s.writable)
		if err != nil {
			return err
		}
		section, field, _ := strings.Cut(key, ".")
		values, _ := doc[section].(map[string]any)
		raw, ok := values[field]
		if !ok {
			return fmt.Errorf("%s is unset in %s", key, s.writable)
		}
		value, origin = fmt.Sprint(raw), s.writable
		if items, ok := raw.([]any); ok {
			parts := make([]string, len(items))
			for i, item := range items {
				parts[i] = fmt.Sprint(item)
			}
			value = strings.Join(parts, ",")
		}
	}
	if show, _ := cmd.Flags().GetBool("show-origin"); show {
		value += "\t" + origin
	}
	fmt.Fprintln(cmd.OutOrStdout(), value)
	return nil
}

func runConfigListCmd(cmd *cobra.Command, args []string) error {
	s, err := commandSettings(cmd)
	if err != nil {
		return err
	}
	var data any = s.cfg
	fileOnly, _ := cmd.Flags().GetBool("file-only")
	if fileOnly {
		data, err = config.FileValues(s.writable)
		if err != nil {
			return err
		}
	}
	format, _ := cmd.Flags().GetString("format")
	out := cmd.OutOrStdout()
	switch format {
	case "json", "yaml":
		if show, _ := cmd.Flags().GetBool("show-origin"); show && !fileOnly {
			origins := make(map[string]string)
			for _, key := range config.Keys() {
				origins[key] = s.origin(key)
			}
			data = map[string]any{"values": data, "sources": origins}
		}
		if format == "json" {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(data)
		}
		return yaml.NewEncoder(out).Encode(data)
	case "", "text":
		if fileOnly {
			return yaml.NewEncoder(out).Encode(data)
		}
	default:
		return fmt.Errorf("invalid --format %q, use text, json or yaml", format)
	}
	return s.listText(out)
}

func (s *settings) listText(out io.Writer) error {
	s.describe(out)
	c := render.NewColorizer(shouldUseColor())
	for _, key := range config.Keys() {
		raw, err := s.cfg.Value(key)
		if err != nil {
			return err
		}
		value := fmt.Sprint(raw)
		switch v := raw.(type) {
		case bool:
			value = formatBool(v, c)
		case []string:
			value = formatSlice(v, c)
		}
		origin := s.origin(key)
		if note := config.SettingNote(key); note != "" {
			origin += ", " + note
		}
		fmt.Fprintf(out, "%-32s %s  %s\n", key, value, c.Dim("["+origin+"]"))
	}
	return nil
}
