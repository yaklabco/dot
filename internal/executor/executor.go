// Package executor implements the imperative shell for executing plans.
// It provides transaction safety with two-phase commit and rollback capabilities.
package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/yaklabco/dot/internal/domain"
)

// Executor executes validated plans with transaction safety.
type Executor struct {
	relativeLinks bool
	fs            domain.FS
	log           domain.Logger
	tracer        domain.Tracer
	checkpoint    CheckpointStore
	concurrency   int
}

// Opts configures executor creation.
type Opts struct {
	RelativeLinks bool
	FS            domain.FS
	Logger        domain.Logger
	Tracer        domain.Tracer
	Metrics       domain.Metrics
	Checkpoint    CheckpointStore
	// Concurrency limits the number of concurrent operations within a batch.
	// If zero, defaults to runtime.NumCPU().
	// If negative, no limit is applied (all operations in batch run concurrently).
	Concurrency int
}

// New creates a new Executor with the given options.
// If no checkpoint store is provided, a memory-based store is used.
// For metrics collection, wrap the returned executor with NewInstrumented().
func New(opts Opts) *Executor {
	if opts.Tracer == nil {
		opts.Tracer = domain.NewNoopTracer()
	}
	if opts.Checkpoint == nil {
		opts.Checkpoint = NewMemoryCheckpointStore()
	}

	return &Executor{
		relativeLinks: opts.RelativeLinks,
		fs:            opts.FS,
		log:           opts.Logger,
		tracer:        opts.Tracer,
		checkpoint:    opts.Checkpoint,
		concurrency:   opts.Concurrency,
	}
}

// WithRelativeLinks copies the executor with a link mode for this installation.
func (e Executor) WithRelativeLinks(relative bool) *Executor {
	e.relativeLinks = relative
	return &e
}

// Execute executes a plan with two-phase commit and automatic rollback on failure.
func (e *Executor) Execute(ctx context.Context, plan domain.Plan) domain.Result[ExecutionResult] {
	return e.ExecuteWithCommit(ctx, plan, nil)
}

// ExecuteWithCommit retains the rollback checkpoint until commit succeeds.
// The callback must publish its changes atomically, e.g. by renaming a file.
func (e *Executor) ExecuteWithCommit(ctx context.Context, plan domain.Plan, commit func() error) domain.Result[ExecutionResult] {
	ctx, span := e.tracer.Start(ctx, "executor.Execute")
	defer span.End()

	// Validate plan is not empty
	if len(plan.Operations) == 0 {
		err := domain.ErrEmptyPlan{}
		e.log.Error(ctx, "empty_plan")
		span.RecordError(err)
		return domain.Err[ExecutionResult](err)
	}

	e.log.Info(ctx, "executing_plan",
		"operation_count", len(plan.Operations))

	// Phase 1: Prepare - validate all operations
	if err := e.prepare(ctx, plan); err != nil {
		e.log.Error(ctx, "prepare_failed", "error", err)
		span.RecordError(err)
		return domain.Err[ExecutionResult](err)
	}

	// Create checkpoint before execution
	checkpoint := e.checkpoint.Create(ctx)
	e.log.Info(ctx, "checkpoint_created", "checkpoint_id", checkpoint.ID)

	// Phase 2: Commit - execute operations
	var result ExecutionResult
	if plan.CanParallelize() {
		result = e.executeParallel(ctx, plan, checkpoint)
	} else {
		result = e.executeSequential(ctx, plan, checkpoint)
	}

	if commit != nil && result.Success() && len(result.Errors) == 0 {
		if err := commit(); err != nil {
			result.Errors = append(result.Errors, err)
		}
	}

	// Check if execution was cancelled or failed
	if len(result.Failed) > 0 || len(result.Errors) > 0 {
		var cancelErr domain.ErrExecutionCancelled
		isCancelled := errors.As(errors.Join(result.Errors...), &cancelErr)

		// Perform rollback if operations were executed. rollback detaches
		// from cancellation internally, so executed operations are reverted
		// even when execution stopped because ctx was cancelled.
		if len(result.Executed) > 0 {
			e.log.Warn(ctx, "execution_failed_rolling_back",
				"executed", len(result.Executed),
				"failed_count", len(result.Failed),
				"cancelled", isCancelled)
			rolledBack, rollbackFailed := e.rollback(ctx, result.Executed, checkpoint)
			result.RolledBack = rolledBack
			result.RollbackFailed = rollbackFailed
		}

		// Return appropriate error
		if isCancelled {
			return domain.Err[ExecutionResult](cancelErr)
		}

		// Return execution failure
		err := domain.ErrExecutionFailed{
			Executed:       len(result.Executed),
			Failed:         len(result.Failed),
			RolledBack:     len(result.RolledBack),
			RollbackFailed: len(result.RollbackFailed),
			Errors:         result.Errors,
		}
		return domain.Err[ExecutionResult](err)
	}

	// Success - delete checkpoint
	if err := e.checkpoint.Delete(ctx, checkpoint.ID); err != nil {
		e.log.Error(ctx, "checkpoint_delete_failed", "checkpoint_id", checkpoint.ID, "error", err)
		return domain.Err[ExecutionResult](fmt.Errorf("checkpoint cleanup failed: %w", err))
	}

	e.log.Info(ctx, "execution_complete", "operations", len(result.Executed))

	return domain.Ok(result)
}

// Preflight checks exactly the preconditions used by execution, without writing.
func (e *Executor) Preflight(ctx context.Context, plan domain.Plan) error {
	return e.prepare(ctx, plan)
}

// prepare validates all operations and checks preconditions.
func (e *Executor) prepare(ctx context.Context, plan domain.Plan) error {
	ctx, span := e.tracer.Start(ctx, "executor.Prepare")
	defer span.End()

	e.log.Debug(ctx, "preparing_plan", "operations", len(plan.Operations))

	// Track directories and files that will be created by earlier operations
	pendingDirs := make(map[string]struct{})
	pendingFiles := make(map[string]struct{})

	for _, op := range plan.Operations {
		// Check for context cancellation
		if err := ctx.Err(); err != nil {
			e.log.Warn(ctx, "prepare_cancelled", "context_error", err)
			span.RecordError(err)
			return fmt.Errorf("prepare cancelled: %w", err)
		}

		if err := op.Validate(); err != nil {
			return fmt.Errorf("validation failed for %v: %w", op.ID(), err)
		}

		if err := e.checkPreconditionsWithPending(ctx, op, pendingDirs, pendingFiles); err != nil {
			return fmt.Errorf("precondition check failed for %v: %w", op.ID(), err)
		}

		// Track directory creations for subsequent operations
		if dirOp, ok := op.(domain.DirCreate); ok {
			pendingDirs[dirOp.Path.String()] = struct{}{}
		}

		// Track file moves for subsequent operations
		if moveOp, ok := op.(domain.FileMove); ok {
			pendingFiles[moveOp.Dest.String()] = struct{}{}
		}
	}

	e.log.Debug(ctx, "prepare_complete")
	return nil
}

// checkPreconditions verifies operation preconditions before execution.
func (e *Executor) checkPreconditions(ctx context.Context, op domain.Operation) error {
	return e.checkPreconditionsWithPending(ctx, op, nil, nil)
}

// checkPreconditionsWithPending verifies preconditions accounting for pending directory and file creations.
func (e *Executor) checkPreconditionsWithPending(ctx context.Context, op domain.Operation, pendingDirs map[string]struct{}, pendingFiles map[string]struct{}) error {
	switch operation := op.(type) {
	case domain.LinkCreate:
		return e.checkLinkCreatePreconditionsWithPending(ctx, operation, pendingDirs, pendingFiles)
	case domain.LinkDelete:
		return e.checkLinkDeletePreconditions(ctx, operation)
	case domain.DirCreate:
		return e.checkDirCreatePreconditionsWithPending(ctx, operation, pendingDirs)
	case domain.FileMove:
		return e.checkFileMovePreconditionsWithPending(ctx, operation, pendingDirs)
	default:
		return nil
	}
}

// checkLinkDeletePreconditions verifies that a LinkDelete target is either
// absent or a symlink still pointing at the destination recorded at plan time.
func (e *Executor) checkLinkDeletePreconditions(ctx context.Context, op domain.LinkDelete) error {
	target := op.Target.String()

	info, err := e.fs.Lstat(ctx, target)
	if err != nil {
		if os.IsNotExist(err) {
			// Already gone - the operation is an idempotent no-op.
			return nil
		}
		return fmt.Errorf("lstat %s: %w", target, err)
	}

	if info.Mode()&os.ModeSymlink == 0 {
		return domain.ErrUnsafeDelete{
			Path:   target,
			Reason: "expected a symlink but found a regular file or directory",
		}
	}

	if op.Destination != "" {
		actual, err := e.fs.ReadLink(ctx, target)
		if err != nil {
			return fmt.Errorf("readlink %s: %w", target, err)
		}
		if actual != op.Destination {
			return domain.ErrUnsafeDelete{
				Path:   target,
				Reason: fmt.Sprintf("symlink points to %q, expected %q", actual, op.Destination),
			}
		}
	}

	return nil
}

func (e *Executor) checkLinkCreatePreconditions(ctx context.Context, op domain.LinkCreate) error {
	return e.checkLinkCreatePreconditionsWithPending(ctx, op, nil, nil)
}

func (e *Executor) checkLinkCreatePreconditionsWithPending(ctx context.Context, op domain.LinkCreate, pendingDirs map[string]struct{}, pendingFiles map[string]struct{}) error {
	// Verify source exists or will exist after a pending operation
	sourceStr := op.Source.String()
	sourceExists := e.fs.Exists(ctx, sourceStr)

	// Check if source will be created by a pending directory or file operation
	if !sourceExists {
		if pendingDirs != nil {
			if _, ok := pendingDirs[sourceStr]; ok {
				sourceExists = true
			}
		}
		if !sourceExists && pendingFiles != nil {
			if _, ok := pendingFiles[sourceStr]; ok {
				sourceExists = true
			}
		}
	}

	if !sourceExists {
		return domain.ErrSourceNotFound{Path: sourceStr}
	}

	// Verify target parent directory exists (or will exist)
	parent := op.Target.Parent()
	if !parent.IsOk() {
		return parent.UnwrapErr()
	}
	parentPath := parent.Unwrap()
	parentStr := parentPath.String()

	// Check if parent exists in filesystem OR will be created
	parentExists := e.fs.Exists(ctx, parentStr)
	if !parentExists && pendingDirs != nil {
		_, parentExists = pendingDirs[parentStr]
	}

	if !parentExists {
		return domain.ErrParentNotFound{Path: parentStr}
	}

	// Check write permission on parent if it already exists
	if e.fs.Exists(ctx, parentStr) {
		info, err := e.fs.Stat(ctx, parentStr)
		if err != nil {
			return err
		}

		if info.Mode().Perm()&domain.PermUserW == 0 {
			return domain.ErrPermissionDenied{
				Path:      parentStr,
				Operation: "write",
			}
		}
	}

	return nil
}

func (e *Executor) checkDirCreatePreconditions(ctx context.Context, op domain.DirCreate) error {
	return e.checkDirCreatePreconditionsWithPending(ctx, op, nil)
}

func (e *Executor) checkDirCreatePreconditionsWithPending(ctx context.Context, op domain.DirCreate, pendingDirs map[string]struct{}) error {
	// Check parent directory exists (or will exist)
	parent := op.Path.Parent()
	if !parent.IsOk() {
		// Root directory or no parent
		return nil
	}
	parentPath := parent.Unwrap()
	parentStr := parentPath.String()

	// Check if parent exists in filesystem OR will be created
	parentExists := e.fs.Exists(ctx, parentStr)
	if !parentExists && pendingDirs != nil {
		_, parentExists = pendingDirs[parentStr]
	}

	if !parentExists {
		return domain.ErrParentNotFound{Path: parentStr}
	}

	// Check write permission on parent if it already exists
	if e.fs.Exists(ctx, parentStr) {
		info, err := e.fs.Stat(ctx, parentStr)
		if err != nil {
			return err
		}

		if info.Mode().Perm()&domain.PermUserW == 0 {
			return domain.ErrPermissionDenied{
				Path:      parentStr,
				Operation: "write",
			}
		}
	}

	return nil
}

func (e *Executor) checkFileMovePreconditions(ctx context.Context, op domain.FileMove) error {
	return e.checkFileMovePreconditionsWithPending(ctx, op, nil)
}

func (e *Executor) checkFileMovePreconditionsWithPending(ctx context.Context, op domain.FileMove, pendingDirs map[string]struct{}) error {
	// Verify source exists
	if !e.fs.Exists(ctx, op.Source.String()) {
		return domain.ErrSourceNotFound{Path: op.Source.String()}
	}

	// Verify destination parent exists (or will exist)
	parent := op.Dest.Parent()
	if !parent.IsOk() {
		return parent.UnwrapErr()
	}
	parentPath := parent.Unwrap()
	parentStr := parentPath.String()

	// Check if parent exists in filesystem OR will be created
	parentExists := e.fs.Exists(ctx, parentStr)
	if !parentExists && pendingDirs != nil {
		_, parentExists = pendingDirs[parentStr]
	}

	if !parentExists {
		return domain.ErrParentNotFound{Path: parentStr}
	}

	return nil
}

// executeSequential executes operations sequentially, stopping on first failure.
func (e *Executor) executeOperation(ctx context.Context, op domain.Operation) error {
	if link, ok := op.(domain.LinkCreate); ok && e.relativeLinks {
		return link.ExecuteRelative(ctx, e.fs)
	}
	return op.Execute(ctx, e.fs)
}

func (e *Executor) executeSequential(ctx context.Context, plan domain.Plan, checkpoint *Checkpoint) ExecutionResult {
	result := ExecutionResult{
		Executed:   []domain.OperationID{},
		Failed:     []domain.OperationID{},
		RolledBack: []domain.OperationID{},
		Errors:     []error{},
	}

	for i, op := range plan.Operations {
		// Check for context cancellation before each operation
		if err := ctx.Err(); err != nil {
			skipped := len(plan.Operations) - i
			e.log.Warn(ctx, "execution_cancelled",
				"executed", len(result.Executed),
				"skipped", skipped,
				"context_error", err)

			cancelErr := domain.ErrExecutionCancelled{
				Executed: len(result.Executed),
				Skipped:  skipped,
			}
			result.Errors = append(result.Errors, cancelErr)
			return result
		}

		opID := op.ID()

		ctx, span := e.tracer.Start(ctx, "operation.Execute")
		e.log.Debug(ctx, "executing_operation",
			"op_id", opID,
			"op_kind", op.Kind())

		if err := e.executeOperation(ctx, op); err != nil {
			e.log.Error(ctx, "operation_failed", "op_id", opID, "error", err)
			result.Failed = append(result.Failed, opID)
			result.Errors = append(result.Errors, err)
			span.RecordError(err)
			span.End()
			break
		}

		result.Executed = append(result.Executed, opID)
		checkpoint.Record(opID, op)
		span.End()
	}

	return result
}

// rollback reverses executed operations in reverse order.
// It returns the operations whose rollback actually restored state and the
// operations whose rollback failed or was impossible.
//
// Rollback runs on a context detached from cancellation: when execution
// stops because the caller's context was cancelled (e.g. Ctrl-C mid-plan),
// the rollback must still complete, and filesystem adapters check ctx.Err()
// on every call. context.WithoutCancel preserves context values (tracing,
// logging) while ignoring the parent's cancellation.
func (e *Executor) rollback(ctx context.Context, executed []domain.OperationID, checkpoint *Checkpoint) (rolledBack, rollbackFailed []domain.OperationID) {
	ctx = context.WithoutCancel(ctx)

	ctx, span := e.tracer.Start(ctx, "executor.Rollback")
	defer span.End()

	e.log.Warn(ctx, "starting_rollback", "operations", len(executed))

	// Rollback in reverse order
	for i := len(executed) - 1; i >= 0; i-- {
		opID := executed[i]
		op := checkpoint.Lookup(opID)

		if op == nil {
			e.log.Error(ctx, "operation_not_in_checkpoint", "op_id", opID)
			rollbackFailed = append(rollbackFailed, opID)
			continue
		}

		e.log.Debug(ctx, "rolling_back_operation", "op_id", opID, "op_kind", op.Kind())

		if err := op.Rollback(ctx, e.fs); err != nil {
			e.log.Error(ctx, "rollback_failed", "op_id", opID, "error", err)
			rollbackFailed = append(rollbackFailed, opID)
			// Continue rolling back other operations
		} else {
			rolledBack = append(rolledBack, opID)
		}
	}

	e.log.Info(ctx, "rollback_complete",
		"attempted", len(executed),
		"succeeded", len(rolledBack),
		"failed", len(rollbackFailed))

	return rolledBack, rollbackFailed
}

// executeParallel executes operations in parallel batches based on dependencies.
func (e *Executor) executeParallel(ctx context.Context, plan domain.Plan, checkpoint *Checkpoint) ExecutionResult {
	batches := plan.ParallelBatches()

	e.log.Info(ctx, "executing_parallel",
		"batch_count", len(batches),
		"total_operations", len(plan.Operations))

	result := ExecutionResult{
		Executed:   []domain.OperationID{},
		Failed:     []domain.OperationID{},
		RolledBack: []domain.OperationID{},
		Errors:     []error{},
	}

	for i, batch := range batches {
		// Check for context cancellation before each batch
		if err := ctx.Err(); err != nil {
			// Count remaining operations in unprocessed batches
			skipped := 0
			for j := i; j < len(batches); j++ {
				skipped += len(batches[j])
			}

			e.log.Warn(ctx, "parallel_execution_cancelled",
				"executed", len(result.Executed),
				"skipped", skipped,
				"context_error", err)

			cancelErr := domain.ErrExecutionCancelled{
				Executed: len(result.Executed),
				Skipped:  skipped,
			}
			result.Errors = append(result.Errors, cancelErr)
			return result
		}

		e.log.Debug(ctx, "executing_batch", "batch", i, "size", len(batch))

		batchResult := e.executeBatch(ctx, batch, checkpoint)

		result.Executed = append(result.Executed, batchResult.Executed...)
		result.Failed = append(result.Failed, batchResult.Failed...)
		result.Errors = append(result.Errors, batchResult.Errors...)

		if len(batchResult.Failed) > 0 {
			// Stop on first batch failure
			e.log.Error(ctx, "batch_failed", "batch", i, "failures", len(batchResult.Failed))
			break
		}
	}

	return result
}

// executeBatch executes a batch of operations concurrently, respecting the concurrency limit.
func (e *Executor) executeBatch(ctx context.Context, batch []domain.Operation, checkpoint *Checkpoint) ExecutionResult {
	result := ExecutionResult{
		Executed:   []domain.OperationID{},
		Failed:     []domain.OperationID{},
		RolledBack: []domain.OperationID{},
		Errors:     []error{},
	}

	if len(batch) == 0 {
		return result
	}

	// If only one operation, execute sequentially
	if len(batch) == 1 {
		op := batch[0]
		opID := op.ID()

		e.log.Debug(ctx, "executing_operation", "op_id", opID, "op_kind", op.Kind())

		if err := e.executeOperation(ctx, op); err != nil {
			e.log.Error(ctx, "operation_failed", "op_id", opID, "error", err)
			result.Failed = append(result.Failed, opID)
			result.Errors = append(result.Errors, err)
		} else {
			result.Executed = append(result.Executed, opID)
			checkpoint.Record(opID, op)
		}

		return result
	}

	// Determine effective concurrency limit
	limit := e.concurrency
	if limit == 0 {
		limit = runtime.NumCPU()
	}
	// Negative means no limit; also cap at batch size
	if limit < 0 || limit > len(batch) {
		limit = len(batch)
	}

	// Execute multiple operations concurrently with limited parallelism
	type opResult struct {
		id  domain.OperationID
		err error
	}

	resultCh := make(chan opResult, len(batch))
	semaphore := make(chan struct{}, limit) // Limits concurrent goroutines

	for _, op := range batch {
		semaphore <- struct{}{} // Acquire semaphore slot
		go func(operation domain.Operation) {
			defer func() { <-semaphore }() // Release semaphore slot

			opID := operation.ID()

			e.log.Debug(ctx, "executing_operation_parallel",
				"op_id", opID,
				"op_kind", operation.Kind())

			err := e.executeOperation(ctx, operation)
			resultCh <- opResult{id: opID, err: err}
		}(op)
	}

	// Collect results
	opMap := make(map[domain.OperationID]domain.Operation)
	for _, op := range batch {
		opMap[op.ID()] = op
	}

	for i := 0; i < len(batch); i++ {
		res := <-resultCh

		if res.err != nil {
			e.log.Error(ctx, "operation_failed", "op_id", res.id, "error", res.err)
			result.Failed = append(result.Failed, res.id)
			result.Errors = append(result.Errors, res.err)
		} else {
			result.Executed = append(result.Executed, res.id)
			checkpoint.Record(res.id, opMap[res.id])
		}
	}

	return result
}
