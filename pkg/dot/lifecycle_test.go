package dot_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yaklabco/dot/pkg/dot"
)

func lifecycleConfig(t *testing.T) dot.Config {
	t.Helper()
	root := t.TempDir()
	cfg := dot.Config{
		PackageDir: filepath.Join(root, "repo"), TargetDir: filepath.Join(root, "home"),
		ManifestDir: filepath.Join(root, "state"), FS: dot.NewOSFilesystem(),
		Logger: dot.NewNoopLogger(), PackageNameMapping: true, PerPackageIgnore: true,
		Concurrency: 1,
	}
	for _, dir := range []string{cfg.PackageDir, cfg.TargetDir, cfg.ManifestDir} {
		require.NoError(t, os.Mkdir(dir, 0700))
	}
	return cfg
}

func lifecycleClient(t *testing.T, cfg dot.Config) *dot.Client {
	t.Helper()
	client, err := dot.NewClient(cfg)
	require.NoError(t, err)
	return client
}

func putFile(t *testing.T, path, data string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
}

func requireFile(t *testing.T, path, data string) {
	t.Helper()
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, data, string(got))
}

type failManifestRename struct{ dot.FS }

func (f failManifestRename) Rename(ctx context.Context, from, to string) error {
	if filepath.Base(to) == ".dot-manifest.json" {
		return os.ErrPermission
	}
	return f.FS.Rename(ctx, from, to)
}

func TestManageManifestFailurePreservesOriginal(t *testing.T) {
	for _, failure := range []string{"malformed", "final write", "overwrite"} {
		t.Run(failure, func(t *testing.T) {
			cfg := lifecycleConfig(t)
			cfg.Overwrite = failure == "overwrite"
			cfg.Backup = !cfg.Overwrite
			if failure == "malformed" {
				putFile(t, filepath.Join(cfg.ManifestDir, ".dot-manifest.json"), "oops")
			} else {
				cfg.FS = failManifestRename{cfg.FS}
			}
			target := filepath.Join(cfg.TargetDir, "p", "a")
			putFile(t, target, "local")
			putFile(t, filepath.Join(cfg.PackageDir, "p", "a"), "managed")
			putFile(t, filepath.Join(cfg.PackageDir, "p", "b"), "new")
			err := lifecycleClient(t, cfg).Manage(t.Context(), "p")
			require.ErrorContains(t, err, "manifest")
			assert.NoFileExists(t, filepath.Join(cfg.TargetDir, "p", "b"))
			requireFile(t, target, "local")
		})
	}
}

func TestInstallationsIndependentAcrossRoots(t *testing.T) {
	cfg := lifecycleConfig(t)
	ctx := t.Context()
	putFile(t, filepath.Join(cfg.PackageDir, "p", "a"), "first")
	home := lifecycleClient(t, cfg)
	require.NoError(t, home.Manage(ctx, "p"))

	alternate := cfg
	alternate.TargetDir = t.TempDir()
	other := lifecycleClient(t, alternate)
	before, err := other.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, before)
	require.NoError(t, other.Manage(ctx, "p"))

	wrongRepo := cfg
	wrongRepo.PackageDir = t.TempDir()
	putFile(t, filepath.Join(wrongRepo.PackageDir, "p", "a"), "second")
	require.Error(t, lifecycleClient(t, wrongRepo).Unmanage(ctx, "p"))
	requireFile(t, filepath.Join(cfg.TargetDir, "p", "a"), "first")

	require.NoError(t, other.Unmanage(ctx, "p"))
	remaining, err := home.List(ctx)
	require.NoError(t, err)
	require.Len(t, remaining, 1)
	requireFile(t, filepath.Join(cfg.TargetDir, "p", "a"), "first")
	require.NoError(t, home.Unmanage(ctx, "p"))
}

func TestRefuseRedirectedSymlink(t *testing.T) {
	cfg := lifecycleConfig(t)
	ctx := t.Context()
	client := lifecycleClient(t, cfg)
	for _, name := range []string{"a", "b"} {
		putFile(t, filepath.Join(cfg.PackageDir, "p", name), name)
	}
	require.NoError(t, client.Manage(ctx, "p"))
	link := filepath.Join(cfg.TargetDir, "p", "a")
	other := filepath.Join(cfg.PackageDir, "p", "b")
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(other, link))
	err := client.Unmanage(ctx, "p")
	require.ErrorContains(t, err, other)
	requireFile(t, link, "b")
	status, err := client.List(ctx)
	require.NoError(t, err)
	require.Len(t, status, 1)
}

func TestManageNestedPackageNames(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	for _, name := range []string{"editors/vim", ".dot/tool", "editors/dot", "editors/DOT-config", ".git/objects", "dot-", "dot-./sub"} {
		putFile(t, filepath.Join(cfg.PackageDir, name, "file"), "a")
	}
	for _, name := range []string{"editors/../editors/vim", "editors//vim", "./editors/vim", "editors/./vim", ".dot/tool", "editors/dot", "editors/DOT-config", ".git/objects", "dot-", "dot-./sub"} {
		_, err := client.PlanManage(ctx, name)
		assert.Error(t, err, name)
	}
	require.NoError(t, client.Manage(ctx, "editors/vim"))
	requireFile(t, filepath.Join(cfg.TargetDir, "editors/vim/file"), "a")
	require.NoError(t, client.Unmanage(ctx, "editors/vim"))
	require.NoFileExists(t, filepath.Join(cfg.TargetDir, "editors/vim/file"))
}

func TestUnmanageLegacyNestedOwnership(t *testing.T) {
	cfg := lifecycleConfig(t)
	ctx := t.Context()
	source := filepath.Join(cfg.PackageDir, "editors", "vim")
	putFile(t, filepath.Join(source, "dot-vimrc"), "local")
	putFile(t, filepath.Join(source, "other"), "different")
	link := filepath.Join(cfg.TargetDir, ".vimrc")
	require.NoError(t, os.Symlink(filepath.Join(source, "other"), link))
	legacy := map[string]any{"packages": map[string]any{
		"editors/vim": map[string]any{"name": "editors/vim", "source": "managed", "links": []string{".vimrc"}, "target_dir": cfg.TargetDir, "package_dir": source},
	}}
	state, err := json.Marshal(legacy)
	require.NoError(t, err)
	putFile(t, filepath.Join(cfg.ManifestDir, ".dot-manifest.json"), string(state))
	client := lifecycleClient(t, cfg)
	require.ErrorContains(t, client.Unmanage(ctx, "editors/vim"), "--forget")
	requireFile(t, link, "different")
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(filepath.Join(source, "dot-vimrc"), link))
	require.NoError(t, client.Unmanage(ctx, "editors/vim"))
}

func TestRefuseRedirectedParents(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	outside := t.TempDir()
	putFile(t, filepath.Join(outside, "p", "file"), "local")
	for _, root := range []string{cfg.PackageDir, cfg.TargetDir} {
		require.NoError(t, os.Symlink(outside, filepath.Join(root, "redirect")))
	}
	putFile(t, filepath.Join(cfg.TargetDir, ".profile"), "local")
	require.ErrorContains(t, client.Adopt(ctx, []string{"redirect/p/file"}, "p"), "symlink")
	require.ErrorContains(t, client.Adopt(ctx, []string{".profile"}, "redirect"), "symlink")
	require.ErrorContains(t, client.Manage(ctx, "redirect/p"), "symlink")
	requireFile(t, filepath.Join(outside, "p", "file"), "local")
	require.NoFileExists(t, filepath.Join(outside, "dot-profile"))
}

func TestRefreshFailureLeavesLinksUntouched(t *testing.T) {
	for _, failure := range []string{"conflict", "unknown package"} {
		t.Run(failure, func(t *testing.T) {
			cfg := lifecycleConfig(t)
			client := lifecycleClient(t, cfg)
			ctx := t.Context()
			link := filepath.Join(cfg.TargetDir, "p", "a")
			putFile(t, filepath.Join(cfg.PackageDir, "p", "a"), "a")
			require.NoError(t, client.Manage(ctx, "p"))
			original, err := os.Readlink(link)
			require.NoError(t, err)
			putFile(t, filepath.Join(cfg.PackageDir, "p", "b"), "b")
			names := []string{"p"}
			if failure == "conflict" {
				putFile(t, filepath.Join(cfg.TargetDir, "p", "b"), "local")
			} else {
				names = append(names, "missing")
			}
			require.Error(t, client.Remanage(ctx, names...))
			got, err := os.Readlink(link)
			require.NoError(t, err)
			require.Equal(t, original, got)
		})
	}
}

func TestRefreshRetiresOnlyObsoleteLinks(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	for _, name := range []string{"a", "b", "c"} {
		putFile(t, filepath.Join(cfg.PackageDir, "p", name), name)
	}
	require.NoError(t, client.Manage(ctx, "p"))
	require.NoError(t, os.Remove(filepath.Join(cfg.PackageDir, "p", "a")))
	putFile(t, filepath.Join(cfg.PackageDir, "p", ".dotignore"), "b\n")
	_, err := client.PlanRemanage(ctx, "p")
	require.NoError(t, err)
	_, err = os.Readlink(filepath.Join(cfg.TargetDir, "p", "a"))
	assert.NoError(t, err, "planning must preserve broken links too")
	require.NoError(t, client.Remanage(ctx, "p"))
	for _, retired := range []string{"a", "b"} {
		_, err := os.Lstat(filepath.Join(cfg.TargetDir, "p", retired))
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	packages, err := client.List(ctx)
	require.NoError(t, err)
	require.Len(t, packages, 1)
	require.Equal(t, []string{"p/c"}, packages[0].Links)
	require.ErrorAs(t, client.Remanage(ctx, "p"), &dot.ErrNoChanges{})
}

func TestRefreshRetiresLastLink(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	putFile(t, filepath.Join(cfg.PackageDir, "p", "file"), "a")
	require.NoError(t, client.Manage(ctx, "p"))
	require.NoError(t, os.Remove(filepath.Join(cfg.PackageDir, "p", "file")))
	require.NoError(t, client.Remanage(ctx, "p"))
	installed, err := client.List(ctx)
	require.NoError(t, err)
	require.Empty(t, installed)
	require.ErrorAs(t, client.Remanage(ctx, "p"), &dot.ErrNoChanges{})
}

func TestAdoptNestedFilesRoundTrip(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	files := []string{".config/git/config", ".config/tool/config"}
	for _, name := range files {
		putFile(t, filepath.Join(cfg.TargetDir, name), name)
	}
	require.NoError(t, client.Adopt(ctx, files, "both"))
	require.NoError(t, client.Unmanage(ctx, "both"))
	for _, name := range files {
		path := filepath.Join(cfg.TargetDir, name)
		info, err := os.Lstat(path)
		require.NoError(t, err)
		require.True(t, info.Mode().IsRegular(), name)
		requireFile(t, path, name)
	}
}

func TestAdoptionRejectsBlockedPlanBeforePreview(t *testing.T) {
	cfg := lifecycleConfig(t)
	cfg.PackageDir = filepath.Join(cfg.PackageDir, "missing root")
	ctx := t.Context()
	source := filepath.Join(cfg.TargetDir, ".profile")
	putFile(t, source, "unchanged")
	for _, dry := range []bool{true, false} {
		cfg.DryRun = dry
		client := lifecycleClient(t, cfg)
		_, err := client.PlanAdopt(ctx, []string{".profile"}, "shell")
		require.ErrorContains(t, err, cfg.PackageDir)
		_, err = client.PlanAdoptBatch(ctx, map[string][]string{"shell": {".profile"}})
		require.ErrorContains(t, err, cfg.PackageDir)
		require.ErrorContains(t, client.Adopt(ctx, []string{".profile"}, "shell"), cfg.PackageDir)
		require.NoDirExists(t, cfg.PackageDir)
		requireFile(t, source, "unchanged")
	}
}

func TestAdoptFailurePreservesOriginal(t *testing.T) {
	cfg := lifecycleConfig(t)
	cfg.FS = failManifestRename{cfg.FS}
	path := filepath.Join(cfg.TargetDir, ".profile")
	putFile(t, path, "local")
	err := lifecycleClient(t, cfg).Adopt(t.Context(), []string{".profile"}, "shell")
	require.ErrorContains(t, err, "manifest")
	fi, err := os.Lstat(path)
	require.NoError(t, err)
	require.True(t, fi.Mode().IsRegular())
	requireFile(t, path, "local")
	require.NoDirExists(t, filepath.Join(cfg.PackageDir, "shell"))
}

func TestAdoptUnsafeMovesAreRejected(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	file := filepath.Join(cfg.TargetDir, ".actual")
	putFile(t, file, "content")
	link := filepath.Join(cfg.TargetDir, ".link")
	require.NoError(t, os.Symlink(".actual", link))
	require.ErrorContains(t, client.Adopt(ctx, []string{".link"}, "link"), "relative symlink")
	requireFile(t, link, "content")
	dest, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, ".actual", dest)
}

func TestAdoptLinksPreserveDestinations(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	dir := filepath.Join(cfg.TargetDir, ".tools")
	file := filepath.Join(dir, ".actual")
	putFile(t, file, "data")
	absolute := filepath.Join(cfg.TargetDir, ".external")
	source := filepath.Join(t.TempDir(), "source")
	putFile(t, source, "data")
	relative := filepath.Join(dir, ".link")
	require.NoError(t, os.Symlink(".actual", relative))
	require.NoError(t, os.Symlink(source, absolute))
	require.NoError(t, client.Adopt(ctx, []string{dir}, "tools"))
	require.NoError(t, client.Adopt(ctx, []string{absolute}, "external"))
	requireFile(t, relative, "data")
	requireFile(t, absolute, "data")
	for _, tc := range []struct{ pkg, name, link string }{{"tools", relative, ".actual"}, {"external", absolute, source}} {
		t.Run(tc.pkg, func(t *testing.T) {
			require.NoError(t, client.Unmanage(ctx, tc.pkg))
			got, err := os.Readlink(tc.name)
			require.NoError(t, err)
			require.Equal(t, tc.link, got)
			requireFile(t, tc.name, "data")
		})
	}
}

func TestAdoptRejectsOverlappingMoves(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	putFile(t, filepath.Join(cfg.TargetDir, ".config", "foo"), "one")
	putFile(t, filepath.Join(cfg.TargetDir, "dot-config", "foo"), "two")
	for _, pkg := range []string{".", "..", "one/two"} {
		_, err := client.PlanAdopt(ctx, []string{".config/foo"}, pkg)
		assert.Error(t, err)
	}
	for _, pkg := range []string{".dot", "dot", "dot-config"} {
		_, err := client.PlanAdopt(ctx, []string{".config"}, pkg)
		assert.ErrorContains(t, err, "reserved")
	}
	for _, files := range [][]string{{".config", ".config/foo"}, {".config/foo", "dot-config/foo"}} {
		_, err := client.PlanAdopt(ctx, files, "batch")
		assert.Error(t, err)
	}
	require.Error(t, client.AdoptBatch(ctx, map[string][]string{"a": {".config"}, "b": {".config/foo"}}))
	requireFile(t, filepath.Join(cfg.TargetDir, ".config", "foo"), "one")
}

func TestAdoptRefusesMixedOwnership(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	putFile(t, filepath.Join(cfg.PackageDir, "app", "rules"), "rules")
	putFile(t, filepath.Join(cfg.TargetDir, ".profile"), "profile")
	require.NoError(t, client.Manage(ctx, "app"))
	require.ErrorContains(t, client.Adopt(ctx, []string{".profile"}, "app"), "managed")
	require.NoError(t, client.Unmanage(ctx, "app"))
	require.NoFileExists(t, filepath.Join(cfg.TargetDir, "app", "rules"))
	requireFile(t, filepath.Join(cfg.TargetDir, ".profile"), "profile")
}

func TestAdoptProtectsOrdinaryPackageAcrossInstallations(t *testing.T) {
	cfg := lifecycleConfig(t)
	ctx := t.Context()
	first := lifecycleClient(t, cfg)
	path := filepath.Join(cfg.TargetDir, "app", "rules")
	putFile(t, filepath.Join(cfg.PackageDir, "app", "rules"), "original")
	require.NoError(t, first.Manage(ctx, "app"))
	cfg.TargetDir = t.TempDir()
	local := filepath.Join(cfg.TargetDir, ".profile")
	putFile(t, local, "local")
	for _, state := range []string{cfg.ManifestDir, t.TempDir()} {
		cfg.ManifestDir = state
		second := lifecycleClient(t, cfg)
		_, err := second.PlanAdopt(ctx, []string{".profile"}, "app")
		require.ErrorContains(t, err, "separate package")
		require.Error(t, second.Adopt(ctx, []string{".profile"}, "app"))
		require.NoFileExists(t, filepath.Join(cfg.PackageDir, "app", ".dot-adopt.json"))
		requireFile(t, local, "local")
		require.ErrorAs(t, first.Remanage(ctx, "app"), &dot.ErrNoChanges{})
		requireFile(t, path, "original")
	}
}

func TestAdoptionLayoutSurvivesRefreshAndFreshInstall(t *testing.T) {
	cfg := lifecycleConfig(t)
	ctx := t.Context()
	client := lifecycleClient(t, cfg)
	for _, path := range []string{".vimrc", ".profile", ".bashrc", ".config/app/.secret"} {
		putFile(t, filepath.Join(cfg.TargetDir, path), path)
	}
	groups := map[string][]string{
		"dot-vimrc": {".vimrc"}, "shell": {".profile", ".bashrc"}, "app": {".config/app"},
	}
	require.NoError(t, client.AdoptBatch(ctx, groups))
	for pkg := range groups {
		assert.ErrorAs(t, client.Remanage(ctx, pkg), &dot.ErrNoChanges{})
	}
	require.NoDirExists(t, filepath.Join(cfg.TargetDir, "shell"))
	putFile(t, filepath.Join(cfg.PackageDir, "shell", "dot-profile"), "edited")
	require.NoError(t, os.Remove(filepath.Join(cfg.TargetDir, ".bashrc")))
	require.NoError(t, client.Remanage(ctx, "shell"))
	requireFile(t, filepath.Join(cfg.TargetDir, ".profile"), "edited")
	requireFile(t, filepath.Join(cfg.TargetDir, ".bashrc"), ".bashrc")
	require.NoError(t, client.UnmanageWithOptions(ctx, dot.UnmanageOptions{}, "dot-vimrc"))
	require.NoError(t, client.Manage(ctx, "dot-vimrc"))
	requireFile(t, filepath.Join(cfg.TargetDir, ".vimrc"), ".vimrc")

	fresh := lifecycleConfig(t)
	require.NoError(t, os.CopyFS(fresh.PackageDir, os.DirFS(cfg.PackageDir)))
	other := lifecycleClient(t, fresh)
	require.NoError(t, other.Manage(ctx, "dot-vimrc", "shell", "app"))
	requireFile(t, filepath.Join(fresh.TargetDir, ".vimrc"), ".vimrc")
	requireFile(t, filepath.Join(fresh.TargetDir, ".profile"), "edited")
	requireFile(t, filepath.Join(fresh.TargetDir, ".config/app/.secret"), ".config/app/.secret")
	require.NoDirExists(t, filepath.Join(fresh.TargetDir, "shell"))
	require.NoError(t, other.Unmanage(ctx, "dot-vimrc", "shell", "app"))
	requireFile(t, filepath.Join(fresh.TargetDir, ".profile"), "edited")
}

func TestAdoptionLayoutRejectsUnrelatedPaths(t *testing.T) {
	cfg := lifecycleConfig(t)
	putFile(t, filepath.Join(cfg.PackageDir, "p", "dot-a"), "a")
	putFile(t, filepath.Join(cfg.PackageDir, "p", ".dot-adopt.json"),
		`{"version":1,"members":{"../other":{"path":"dot-a","adopted":true}}}`)
	client := lifecycleClient(t, cfg)
	require.Error(t, client.Manage(t.Context(), "p"))
	require.NoFileExists(t, filepath.Join(cfg.TargetDir, "..", "other"))
}

func TestRepeatedAdoptionKeepsDivergentFiles(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	path := filepath.Join(cfg.TargetDir, ".vimrc")
	putFile(t, path, "initial")
	for range 2 {
		require.NoError(t, client.Adopt(ctx, []string{".vimrc"}, "dot-vimrc"))
		require.NoError(t, client.Unmanage(ctx, "dot-vimrc"))
		requireFile(t, path, "initial")
	}
	putFile(t, path, "changed")
	err := client.Adopt(ctx, []string{".vimrc"}, "dot-vimrc")
	require.ErrorContains(t, err, "already exists")
	require.NotContains(t, err.Error(), "purge")
	requireFile(t, path, "changed")
	requireFile(t, filepath.Join(cfg.PackageDir, "dot-vimrc", "dot-vimrc"), "initial")
}

func TestCleanupPreviewPreservesManifestAndCountsOnlyOrphans(t *testing.T) {
	cfg := lifecycleConfig(t)
	ctx := t.Context()
	client := lifecycleClient(t, cfg)
	for _, pkg := range []string{"a", "b"} {
		putFile(t, filepath.Join(cfg.PackageDir, pkg, "file"), pkg)
	}
	require.NoError(t, client.Manage(ctx, "a", "b"))
	require.NoError(t, os.Remove(filepath.Join(cfg.TargetDir, "a", "file")))
	path := filepath.Join(cfg.ManifestDir, ".dot-manifest.json")
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	cfg.DryRun = true
	preview := lifecycleClient(t, cfg)
	opts := dot.UnmanageOptions{Cleanup: true}
	require.NoError(t, preview.UnmanageWithOptions(ctx, opts, "a"))
	requireFile(t, path, string(before))
	count, err := preview.UnmanageAll(ctx, opts)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	requireFile(t, path, string(before))
	count, err = client.UnmanageAll(ctx, opts)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	requireFile(t, filepath.Join(cfg.TargetDir, "b", "file"), "b")
	require.Error(t, client.UnmanageWithOptions(ctx, dot.UnmanageOptions{Cleanup: true, Purge: true}, "b"))
}

func TestRefreshPreservesBackupHistory(t *testing.T) {
	cfg := lifecycleConfig(t)
	cfg.Backup = true
	ctx := t.Context()
	client := lifecycleClient(t, cfg)
	target := filepath.Join(cfg.TargetDir, "p", "a")
	putFile(t, target, "old")
	putFile(t, filepath.Join(cfg.PackageDir, "p", "a"), "a")
	require.NoError(t, client.Manage(ctx, "p"))
	for _, name := range []string{"b", "c"} {
		putFile(t, filepath.Join(cfg.PackageDir, "p", name), name)
		require.NoError(t, client.Remanage(ctx, "p"))
	}
	var state struct {
		Packages map[string]struct{ Backups map[string]string }
	}
	data, err := os.ReadFile(filepath.Join(cfg.ManifestDir, ".dot-manifest.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &state))
	backup := state.Packages["p"].Backups[target]
	require.NotEmpty(t, backup)
	require.NoError(t, client.Unmanage(ctx, "p"))
	requireFile(t, backup, "old")
}

func TestRepeatedBackupsPreserveEveryVersion(t *testing.T) {
	cfg := lifecycleConfig(t)
	cfg.Backup = true
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	target := filepath.Join(cfg.TargetDir, "p", "a")
	putFile(t, filepath.Join(cfg.PackageDir, "p", "a"), "managed")
	for _, version := range []string{"first", "second", "third"} {
		putFile(t, target, version)
		require.NoError(t, client.Manage(ctx, "p"))
		requireFile(t, target, "managed")
		require.NoError(t, os.Remove(target))
	}
	require.NoError(t, client.Remanage(ctx, "p"))
	plan, err := client.PlanUnmanage(ctx, "p")
	require.NoError(t, err)
	require.Len(t, plan.Metadata.RetainedBackups, 3)
	require.NoError(t, client.Unmanage(ctx, "p"))
	saved := make([]string, 0, len(plan.Metadata.RetainedBackups))
	for _, path := range plan.Metadata.RetainedBackups {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		saved = append(saved, string(data))
	}
	require.ElementsMatch(t, []string{"first", "second", "third"}, saved)
}

func TestRecoverInstallationTimestamp(t *testing.T) {
	cfg := lifecycleConfig(t)
	client := lifecycleClient(t, cfg)
	ctx := t.Context()
	putFile(t, filepath.Join(cfg.PackageDir, "p", "a"), "a")
	require.NoError(t, client.Manage(ctx, "p"))
	path := filepath.Join(cfg.ManifestDir, ".dot-manifest.json")
	require.NoError(t, os.Remove(path))
	require.NoError(t, client.Manage(ctx, "p"))
	list, err := client.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.False(t, list[0].InstalledAt.IsZero())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(data), `"recovered": true`)
}

func TestTranslationCannotOverwriteAnotherMember(t *testing.T) {
	cfg := lifecycleConfig(t)
	for _, name := range []string{".test", "dot-test"} {
		putFile(t, filepath.Join(cfg.PackageDir, "x", name), name)
	}
	err := lifecycleClient(t, cfg).Manage(t.Context(), "x")
	require.ErrorContains(t, err, "dot-test")
	require.Contains(t, err.Error(), ".test")
	require.NoDirExists(t, filepath.Join(cfg.TargetDir, "x"))
}

func TestPurgeRollsBackWhenManifestCommitFails(t *testing.T) {
	cfg := lifecycleConfig(t)
	ctx := t.Context()
	putFile(t, filepath.Join(cfg.PackageDir, "p", "a"), "original")
	require.NoError(t, lifecycleClient(t, cfg).Manage(ctx, "p"))
	cfg.FS = failManifestRename{cfg.FS}
	client := lifecycleClient(t, cfg)
	require.Error(t, client.UnmanageWithOptions(ctx, dot.UnmanageOptions{Purge: true}, "p"))
	requireFile(t, filepath.Join(cfg.PackageDir, "p", "a"), "original")
	requireFile(t, filepath.Join(cfg.TargetDir, "p", "a"), "original")
}

func TestPurgeProtectsOtherInstallations(t *testing.T) {
	cfg := lifecycleConfig(t)
	ctx := t.Context()
	putFile(t, filepath.Join(cfg.PackageDir, "p", "a"), "original")
	client := lifecycleClient(t, cfg)
	require.NoError(t, client.Manage(ctx, "p"))
	cfg.TargetDir = t.TempDir()
	require.NoError(t, lifecycleClient(t, cfg).Manage(ctx, "p"))
	require.ErrorContains(t, client.UnmanageWithOptions(ctx, dot.UnmanageOptions{Purge: true}, "p"), cfg.TargetDir)
	requireFile(t, filepath.Join(cfg.TargetDir, "p", "a"), "original")
}

func TestPurgeProtectsOverlappingPackages(t *testing.T) {
	for _, purge := range []string{"editors", "editors/vim"} {
		t.Run(purge, func(t *testing.T) {
			cfg := lifecycleConfig(t)
			ctx := t.Context()
			putFile(t, filepath.Join(cfg.PackageDir, "editors", "vim", "file"), "original")
			first := lifecycleClient(t, cfg)
			require.NoError(t, first.Manage(ctx, "editors"))
			cfg.TargetDir = t.TempDir()
			second := lifecycleClient(t, cfg)
			require.NoError(t, second.Manage(ctx, "editors/vim"))
			victim := first
			if purge == "editors/vim" {
				victim = second
			}
			opts := dot.UnmanageOptions{Purge: true}
			_, err := victim.PlanUnmanageWithOptions(ctx, opts, purge)
			require.ErrorContains(t, err, "cannot purge")
			require.ErrorContains(t, victim.UnmanageWithOptions(ctx, opts, purge), "cannot purge")
			for _, client := range []*dot.Client{first, second} {
				requireFile(t, filepath.Join(client.Config().TargetDir, "editors", "vim", "file"), "original")
			}
		})
	}
}
