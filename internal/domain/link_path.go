package domain

import (
	"context"
	"path/filepath"
)

type linkReader interface {
	ReadLink(context.Context, string) (string, error)
}

// LinkParent allows filesystems with directory aliases to identify the real
// location of a link. Virtual filesystems can use lexical paths.
func LinkParent(fs linkReader, target string) string {
	if resolver, ok := fs.(interface{ LinkParent(string) string }); ok {
		return resolver.LinkParent(target)
	}
	return filepath.Dir(target)
}

// LinkDestination resolves the stored link text against its containing directory.
func LinkDestination(fs linkReader, target, dest string) string {
	if filepath.IsAbs(dest) {
		return filepath.Clean(dest)
	}
	return filepath.Join(LinkParent(fs, target), dest)
}
