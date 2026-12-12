package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type lifecycleCLI struct{ repo, home string }

func newLifecycleCLI(t *testing.T) lifecycleCLI {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	setupIntegrationTestFlags(t, CLIFlags{})
	cli := lifecycleCLI{filepath.Join(root, "repo"), filepath.Join(root, "home")}
	for _, dir := range []string{cli.repo, cli.home} {
		require.NoError(t, os.Mkdir(dir, 0700))
	}
	return cli
}

func (cli lifecycleCLI) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewRootCommand("dev", "", "")
	var output bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	cmd.SetArgs(append([]string{"--dir", cli.repo, "--target", cli.home, "--no-color"}, args...))
	err := cmd.ExecuteContext(t.Context())
	return output.String(), err
}

func (cli lifecycleCLI) write(t *testing.T, path, data string) {
	t.Helper()
	name := filepath.Join(cli.repo, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0700))
	require.NoError(t, os.WriteFile(name, []byte(data), 0600))
}

func TestUnmanagePreviewMatchesSelectedPolicy(t *testing.T) {
	cli := newLifecycleCLI(t)
	require.NoError(t, os.WriteFile(filepath.Join(cli.home, ".vimrc"), []byte("vim"), 0600))
	_, err := cli.run(t, "adopt", ".vimrc")
	require.NoError(t, err)
	for _, tc := range []struct{ flag, want, avoid string }{
		{"", "Restore", "Delete source"},
		{"--no-restore", "Unlink", "Restore"},
		{"--purge", "Delete source", "Restore"},
	} {
		args := []string{"-n", "unmanage", "dot-vimrc"}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		out, err := cli.run(t, args...)
		require.NoError(t, err)
		assert.Contains(t, out, tc.want)
		assert.NotContains(t, out, tc.avoid)
		if tc.flag == "--purge" {
			assert.Contains(t, out, filepath.Join(cli.repo, "dot-vimrc"))
		}
	}
	_, err = cli.run(t, "unmanage", "dot-vimrc", "--purge")
	require.ErrorContains(t, err, "--yes")
	require.FileExists(t, filepath.Join(cli.home, ".vimrc"))
	_, err = cli.run(t, "unmanage", "dot-vimrc", "--purge", "--yes")
	require.NoError(t, err)
	require.NoDirExists(t, filepath.Join(cli.repo, "dot-vimrc"))
}

func TestUnmanageBatchSummary(t *testing.T) {
	cli := newLifecycleCLI(t)
	cli.write(t, "z/f", "a")
	cli.write(t, "a/f", "z")
	_, err := cli.run(t, "manage", "z", "a")
	require.NoError(t, err)
	for _, pkg := range []string{"a", "--all"} {
		out, err := cli.run(t, "-n", "unmanage", pkg, "--cleanup")
		require.NoError(t, err)
		assert.Contains(t, strings.ToLower(out), "skip")
		assert.NotContains(t, out, "Delete symlink")
	}
	out, err := cli.run(t, "-n", "unmanage", "--all")
	require.NoError(t, err)
	assert.Contains(t, out, "2 packages")
	assert.NotContains(t, out, "restore")
	assert.Less(t, strings.Index(out, "  a "), strings.Index(out, "  z "))
	assert.NotContains(t, out, "a/f")
	out, err = cli.run(t, "-v", "-n", "unmanage", "--all")
	require.NoError(t, err)
	assert.Contains(t, out, "a/f")
	_, err = cli.run(t, "unmanage", "a", "--purge", "--cleanup")
	require.Error(t, err)
	out, err = cli.run(t, "unmanage", "a")
	require.NoError(t, err)
	assert.Contains(t, out, "1 link")
	assert.NotContains(t, out, "restored")
}

func TestUnmanageForgetKeepsRedirect(t *testing.T) {
	cli := newLifecycleCLI(t)
	cli.write(t, "p/f", "a")
	_, err := cli.run(t, "manage", "p")
	require.NoError(t, err)
	path := filepath.Join(cli.home, "p", "f")
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink("other", path))
	_, err = cli.run(t, "unmanage", "--forget", "p")
	require.NoError(t, err)
	target, err := os.Readlink(path)
	require.NoError(t, err)
	require.Equal(t, "other", target)
	_, err = cli.run(t, "unmanage", "p")
	require.Error(t, err)
}

func TestUnmanageShowsRetainedBackup(t *testing.T) {
	cli := newLifecycleCLI(t)
	cli.write(t, "p/file", "managed")
	cli.write(t, ".config/dot/config.yaml", "symlinks:\n  backup: true\n")
	require.NoError(t, os.Mkdir(filepath.Join(cli.home, "p"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(cli.home, "p", "file"), []byte("original"), 0600))
	_, err := cli.run(t, "manage", "p")
	require.NoError(t, err)
	cli.write(t, "p/extra", "extra")
	_, err = cli.run(t, "remanage", "p")
	require.NoError(t, err)
	backups, err := filepath.Glob(filepath.Join(cli.home, ".dot-backup", "file.*"))
	require.NoError(t, err)
	require.Len(t, backups, 1)
	for _, args := range [][]string{{"-n", "unmanage", "p"}, {"unmanage", "p"}} {
		out, err := cli.run(t, args...)
		require.NoError(t, err)
		require.Contains(t, out, backups[0])
	}
	data, err := os.ReadFile(backups[0])
	require.NoError(t, err)
	require.Equal(t, "original", string(data))
}

func TestManagePreviewRejectsBlockedTargets(t *testing.T) {
	for _, blocker := range []string{"regular", "directory", "dangling", "unwritable", "missing root"} {
		t.Run(blocker, func(t *testing.T) {
			cli := newLifecycleCLI(t)
			cli.write(t, "p/a", "data")
			parent := filepath.Join(cli.home, "p")
			target := filepath.Join(parent, "a")
			require.NoError(t, os.Mkdir(parent, 0700))
			want := target
			switch blocker {
			case "regular":
				require.NoError(t, os.WriteFile(target, []byte("other"), 0600))
			case "directory":
				require.NoError(t, os.Mkdir(target, 0700))
			case "dangling":
				require.NoError(t, os.Symlink("missing", target))
			case "unwritable":
				require.NoError(t, os.Chmod(parent, 0500))
				defer os.Chmod(parent, 0700)
				want = parent
			case "missing root":
				cli.home = filepath.Join(cli.home, "missing root")
				want = cli.home
			}
			for _, args := range [][]string{{"-n", "manage", "p"}, {"manage", "p"}} {
				out, err := cli.run(t, args...)
				require.ErrorContains(t, err, want)
				assert.NotContains(t, out, "No operations required")
				if blocker == "missing root" {
					assert.Contains(t, err.Error(), "mkdir -p")
				}
			}
		})
	}
}

func TestManageCountsAcceptedPackagesAndHonorsQuiet(t *testing.T) {
	cli := newLifecycleCLI(t)
	cli.write(t, "p/a", "a")
	out, err := cli.run(t, "manage", "p", "p", "dot-config")
	require.NoError(t, err)
	assert.Contains(t, out, "Managed 1 package")
	assert.Contains(t, out, "dot-config")
	out, err = cli.run(t, "-q", "manage", "p")
	require.NoError(t, err)
	assert.Empty(t, out)
	cli.write(t, "p/b", "b")
	out, err = cli.run(t, "-q", "remanage", "p")
	require.NoError(t, err)
	assert.Empty(t, out)
	out, err = cli.run(t, "-q", "unmanage", "p")
	require.NoError(t, err)
	assert.Empty(t, out)
}

func TestRefreshPreviewDescribesIncrementalChanges(t *testing.T) {
	cli := newLifecycleCLI(t)
	for _, name := range []string{"a", "b", "c"} {
		cli.write(t, "p/"+name, name)
	}
	_, err := cli.run(t, "manage", "p")
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(cli.repo, "p/a")))
	require.NoError(t, os.Remove(filepath.Join(cli.home, "p/b")))
	cli.write(t, "p/new", "new")
	out, err := cli.run(t, "-n", "remanage", "p")
	require.NoError(t, err)
	for _, want := range []string{"Add", "p/new", "Retire", "p/a", "Repair", "p/b", "Unchanged", "p/c"} {
		assert.Contains(t, out, want)
	}
	_, err = os.Readlink(filepath.Join(cli.home, "p/a"))
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(cli.home, "p/new"))
}

func TestManageNamesIncludedAndExcludedSensitiveFiles(t *testing.T) {
	cli := newLifecycleCLI(t)
	cli.write(t, "app/.env", "synthetic")
	out, err := cli.run(t, "manage", "app")
	require.NoError(t, err)
	assert.Contains(t, out, ".env")
	assert.Contains(t, strings.ToLower(out), "excluded")
	assert.NotContains(t, out, "help secrets")
	require.NoFileExists(t, filepath.Join(cli.home, "app/.env"))
	out, err = cli.run(t, "--no-defaults", "manage", "app")
	require.NoError(t, err)
	assert.Contains(t, strings.ToLower(out), "included")
	assert.Contains(t, out, ".env")
	require.FileExists(t, filepath.Join(cli.home, "app/.env"))
}

func TestAdoptionLayoutSurvivesLocalClone(t *testing.T) {
	s := newSyncSandbox(t)
	ctx := lifecycleCLI{repo: s.packageDir, home: s.targetDir}
	for _, path := range []string{".vimrc", ".config/nvim/.hidden", ".profile", ".bashrc"} {
		target := filepath.Join(s.targetDir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0700))
		require.NoError(t, os.WriteFile(target, []byte(path), 0600))
	}
	for _, args := range [][]string{{"adopt", ".vimrc"}, {"adopt", "nvim", ".config/nvim"}, {"adopt", "shell", ".profile", ".bashrc"}} {
		_, err := ctx.run(t, args...)
		require.NoError(t, err)
	}
	gitInDir(t, s.packageDir, "add", "--", "dot-vimrc", "nvim", ".dot-adopt-nvim.json", "shell")
	gitInDir(t, s.packageDir, "commit", "-m", "Keep adopted package layouts")

	fresh := t.TempDir()
	t.Setenv("HOME", fresh)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fresh, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(fresh, "data"))
	checkout := lifecycleCLI{repo: filepath.Join(fresh, "repo"), home: filepath.Join(fresh, "target")}
	require.NoError(t, os.Mkdir(checkout.home, 0700))
	_, err := checkout.run(t, "--batch", "clone", s.packageDir)
	require.NoError(t, err)
	for _, path := range []string{".vimrc", ".config/nvim/.hidden", ".profile", ".bashrc"} {
		data, err := os.ReadFile(filepath.Join(checkout.home, path))
		require.NoError(t, err)
		require.Equal(t, path, string(data))
	}
	require.NoDirExists(t, filepath.Join(checkout.home, "shell"))
	_, err = checkout.run(t, "unmanage", "dot-vimrc", "shell", "nvim")
	require.NoError(t, err)
	info, err := os.Lstat(filepath.Join(checkout.home, ".vimrc"))
	require.NoError(t, err)
	require.True(t, info.Mode().IsRegular())
}

func TestManageExplainsLastMatchingRule(t *testing.T) {
	cli := newLifecycleCLI(t)
	cli.write(t, "p/a.tmp", "a")
	cli.write(t, "p/.dotignore", "!a.tmp\n")
	for _, tc := range []struct {
		flags                []string
		rule, source, action string
	}{
		{nil, "!a.tmp", ".dotignore", "included"},
		{[]string{"--no-dotignore"}, "*.tmp", "--ignore", "ignored"},
	} {
		args := tc.flags
		args = append(args, "-n", "-v", "--ignore", "*.tmp", "manage", "p")
		out, err := cli.run(t, args...)
		require.NoError(t, err)
		for _, want := range []string{tc.rule, tc.source, tc.action, "a.tmp"} {
			assert.Contains(t, strings.ToLower(out), want)
		}
	}
}

func TestManageZeroInstallReasons(t *testing.T) {
	cli := newLifecycleCLI(t)
	require.NoError(t, os.MkdirAll(filepath.Join(cli.repo, "empty"), 0700))
	cli.write(t, "ignored/.DS_Store", "")
	cli.write(t, "oversized/big", "abcd")
	require.NoError(t, os.MkdirAll(filepath.Join(cli.repo, "unsupported"), 0700))
	require.NoError(t, os.Symlink("../oversized/big", filepath.Join(cli.repo, "unsupported", "link")))
	for pkg, want := range map[string]string{
		"empty": "1 empty package", "ignored": "1 ignored entry",
		"unsupported": "1 unsupported symlink", "oversized": "1 oversized file",
	} {
		out, err := cli.run(t, "--batch", "--max-file-size", "2B", "manage", pkg)
		require.NoError(t, err)
		assert.Contains(t, strings.ToLower(out), want)
		assert.Contains(t, out, "0 packages installed")
	}
	cli.write(t, "correct/a", "a")
	_, err := cli.run(t, "manage", "correct")
	require.NoError(t, err)
	out, err := cli.run(t, "manage", "correct")
	require.NoError(t, err)
	assert.Contains(t, strings.ToLower(out), "1 link already correct")
}
