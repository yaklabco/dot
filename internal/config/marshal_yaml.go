package config

import (
	"bytes"
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"
)

// YAMLStrategy implements Strategy for YAML format.
type YAMLStrategy struct{}

// NewYAMLStrategy creates a new YAML marshaling strategy.
func NewYAMLStrategy() *YAMLStrategy {
	return &YAMLStrategy{}
}

// Name returns "yaml".
func (s *YAMLStrategy) Name() string {
	return "yaml"
}

// Marshal converts configuration to YAML bytes.
func (s *YAMLStrategy) Marshal(cfg *ExtendedConfig, opts MarshalOptions) ([]byte, error) {
	if cfg == nil {
		return nil, errors.New("cannot marshal nil config")
	}

	if opts.IncludeComments {
		return s.marshalWithComments(cfg)
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal yaml: %w", err)
	}

	return data, nil
}

// Unmarshal converts YAML bytes to configuration.
func (s *YAMLStrategy) Unmarshal(data []byte) (*ExtendedConfig, error) {
	if len(data) == 0 {
		return nil, errors.New("cannot unmarshal empty data")
	}

	var cfg ExtendedConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("unmarshal yaml: %w", err)
	}

	return &cfg, nil
}

// Attach comments to the encoded schema so new settings, quoted strings and
// list items follow the same rules as ordinary YAML output.
func (s *YAMLStrategy) marshalWithComments(cfg *ExtendedConfig) ([]byte, error) {
	var node yaml.Node
	if err := node.Encode(cfg); err != nil {
		return nil, err
	}
	for i := 0; i < len(node.Content); i += 2 {
		section, values := node.Content[i], node.Content[i+1]
		section.HeadComment = sectionComments[section.Value]
		for j := 0; j < len(values.Content); j += 2 {
			key := values.Content[j]
			path := section.Value + "." + key.Value
			key.HeadComment = fieldComments[path]
			if note := SettingNote(path); note != "" {
				key.LineComment = note
			}
		}
	}
	var buf bytes.Buffer
	buf.WriteString("# Dot Configuration File\n")
	buf.WriteString("# https://github.com/yaklabco/dot/blob/main/docs/user/04-configuration.md\n\n")
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(&node); err != nil {
		return nil, err
	}
	return buf.Bytes(), encoder.Close()
}

var sectionComments = map[string]string{
	"directories":  "Core Directories",
	"logging":      "Logging Configuration",
	"symlinks":     "Symlink Behavior",
	"ignore":       "Ignore Patterns",
	"dotfile":      "Dotfile Translation",
	"output":       "Output Configuration",
	"operations":   "Operation Defaults",
	"packages":     "Package Management",
	"doctor":       "Doctor Configuration",
	"update":       "Release Checks",
	"network":      "Network Settings",
	"experimental": "Experimental Features",
}

var fieldComments = map[string]string{
	"directories.package":          "Package directory containing packages",
	"directories.target":           "Directory for symlinks",
	"directories.manifest":         "Directory for the installation manifest",
	"logging.level":                "Log level: DEBUG, INFO, WARN, ERROR",
	"logging.format":               "Use json for one diagnostic object per line on stderr",
	"symlinks.mode":                "Link mode: relative, absolute",
	"symlinks.folding":             "Directory folding is deprecated and unsupported. This setting has no effect.",
	"symlinks.overwrite":           "Replace conflicting files",
	"symlinks.backup":              "Move conflicting files into the backup directory",
	"symlinks.backup_dir":          "Defaults to .dot-backup under the target directory",
	"ignore.patterns":              "Use !pattern to include a previously ignored path",
	"ignore.max_file_size":         "Size limit in bytes, or 0 for no limit",
	"dotfile.translate":            "Translate the configured prefix into a leading dot",
	"dotfile.package_name_mapping": "Use false for packages that mirror the full target tree",
	"output.format":                "Default output format for list, status and doctor",
	"output.color":                 "Use auto, always or never",
	"output.verbosity":             "Verbosity level: 0 (quiet), 1 (normal), 2 (verbose), 3 (debug)",
	"output.width":                 "Use 0 for automatic terminal width",
	"operations.dry_run":           "Preview changes by default. Override with --dry-run=false",
	"packages.sort_by":             "Sort by name, links or date",
	"update.check_frequency":       "Hours between background checks. Use 0 for every invocation or -1 to disable",
	"update.package_manager":       "Automatic detection only shows instructions",
}
