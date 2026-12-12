package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yaklabco/dot/internal/cli/render"
	"github.com/yaklabco/dot/internal/config"
)

func TestConfigCommand_Init(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	// Set DOT_CONFIG to use temp directory
	os.Setenv("DOT_CONFIG", configPath)
	defer os.Unsetenv("DOT_CONFIG")

	// Run init
	err := runConfigInit(newConfigInitCommand(), false, "yaml")
	require.NoError(t, err)

	// Verify file was created
	assert.FileExists(t, configPath)

	// Verify file has correct permissions
	info, err := os.Stat(configPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())

	// Verify content is valid
	cfg, err := config.LoadExtendedFromFile(configPath)
	require.NoError(t, err)
	assert.NotNil(t, cfg)
}

func TestGetConfigValue(t *testing.T) {
	cfg := &config.ExtendedConfig{
		Directories: config.DirectoriesConfig{
			Package:  "/test/package",
			Target:   "/test/target",
			Manifest: "/test/manifest",
		},
		Logging: config.LoggingConfig{
			Level:       "INFO",
			Format:      "text",
			Destination: "stderr",
		},
		Symlinks: config.SymlinksConfig{
			Mode:         "relative",
			BackupSuffix: ".bak",
			BackupDir:    "/test/backup",
		},
		Dotfile: config.DotfileConfig{
			Prefix: "dot-",
		},
		Output: config.OutputConfig{
			Format: "text",
			Color:  "auto",
		},
		Packages: config.PackagesConfig{
			SortBy: "name",
		},
	}

	tests := []struct {
		key      string
		expected string
		wantErr  bool
	}{
		{"directories.package", "/test/package", false},
		{"directories.target", "/test/target", false},
		{"directories.manifest", "/test/manifest", false},
		{"logging.level", "INFO", false},
		{"logging.format", "text", false},
		{"logging.destination", "stderr", false},
		{"symlinks.mode", "relative", false},
		{"symlinks.backup_suffix", ".bak", false},
		{"symlinks.backup_dir", "/test/backup", false},
		{"dotfile.prefix", "dot-", false},
		{"output.format", "text", false},
		{"output.color", "auto", false},
		{"packages.sort_by", "name", false},
		{"unknown.key", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			value, err := getConfigValue(cfg, tt.key)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expected, value)
			}
		})
	}
}

func TestConfigCommand_InitForce(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	os.Setenv("DOT_CONFIG", configPath)
	defer os.Unsetenv("DOT_CONFIG")

	// Create initial config
	err := runConfigInit(newConfigInitCommand(), false, "yaml")
	require.NoError(t, err)

	// Try to init again without force - should fail
	err = runConfigInit(newConfigInitCommand(), false, "yaml")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "already exists")

	// Init with force - should succeed
	err = runConfigInit(newConfigInitCommand(), true, "yaml")
	assert.NoError(t, err)
}

func TestConfigCommand_Get(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	// Create config file
	cfg := config.DefaultExtended()
	cfg.Directories.Package = "/test/dotfiles"
	cfg.Logging.Level = "DEBUG"

	writer := config.NewWriter(configPath)
	err := writer.Write(cfg, config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	os.Setenv("DOT_CONFIG", configPath)
	defer os.Unsetenv("DOT_CONFIG")

	// Test get
	value, err := getConfigValue(cfg, "directories.package")
	require.NoError(t, err)
	assert.Equal(t, "/test/dotfiles", value)

	value, err = getConfigValue(cfg, "logging.level")
	require.NoError(t, err)
	assert.Equal(t, "DEBUG", value)
}

func TestConfigCommand_GetUnknownKey(t *testing.T) {
	cfg := config.DefaultExtended()

	_, err := getConfigValue(cfg, "invalid.key")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unknown config key")
}

func TestConfigCommand_Set(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	os.Setenv("DOT_CONFIG", configPath)
	defer os.Unsetenv("DOT_CONFIG")

	// Create initial config
	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	// Set a value
	err = runConfigSet(newConfigSetCommand(), "directories.package", "/new/dotfiles")
	require.NoError(t, err)

	// Verify value was set
	loader := config.NewLoader("dot", configPath)
	cfg, err := loader.Load()
	require.NoError(t, err)
	assert.Equal(t, "/new/dotfiles", cfg.Directories.Package)
}

func TestConfigCommand_Path(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	os.Setenv("DOT_CONFIG", configPath)
	defer os.Unsetenv("DOT_CONFIG")

	// Should not error even if file doesn't exist
	err := runConfigPath(newConfigPathCommand())
	assert.NoError(t, err)
}

func TestConfigCommand_Structure(t *testing.T) {
	cmd := newConfigCommand()

	assert.Equal(t, "config", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
	assert.NotEmpty(t, cmd.Long)

	// Verify subcommands exist
	subcommands := cmd.Commands()
	assert.GreaterOrEqual(t, len(subcommands), 5) // init, get, set, list, path
}

func TestConfigCommand_HasRequiredSubcommands(t *testing.T) {
	cmd := newConfigCommand()

	commands := cmd.Commands()
	subcommandNames := make([]string, 0, len(commands))
	for _, subcmd := range commands {
		subcommandNames = append(subcommandNames, subcmd.Name())
	}

	assert.Contains(t, subcommandNames, "init")
	assert.Contains(t, subcommandNames, "get")
	assert.Contains(t, subcommandNames, "set")
	assert.Contains(t, subcommandNames, "list")
	assert.Contains(t, subcommandNames, "path")
}

func TestConfigCommand_List_DisplaysAllSections(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	os.Setenv("DOT_CONFIG", configPath)
	defer os.Unsetenv("DOT_CONFIG")

	// Create a config file with custom values
	cfg := config.DefaultExtended()
	cfg.Directories.Package = "/test/dotfiles"
	cfg.Logging.Level = "DEBUG"
	cfg.Symlinks.Mode = "absolute"
	cfg.Ignore.UseDefaults = false
	cfg.Dotfile.Translate = false
	cfg.Output.Format = "json"
	cfg.Operations.DryRun = true
	cfg.Packages.SortBy = "date"
	cfg.Doctor.AutoFix = true
	cfg.Experimental.Parallel = true

	writer := config.NewWriter(configPath)
	err := writer.Write(cfg, config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	// Load the config using the list command
	loader := config.NewLoader("dot", configPath)
	loadedCfg, err := loader.LoadWithEnv()
	require.NoError(t, err)

	// Verify all sections are present in loaded config
	assert.Equal(t, "/test/dotfiles", loadedCfg.Directories.Package)
	assert.Equal(t, "DEBUG", loadedCfg.Logging.Level)
	assert.Equal(t, "absolute", loadedCfg.Symlinks.Mode)
	assert.False(t, loadedCfg.Ignore.UseDefaults)
	assert.False(t, loadedCfg.Dotfile.Translate)
	assert.Equal(t, "json", loadedCfg.Output.Format)
	assert.True(t, loadedCfg.Operations.DryRun)
	assert.Equal(t, "date", loadedCfg.Packages.SortBy)
	assert.True(t, loadedCfg.Doctor.AutoFix)
	assert.True(t, loadedCfg.Experimental.Parallel)
}

func TestConfigCommand_List_DisplaysDefaults(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	os.Setenv("DOT_CONFIG", configPath)
	defer os.Unsetenv("DOT_CONFIG")

	// Create config with defaults
	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	loader := config.NewLoader("dot", configPath)
	cfg, err := loader.LoadWithEnv()
	require.NoError(t, err)

	// Verify defaults are loaded correctly
	assert.NotNil(t, cfg)
	assert.Equal(t, ".", cfg.Directories.Package)
	assert.Equal(t, "INFO", cfg.Logging.Level)
	assert.Equal(t, "relative", cfg.Symlinks.Mode)
	assert.True(t, cfg.Ignore.UseDefaults)
	assert.True(t, cfg.Dotfile.Translate)
	assert.Equal(t, "text", cfg.Output.Format)
	assert.False(t, cfg.Operations.DryRun)
	assert.Equal(t, "name", cfg.Packages.SortBy)
	assert.False(t, cfg.Doctor.AutoFix)
	assert.False(t, cfg.Experimental.Parallel)
}

func TestGetValidConfigKeys(t *testing.T) {
	keys := getValidConfigKeys()

	// Verify keys are returned
	assert.NotEmpty(t, keys)

	// Verify specific keys are present
	expectedKeys := []string{
		"directories.package",
		"directories.target",
		"directories.manifest",
		"logging.level",
		"logging.format",
		"logging.destination",
		"symlinks.mode",
		"symlinks.backup_suffix",
		"symlinks.backup_dir",
		"dotfile.prefix",
		"dotfile.translate",
		"dotfile.package_name_mapping",
		"output.format",
		"output.color",
		"packages.sort_by",
	}

	for _, expected := range expectedKeys {
		assert.Contains(t, keys, expected)
	}
}

func TestConfigGetValue_DotfileTranslateAndPackageNameMapping(t *testing.T) {
	cfg := &config.ExtendedConfig{
		Dotfile: config.DotfileConfig{
			Translate:          false,
			Prefix:             "dot-",
			PackageNameMapping: true,
		},
	}

	val, err := getConfigValue(cfg, "dotfile.translate")
	require.NoError(t, err)
	assert.Equal(t, "false", val)

	val, err = getConfigValue(cfg, "dotfile.package_name_mapping")
	require.NoError(t, err)
	assert.Equal(t, "true", val)
}

func TestConfigSet_DotfilePackageNameMapping(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	os.Setenv("DOT_CONFIG", configPath)
	defer os.Unsetenv("DOT_CONFIG")

	// Create initial config
	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	// Set package_name_mapping to false
	err = runConfigSet(newConfigSetCommand(), "dotfile.package_name_mapping", "false")
	require.NoError(t, err)

	// Verify value was set
	loader := config.NewLoader("dot", configPath)
	cfg, err := loader.Load()
	require.NoError(t, err)
	assert.False(t, cfg.Dotfile.PackageNameMapping)
}

func TestConfigGetCommand_Completion(t *testing.T) {
	cmd := newConfigGetCommand()

	// Verify ValidArgsFunction is set
	assert.NotNil(t, cmd.ValidArgsFunction)

	// Test completion function
	completions, directive := cmd.ValidArgsFunction(cmd, []string{}, "")

	// Should return all valid config keys
	assert.NotEmpty(t, completions)
	assert.Contains(t, completions, "directories.package")
	assert.Contains(t, completions, "logging.level")
	assert.Contains(t, completions, "output.format")

	// Should use NoFileComp directive (don't complete file names)
	assert.Equal(t, 4, int(directive))
}

func TestConfigSetCommand_Completion(t *testing.T) {
	cmd := newConfigSetCommand()

	// Verify ValidArgsFunction is set
	assert.NotNil(t, cmd.ValidArgsFunction)

	// Test completion for first argument (key)
	completions, directive := cmd.ValidArgsFunction(cmd, []string{}, "")

	// Should return all valid config keys
	assert.NotEmpty(t, completions)
	assert.Contains(t, completions, "directories.package")
	assert.Contains(t, completions, "logging.level")

	// Should use NoFileComp directive
	assert.Equal(t, 4, int(directive))

	// Test completion for second argument (value) - finite choices come from the config schema
	completions, directive = cmd.ValidArgsFunction(cmd, []string{"logging.level"}, "")

	assert.ElementsMatch(t, []string{"DEBUG", "INFO", "WARN", "ERROR"}, completions)
	assert.Equal(t, 4, int(directive)) // NoFileComp
}

func TestFormatBool(t *testing.T) {
	c := render.NewColorizer(false)

	// Test true
	result := formatBool(true, c)
	assert.Contains(t, result, "true")

	// Test false
	result = formatBool(false, c)
	assert.Contains(t, result, "false")
}

func TestFormatSlice(t *testing.T) {
	c := render.NewColorizer(false)

	tests := []struct {
		name     string
		slice    []string
		expected string
	}{
		{
			name:     "empty slice",
			slice:    []string{},
			expected: "none",
		},
		{
			name:     "single item",
			slice:    []string{"item1"},
			expected: "item1",
		},
		{
			name:     "multiple items",
			slice:    []string{"item1", "item2", "item3"},
			expected: "item1, item2, item3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatSlice(tt.slice, c)
			assert.Contains(t, result, tt.expected)
		})
	}
}

func TestConfigListCommand_HasFormatFlag(t *testing.T) {
	cmd := newConfigListCommand()

	flag := cmd.Flags().Lookup("format")
	require.NotNil(t, flag, "config list command should have --format flag")
	assert.Equal(t, "text", flag.DefValue, "default format should be text")
}

func TestConfigListCommand_JsonFormat(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	cfg := config.DefaultExtended()
	cfg.Directories.Package = "/my/dotfiles"
	writer := config.NewWriter(configPath)
	err := writer.Write(cfg, config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	t.Setenv("DOT_CONFIG", configPath)

	cmd := newConfigListCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--format", "json"})

	err = cmd.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, `"directories"`)
	assert.Contains(t, output, `/my/dotfiles`)
}

func TestConfigListCommand_YamlFormat(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	cfg := config.DefaultExtended()
	cfg.Logging.Level = "DEBUG"
	writer := config.NewWriter(configPath)
	err := writer.Write(cfg, config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	t.Setenv("DOT_CONFIG", configPath)

	cmd := newConfigListCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--format", "yaml"})

	err = cmd.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "directories:")
	assert.Contains(t, output, "DEBUG")
}

func TestRunConfigListCmd(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	// Create a minimal config file
	cfg := config.DefaultExtended()
	writer := config.NewWriter(configPath)
	err := writer.Write(cfg, config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	// Set DOT_CONFIG to use temp directory
	os.Setenv("DOT_CONFIG", configPath)
	defer os.Unsetenv("DOT_CONFIG")

	// Create command
	cmd := newConfigListCommand()

	// Test execution doesn't error
	err = runConfigListCmd(cmd, []string{})
	assert.NoError(t, err)
}

func TestConfigCommand_EveryCompletedKeyRoundTrips(t *testing.T) {
	// Shell completion offers getValidConfigKeys() for BOTH get and set, so
	// every completed key must survive set -> load -> get (issue #94: the
	// getter and setter hand-lists had drifted, so freshly set keys read
	// back as unknown). Driving the loop from getValidConfigKeys keeps the
	// invariant self-maintaining: a new getter without a matching setter
	// (or sample here) fails this test instead of failing users.
	samples := map[string]string{
		"directories.package":            "/set/pkgs",
		"directories.target":             "/set/target",
		"directories.manifest":           "/set/manifest",
		"logging.level":                  "DEBUG",
		"logging.format":                 "json",
		"logging.destination":            "stdout",
		"logging.file":                   "/set/dot.log",
		"symlinks.mode":                  "absolute",
		"symlinks.folding":               "true",
		"symlinks.overwrite":             "true",
		"symlinks.backup":                "true",
		"symlinks.backup_suffix":         ".orig",
		"symlinks.backup_dir":            "/set/backups",
		"ignore.use_defaults":            "false",
		"ignore.patterns":                "*.log,cache",
		"ignore.overrides":               "keep,also",
		"dotfile.translate":              "false",
		"dotfile.prefix":                 "custom-",
		"dotfile.package_name_mapping":   "false",
		"output.format":                  "json",
		"output.color":                   "always",
		"output.progress":                "false",
		"output.verbosity":               "2",
		"output.width":                   "120",
		"operations.dry_run":             "true",
		"operations.atomic":              "false",
		"operations.max_parallel":        "4",
		"packages.sort_by":               "links",
		"packages.auto_discover":         "false",
		"packages.validate_names":        "false",
		"doctor.auto_fix":                "true",
		"doctor.check_manifest":          "false",
		"doctor.check_broken_links":      "false",
		"doctor.check_orphaned":          "false",
		"doctor.check_permissions":       "false",
		"experimental.parallel":          "true",
		"experimental.profiling":         "true",
		"ignore.per_package_ignore":      "false",
		"ignore.max_file_size":           "9876543210",
		"ignore.interactive_large_files": "false",
		"output.table_style":             "simple",
		"update.check_on_startup":        "true",
		"update.check_frequency":         "48",
		"update.package_manager":         "manual",
		"update.repository":              "someone/dot",
		"update.include_prerelease":      "true",
		"network.http_proxy":             "http://proxy.test",
		"network.https_proxy":            "https://proxy.test",
		"network.no_proxy":               "localhost",
		"network.timeout":                "35",
		"network.connect_timeout":        "15",
		"network.tls_timeout":            "7",
	}

	require.Len(t, getValidConfigKeys(), len(samples))
	for _, key := range getValidConfigKeys() {
		t.Run(key, func(t *testing.T) {
			sample, ok := samples[key]
			require.True(t, ok, "key %s is offered for completion but has no sample here; add one and make sure config set accepts it", key)

			configPath := filepath.Join(t.TempDir(), "config.yaml")
			writer := config.NewWriter(configPath)
			require.NoError(t, writer.WriteDefault(config.WriteOptions{Format: "yaml"}))

			require.NoError(t, writer.Update(key, sample), "config set rejects a key it offers for completion")

			loaded, err := config.LoadExtendedFromFile(configPath)
			require.NoError(t, err)

			got, err := getConfigValue(loaded, key)
			require.NoError(t, err, "config get rejects a key it offers for completion")
			assert.Equal(t, sample, got)
		})
	}
}

func TestConfigCommand_GetRendersTypedValues(t *testing.T) {
	cfg := config.DefaultExtended()
	cfg.Symlinks.Backup = true
	cfg.Output.Verbosity = 2
	cfg.Ignore.Patterns = []string{"*.log", "cache"}

	tests := []struct {
		key      string
		expected string
	}{
		{"symlinks.backup", "true"},
		{"output.verbosity", "2"},
		{"ignore.patterns", "*.log,cache"},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			value, err := getConfigValue(cfg, tt.key)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, value)
		})
	}
}

func TestConfigListTextDisplaysAllSections(t *testing.T) {
	path := isolatedConfig(t)
	cfg := config.DefaultExtended()
	cfg.Directories.Manifest = "/tmp/manifest.json"
	cfg.Logging.File = "/tmp/dot.log"
	cfg.Symlinks.BackupDir = "/tmp/backups"
	cfg.Ignore.Patterns = []string{"*.log", "*.tmp"}
	cfg.Ignore.Overrides = []string{"!important.log"}
	cfg.Output.Verbosity = 2
	require.NoError(t, config.NewWriter(path).Write(cfg, config.WriteOptions{Format: "yaml"}))
	out, _, err := runSettingsCLI("config", "list")
	require.NoError(t, err)
	for _, want := range []string{"manifest.json", "/tmp/dot.log", "/tmp/backups", "INFO", "stderr", "relative", "true", "false", ".bak", "*.log", "*.tmp", "!important.log", "dot-", "text", "auto", "2"} {
		require.Contains(t, out, want)
	}
	for _, key := range config.Keys() {
		require.Contains(t, out, key)
	}
}
