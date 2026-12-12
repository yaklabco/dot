package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func workflowCLI(t *testing.T, input string, args ...string) (string, string, error) {
	t.Helper()
	t.Setenv("DOT_UPDATE_CHECK_ON_STARTUP", "false")
	var out, diag bytes.Buffer
	cmd := NewRootCommand("dev", "none", "unknown")
	cmd.SetOut(&out)
	cmd.SetErr(&diag)
	cmd.SetIn(strings.NewReader(input))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), diag.String(), err
}

func TestBootstrapPreviewIsRedirectable(t *testing.T) {
	s := newSyncSandbox(t)
	for _, flag := range []string{"-n", "--dry-run"} {
		t.Run(flag, func(t *testing.T) {
			out, _, err := workflowCLI(t, "", flag, "--dir", s.packageDir, "clone", "bootstrap")
			require.NoError(t, err)
			var config struct{ Packages []struct{ Name string } }
			require.NoError(t, yaml.Unmarshal([]byte(out), &config))
			require.Len(t, config.Packages, 1)
			assert.Equal(t, "dot-vim", config.Packages[0].Name)
			assert.NoFileExists(t, filepath.Join(s.packageDir, ".dotbootstrap.yaml"))
		})
	}
}

func TestBootstrapAndCompletionDiscoverSamePackages(t *testing.T) {
	s := newSyncSandbox(t)
	for _, name := range []string{"editor tools", "node_modules", "vendor", "dot-config"} {
		require.NoError(t, os.MkdirAll(filepath.Join(s.packageDir, name), 0o700))
	}
	t.Setenv("DOT_PACKAGE_DIR", s.packageDir)
	t.Chdir(t.TempDir())
	out, _, err := workflowCLI(t, "", "__complete", "manage", "dot-vim", "")
	require.NoError(t, err)
	assert.Contains(t, out, "editor tools")
	assert.NotContains(t, out, "dot-vim")
	assert.NotContains(t, out, "dot-config")
	out, diag, err := workflowCLI(t, "", "clone", "bootstrap", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, out, "name: editor tools")
	for _, name := range []string{"dot-config", "node_modules", "vendor"} {
		assert.NotContains(t, out, "name: "+name)
		assert.Contains(t, diag, name)
	}
}

func TestFlagValuesAndProfileCompletion(t *testing.T) {
	s := newSyncSandbox(t)
	t.Setenv("DOT_PACKAGE_DIR", t.TempDir())
	require.NoError(t, os.WriteFile(filepath.Join(s.packageDir, ".dotbootstrap.yaml"), []byte("version: '1'\npackages: [{name: dot-vim}]\nprofiles: {basic: {packages: [dot-vim]}}\n"), 0600))
	for _, tc := range []struct{ args, want string }{
		{"status --format", "json"}, {"doctor --scan-mode", "scoped"}, {"doctor --mode", "deep"}, {"list --sort", "links"}, {"list --color", "never"}, {"config --scope", "repo"}, {"config init --format", "toml"}, {"clone bootstrap --conflict-policy", "backup"}, {"clone bootstrap --layout", "full-tree"}, {"clone --profile", "basic"},
	} {
		args := append([]string{"__complete", "--dir", s.packageDir}, strings.Fields(tc.args)...)
		out, _, err := workflowCLI(t, "", append(args, "")...)
		require.NoError(t, err)
		assert.Contains(t, out, tc.want+"\n", tc.args)
		assert.Contains(t, out, ":4", tc.args)
	}
	t.Setenv("DOT_PACKAGE_DIR", "")
	t.Chdir(filepath.Join(s.packageDir, "dot-vim"))
	out, _, err := workflowCLI(t, "", "__complete", "manage", "")
	require.NoError(t, err)
	assert.Contains(t, out, "dot-vim")
}

func TestBootstrapExplainsLayoutAndRespectsOverrides(t *testing.T) {
	s := newSyncSandbox(t)
	repo := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(repo, "vim"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "vim", "dot-vimrc"), []byte("set number"), 0600))
	for _, tt := range []struct{ layout, target string }{{"auto", "vim/.vimrc"}, {"full-tree", ".vimrc"}} {
		_, diag, err := workflowCLI(t, "", "-n", "-d", repo, "-t", s.targetDir, "clone", "bootstrap", "--layout", tt.layout)
		require.NoError(t, err)
		assert.Contains(t, diag, "prefixed")
		assert.Contains(t, diag, "vim/dot-vimrc")
		assert.Contains(t, diag, "-> "+filepath.Join(s.targetDir, tt.target))
		if tt.layout == "full-tree" {
			assert.Contains(t, diag, ".config/dot/config.yaml")
		}
		assert.NoDirExists(t, filepath.Join(repo, ".config"))
	}
	_, _, err := workflowCLI(t, "", "-d", repo, "clone", "bootstrap", "--layout", "bad")
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(repo, ".dotbootstrap.yaml"))
	_, _, err = workflowCLI(t, "", "-d", repo, "clone", "bootstrap", "--layout", "full-tree")
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(repo, ".config", "dot", "config.yaml"))
}

func TestBootstrapShowsEffectiveLayout(t *testing.T) {
	s := newSyncSandbox(t)
	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "vim"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "vim", ".vimrc"), []byte("set number"), 0600))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".config", "dot"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".config", "dot", "config.yaml"), []byte("dotfile:\n  package_name_mapping: true\n"), 0600))
	_, diag, err := workflowCLI(t, "", "-n", "-d", repo, "-t", s.targetDir, "clone", "bootstrap")
	require.NoError(t, err)
	assert.Contains(t, diag, "Detected full-tree layout. Using prefixed")
	assert.Contains(t, diag, "-> "+filepath.Join(s.targetDir, "vim", ".vimrc"))
}

func TestBootstrapExampleUsesAdoptionLayout(t *testing.T) {
	s := newSyncSandbox(t)
	repo := t.TempDir()
	target := filepath.Join(s.targetDir, ".vimrc")
	require.NoError(t, os.WriteFile(target, []byte("set number"), 0600))
	_, _, err := workflowCLI(t, "", "-d", repo, "-t", s.targetDir, "adopt", "editor", target)
	require.NoError(t, err)
	_, diag, err := workflowCLI(t, "", "-n", "-d", repo, "-t", s.targetDir, "clone", "bootstrap")
	require.NoError(t, err)
	assert.Contains(t, diag, "editor/dot-vimrc -> "+target)
}

func TestClonePreviewAndInvalidSelectionsNeverWrite(t *testing.T) {
	s := newSyncSandbox(t)
	dir := filepath.Join(t.TempDir(), "fresh")
	args := []string{"clone", "--dir", dir, s.origin}
	out, diag, err := workflowCLI(t, "", append(args, "--profile", "unknown", "-n")...)
	require.NoError(t, err)
	assert.Contains(t, out, "Would clone")
	assert.Contains(t, out, dir)
	assert.Contains(t, out, "unknown")
	assert.NotContains(t, out+diag, "Cloned repository")
	assert.NoDirExists(t, dir)
	for _, flags := range [][]string{{"--profile", "unknown", "--interactive"}, {"--batch", "--interactive"}, {"--checkout-only", "--interactive"}, {"--checkout-only", "--profile", "a"}} {
		_, _, err := workflowCLI(t, "", append(args, flags...)...)
		require.Error(t, err)
		assert.NoDirExists(t, dir)
	}
}

func TestCloneResumeAfterProfileError(t *testing.T) {
	s := newSyncSandbox(t)
	dir := filepath.Join(t.TempDir(), "my dots")
	args := []string{"clone", "--dir", dir, "--target", s.targetDir, s.origin}
	_, _, err := workflowCLI(t, "", append(args, "--profile", "missing")...)
	require.ErrorContains(t, err, "profile not found")
	assert.ErrorContains(t, err, "--resume")
	assert.NoDirExists(t, filepath.Join(s.targetDir, ".vim"))
	path := filepath.Join(dir, "dot-vim", "dot-vimrc")
	require.NoError(t, os.WriteFile(path, []byte("local edit"), 0600))
	_, _, err = workflowCLI(t, "", args...)
	require.ErrorContains(t, err, "--resume")
	_, _, err = workflowCLI(t, "", append(args, "--resume", "--branch", "other")...)
	require.ErrorContains(t, err, "branch")
	_, _, err = workflowCLI(t, "", "clone", "--dir", dir, "--resume", s.packageDir)
	require.ErrorContains(t, err, "origin")
	out, _, err := workflowCLI(t, "", append(args, "--resume", "--dry-run")...)
	require.NoError(t, err)
	assert.Contains(t, out, "dot-vim")
	assert.NoDirExists(t, filepath.Join(s.targetDir, ".vim"))
	out, _, err = workflowCLI(t, "", append(args, "--resume", "--save")...)
	require.NoError(t, err)
	assert.Contains(t, out, "1 package")
	assert.Contains(t, out, "--dir '"+dir+"'")
	content, err := os.ReadFile(filepath.Join(s.targetDir, ".vim", ".vimrc"))
	require.NoError(t, err)
	assert.Equal(t, "local edit", string(content))
	out, _, err = workflowCLI(t, "", "config", "get", "directories.package")
	require.NoError(t, err)
	assert.Contains(t, out, dir)
}

func TestCloneKeepsCheckoutAndShowsSelection(t *testing.T) {
	s := newSyncSandbox(t)
	s.publish(t, "docs/help", "notes", "documentation")
	s.publish(t, "vendor/example", "skip", "excluded")
	dir := filepath.Join(t.TempDir(), "checkout")
	args := []string{"clone", "--dir", dir, "--target", s.targetDir, s.origin}
	out, _, err := workflowCLI(t, "", append(args, "--checkout-only")...)
	require.NoError(t, err)
	assert.Contains(t, out, "--resume")
	assert.NoFileExists(t, getConfigFilePath())
	require.NoDirExists(t, filepath.Join(s.targetDir, ".vim"))
	for _, input := range []string{"q\n", ""} {
		out, _, err := workflowCLI(t, input, append(args, "--interactive", "--resume")...)
		require.ErrorContains(t, err, "--resume")
		assert.ErrorContains(t, err, dir)
		assert.Contains(t, out, "q")
		if input != "" {
			assert.ErrorContains(t, err, "cancel")
		}
	}
	out, _, err = workflowCLI(t, "none\n", append(args, "--resume", "--interactive")...)
	require.NoError(t, err)
	assert.Contains(t, out, "0 packages")
	assert.NoDirExists(t, filepath.Join(s.targetDir, ".vim"))
	out, _, err = workflowCLI(t, "", append(args, "--resume", "--batch", "-n")...)
	require.NoError(t, err)
	for _, match := range []string{"automatic", "docs", "dot-vim", "Excluded", "vendor"} {
		assert.Contains(t, out, match)
	}
	out, diag, err := workflowCLI(t, "", append(args, "--batch", "--resume", "--quiet")...)
	require.NoError(t, err)
	assert.Empty(t, out+diag)
	assert.FileExists(t, filepath.Join(s.targetDir, "docs", "help"))
	assert.NoFileExists(t, getConfigFilePath())
}

func TestCloneUsesBootstrapPolicies(t *testing.T) {
	s := newSyncSandbox(t)
	s.publish(t, "shell/rc", "new", "second package")
	s.publish(t, ".dotbootstrap.yaml", "version: '1'\ndefaults: {on_conflict: backup}\npackages: [{name: dot-vim}, {name: shell, on_conflict: skip}]\nprofiles: {basic: {packages: [dot-vim, shell]}}\n", "metadata")
	for _, dir := range []string{".vim", "shell"} {
		require.NoError(t, os.Mkdir(filepath.Join(s.targetDir, dir), 0700))
	}
	for _, name := range []string{".vim/.vimrc", "shell/rc"} {
		require.NoError(t, os.WriteFile(filepath.Join(s.targetDir, name), []byte("original"), 0600))
	}
	dir := filepath.Join(t.TempDir(), "repo")
	out, _, err := workflowCLI(t, "", "clone", "-d", dir, "-t", s.targetDir, "--profile", "basic", s.origin)
	require.NoError(t, err)
	for _, match := range []string{"backup", "skip", "basic", "1 package"} {
		assert.Contains(t, out, match)
	}
	data, err := os.ReadFile(filepath.Join(s.targetDir, "shell", "rc"))
	require.NoError(t, err)
	assert.Equal(t, "original", string(data))
	matches, err := filepath.Glob(filepath.Join(s.targetDir, ".dot-backup", "*"))
	require.NoError(t, err)
	require.Len(t, matches, 1)
	data, err = os.ReadFile(matches[0])
	require.NoError(t, err)
	assert.Equal(t, "original", string(data))
	data, err = os.ReadFile(filepath.Join(s.targetDir, ".vim", ".vimrc"))
	require.NoError(t, err)
	assert.Equal(t, "set number\n", string(data))
}

func TestCloneDoesNotTrustRepositoryOverwrite(t *testing.T) {
	s := newSyncSandbox(t)
	s.publish(t, ".dotbootstrap.yaml", "version: '1'\ndefaults: {on_conflict: overwrite}\npackages: [{name: dot-vim}]\n", "overwrite")
	dir := filepath.Join(t.TempDir(), "repo")
	require.NoError(t, os.Mkdir(filepath.Join(s.targetDir, ".vim"), 0700))
	original := filepath.Join(s.targetDir, ".vim/.vimrc")
	require.NoError(t, os.WriteFile(original, []byte("original"), 0600))
	args := []string{"clone", "-d", dir, "-t", s.targetDir, s.origin}
	_, _, err := workflowCLI(t, "", args...)
	require.ErrorContains(t, err, "--allow-overwrite")
	data, err := os.ReadFile(original)
	require.NoError(t, err)
	assert.Equal(t, "original", string(data))
	_, _, err = workflowCLI(t, "", append(args, "--resume", "--allow-overwrite")...)
	require.NoError(t, err)
	data, err = os.ReadFile(original)
	require.NoError(t, err)
	assert.Equal(t, "set number\n", string(data))
}

func TestCloneOnlyReloadsLayoutFromCheckout(t *testing.T) {
	for _, resume := range []bool{true, false} {
		t.Run(fmt.Sprint(resume), func(t *testing.T) {
			s := newSyncSandbox(t)
			unexpected := t.TempDir()
			s.publish(t, ".config/dot/config.toml", fmt.Sprintf("[directories]\ntarget = %q\n[dotfile]\nprefix = 'dot-v'\n[symlinks]\nmode = 'absolute'\n", unexpected), "layout")
			repo := filepath.Join(t.TempDir(), "package root")
			args := []string{"clone", "-d", repo, s.origin, "--batch"}
			if resume {
				_, _, err := workflowCLI(t, "", append(args, "--checkout-only")...)
				require.NoError(t, err)
				args = append(args, "--resume")
			}
			_, _, err := workflowCLI(t, "", args...)
			require.NoError(t, err)
			assert.NoDirExists(t, filepath.Join(unexpected, ".vim"))
			target, err := os.Readlink(filepath.Join(os.Getenv("HOME"), ".vim", ".imrc"))
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(repo, "dot-vim", "dot-vimrc"), target)
		})
	}
}

func TestBatchCloneSkipsPromptsAndRoutineSuccess(t *testing.T) {
	s := newSyncSandbox(t)
	destination := filepath.Join(t.TempDir(), "checkout")
	args := []string{"--batch", "--dir", destination, "--target", s.targetDir, "clone", s.origin}
	out, diag, err := workflowCLI(t, "q\ny\n", args...)
	require.NoError(t, err)
	assert.Contains(t, out, "automatic")
	for _, part := range []string{"Save ", "Installed ", "Next:", "Package Selection"} {
		assert.NotContains(t, out+diag, part)
	}
	assert.NoFileExists(t, getConfigFilePath())
	out, _, err = workflowCLI(t, "", "--batch", "--dir", destination, "clone", "bootstrap")
	require.NoError(t, err)
	assert.Empty(t, out)
	out, _, err = workflowCLI(t, "", "--batch", "--dir", destination, "clone", "bootstrap", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, out, "name: dot-vim")
}
