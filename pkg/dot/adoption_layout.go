package dot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/manifest"
)

// File packages carry their layout in the package itself. A directory linked
// as a whole must expose exactly its original contents, so its layout lives
// next to it. Neither representation contains absolute machine paths.
type adoptionLayout struct {
	Version int                        `json:"version"`
	Members map[string]manifest.Member `json:"members"`
}

func layoutPath(root string, directory bool) string {
	if directory {
		return filepath.Join(filepath.Dir(root), ".dot-adopt-"+filepath.Base(root)+".json")
	}
	return filepath.Join(root, ".dot-adopt.json")
}

// AdoptionPaths returns the portable target-to-source mapping for an adopted
// package. An ordinary package has no mapping and uses the repository layout.
func AdoptionPaths(ctx context.Context, fs FS, root string) (map[string]string, error) {
	layout, _, err := readLayout(ctx, fs, root)
	if err != nil {
		return nil, err
	}
	paths := make(map[string]string, len(layout.Members))
	for target, member := range layout.Members {
		paths[target] = member.Path
	}
	return paths, nil
}

func readLayout(ctx context.Context, fs FS, root string) (adoptionLayout, []byte, error) {
	for _, directory := range []bool{true, false} {
		path := layoutPath(root, directory)
		fi, err := fs.Lstat(ctx, path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return adoptionLayout{}, nil, err
		}
		if !fi.Mode().IsRegular() {
			return adoptionLayout{}, nil, fmt.Errorf("expected regular adoption metadata file %q", path)
		}
		data, err := fs.ReadFile(ctx, path)
		if err != nil {
			return adoptionLayout{}, nil, err
		}
		var layout adoptionLayout
		if err := json.Unmarshal(data, &layout); err != nil || layout.Version != 1 || len(layout.Members) == 0 {
			return adoptionLayout{}, nil, fmt.Errorf("invalid adoption metadata in %q", path)
		}
		if err := layout.validate(directory, path); err != nil {
			return adoptionLayout{}, nil, err
		}
		return layout, data, nil
	}
	return adoptionLayout{Version: 1, Members: make(map[string]manifest.Member)}, nil, nil
}

func (layout adoptionLayout) validate(directory bool, path string) error {
	for target, member := range layout.Members {
		if !localMember(target) || !member.Adopted || !filepath.IsLocal(member.Path) {
			return fmt.Errorf("invalid adopted target %q in %q", target, path)
		}
		want := translatePathComponents(target)
		if directory {
			if len(layout.Members) != 1 || !member.Directory {
				return fmt.Errorf("invalid directory adoption metadata in %q", path)
			}
			want = "."
		}
		if member.Path != want {
			return fmt.Errorf("invalid adopted target %q in %q", target, path)
		}
	}
	return nil
}

func (s *AdoptService) planLayout(ctx context.Context, root string, ops []Operation) (Operation, error) {
	layout, previous, err := readLayout(ctx, s.fs, root)
	if err != nil {
		return nil, err
	}
	directory := false
	for _, op := range ops {
		link, ok := op.(LinkCreate)
		if !ok {
			continue
		}
		target, _ := filepath.Rel(s.targetDir, link.Target.String())
		path, _ := filepath.Rel(root, link.Source.String())
		fi, err := s.fs.Lstat(ctx, link.Target.String())
		if err != nil {
			return nil, err
		}
		layout.Members[target] = manifest.Member{Path: path, Directory: fi.IsDir(), Symlink: fi.Mode()&os.ModeSymlink != 0, Adopted: true}
		directory = directory || path == "."
	}
	for _, member := range layout.Members {
		if member.Path == "." && len(layout.Members) > 1 {
			return nil, fmt.Errorf("a linked directory needs its own package: %s", root)
		}
	}
	data, err := json.MarshalIndent(layout, "", "  ")
	if err != nil {
		return nil, err
	}
	return writeLayout{path: layoutPath(root, directory), data: data, previous: previous}, nil
}

// writeLayout is checkpointed alongside the file moves and links.
type writeLayout struct {
	path           string
	data, previous []byte
}

func (op writeLayout) ID() OperationID           { return OperationID("adopt-layout-" + op.path) }
func (op writeLayout) Kind() OperationKind       { return domain.OpKindWriteLayout }
func (op writeLayout) Dependencies() []Operation { return nil }
func (op writeLayout) Validate() error           { return nil }
func (op writeLayout) String() string            { return "Record adoption layout in " + op.path }
func (op writeLayout) Equals(other Operation) bool {
	o, ok := other.(writeLayout)
	return ok && o.path == op.path && bytes.Equal(o.data, op.data)
}
func (op writeLayout) Execute(ctx context.Context, fs FS) error {
	return op.write(ctx, fs, op.data)
}
func (op writeLayout) Rollback(ctx context.Context, fs FS) error {
	if op.previous == nil {
		return fs.Remove(ctx, op.path)
	}
	return op.write(ctx, fs, op.previous)
}

func (op writeLayout) write(ctx context.Context, fs FS, data []byte) error {
	tmp := op.path + "." + uuid.NewString()
	if err := fs.WriteFile(ctx, tmp, data, 0600); err != nil {
		return err
	}
	if err := fs.Rename(ctx, tmp, op.path); err != nil {
		_ = fs.Remove(context.WithoutCancel(ctx), tmp)
		return err
	}
	return nil
}
