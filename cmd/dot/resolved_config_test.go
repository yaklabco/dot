package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func isolatedConfig(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Chdir(tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("DOT_CONFIG", "")
	t.Setenv("DOT_PACKAGE_DIR", "")
	return filepath.Join(tmp, "config", "dot", "config.yaml")
}

func runSettingsCLI(args ...string) (string, string, error) {
	root := NewRootCommand("dev", "", "")
	var out, diag bytes.Buffer
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&diag)
	err := root.Execute()
	return out.String(), diag.String(), err
}

func TestManageHonorsConfiguredDryRun(t *testing.T) {
	for _, tc := range []struct {
		name, file, env string
		args            []string
		apply           bool
	}{
		{"default", "false", "", nil, true},
		{"file", "true", "", nil, false},
		{"env", "false", "true", nil, false},
		{"env overrides file", "true", "false", nil, true},
		{"explicit false", "true", "true", []string{"--dry-run=false"}, true},
		{"explicit true", "false", "false", []string{"-n"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := isolatedConfig(t)
			t.Setenv("DOT_OPERATIONS_DRY_RUN", tc.env)
			require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0700))
			require.NoError(t, os.WriteFile(settings, []byte("operations:\n  dry_run: "+tc.file+"\n"), 0600))
			require.NoError(t, os.MkdirAll("repo/dot-vim", 0700))
			require.NoError(t, os.WriteFile("repo/dot-vim/vimrc", []byte("set number"), 0600))
			_, _, err := runSettingsCLI(append(tc.args, "-d", "repo", "manage", "dot-vim")...)
			require.NoError(t, err)
			if tc.apply {
				require.FileExists(t, ".vim/vimrc")
			} else {
				require.NoDirExists(t, ".vim")
				require.NoDirExists(t, "data")
			}
		})
	}
}

func TestConfigValueCompletion(t *testing.T) {
	isolatedConfig(t)
	for key, values := range map[string][]string{
		"operations.dry_run":     {"true", "false"},
		"output.table_style":     {"default", "simple"},
		"update.package_manager": {"pacman", "manual"},
	} {
		out, _, err := runSettingsCLI("__complete", "config", "set", key, "")
		require.NoError(t, err)
		for _, value := range values {
			require.Contains(t, out, value)
		}
	}
}

func TestPackageSettingsAtResolvedRoot(t *testing.T) {
	for _, mode := range []string{"cwd", "parent", "DOT_PACKAGE_DIR", "dot", "absolute", "user"} {
		t.Run(mode, func(t *testing.T) {
			user := isolatedConfig(t)
			root := filepath.Join(os.Getenv("HOME"), "repo")
			child := filepath.Join(root, "vim")
			repo := filepath.Join(root, ".config", "dot", "config.yaml")
			require.NoError(t, os.MkdirAll(filepath.Dir(user), 0700))
			require.NoError(t, os.MkdirAll(filepath.Dir(repo), 0700))
			require.NoError(t, os.MkdirAll(child, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(root, ".dotbootstrap.yaml"), nil, 0600))
			require.NoError(t, os.WriteFile(filepath.Join(child, ".vimrc"), []byte("set number"), 0600))
			require.NoError(t, os.WriteFile(repo, []byte("dotfile:\n  package_name_mapping: false\n"), 0600))
			require.NoError(t, os.WriteFile(user, []byte("directories:\n  target: /does/not/exist\n  package: "+root+"\noperations:\n  dry_run: true\n"), 0600))
			args := []string{"--target", os.Getenv("HOME")}
			switch mode {
			case "parent":
				t.Chdir(child)
			case "cwd":
				t.Chdir(root)
			case "DOT_PACKAGE_DIR":
				t.Setenv("DOT_PACKAGE_DIR", root)
			case "dot":
				t.Chdir(root)
				t.Setenv("DOT_PACKAGE_DIR", child)
				args = append(args, "--dir", ".")
			case "absolute":
				args = append(args, "--dir", root)
			}
			out, _, err := runSettingsCLI(append(args, "config", "list", "--format", "json")...)
			require.NoError(t, err)
			require.Contains(t, out, `"package_name_mapping": false`)
			require.Contains(t, out, `"dry_run": true`)
			require.Contains(t, out, `"target": "`+os.Getenv("HOME")+`"`)
			require.Contains(t, out, `"package": "`+root+`"`)
			_, _, err = runSettingsCLI(append(args, "--dry-run=false", "manage", "vim")...)
			require.NoError(t, err)
			require.FileExists(t, filepath.Join(os.Getenv("HOME"), ".vimrc"))
			require.NoDirExists(t, filepath.Join(os.Getenv("HOME"), "vim"))
		})
	}
}

func TestConfigDiscovery(t *testing.T) {
	for _, format := range []string{"json", "toml"} {
		t.Run(format, func(t *testing.T) {
			yamlPath := isolatedConfig(t)
			path := filepath.Join(filepath.Dir(yamlPath), "config."+format)
			_, _, err := runSettingsCLI("config", "init", "--format", format)
			require.NoError(t, err)
			out, _, err := runSettingsCLI("config", "path")
			require.NoError(t, err)
			require.Contains(t, out, path)
			_, _, err = runSettingsCLI("config", "set", "output.width", "91")
			require.NoError(t, err)
			require.NoFileExists(t, yamlPath)
			require.NoError(t, os.WriteFile(yamlPath, nil, 0600))
			_, _, err = runSettingsCLI("config", "get", "output.width")
			require.ErrorContains(t, err, "DOT_CONFIG")
			t.Setenv("DOT_CONFIG", path)
			out, _, err = runSettingsCLI("config", "get", "output.width")
			require.NoError(t, err)
			require.Equal(t, "91\n", out)
		})
	}
}

func TestConfigRepoInitIndependentOfDOTConfig(t *testing.T) {
	user := isolatedConfig(t)
	t.Setenv("DOT_CONFIG", user)
	_, _, err := runSettingsCLI("--dir", "repo", "config", "init", "--scope", "repo", "--format", "json")
	require.NoError(t, err)
	require.FileExists(t, "repo/.config/dot/config.json")
	require.NoFileExists(t, user)
}

func TestCloneResolvesUserBeforeRepository(t *testing.T) {
	isolatedConfig(t)
	require.NoError(t, os.MkdirAll("repo/.config/dot", 0700))
	require.NoError(t, os.WriteFile("repo/.config/dot/config.yaml", []byte("directories: {target: other}"), 0600))
	cmd, _, err := NewRootCommand("dev", "", "").Find([]string{"clone"})
	require.NoError(t, err)
	s, err := resolveSettings(&CLIFlags{packageDir: "repo"}, cmd, "")
	require.NoError(t, err)
	require.Equal(t, os.Getenv("HOME"), s.cfg.Directories.Target)
}

func TestConfigPreviewsHaveNoSideEffects(t *testing.T) {
	for _, tc := range [][]string{{"init", "--force"}, {"set", "output.width", "88"}, {"upgrade", "--yes"}} {
		t.Run(tc[0], func(t *testing.T) {
			path := isolatedConfig(t)
			if tc[0] == "upgrade" {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
				require.NoError(t, os.WriteFile(path, []byte("output: {width: 91}\n"), 0600))
			}
			out, _, err := runSettingsCLI(append([]string{"--dry-run", "config"}, tc...)...)
			require.NoError(t, err)
			if tc[0] == "upgrade" {
				content, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, "output: {width: 91}\n", string(content))
				require.NoDirExists(t, filepath.Join(filepath.Dir(path), "backups"))
			} else {
				require.NoDirExists(t, os.Getenv("XDG_CONFIG_HOME"))
			}
			require.Contains(t, out, path)
			require.Contains(t, out, "Would")
		})
	}
}

func TestConfigBatch(t *testing.T) {
	isolatedConfig(t)
	out, _, err := runSettingsCLI("--batch", "config", "init")
	require.NoError(t, err)
	require.Empty(t, out)
	_, _, err = runSettingsCLI("--batch", "config", "upgrade")
	require.ErrorContains(t, err, "--yes")
	out, _, err = runSettingsCLI("--batch", "config", "get", "operations.dry_run")
	require.NoError(t, err)
	require.Equal(t, "false\n", out)
}

func TestConfigScopesAndOrigins(t *testing.T) {
	user := isolatedConfig(t)
	repo := filepath.Join(os.Getenv("HOME"), "repo", ".config", "dot", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(repo), 0700))
	require.NoError(t, os.WriteFile(repo, []byte("dotfile: {package_name_mapping: false}\n"), 0600))
	cmd := func(args ...string) (string, string) {
		t.Helper()
		out, diag, err := runSettingsCLI(append([]string{"--dir", "repo", "--target", "dest", "config"}, args...)...)
		require.NoError(t, err)
		return out, diag
	}
	out, _ := cmd("path")
	require.Contains(t, out, "Active")
	require.Contains(t, out, repo)
	require.Contains(t, out, "Writable")
	require.Contains(t, out, user)
	_, diag := cmd("set", "dotfile.package_name_mapping", "true")
	require.Contains(t, diag, repo)
	out, _ = cmd("get", "dotfile.package_name_mapping", "--show-origin")
	require.Contains(t, out, repo)
	require.Contains(t, out, "false")
	out, _ = cmd("get", "dotfile.package_name_mapping", "--file-only")
	require.Equal(t, "true\n", out)
	out, _ = cmd("list", "--file-only", "-f", "json")
	require.JSONEq(t, `{"dotfile":{"package_name_mapping":true}}`, out)
	cmd("set", "--scope", "repo", "dotfile.package_name_mapping", "true")
	out, _ = cmd("get", "dotfile.package_name_mapping")
	require.Equal(t, "true\n", out)
	out, _ = cmd("get", "directories.target", "--show-origin")
	require.Contains(t, out, "--target")
	require.Contains(t, out, filepath.Join(os.Getenv("HOME"), "dest"))
	t.Setenv("DOT_OUTPUT_WIDTH", "111")
	out, _ = cmd("list")
	for _, want := range []string{"update.repository", "network.timeout", "DOT_OUTPUT_WIDTH", "--target", "--dir", "unsupported"} {
		require.Contains(t, out, want)
	}
}

func TestConfigGeneratedCommentsDescribeUnsupportedFolding(t *testing.T) {
	path := isolatedConfig(t)
	_, _, err := runSettingsCLI("config", "init")
	require.NoError(t, err)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(got), "folding is deprecated")
}

func TestConfigFoldingDefaultsOffAndKeepsLegacyTrue(t *testing.T) {
	for _, format := range []string{"yaml", "toml", "json"} {
		t.Run(format, func(t *testing.T) {
			isolatedConfig(t)
			t.Setenv("DOT_SYMLINKS_FOLDING", "")
			out, _, err := runSettingsCLI("config", "get", "symlinks.folding")
			require.NoError(t, err)
			require.Equal(t, "false\n", out)
			_, _, err = runSettingsCLI("config", "init", "--format", format)
			require.NoError(t, err)
			out, _, err = runSettingsCLI("config", "get", "symlinks.folding", "--file-only")
			require.NoError(t, err)
			require.Equal(t, "false\n", out)
			_, diag, err := runSettingsCLI("config", "set", "symlinks.folding", "true")
			require.NoError(t, err)
			require.Contains(t, diag, "deprecated and unsupported")
			_, _, err = runSettingsCLI("config", "upgrade", "--yes")
			require.NoError(t, err)
			out, _, err = runSettingsCLI("config", "get", "symlinks.folding", "--file-only")
			require.NoError(t, err)
			require.Equal(t, "true\n", out)
		})
	}
}

func TestConfigSetRepositoryRootCannotRedirectItself(t *testing.T) {
	isolatedConfig(t)
	_, diag, err := runSettingsCLI("config", "set", "--scope", "repo", "directories.package", "/tmp/another-repo")
	require.NoError(t, err)
	require.Contains(t, diag, "directories.package")
	require.Contains(t, diag, "--scope user")
}

func TestInvalidConfigInputsAreRejectedBeforeWrites(t *testing.T) {
	for _, tc := range [][]string{
		{"config", "init", "extra"}, {"config", "nonsense"}, {"config", "list", "extra"},
		{"config", "path", "extra"}, {"config", "upgrade", "extra", "--yes"},
		{"config", "list", "--format", "junk"}, {"config", "set", "output.table_style", "junk"},
		{"config", "set", "ignore.max_file_size", "--", "-3"},
		{"--max-file-size=-9MB", "config", "init"},
		{"--max-file-size=1GB garbage", "config", "init"},
		{"--max-file-size=999999999TB", "config", "init"},
		{"--max-file-size=NaNMB", "config", "init"},
	} {
		t.Run(strings.Join(tc, "_"), func(t *testing.T) {
			path := isolatedConfig(t)
			_, _, err := runSettingsCLI(tc...)
			require.Error(t, err)
			require.NoFileExists(t, path)
		})
	}
}

func TestConfigOriginIsStableWithEffectiveFlags(t *testing.T) {
	isolatedConfig(t)
	t.Setenv("DOT_OPERATIONS_DRY_RUN", "true")
	t.Setenv("DOT_OUTPUT_VERBOSITY", "2")
	t.Setenv("DOT_LOGGING_FORMAT", "json")
	for key, origin := range map[string]string{
		"operations.dry_run":        "DOT_OPERATIONS_DRY_RUN",
		"output.verbosity":          "DOT_OUTPUT_VERBOSITY",
		"logging.format":            "DOT_LOGGING_FORMAT",
		"ignore.max_file_size":      "--max-file-size",
		"ignore.use_defaults":       "--no-defaults",
		"ignore.per_package_ignore": "--no-dotignore",
	} {
		out, _, err := runSettingsCLI("--max-file-size=10KB", "--no-defaults", "--no-dotignore", "config", "get", key, "--show-origin")
		require.NoError(t, err)
		require.Contains(t, out, origin)
		if key == "ignore.max_file_size" {
			require.Contains(t, out, "10240")
		}
	}
}
