package adopt

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yaklabco/dot/internal/adapters"
	"github.com/yaklabco/dot/pkg/dot"
)

func adoptionClient(t *testing.T, dryRun bool) *dot.Client {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", "/home/.config")
	client, err := dot.NewClient(dot.Config{PackageDir: "/packages", TargetDir: "/home", DryRun: dryRun, FS: adapters.NewMemFS(), Logger: dot.NewNoopLogger()})
	require.NoError(t, err)
	require.NoError(t, client.Config().FS.MkdirAll(t.Context(), client.Config().PackageDir, 0755))
	return client
}

func TestAdoptionPreviewIgnores(t *testing.T) {
	client := adoptionClient(t, true)
	var out bytes.Buffer
	fs := client.Config().FS
	a := NewInteractiveAdopter(strings.NewReader("i\r"), &out, false, fs, "/home/.config/dot").WithClient(client)
	groups, err := a.Run(t.Context(), []DotfileCandidate{{Path: "/home/.bashrc", RelPath: ".bashrc"}})
	require.NoError(t, err)
	require.Empty(t, groups)
	require.False(t, fs.Exists(t.Context(), "/home/.config/dot/.dotignore"))
	require.Contains(t, out.String(), "Would ignore .bashrc")
}

func TestDiscoverRespectsSavedIgnores(t *testing.T) {
	ctx := t.Context()
	client := adoptionClient(t, false)
	fs := client.Config().FS
	require.NoError(t, fs.MkdirAll(ctx, "/home/.config/dot", 0755))
	require.NoError(t, fs.WriteFile(ctx, "/home/.bashrc", []byte("test"), 0644))
	require.NoError(t, AppendToGlobalDotignore(ctx, fs, "/home/.config/dot", ".bashrc"))
	require.NoError(t, fs.WriteFile(ctx, "/home/.vimrc", []byte("test"), 0644))
	files, err := DiscoverDotfiles(ctx, fs, DiscoveryOptions{ScanDirs: DefaultScanDirs("/home")}, client, "/home")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "/home/.vimrc", files[0].Path)
}

func TestDiscoverExtraRootsAndExclusions(t *testing.T) {
	ctx := t.Context()
	client := adoptionClient(t, false)
	fs := client.Config().FS
	for _, dir := range []string{"/home/.config/skip", "/home/.config/keep", "/home/extra"} {
		require.NoError(t, fs.MkdirAll(ctx, dir, 0755))
	}
	for _, path := range []string{"/home/.vimrc", "/home/extra/.test"} {
		require.NoError(t, fs.WriteFile(ctx, path, []byte("test"), 0644))
	}
	for _, exclude := range []string{"/home/.config/skip", "skip"} {
		opts := DiscoveryOptions{ScanDirs: []string{"/home/extra", "/home/extra/.", "/home/.config"}, ExcludeDirs: []string{exclude}}
		files, err := DiscoverDotfiles(ctx, fs, opts, client, "/home")
		require.NoError(t, err)
		got := make([]string, 0, len(files))
		for _, f := range files {
			got = append(got, f.Path)
		}
		require.ElementsMatch(t, []string{"/home/.vimrc", "/home/extra/.test", "/home/.config/keep"}, got)
	}
}
