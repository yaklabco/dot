package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yaklabco/dot/internal/config"
	"gopkg.in/yaml.v3"
)

func TestWriter_WriteDefault(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{
		Format:          "yaml",
		IncludeComments: true,
	})
	require.NoError(t, err)

	// Verify file was created
	assert.FileExists(t, configPath)

	// Verify file permissions are secure (0600)
	info, err := os.Stat(configPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())

	// Verify content contains comments
	content, err := os.ReadFile(configPath)
	require.NoError(t, err)
	assert.Contains(t, string(content), "# Dot Configuration File")
	assert.Contains(t, string(content), "# Core Directories")
}

func TestWriter_WriteYAML(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	cfg := config.DefaultExtended()
	cfg.Directories.Package = "/test/dotfiles"
	cfg.Logging.Level = "DEBUG"

	writer := config.NewWriter(configPath)
	err := writer.Write(cfg, config.WriteOptions{
		Format:          "yaml",
		IncludeComments: false,
	})
	require.NoError(t, err)

	// Load and verify
	loaded, err := config.LoadExtendedFromFile(configPath)
	require.NoError(t, err)
	assert.Equal(t, "/test/dotfiles", loaded.Directories.Package)
	assert.Equal(t, "DEBUG", loaded.Logging.Level)
}

func TestWriter_WriteJSON(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.json")

	cfg := config.DefaultExtended()
	cfg.Symlinks.Mode = "absolute"
	cfg.Output.Color = "always"

	writer := config.NewWriter(configPath)
	err := writer.Write(cfg, config.WriteOptions{
		Format: "json",
	})
	require.NoError(t, err)

	// Load and verify
	loaded, err := config.LoadExtendedFromFile(configPath)
	require.NoError(t, err)
	assert.Equal(t, "absolute", loaded.Symlinks.Mode)
	assert.Equal(t, "always", loaded.Output.Color)
}

func TestWriter_WriteTOML(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	cfg := config.DefaultExtended()
	cfg.Operations.DryRun = true
	cfg.Packages.SortBy = "links"

	writer := config.NewWriter(configPath)
	err := writer.Write(cfg, config.WriteOptions{
		Format: "toml",
	})
	require.NoError(t, err)

	// Load and verify
	loaded, err := config.LoadExtendedFromFile(configPath)
	require.NoError(t, err)
	assert.True(t, loaded.Operations.DryRun)
	assert.Equal(t, "links", loaded.Packages.SortBy)
}

func TestWriter_Update(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	// Create initial config
	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{
		Format:          "yaml",
		IncludeComments: false,
	})
	require.NoError(t, err)

	// Update a value
	err = writer.Update("directories.package", "/new/dotfiles")
	require.NoError(t, err)

	// Load and verify
	loaded, err := config.LoadExtendedFromFile(configPath)
	require.NoError(t, err)
	assert.Equal(t, "/new/dotfiles", loaded.Directories.Package)
}

func TestWriter_UpdateNonExistentFile(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	// Update non-existent file should create it with default + update
	writer := config.NewWriter(configPath)
	err := writer.Update("logging.level", "DEBUG")
	require.NoError(t, err)

	// Load and verify
	loaded, err := config.LoadExtendedFromFile(configPath)
	require.NoError(t, err)
	assert.Equal(t, "DEBUG", loaded.Logging.Level)
}

func TestWriter_UpdateInvalidKey(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	// Try to update with invalid key
	err = writer.Update("invalid", "value")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid key")
}

func TestWriter_UpdateInvalidValue(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	// Try to update with invalid value
	err = writer.Update("logging.level", "INVALID")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid")
}

func TestWriter_CreateDirectory(t *testing.T) {
	tmpDir := t.TempDir()
	// Non-existent subdirectory
	configPath := filepath.Join(tmpDir, "subdir", "config.yaml")

	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{Format: "yaml"})
	require.NoError(t, err)

	// Verify directory was created
	assert.DirExists(t, filepath.Dir(configPath))
	assert.FileExists(t, configPath)
}

func TestWriter_WriteWithComments(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{
		Format:          "yaml",
		IncludeComments: true,
	})
	require.NoError(t, err)

	content, err := os.ReadFile(configPath)
	require.NoError(t, err)

	// Verify comments are present
	contentStr := string(content)
	assert.Contains(t, contentStr, "# Dot Configuration File")
	assert.Contains(t, contentStr, "# Core Directories")
	assert.Contains(t, contentStr, "# Package directory containing packages")
	assert.Contains(t, contentStr, "# Logging Configuration")
	assert.Contains(t, contentStr, "# Symlink Behavior")
}

func TestWriter_WriteWithoutComments(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	writer := config.NewWriter(configPath)
	err := writer.WriteDefault(config.WriteOptions{
		Format:          "yaml",
		IncludeComments: false,
	})
	require.NoError(t, err)

	content, err := os.ReadFile(configPath)
	require.NoError(t, err)

	// Parse as YAML to verify it's valid
	var parsed map[string]interface{}
	err = yaml.Unmarshal(content, &parsed)
	require.NoError(t, err)

	// Should have key sections
	assert.Contains(t, parsed, "directories")
	assert.Contains(t, parsed, "logging")
	assert.Contains(t, parsed, "symlinks")
}

func TestWriter_DetectFormat(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		expected string
	}{
		{"yaml extension", "/path/to/config.yaml", "yaml"},
		{"yml extension", "/path/to/config.yml", "yaml"},
		{"json extension", "/path/to/config.json", "json"},
		{"toml extension", "/path/to/config.toml", "toml"},
		{"no extension defaults to yaml", "/path/to/config", "yaml"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writer := config.NewWriter(tt.path)
			format := writer.DetectFormat()
			assert.Equal(t, tt.expected, format)
		})
	}
}

func TestWriter_UpdateCoercesCLIStrings(t *testing.T) {
	// dot config set delivers every value as a string; each typed field must
	// coerce it rather than type-assert it (issue #94).
	tests := []struct {
		key   string
		value string
		read  func(cfg *config.ExtendedConfig) interface{}
		want  interface{}
	}{
		{"symlinks.folding", "false", func(c *config.ExtendedConfig) interface{} { return c.Symlinks.Folding }, false},
		{"symlinks.overwrite", "true", func(c *config.ExtendedConfig) interface{} { return c.Symlinks.Overwrite }, true},
		{"symlinks.backup", "true", func(c *config.ExtendedConfig) interface{} { return c.Symlinks.Backup }, true},
		{"ignore.use_defaults", "false", func(c *config.ExtendedConfig) interface{} { return c.Ignore.UseDefaults }, false},
		{"dotfile.translate", "false", func(c *config.ExtendedConfig) interface{} { return c.Dotfile.Translate }, false},
		{"dotfile.package_name_mapping", "false", func(c *config.ExtendedConfig) interface{} { return c.Dotfile.PackageNameMapping }, false},
		{"output.progress", "false", func(c *config.ExtendedConfig) interface{} { return c.Output.Progress }, false},
		{"output.verbosity", "2", func(c *config.ExtendedConfig) interface{} { return c.Output.Verbosity }, 2},
		{"output.width", "120", func(c *config.ExtendedConfig) interface{} { return c.Output.Width }, 120},
		{"operations.dry_run", "true", func(c *config.ExtendedConfig) interface{} { return c.Operations.DryRun }, true},
		{"operations.atomic", "false", func(c *config.ExtendedConfig) interface{} { return c.Operations.Atomic }, false},
		{"operations.max_parallel", "4", func(c *config.ExtendedConfig) interface{} { return c.Operations.MaxParallel }, 4},
		{"packages.auto_discover", "false", func(c *config.ExtendedConfig) interface{} { return c.Packages.AutoDiscover }, false},
		{"packages.validate_names", "false", func(c *config.ExtendedConfig) interface{} { return c.Packages.ValidateNames }, false},
		{"doctor.auto_fix", "true", func(c *config.ExtendedConfig) interface{} { return c.Doctor.AutoFix }, true},
		{"doctor.check_manifest", "false", func(c *config.ExtendedConfig) interface{} { return c.Doctor.CheckManifest }, false},
		{"doctor.check_broken_links", "false", func(c *config.ExtendedConfig) interface{} { return c.Doctor.CheckBrokenLinks }, false},
		{"doctor.check_orphaned", "false", func(c *config.ExtendedConfig) interface{} { return c.Doctor.CheckOrphaned }, false},
		{"doctor.check_permissions", "false", func(c *config.ExtendedConfig) interface{} { return c.Doctor.CheckPermissions }, false},
		{"experimental.parallel", "true", func(c *config.ExtendedConfig) interface{} { return c.Experimental.Parallel }, true},
		{"experimental.profiling", "true", func(c *config.ExtendedConfig) interface{} { return c.Experimental.Profiling }, true},
		{"symlinks.backup_dir", "/set/backups", func(c *config.ExtendedConfig) interface{} { return c.Symlinks.BackupDir }, "/set/backups"},
		// A quoting accident must not change the outcome by type.
		{"symlinks.folding", " true ", func(c *config.ExtendedConfig) interface{} { return c.Symlinks.Folding }, true},
		{"output.width", " 120 ", func(c *config.ExtendedConfig) interface{} { return c.Output.Width }, 120},
	}

	for _, tt := range tests {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.yaml")
			writer := config.NewWriter(configPath)
			require.NoError(t, writer.WriteDefault(config.WriteOptions{Format: "yaml"}))

			require.NoError(t, writer.Update(tt.key, tt.value))

			loaded, err := config.LoadExtendedFromFile(configPath)
			require.NoError(t, err)
			assert.Equal(t, tt.want, tt.read(loaded))
		})
	}
}

func TestWriter_UpdateRejectsUnparsableStrings(t *testing.T) {
	tests := []struct {
		key   string
		value string
	}{
		{"symlinks.backup", "banana"},
		{"output.verbosity", "loud"},
		{"operations.max_parallel", "many"},
	}

	for _, tt := range tests {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.yaml")
			writer := config.NewWriter(configPath)
			require.NoError(t, writer.WriteDefault(config.WriteOptions{Format: "yaml"}))

			err := writer.Update(tt.key, tt.value)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.key)
		})
	}
}

func TestWriter_UpdateUnknownFieldNamesTheField(t *testing.T) {
	// An unknown field must be reported as unknown, not as a value error.
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	writer := config.NewWriter(configPath)
	require.NoError(t, writer.WriteDefault(config.WriteOptions{Format: "yaml"}))

	for _, key := range []string{"doctor.bogus", "experimental.bogus"} {
		err := writer.Update(key, "banana")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown field: "+key)
	}
}

func TestWriterUpdatePreservesUnrelatedSettings(t *testing.T) {
	for ext, content := range map[string]string{
		"yaml": "# local note\noutput:\n  width: 80 # width note\ncustom:\n  unicode: café\n",
		"toml": "# local note\n[output]\nwidth = 80 # width note\n[custom]\nunicode = 'café'\n",
		"json": `{"output":{"width":80},"custom":{"unicode":"café","large":1234567890123456789}}`,
	} {
		t.Run(ext, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config."+ext)
			require.NoError(t, os.WriteFile(path, []byte(content), 0600))
			w := config.NewWriter(path)
			require.NoError(t, w.Update("output.width", "97"))
			require.NoError(t, w.Update("output.color", "always"))
			require.NoError(t, w.Update("dotfile.translate", "false"))
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Contains(t, string(got), "café")
			if ext == "json" {
				require.Contains(t, string(got), "1234567890123456789")
			} else {
				require.Contains(t, string(got), "# local note")
				require.Contains(t, string(got), "# width note")
			}
			require.NotContains(t, string(got), "directories")
			cfg, err := config.LoadExtendedFromFile(path)
			require.NoError(t, err)
			require.Equal(t, 97, cfg.Output.Width)
			require.Equal(t, "always", cfg.Output.Color)
			require.False(t, cfg.Dotfile.Translate)
		})
	}
}

func TestUpgradeEveryFormatRemainsReadable(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, ext := range []string{"json", "toml", "yaml"} {
		t.Run(ext, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config."+ext)
			writer := config.NewWriter(path)
			require.NoError(t, writer.WriteDefault(config.WriteOptions{Format: ext}))
			require.NoError(t, writer.Update("output.width", "123"))
			_, err := config.UpgradeConfig(path, true)
			require.NoError(t, err)
			cfg, err := config.LoadExtendedFromFile(path)
			require.NoError(t, err)
			require.Equal(t, 123, cfg.Output.Width)
		})
	}
}

func TestWriterRejectsUnreadableEditBeforeReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	original := []byte("output:\n  width: 71\n")
	require.NoError(t, os.WriteFile(path, original, 0600))
	err := config.NewWriter(path).Update("directories.target", "$DOT_UNDEFINED_TARGET_TEST")
	require.ErrorContains(t, err, "DOT_UNDEFINED_TARGET_TEST")
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, original, got)
}
