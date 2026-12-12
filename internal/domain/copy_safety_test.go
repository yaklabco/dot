package domain_test

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yaklabco/dot/internal/adapters"
	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/executor"
)

// Only the original move crosses devices. A rename inside the destination
// directory still uses the real filesystem.
type crossDeviceCopyFS struct {
	*adapters.OSFilesystem
	source string
}

func (fs crossDeviceCopyFS) Rename(ctx context.Context, from, to string) error {
	if from == fs.source {
		return syscall.EXDEV
	}
	return fs.OSFilesystem.Rename(ctx, from, to)
}

func (fs crossDeviceCopyFS) RemoveAll(ctx context.Context, path string) error {
	if path == fs.source {
		if err := fs.Remove(ctx, filepath.Join(path, "first")); err != nil {
			return err
		}
		return os.ErrPermission
	}
	return fs.OSFilesystem.RemoveAll(ctx, path)
}

func TestFileMoveCrossDeviceRemovalFailureRetainsCompleteCopy(t *testing.T) {
	for _, phase := range []string{"execute", "rollback"} {
		t.Run(phase, func(t *testing.T) {
			src := t.TempDir()
			dst := filepath.Join(t.TempDir(), "copy")
			fs := crossDeviceCopyFS{adapters.NewOSFilesystem(), src}
			for _, name := range []string{"first", "second"} {
				require.NoError(t, os.WriteFile(filepath.Join(src, name), []byte(name), 0600))
			}
			var err error
			if phase == "execute" {
				op := domain.NewFileMove("move", domain.MustParseTargetPath(src), domain.MustParsePath(dst))
				err = op.Execute(t.Context(), fs)
			} else {
				op := domain.NewFileMove("move", domain.MustParseTargetPath(dst), domain.MustParsePath(src))
				err = op.Rollback(t.Context(), fs)
			}
			require.ErrorIs(t, err, os.ErrPermission)
			require.NoFileExists(t, filepath.Join(src, "first"))
			require.FileExists(t, filepath.Join(src, "second"))
			for _, name := range []string{"first", "second"} {
				data, readErr := os.ReadFile(filepath.Join(dst, name))
				require.NoError(t, readErr)
				require.Equal(t, name, string(data))
			}
			require.ErrorContains(t, err, dst)
		})
	}
}

type interruptedCopyFS struct {
	*adapters.OSFilesystem
	cancel context.CancelFunc
}

func (fs interruptedCopyFS) ReadFile(ctx context.Context, path string) ([]byte, error) {
	if filepath.Base(path) == "second" {
		if fs.cancel != nil {
			fs.cancel()
			return nil, ctx.Err()
		}
		return nil, os.ErrPermission
	}
	return fs.OSFilesystem.ReadFile(ctx, path)
}

func TestDirCopyFailureLeavesOriginalLinkRestorable(t *testing.T) {
	for _, cause := range []string{"read error", "cancellation"} {
		t.Run(cause, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fs := interruptedCopyFS{OSFilesystem: adapters.NewOSFilesystem()}
			if cause == "cancellation" {
				fs.cancel = cancel
			}
			src, target := t.TempDir(), t.TempDir()
			link := filepath.Join(target, ".tools")
			for _, name := range []string{"first", "second"} {
				require.NoError(t, os.WriteFile(filepath.Join(src, name), []byte(name), 0600))
			}
			require.NoError(t, os.Symlink(src, link))
			plan := domain.Plan{Operations: []domain.Operation{
				domain.NewLinkDeleteWithDestination("unlink", domain.MustParseTargetPath(link), src),
				domain.NewDirCopy("restore", domain.MustParsePath(src), domain.MustParsePath(link)),
			}}
			exec := executor.New(executor.Opts{FS: fs, Logger: adapters.NewNoopLogger(), Concurrency: 1})
			result := exec.Execute(ctx, plan)
			require.True(t, result.IsErr())
			got, err := os.Readlink(link)
			require.NoError(t, err)
			require.Equal(t, src, got)
			entries, err := os.ReadDir(target)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			for _, name := range []string{"first", "second"} {
				data, err := os.ReadFile(filepath.Join(link, name))
				require.NoError(t, err)
				require.Equal(t, name, string(data))
			}
		})
	}
}

func TestDirCopyPopulatesReadOnlyDirectoryBeforeRestoringMode(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "copy")
	require.NoError(t, os.WriteFile(filepath.Join(src, "data"), []byte("contents"), 0600))
	require.NoError(t, os.Chmod(src, 0500))
	t.Cleanup(func() {
		_ = os.Chmod(src, 0700)
		_ = os.Chmod(dst, 0700)
	})
	op := domain.NewDirCopy("restore", domain.MustParsePath(src), domain.MustParsePath(dst))
	require.NoError(t, op.Execute(t.Context(), adapters.NewOSFilesystem()))
	data, err := os.ReadFile(filepath.Join(dst, "data"))
	require.NoError(t, err)
	require.Equal(t, "contents", string(data))
	info, err := os.Stat(dst)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0500), info.Mode().Perm())
}

func TestDirCopyKeepsExistingDestination(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dst, "local"), []byte("kept"), 0600))
	op := domain.NewDirCopy("restore", domain.MustParsePath(src), domain.MustParsePath(dst))
	require.Error(t, op.Execute(t.Context(), adapters.NewOSFilesystem()))
	data, err := os.ReadFile(filepath.Join(dst, "local"))
	require.NoError(t, err)
	require.Equal(t, "kept", string(data))
}

func TestDirCopyRollbackRestoresLinkAfterCommitFailure(t *testing.T) {
	src, target := t.TempDir(), t.TempDir()
	child := filepath.Join(src, "private")
	require.NoError(t, os.Mkdir(child, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(child, "data"), []byte("source"), 0600))
	require.NoError(t, os.Chmod(child, 0500))
	link := filepath.Join(target, ".tools")
	require.NoError(t, os.Symlink(src, link))
	t.Cleanup(func() {
		_ = os.Chmod(child, 0700)
		_ = os.Chmod(filepath.Join(link, "private"), 0700)
	})
	plan := domain.Plan{Operations: []domain.Operation{
		domain.NewLinkDeleteWithDestination("unlink", domain.MustParseTargetPath(link), src),
		domain.NewDirCopy("restore", domain.MustParsePath(src), domain.MustParsePath(link)),
	}}
	exec := executor.New(executor.Opts{FS: adapters.NewOSFilesystem(), Logger: adapters.NewNoopLogger(), Concurrency: 1})
	committed := false
	result := exec.ExecuteWithCommit(t.Context(), plan, func() error {
		committed = true
		return os.ErrPermission
	})
	require.True(t, committed)
	require.True(t, result.IsErr())
	got, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, src, got)
	info, err := os.Stat(child)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0500), info.Mode().Perm())
}
