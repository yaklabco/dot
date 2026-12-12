package dot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yaklabco/dot/internal/scanner"
)

func localMember(path string) bool {
	return filepath.IsLocal(path) && path != "." && filepath.Clean(path) == path
}

func validPackagePath(name string) bool {
	if !localMember(name) {
		return false
	}
	for part := range strings.SplitSeq(name, string(filepath.Separator)) {
		if strings.EqualFold(part, ".git") || strings.ContainsRune(part, 0) || !localMember(scanner.TranslatePackageName(part)) {
			return false
		}
	}
	return true
}

func isReservedPackageName(name string) bool {
	for part := range strings.SplitSeq(name, string(filepath.Separator)) {
		if scanner.IsReservedPackageName(part) {
			return true
		}
	}
	return false
}

// A local path can still leave the selected root through a symlink. Check
// existing directories from the root down before planning any changes.
func checkDirectories(ctx context.Context, fs FS, root, relative string) error {
	if !filepath.IsLocal(relative) || filepath.Clean(relative) != relative {
		return fmt.Errorf("invalid directory %q", relative)
	}
	if relative == "." {
		return nil
	}
	for part := range strings.SplitSeq(relative, string(filepath.Separator)) {
		root = filepath.Join(root, part)
		info, err := fs.Lstat(ctx, root)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("cannot use symlink %q as an intermediate directory", root)
		}
		if !info.IsDir() {
			return fmt.Errorf("expected directory at %q", root)
		}
	}
	return nil
}
