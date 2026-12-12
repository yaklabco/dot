package planner

import (
	"fmt"
	"path/filepath"

	"github.com/yaklabco/dot/internal/domain"
)

// ConflictType categorizes conflicts by their nature
type ConflictType int

const (
	// ConflictFileExists indicates a file exists at the link target location
	ConflictFileExists ConflictType = iota
	// ConflictWrongLink indicates a symlink points to the wrong source
	ConflictWrongLink
	// ConflictPermission indicates permission denied for operation
	ConflictPermission
	// ConflictCircular indicates a circular symlink dependency
	ConflictCircular
	// ConflictDirExpected indicates a directory was expected but file found
	ConflictDirExpected
	// ConflictFileExpected indicates a file was expected but directory found
	ConflictFileExpected
)

// String returns the string representation of ConflictType
func (ct ConflictType) String() string {
	switch ct {
	case ConflictFileExists:
		return "file_exists"
	case ConflictWrongLink:
		return "wrong_link"
	case ConflictPermission:
		return "permission"
	case ConflictCircular:
		return "circular"
	case ConflictDirExpected:
		return "dir_expected"
	case ConflictFileExpected:
		return "file_expected"
	default:
		return "unknown"
	}
}

// Suggestion provides actionable resolution guidance
type Suggestion struct {
	Action      string // What to do
	Explanation string // Why this helps
	Example     string // Example command (optional)
}

// Conflict represents a detected conflict during planning
type Conflict struct {
	Type        ConflictType
	Path        domain.FilePath
	Details     string
	Context     map[string]string // Additional context
	Suggestions []Suggestion
}

// NewConflict creates a new Conflict with the given type, path, and details
func NewConflict(ct ConflictType, path domain.FilePath, details string) Conflict {
	return Conflict{
		Type:        ct,
		Path:        path,
		Details:     details,
		Context:     make(map[string]string),
		Suggestions: []Suggestion{},
	}
}

// WithContext adds a context key-value pair to the conflict
func (c Conflict) WithContext(key, value string) Conflict {
	newContext := make(map[string]string, len(c.Context)+1)
	for k, v := range c.Context {
		newContext[k] = v
	}
	newContext[key] = value
	c.Context = newContext
	return c
}

// WithSuggestion adds a suggestion to the conflict
func (c Conflict) WithSuggestion(s Suggestion) Conflict {
	newSuggestions := make([]Suggestion, len(c.Suggestions)+1)
	copy(newSuggestions, c.Suggestions)
	newSuggestions[len(c.Suggestions)] = s
	c.Suggestions = newSuggestions
	return c
}

// WarningSeverity indicates the severity level of a warning
type WarningSeverity int

const (
	// WarnInfo is informational only
	WarnInfo WarningSeverity = iota
	// WarnCaution requires attention
	WarnCaution
	// WarnDanger indicates potentially destructive operation
	WarnDanger
)

// String returns the string representation of WarningSeverity
func (ws WarningSeverity) String() string {
	switch ws {
	case WarnInfo:
		return "info"
	case WarnCaution:
		return "caution"
	case WarnDanger:
		return "danger"
	default:
		return "unknown"
	}
}

// Warning represents a non-fatal issue
type Warning struct {
	Message  string
	Severity WarningSeverity
	Context  map[string]string
}

// ResolutionStatus indicates the outcome of conflict resolution
type ResolutionStatus int

const (
	// ResolveOK indicates no conflict, proceed with operation
	ResolveOK ResolutionStatus = iota
	// ResolveConflict indicates unresolved conflict, operation fails
	ResolveConflict
	// ResolveWarning indicates resolved with warning
	ResolveWarning
	// ResolveSkip indicates operation was skipped
	ResolveSkip
)

// String returns the string representation of ResolutionStatus
func (rs ResolutionStatus) String() string {
	switch rs {
	case ResolveOK:
		return "ok"
	case ResolveConflict:
		return "conflict"
	case ResolveWarning:
		return "warning"
	case ResolveSkip:
		return "skip"
	default:
		return "unknown"
	}
}

// ResolutionOutcome captures the result of resolving a single operation
type ResolutionOutcome struct {
	Status     ResolutionStatus
	Operations []domain.Operation // Modified operations after resolution
	Conflict   *Conflict          // If status is ResolveConflict
	Warning    *Warning           // If status is ResolveWarning
	Skipped    []domain.Operation // Operations whose desired effect already exists on disk
}

// ResolveResult contains all resolved operations, conflicts, and warnings
type ResolveResult struct {
	Operations []domain.Operation
	Conflicts  []Conflict
	Warnings   []Warning
	// Skipped holds operations that were not emitted because their desired
	// effect already exists on disk (e.g. a symlink that already points at
	// the correct source). They carry no work but still describe managed state.
	Skipped []domain.Operation
}

// NewResolveResult creates a new ResolveResult with the given operations
func NewResolveResult(ops []domain.Operation) ResolveResult {
	if ops == nil {
		ops = []domain.Operation{}
	}
	return ResolveResult{
		Operations: ops,
		Conflicts:  []Conflict{},
		Warnings:   []Warning{},
		Skipped:    []domain.Operation{},
	}
}

// WithConflict adds a conflict to the result
func (r ResolveResult) WithConflict(c Conflict) ResolveResult {
	newConflicts := make([]Conflict, len(r.Conflicts)+1)
	copy(newConflicts, r.Conflicts)
	newConflicts[len(r.Conflicts)] = c
	r.Conflicts = newConflicts
	return r
}

// WithWarning adds a warning to the result
func (r ResolveResult) WithWarning(w Warning) ResolveResult {
	newWarnings := make([]Warning, len(r.Warnings)+1)
	copy(newWarnings, r.Warnings)
	newWarnings[len(r.Warnings)] = w
	r.Warnings = newWarnings
	return r
}

// HasConflicts returns true if there are any conflicts
func (r ResolveResult) HasConflicts() bool {
	return len(r.Conflicts) > 0
}

// ConflictCount returns the number of conflicts
func (r ResolveResult) ConflictCount() int {
	return len(r.Conflicts)
}

// WarningCount returns the number of warnings
func (r ResolveResult) WarningCount() int {
	return len(r.Warnings)
}

// FileInfo represents basic file information
type FileInfo struct {
	Size int64
	Mode uint32
}

// LinkTarget represents a symlink target
type LinkTarget struct {
	Target string
}

// CurrentState represents the current filesystem state
type CurrentState struct {
	Files map[string]FileInfo   // Regular files at target paths
	Links map[string]LinkTarget // Existing symlinks
	Dirs  map[string]struct{}   // Existing directories (set)
}

// detectLinkCreateConflicts checks for conflicts when creating a symlink
func detectLinkCreateConflicts(op domain.LinkCreate, current CurrentState) ResolutionOutcome {
	targetKey := op.Target.String()
	if _, exists := current.Dirs[targetKey]; exists {
		path := domain.NewFilePath(targetKey).Unwrap()
		return applyFailPolicy(NewConflict(ConflictFileExpected, path, "Directory exists where a symlink is required"))
	}

	// Check if symlink already exists and points to the correct location
	if link, exists := current.Links[targetKey]; exists {
		dest := link.Target
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(targetKey), dest)
		}
		if filepath.Clean(dest) == op.Source.String() {
			// Link already correct: no operation needed, but the link is part of
			// the desired state and must still be recorded in the manifest.
			return ResolutionOutcome{
				Status:  ResolveSkip,
				Skipped: []domain.Operation{op},
			}
		}
		// Symlink exists but points elsewhere
		targetFilePathResult := domain.NewFilePath(op.Target.String())
		if targetFilePathResult.IsErr() {
			// If we cannot create a FilePath, return a generic conflict
			conflict := NewConflict(
				ConflictWrongLink,
				domain.FilePath{}, // Empty path as fallback
				fmt.Sprintf("Symlink points to %s, expected %s (invalid path: %v)", link.Target, op.Source.String(), targetFilePathResult.UnwrapErr()),
			)
			return ResolutionOutcome{
				Status:   ResolveConflict,
				Conflict: &conflict,
			}
		}
		targetFilePath := targetFilePathResult.Unwrap()
		conflict := NewConflict(
			ConflictWrongLink,
			targetFilePath,
			fmt.Sprintf("Symlink points to %s, expected %s", link.Target, op.Source.String()),
		)
		return ResolutionOutcome{
			Status:   ResolveConflict,
			Conflict: &conflict,
		}
	}

	// Check if regular file exists at target
	if fileInfo, exists := current.Files[targetKey]; exists {
		targetFilePathResult := domain.NewFilePath(op.Target.String())
		if targetFilePathResult.IsErr() {
			// If we cannot create a FilePath, return a generic conflict
			conflict := NewConflict(
				ConflictFileExists,
				domain.FilePath{}, // Empty path as fallback
				fmt.Sprintf("File exists at target (size=%d, invalid path: %v)", fileInfo.Size, targetFilePathResult.UnwrapErr()),
			)
			return ResolutionOutcome{
				Status:   ResolveConflict,
				Conflict: &conflict,
			}
		}
		targetFilePath := targetFilePathResult.Unwrap()
		conflict := NewConflict(
			ConflictFileExists,
			targetFilePath,
			fmt.Sprintf("File exists at target (size=%d)", fileInfo.Size),
		)
		return ResolutionOutcome{
			Status:   ResolveConflict,
			Conflict: &conflict,
		}
	}

	// No conflict
	return ResolutionOutcome{
		Status:     ResolveOK,
		Operations: []domain.Operation{op},
	}
}

// detectDirCreateConflicts checks for conflicts when creating a directory
func detectDirCreateConflicts(op domain.DirCreate, current CurrentState) ResolutionOutcome {
	pathKey := op.Path.String()
	if link, exists := current.Links[pathKey]; exists {
		return applyFailPolicy(NewConflict(ConflictDirExpected, op.Path, fmt.Sprintf("Symlink to %q blocks the directory", link.Target)))
	}

	// Check if directory already exists
	if _, exists := current.Dirs[pathKey]; exists {
		// Directory already exists, skip
		return ResolutionOutcome{
			Status: ResolveSkip,
		}
	}

	// Check if file exists where directory is expected
	if _, exists := current.Files[pathKey]; exists {
		conflict := NewConflict(
			ConflictFileExpected,
			op.Path,
			"File exists where directory expected",
		)
		return ResolutionOutcome{
			Status:   ResolveConflict,
			Conflict: &conflict,
		}
	}

	// No conflict
	return ResolutionOutcome{
		Status:     ResolveOK,
		Operations: []domain.Operation{op},
	}
}

// resolveOperation applies policies to resolve conflicts for a single operation
func resolveOperation(
	op domain.Operation,
	current CurrentState,
	policies ResolutionPolicies,
	backupDir string,
) ResolutionOutcome {
	switch op := op.(type) {
	case domain.LinkCreate:
		return resolveLinkCreate(op, current, policies, backupDir)
	case domain.DirCreate:
		return resolveDirCreate(op, current, policies)
	case domain.LinkDelete:
		// LinkDelete operations have no conflicts with existing state
		return ResolutionOutcome{
			Status:     ResolveOK,
			Operations: []domain.Operation{op},
		}
	case domain.DirDelete:
		// DirDelete operations have no conflicts with existing state
		return ResolutionOutcome{
			Status:     ResolveOK,
			Operations: []domain.Operation{op},
		}
	default:
		// Unknown operation types pass through
		return ResolutionOutcome{
			Status:     ResolveOK,
			Operations: []domain.Operation{op},
		}
	}
}

// resolveLinkCreate detects and resolves conflicts for LinkCreate operations
func resolveLinkCreate(
	op domain.LinkCreate,
	current CurrentState,
	policies ResolutionPolicies,
	backupDir string,
) ResolutionOutcome {
	// Detect conflicts
	outcome := detectLinkCreateConflicts(op, current)
	if outcome.Status == ResolveOK || outcome.Status == ResolveSkip {
		return outcome
	}

	// Apply policy based on conflict type
	conflict := *outcome.Conflict
	var policy ResolutionPolicy

	switch conflict.Type {
	case ConflictFileExists:
		policy = policies.OnFileExists
		if override, ok := policies.TargetFiles[op.Target.String()]; ok {
			policy = override
		}
	case ConflictWrongLink:
		policy = policies.OnWrongLink
	case ConflictPermission:
		policy = policies.OnPermissionErr
	default:
		policy = PolicyFail
	}

	return applyPolicyToLinkCreate(op, conflict, policy, backupDir)
}

// resolveDirCreate detects and resolves conflicts for DirCreate operations
func resolveDirCreate(
	op domain.DirCreate,
	current CurrentState,
	policies ResolutionPolicies,
) ResolutionOutcome {
	// Detect conflicts
	outcome := detectDirCreateConflicts(op, current)
	if outcome.Status == ResolveOK || outcome.Status == ResolveSkip {
		return outcome
	}

	// Apply policy
	conflict := *outcome.Conflict
	policy := policies.OnTypeMismatch

	return applyPolicyToDirCreate(op, conflict, policy)
}

// applyPolicyToLinkCreate applies a policy to a link creation conflict
func applyPolicyToLinkCreate(
	op domain.LinkCreate,
	conflict Conflict,
	policy ResolutionPolicy,
	backupDir string,
) ResolutionOutcome {
	switch policy {
	case PolicyFail:
		return applyFailPolicy(conflict)
	case PolicySkip:
		return applySkipPolicy(op, conflict)
	case PolicyBackup:
		return applyBackupPolicy(op, conflict, backupDir)
	case PolicyOverwrite:
		return applyOverwritePolicy(op, conflict)
	default:
		return applyFailPolicy(conflict)
	}
}

// applyPolicyToDirCreate applies a policy to a directory creation conflict
func applyPolicyToDirCreate(
	op domain.DirCreate,
	conflict Conflict,
	policy ResolutionPolicy,
) ResolutionOutcome {
	switch policy {
	case PolicyFail:
		return applyFailPolicy(conflict)
	case PolicySkip:
		warning := Warning{
			Message:  "Skipping directory creation due to conflict: " + op.Path.String(),
			Severity: WarnInfo,
		}
		return ResolutionOutcome{
			Status:  ResolveSkip,
			Warning: &warning,
		}
	default:
		return applyFailPolicy(conflict)
	}
}

// Resolve applies conflict resolution to a list of operations
func Resolve(
	operations []domain.Operation,
	current CurrentState,
	policies ResolutionPolicies,
	backupDir string,
) ResolveResult {
	result := NewResolveResult(nil)

	for _, op := range operations {
		outcome := resolveOperation(op, current, policies, backupDir)

		switch outcome.Status {
		case ResolveOK:
			result.Operations = append(result.Operations, outcome.Operations...)

		case ResolveWarning:
			result.Operations = append(result.Operations, outcome.Operations...)
			if outcome.Warning != nil {
				result = result.WithWarning(*outcome.Warning)
			}

		case ResolveConflict:
			if outcome.Conflict != nil {
				enriched := enrichConflictWithSuggestions(*outcome.Conflict)
				result = result.WithConflict(enriched)
			}

		case ResolveSkip:
			result.Skipped = append(result.Skipped, outcome.Skipped...)
			if outcome.Warning != nil {
				result = result.WithWarning(*outcome.Warning)
			}
		}
	}

	return result
}
