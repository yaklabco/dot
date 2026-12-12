//go:build unix

package dot_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAdoptDirectoryRoundTripPreservesPermissions(t *testing.T) {
	for _, mask := range []int{0022, 0077} {
		t.Run(os.FileMode(mask).String(), func(t *testing.T) {
			cfg := lifecycleConfig(t)
			client := lifecycleClient(t, cfg)
			dir := filepath.Join(cfg.TargetDir, ".config", "nvim")
			sub := filepath.Join(dir, ".hidden")
			path := filepath.Join(sub, ".cover")
			putFile(t, path, "data")
			require.NoError(t, os.Chmod(sub, 0750))
			old := syscall.Umask(mask)
			defer syscall.Umask(old)
			check := func() {
				for path, mode := range map[string]os.FileMode{dir: 0700, sub: 0750} {
					fi, err := os.Stat(path)
					require.NoError(t, err)
					require.Equal(t, mode, fi.Mode().Perm())
				}
				requireFile(t, path, "data")
			}
			require.NoError(t, client.Adopt(t.Context(), []string{dir}, "nvim"))
			check()
			require.NoError(t, client.Unmanage(t.Context(), "nvim"))
			check()
		})
	}
}
