package dot

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/google/uuid"
	"github.com/yaklabco/dot/internal/executor"
)

// Retain purged packages and overwritten files until the manifest commit.
// Renames within the same parent preserve the original contents and mode.
func executeWithStaging(ctx context.Context, exec *executor.Executor, fs FS, plan Plan, commit func() error) error {
	plan.Operations = slices.Clone(plan.Operations)
	var staged []string
	for i, op := range plan.Operations {
		var path string
		switch typed := op.(type) {
		case DirRemoveAll:
			path = typed.Path.String()
		case FileDelete:
			if typed.Backup.String() == "" {
				path = typed.Path.String()
			}
		}
		if path == "" {
			continue
		}
		temp := filepath.Join(filepath.Dir(path), ".dot-purge-"+uuid.NewString())
		plan.Operations[i] = NewFileMove(op.ID(), NewTargetPath(path).Unwrap(), NewFilePath(temp).Unwrap())
		staged = append(staged, temp)
	}
	if len(staged) > 0 {
		plan.Batches = nil
	}
	result := exec.ExecuteWithCommit(ctx, plan, commit)
	if result.IsErr() {
		return result.UnwrapErr()
	}
	var failures []error
	for _, path := range staged {
		if err := fs.RemoveAll(context.WithoutCancel(ctx), path); err != nil {
			failures = append(failures, fmt.Errorf("changes saved but could not delete retained path %q: %w", path, err))
		}
	}
	return errors.Join(failures...)
}
