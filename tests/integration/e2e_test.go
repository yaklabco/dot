package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yaklabco/dot/pkg/dot"
	"github.com/yaklabco/dot/tests/integration/testutil"
)

// TestE2E_Manage_SinglePackage tests managing a single package.
func TestE2E_Manage_SinglePackage(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create a simple vim package
	env.FixtureBuilder().Package("vim").
		WithFile("dot-vimrc", "set nocompatible\nset number").
		Create()

	// Capture state before
	before := testutil.CaptureState(t, env.TargetDir)

	// Manage package
	err := client.Manage(env.Context(), "vim")
	require.NoError(t, err)

	// Verify symlink created
	vimrcLink := filepath.Join(env.TargetDir, ".vimrc")
	testutil.AssertLinkContains(t, vimrcLink, "dot-vimrc")

	// Verify state changes
	after := testutil.CaptureState(t, env.TargetDir)
	require.NotEqual(t, before.CountSymlinks(), after.CountSymlinks())
	require.Equal(t, 1, after.CountSymlinks())
}

// TestE2E_Manage_MultiplePackages tests managing multiple packages.
func TestE2E_Manage_MultiplePackages(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create vim package
	env.FixtureBuilder().Package("vim").
		WithFile("dot-vimrc", "set nocompatible").
		Create()

	// Create zsh package
	env.FixtureBuilder().Package("zsh").
		WithFile("dot-zshrc", "export EDITOR=vim").
		WithFile("dot-zshenv", "export PATH=/usr/local/bin:$PATH").
		Create()

	// Create git package
	env.FixtureBuilder().Package("git").
		WithFile("dot-gitconfig", "[user]\nname = Test User").
		Create()

	// Manage all packages
	err := client.Manage(env.Context(), "vim", "zsh", "git")
	require.NoError(t, err)

	// Verify all symlinks created
	testutil.AssertLinkContains(t, filepath.Join(env.TargetDir, ".vimrc"), "dot-vimrc")
	testutil.AssertLinkContains(t, filepath.Join(env.TargetDir, ".zshrc"), "dot-zshrc")
	testutil.AssertLinkContains(t, filepath.Join(env.TargetDir, ".zshenv"), "dot-zshenv")
	testutil.AssertLinkContains(t, filepath.Join(env.TargetDir, ".gitconfig"), "dot-gitconfig")

	// Verify correct count
	after := testutil.CaptureState(t, env.TargetDir)
	require.Equal(t, 4, after.CountSymlinks())
}

// TestE2E_Manage_NestedDirectories tests managing packages with nested directories.
func TestE2E_Manage_NestedDirectories(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create nvim package with nested structure
	env.FixtureBuilder().Package("nvim").
		WithFile("dot-config/nvim/init.vim", "syntax on\nset number").
		WithFile("dot-config/nvim/plugin/settings.vim", "let g:loaded_netrw=1").
		Create()

	// Manage package
	err := client.Manage(env.Context(), "nvim")
	require.NoError(t, err)

	// Verify directory structure created
	configNvim := filepath.Join(env.TargetDir, ".config/nvim")
	testutil.AssertDir(t, configNvim)

	// Both levels must resolve to the live package files.
	for _, file := range []struct{ name, content string }{
		{"init.vim", "syntax on\nset number"},
		{"plugin/settings.vim", "let g:loaded_netrw=1"},
	} {
		target := filepath.Join(configNvim, file.name)
		testutil.AssertFile(t, target, file.content)
		sourceInfo, err := os.Stat(filepath.Join(env.PackageDir, "nvim", "dot-config", "nvim", file.name))
		require.NoError(t, err)
		targetInfo, err := os.Stat(target)
		require.NoError(t, err)
		require.True(t, os.SameFile(sourceInfo, targetInfo), file.name)
	}
}

// TestE2E_Manage_Idempotent tests that re-managing is idempotent.
func TestE2E_Manage_Idempotent(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create package
	env.FixtureBuilder().Package("vim").
		WithFile("dot-vimrc", "set nocompatible").
		Create()

	// Manage once
	err := client.Manage(env.Context(), "vim")
	require.NoError(t, err)

	// Verify link exists
	vimrcLink := filepath.Join(env.TargetDir, ".vimrc")
	testutil.AssertLinkContains(t, vimrcLink, "dot-vimrc")

	// Manage again should use remanage internally which is idempotent
	err = client.Remanage(env.Context(), "vim")
	if err != nil {
		var noChanges dot.ErrNoChanges
		require.ErrorAs(t, err, &noChanges)
	}

	// Verify link still exists
	testutil.AssertLinkContains(t, vimrcLink, "dot-vimrc")
}

// TestE2E_Unmanage_SinglePackage tests unmanaging a single package.
func TestE2E_Unmanage_SinglePackage(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create and manage package
	env.FixtureBuilder().Package("vim").
		WithFile("dot-vimrc", "set nocompatible").
		Create()

	err := client.Manage(env.Context(), "vim")
	require.NoError(t, err)

	// Verify link exists
	vimrcLink := filepath.Join(env.TargetDir, ".vimrc")
	testutil.AssertLinkContains(t, vimrcLink, "dot-vimrc")

	// Unmanage
	err = client.Unmanage(env.Context(), "vim")
	require.NoError(t, err)

	// Verify link removed
	testutil.AssertNotExists(t, vimrcLink)
}

// TestE2E_Unmanage_MultiplePackages tests unmanaging multiple packages.
func TestE2E_Unmanage_MultiplePackages(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create and manage packages
	env.FixtureBuilder().Package("vim").
		WithFile("dot-vimrc", "set nocompatible").
		Create()

	env.FixtureBuilder().Package("zsh").
		WithFile("dot-zshrc", "export EDITOR=vim").
		Create()

	err := client.Manage(env.Context(), "vim", "zsh")
	require.NoError(t, err)

	// Unmanage all
	err = client.Unmanage(env.Context(), "vim", "zsh")
	require.NoError(t, err)

	// Verify all links removed
	testutil.AssertNotExists(t, filepath.Join(env.TargetDir, ".vimrc"))
	testutil.AssertNotExists(t, filepath.Join(env.TargetDir, ".zshrc"))
}

// TestE2E_Unmanage_EmptyDirectoryCleanup tests that empty directories are cleaned up.
func TestE2E_Unmanage_EmptyDirectoryCleanup(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Clean up the package's empty directories while preserving local files.
	env.FixtureBuilder().FileTree(env.TargetDir).File(".config/local", "keep")
	env.FixtureBuilder().Package("nvim").
		WithFile("dot-config/nvim/init.vim", "syntax on").
		WithFile("dot-config/nvim/plugin/settings.vim", "set number").
		Create()

	err := client.Manage(env.Context(), "nvim")
	require.NoError(t, err)

	// Verify directory created
	configNvim := filepath.Join(env.TargetDir, ".config/nvim")
	testutil.AssertDir(t, configNvim)
	testutil.AssertFile(t, filepath.Join(configNvim, "plugin", "settings.vim"), "set number")

	// Unmanage
	err = client.Unmanage(env.Context(), "nvim")
	require.NoError(t, err)

	// Verify empty directories removed
	testutil.AssertNotExists(t, configNvim)
	testutil.AssertFile(t, filepath.Join(env.TargetDir, ".config", "local"), "keep")
	testutil.AssertFile(t, filepath.Join(env.PackageDir, "nvim", "dot-config", "nvim", "init.vim"), "syntax on")
}

// TestE2E_Remanage_Unchanged tests remanaging unchanged packages (no-op).
func TestE2E_Remanage_Unchanged(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create and manage package
	env.FixtureBuilder().Package("vim").
		WithFile("dot-vimrc", "set nocompatible").
		Create()

	err := client.Manage(env.Context(), "vim")
	require.NoError(t, err)

	// Capture state
	before := testutil.CaptureState(t, env.TargetDir)

	// Remanage unchanged
	err = client.Remanage(env.Context(), "vim")
	if err != nil {
		var noChanges dot.ErrNoChanges
		require.ErrorAs(t, err, &noChanges)
	}

	// Verify state unchanged (no-op)
	after := testutil.CaptureState(t, env.TargetDir)
	testutil.AssertStateUnchanged(t, before, after)
}

// TestE2E_Remanage_Modified tests remanaging when package content changes.
func TestE2E_Remanage_Modified(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create and manage package
	vimPackage := filepath.Join(env.PackageDir, "vim")
	env.FixtureBuilder().Package("vim").
		WithFile("dot-vimrc", "set nocompatible").
		Create()

	err := client.Manage(env.Context(), "vim")
	require.NoError(t, err)

	// Modify package content
	env.FixtureBuilder().FileTree(vimPackage).
		File("dot-vimrc", "set nocompatible\nset number")

	// Remanage
	err = client.Remanage(env.Context(), "vim")
	require.NoError(t, err)

	// Verify link still exists (remanage should be idempotent for symlinks)
	vimrcLink := filepath.Join(env.TargetDir, ".vimrc")
	testutil.AssertLinkContains(t, vimrcLink, "dot-vimrc")
}

// TestE2E_Adopt_SingleFile tests adopting a single file.
func TestE2E_Adopt_SingleFile(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create package directory (without the file we're adopting)
	env.FixtureBuilder().Package("vim").Create()

	// Create existing file in target
	vimrcPath := filepath.Join(env.TargetDir, ".vimrc")
	env.FixtureBuilder().FileTree(env.TargetDir).
		File(".vimrc", "set nocompatible\nset number")

	// Adopt file
	err := client.Adopt(env.Context(), []string{".vimrc"}, "vim")
	require.NoError(t, err)

	// Verify file moved to package
	packageVimrc := filepath.Join(env.PackageDir, "vim/dot-vimrc")
	testutil.AssertFile(t, packageVimrc, "set nocompatible\nset number")

	// Verify that the original target now reads from the retained package file.
	testutil.AssertLinkContains(t, vimrcPath, filepath.Join("vim", "dot-vimrc"))
	testutil.AssertFile(t, vimrcPath, "set nocompatible\nset number")
	env.FixtureBuilder().FileTree(env.PackageDir).File("vim/dot-vimrc", "set number")
	testutil.AssertFile(t, vimrcPath, "set number")
}

// TestE2E_Adopt_MultipleFiles tests adopting multiple files.
func TestE2E_Adopt_MultipleFiles(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Adopt the existing files together into a new package.
	env.FixtureBuilder().FileTree(env.TargetDir).
		File(".zshrc", "export EDITOR=vim").
		File(".zshenv", "export PATH=/usr/local/bin:$PATH")

	// Adopt files
	err := client.Adopt(env.Context(), []string{".zshrc", ".zshenv"}, "zsh")
	require.NoError(t, err)

	// Verify files moved
	testutil.AssertFile(t, filepath.Join(env.PackageDir, "zsh/dot-zshrc"), "export EDITOR=vim")
	testutil.AssertFile(t, filepath.Join(env.PackageDir, "zsh/dot-zshenv"), "export PATH=/usr/local/bin:$PATH")

	testutil.AssertLinkContains(t, filepath.Join(env.TargetDir, ".zshrc"), filepath.Join("zsh", "dot-zshrc"))
	testutil.AssertLinkContains(t, filepath.Join(env.TargetDir, ".zshenv"), filepath.Join("zsh", "dot-zshenv"))
	installed, err := client.List(env.Context())
	require.NoError(t, err)
	require.Len(t, installed, 1)
	require.Equal(t, "zsh", installed[0].Name)
	require.Equal(t, "adopted", installed[0].Source)
	require.ElementsMatch(t, []string{".zshrc", ".zshenv"}, installed[0].Links)
}

// TestE2E_Combined_ManageUnmanageIdentity tests manage then unmanage restores state.
func TestE2E_Combined_ManageUnmanageIdentity(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create and manage package
	env.FixtureBuilder().Package("vim").
		WithFile("dot-vimrc", "set nocompatible").
		Create()

	err := client.Manage(env.Context(), "vim")
	require.NoError(t, err)

	// Verify link exists
	vimrcLink := filepath.Join(env.TargetDir, ".vimrc")
	testutil.AssertLinkContains(t, vimrcLink, "dot-vimrc")

	// Unmanage
	err = client.Unmanage(env.Context(), "vim")
	require.NoError(t, err)

	// Verify link removed (manifest may still exist, which is acceptable)
	testutil.AssertNotExists(t, vimrcLink)
}

// TestE2E_Combined_ManageAdoptUnmanage tests combined workflow.
func TestE2E_Combined_ManageAdoptUnmanage(t *testing.T) {
	env := testutil.NewTestEnvironment(t)
	client := testutil.NewTestClient(t, env)

	// Create and manage vim package
	env.FixtureBuilder().Package("vim").
		WithFile("dot-vimrc", "set nocompatible").
		Create()

	err := client.Manage(env.Context(), "vim")
	require.NoError(t, err)

	// Adopt an existing shell configuration alongside the managed editor.
	env.FixtureBuilder().FileTree(env.TargetDir).File(".zshrc", "export EDITOR=vim")
	err = client.Adopt(env.Context(), []string{".zshrc"}, "zsh")
	require.NoError(t, err)

	// Verify both packages installed
	testutil.AssertLinkContains(t, filepath.Join(env.TargetDir, ".vimrc"), "dot-vimrc")
	testutil.AssertLinkContains(t, filepath.Join(env.TargetDir, ".zshrc"), "dot-zshrc")

	// Unmanage both
	err = client.Unmanage(env.Context(), "vim", "zsh")
	require.NoError(t, err)

	// The managed link disappears. The adopted file returns as a regular file.
	testutil.AssertNotExists(t, filepath.Join(env.TargetDir, ".vimrc"))
	restored := filepath.Join(env.TargetDir, ".zshrc")
	info, err := os.Lstat(restored)
	require.NoError(t, err)
	require.True(t, info.Mode().IsRegular())
	testutil.AssertFile(t, restored, "export EDITOR=vim")
	testutil.AssertFile(t, filepath.Join(env.PackageDir, "zsh", "dot-zshrc"), "export EDITOR=vim")
	installed, err := client.List(env.Context())
	require.NoError(t, err)
	require.Empty(t, installed)
}
