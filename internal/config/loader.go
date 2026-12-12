package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/viper"
)

// Loader handles loading configuration from multiple sources.
type Loader struct {
	appName    string
	configPath string
}

// NewLoader creates a configuration loader.
func NewLoader(appName string, configPath string) *Loader {
	return &Loader{
		appName:    appName,
		configPath: configPath,
	}
}

// Load loads configuration from file with proper precedence.
// Precedence: file > defaults
func (l *Loader) Load() (*ExtendedConfig, error) {
	// Load from config file if it exists
	if fileExists(l.configPath) {
		fileCfg, err := LoadExtendedFromFile(l.configPath)
		if err != nil {
			return nil, fmt.Errorf("load config file: %w", err)
		}
		// Use file config directly to preserve explicit false values
		return fileCfg, nil
	}

	// No file - return defaults
	cfg := DefaultExtended()

	// Validate configuration
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return cfg, nil
}

// LoadWithEnv loads configuration from file and applies environment variable overrides.
// Precedence: env > file > defaults
func (l *Loader) LoadWithEnv() (*ExtendedConfig, error) {
	// Start with file load
	cfg, err := l.Load()
	if err != nil {
		return nil, err
	}

	if err := l.applyEnvOverrides(cfg, nil); err != nil {
		return nil, fmt.Errorf("apply environment configuration: %w", err)
	}

	// Validate merged configuration
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return cfg, nil
}

// LoadWithFlags loads configuration and applies flag overrides.
// Precedence: flags > env > file > defaults
func (l *Loader) LoadWithFlags(flags map[string]interface{}) (*ExtendedConfig, error) {
	// Load with env
	cfg, err := l.LoadWithEnv()
	if err != nil {
		return nil, err
	}

	// Apply flag overrides
	flagCfg, verbositySet := l.configFromFlags(flags)

	// Flags normally arrive already expanded by the shell, but a quoted or
	// script-supplied value reaches us verbatim. Expand the overlay before
	// merging, for the same reason the environment overlay is expanded first.
	if err := flagCfg.ExpandPaths(); err != nil {
		return nil, fmt.Errorf("expand flag configuration: %w", err)
	}

	cfg = mergeConfigsWithVerbosity(cfg, flagCfg, verbositySet)
	if dryRun, explicit := flags["dry-run"].(bool); explicit {
		cfg.Operations.DryRun = dryRun
	}

	// Validate again after flag overrides
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return cfg, nil
}

// splitEnvList splits a comma-separated environment value into its items,
// trimming surrounding whitespace and dropping empty entries.
func splitEnvList(value string) []string {
	parts := strings.Split(value, ",")
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			items = append(items, trimmed)
		}
	}
	return items
}

// configFromFlags creates partial config from flag map.
func (l *Loader) configFromFlags(flags map[string]interface{}) (*ExtendedConfig, bool) {
	cfg := createSparseConfig()

	verbositySet := applyFlagsToConfig(cfg, flags)

	return cfg, verbositySet
}

// createSparseConfig creates an empty config for flag merging. Verbosity -1
// is the "not set" sentinel.
func createSparseConfig() *ExtendedConfig {
	return &ExtendedConfig{Output: OutputConfig{Verbosity: -1}}
}

// applyFlagsToConfig maps command-line flags to configuration fields.
func applyFlagsToConfig(cfg *ExtendedConfig, flags map[string]interface{}) bool {
	verbositySet := false

	applyDirectoryFlags(cfg, flags)
	applyLoggingFlags(cfg, flags)
	verbositySet = applyOutputFlags(cfg, flags)

	return verbositySet
}

// applyDirectoryFlags applies directory-related flags.
func applyDirectoryFlags(cfg *ExtendedConfig, flags map[string]interface{}) {
	if val, ok := flags["dir"].(string); ok && val != "" {
		cfg.Directories.Package = val
	}
	if val, ok := flags["target"].(string); ok && val != "" {
		cfg.Directories.Target = val
	}
}

// applyLoggingFlags applies logging-related flags.
func applyLoggingFlags(cfg *ExtendedConfig, flags map[string]interface{}) {
	if val, ok := flags["log-json"].(bool); ok && val {
		cfg.Logging.Format = "json"
	}
}

// applyOutputFlags applies output-related flags and returns if verbosity was set.
func applyOutputFlags(cfg *ExtendedConfig, flags map[string]interface{}) bool {
	verbositySet := false

	if val, ok := flags["verbose"].(int); ok {
		cfg.Output.Verbosity = val
		verbositySet = true
	}
	if val, ok := flags["quiet"].(bool); ok && val {
		cfg.Output.Verbosity = 0
		verbositySet = true
	}
	if val, ok := flags["color"].(string); ok && val != "" {
		cfg.Output.Color = val
	}
	if val, ok := flags["format"].(string); ok && val != "" {
		cfg.Output.Format = val
	}

	return verbositySet
}

// mergeConfigsWithVerbosity merges configs with special handling for verbosity.
func mergeConfigsWithVerbosity(base, override *ExtendedConfig, verbosityExplicit bool) *ExtendedConfig {
	merged := *base

	mergeDirectories(&merged, override)
	mergeLogging(&merged, override)
	mergeSymlinks(&merged, override)
	mergeIgnore(&merged, override)
	mergeDotfile(&merged, override)
	mergeOutput(&merged, override, verbosityExplicit)
	mergeOperations(&merged, override)
	mergePackages(&merged, override)
	mergeDoctor(&merged, override)
	mergeExperimental(&merged, override)

	return &merged
}

// mergeDirectories merges directory configuration.
func mergeDirectories(merged *ExtendedConfig, override *ExtendedConfig) {
	if override.Directories.Package != "" {
		merged.Directories.Package = override.Directories.Package
	}
	if override.Directories.Target != "" {
		merged.Directories.Target = override.Directories.Target
	}
	if override.Directories.Manifest != "" {
		merged.Directories.Manifest = override.Directories.Manifest
	}
}

// mergeLogging merges logging configuration.
func mergeLogging(merged *ExtendedConfig, override *ExtendedConfig) {
	if override.Logging.Level != "" {
		merged.Logging.Level = override.Logging.Level
	}
	if override.Logging.Format != "" {
		merged.Logging.Format = override.Logging.Format
	}
	if override.Logging.Destination != "" {
		merged.Logging.Destination = override.Logging.Destination
	}
	if override.Logging.File != "" {
		merged.Logging.File = override.Logging.File
	}
}

// mergeSymlinks merges symlink configuration.
func mergeSymlinks(merged *ExtendedConfig, override *ExtendedConfig) {
	if override.Symlinks.Mode != "" {
		merged.Symlinks.Mode = override.Symlinks.Mode
	}
	if override.Symlinks.BackupSuffix != "" {
		merged.Symlinks.BackupSuffix = override.Symlinks.BackupSuffix
	}
	if override.Symlinks.Overwrite {
		merged.Symlinks.Overwrite = true
	}
	if override.Symlinks.Backup {
		merged.Symlinks.Backup = true
	}
}

// mergeIgnore merges ignore pattern configuration.
func mergeIgnore(merged *ExtendedConfig, override *ExtendedConfig) {
	if len(override.Ignore.Patterns) > 0 {
		merged.Ignore.Patterns = override.Ignore.Patterns
	}
	if len(override.Ignore.Overrides) > 0 {
		merged.Ignore.Overrides = override.Ignore.Overrides
	}
}

// mergeDotfile merges dotfile translation configuration.
func mergeDotfile(merged *ExtendedConfig, override *ExtendedConfig) {
	if override.Dotfile.Prefix != "" {
		merged.Dotfile.Prefix = override.Dotfile.Prefix
	}
}

// mergeOutput merges output configuration with special verbosity handling.
func mergeOutput(merged *ExtendedConfig, override *ExtendedConfig, verbosityExplicit bool) {
	if override.Output.Format != "" {
		merged.Output.Format = override.Output.Format
	}
	if override.Output.Color != "" {
		merged.Output.Color = override.Output.Color
	}
	if verbosityExplicit || override.Output.Verbosity >= 0 {
		merged.Output.Verbosity = override.Output.Verbosity
	}
	if override.Output.Width > 0 {
		merged.Output.Width = override.Output.Width
	}
}

// mergeOperations merges operation configuration.
func mergeOperations(merged *ExtendedConfig, override *ExtendedConfig) {
	if override.Operations.DryRun {
		merged.Operations.DryRun = true
	}
	if override.Operations.MaxParallel > 0 {
		merged.Operations.MaxParallel = override.Operations.MaxParallel
	}
}

// mergePackages merges package management configuration.
func mergePackages(merged *ExtendedConfig, override *ExtendedConfig) {
	if override.Packages.SortBy != "" {
		merged.Packages.SortBy = override.Packages.SortBy
	}
}

// mergeDoctor merges doctor configuration.
func mergeDoctor(merged *ExtendedConfig, override *ExtendedConfig) {
	if override.Doctor.AutoFix {
		merged.Doctor.AutoFix = true
	}
}

// mergeExperimental merges experimental feature configuration.
func mergeExperimental(merged *ExtendedConfig, override *ExtendedConfig) {
	if override.Experimental.Parallel {
		merged.Experimental.Parallel = true
	}
	if override.Experimental.Profiling {
		merged.Experimental.Profiling = true
	}
}

// LoadSources overlays the files in order, retaining which file or variable
// supplied each value. Omitted settings inherit the previous layer, including
// explicit false and zero values.
func (l *Loader) LoadSources(overlays ...string) (*ExtendedConfig, map[string]string, error) {
	cfg := DefaultExtended()
	source := make(map[string]string)
	for _, path := range append([]string{l.configPath}, overlays...) {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return nil, nil, err
		}
		v := viper.New()
		v.SetConfigFile(path)
		if err := v.ReadInConfig(); err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", path, err)
		}
		if err := v.Unmarshal(cfg); err != nil {
			return nil, nil, fmt.Errorf("load %s: %w", path, err)
		}
		for _, key := range Keys() {
			if v.IsSet(key) {
				source[key] = path
			}
		}
	}
	if err := cfg.ExpandPaths(); err != nil {
		return nil, nil, fmt.Errorf("expand config paths: %w", err)
	}
	if err := l.applyEnvOverrides(cfg, source); err != nil {
		return nil, nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, nil, fmt.Errorf("invalid configuration: %w", err)
	}
	return cfg, source, nil
}

// FileValues reads only the fields present in the selected document, without
// defaults, environment expansion or command-line overrides.
func FileValues(path string) (map[string]any, error) {
	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return v.AllSettings(), nil
}
