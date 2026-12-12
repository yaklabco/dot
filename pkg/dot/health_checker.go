package dot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/yaklabco/dot/internal/cli/shellquote"
	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/manifest"
)

// LinkHealthResult contains detailed health information for a single link.
type LinkHealthResult struct {
	Expected, Actual string
	IsHealthy        bool
	IssueType        IssueType
	Severity         IssueSeverity
	Message          string
	Suggestion       string
}

// HealthChecker provides unified health checking logic for symlinks.
type HealthChecker struct {
	fs        FS
	targetDir string
}

// newHealthChecker creates a new health checker instance.
func newHealthChecker(fs FS, targetDir string) *HealthChecker {
	return &HealthChecker{
		fs:        fs,
		targetDir: targetDir,
	}
}

// CheckLink validates a single symlink and returns detailed health information.
// This is the single source of truth for link health checking.
func (h *HealthChecker) CheckLink(ctx context.Context, pkgName, linkPath, packageDir string) LinkHealthResult {
	return h.checkLink(ctx, pkgName, linkPath, packageDir, "")
}

func (h *HealthChecker) checkLink(ctx context.Context, pkgName, linkPath, packageDir, memberPath string) LinkHealthResult {
	fullPath := filepath.Join(h.targetDir, linkPath)
	repair := func() string {
		return shellquote.PackageCommand("remanage", pkgName, packageRoot(packageDir, pkgName), h.targetDir)
	}

	// Check if symlink exists using Lstat (doesn't follow symlink)
	linkInfo, err := h.fs.Lstat(ctx, fullPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return LinkHealthResult{
				IsHealthy:  false,
				IssueType:  IssueBrokenLink,
				Severity:   SeverityError,
				Message:    "Link does not exist",
				Suggestion: "Restore the missing link with " + repair(),
			}
		}
		// Permission or other filesystem error
		return LinkHealthResult{
			IsHealthy:  false,
			IssueType:  IssuePermission,
			Severity:   SeverityError,
			Message:    "Cannot access link: " + err.Error(),
			Suggestion: "Check filesystem permissions",
		}
	}

	// Verify it's actually a symlink
	if linkInfo.Mode()&fs.ModeSymlink == 0 {
		return LinkHealthResult{
			IsHealthy:  false,
			IssueType:  IssueWrongTarget,
			Severity:   SeverityError,
			Message:    "Expected symlink but found regular file",
			Suggestion: "Move the replacement file to a safe location, then run " + repair(),
		}
	}

	// Read symlink target
	target, err := h.fs.ReadLink(ctx, fullPath)
	if err != nil {
		return LinkHealthResult{
			IsHealthy:  false,
			IssueType:  IssuePermission,
			Severity:   SeverityError,
			Message:    "Cannot read link target: " + err.Error(),
			Suggestion: "Check filesystem permissions",
		}
	}

	absTarget := domain.LinkDestination(h.fs, fullPath, target)
	if packageDir != "" && memberPath != "" {
		expected := filepath.Join(packageDir, memberPath)
		if !filepath.IsLocal(memberPath) || absTarget != expected {
			return LinkHealthResult{
				IssueType: IssueWrongTarget, Severity: SeverityError,
				Expected: expected, Actual: absTarget,
				Message:    fmt.Sprintf("Wrong target. Expected %s, found %s", expected, absTarget),
				Suggestion: "Review and move the redirected link aside, then run " + repair(),
			}
		}
	}

	// Check if target exists using Stat (follows symlink)
	_, err = h.fs.Stat(ctx, absTarget)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return LinkHealthResult{
				IsHealthy:  false,
				IssueType:  IssueBrokenLink,
				Severity:   SeverityError,
				Message:    "Link target does not exist: " + target,
				Suggestion: "Recover the missing source, then run " + repair(),
			}
		}
		// Permission or other filesystem error
		return LinkHealthResult{
			IsHealthy:  false,
			IssueType:  IssuePermission,
			Severity:   SeverityError,
			Message:    "Cannot access link target: " + err.Error(),
			Suggestion: "Check file permissions for target path or run with appropriate permissions",
		}
	}

	// Verify target is in package directory (only if package_dir is set)
	// Old adopted packages and some legacy packages don't have package_dir set
	if packageDir != "" && !isInPackageDir(absTarget, packageDir) {
		return LinkHealthResult{
			IsHealthy:  false,
			IssueType:  IssueWrongTarget,
			Severity:   SeverityError,
			Message:    "Link target is outside package directory",
			Suggestion: "Review and move the redirected link aside, then run " + repair(),
		}
	}

	// All checks passed
	return LinkHealthResult{
		IsHealthy: true,
	}
}

// A package name can contain several directories under the repository root.
func packageRoot(packageDir, name string) string {
	if packageDir == "" {
		return ""
	}
	root := packageDir
	for range strings.SplitSeq(filepath.Clean(name), string(filepath.Separator)) {
		root = filepath.Dir(root)
	}
	return root
}

// CheckPackage validates all symlinks for a package and returns aggregated health status.
// Returns healthy status and issue type if problems are found.
func (h *HealthChecker) CheckPackage(ctx context.Context, pkgName string, links []string, packageDir string) (bool, string) {
	issues, reason := h.inspectPackage(ctx, pkgName, links, packageDir, nil)
	return len(issues) == 0, reason
}

func (h *HealthChecker) inspectPackage(ctx context.Context, pkgName string, links []string, packageDir string, members map[string]manifest.Member) ([]Issue, string) {
	var issues []Issue
	brokenLinks := 0
	wrongTargets := 0
	missingLinks := 0
	permissionIssues := 0

	for _, linkPath := range links {
		result := h.checkLink(ctx, pkgName, linkPath, packageDir, members[linkPath].Path)
		if !result.IsHealthy {
			issues = append(issues, Issue{Path: linkPath, Type: result.IssueType, Severity: result.Severity, Message: result.Message, Suggestion: result.Suggestion, Expected: result.Expected, Actual: result.Actual})
			switch result.IssueType {
			case IssueBrokenLink:
				if strings.Contains(result.Message, "does not exist") && !strings.Contains(result.Message, "target") {
					missingLinks++
				} else {
					brokenLinks++
				}
			case IssueWrongTarget:
				wrongTargets++
			case IssuePermission:
				permissionIssues++
			}
		}
	}

	// Determine health status and issue type
	totalIssues := brokenLinks + wrongTargets + missingLinks + permissionIssues
	if totalIssues == 0 {
		return nil, ""
	}

	// Return most specific issue type (prioritize by severity)
	if brokenLinks > 0 {
		return issues, "broken links"
	}
	if wrongTargets > 0 {
		return issues, "wrong target"
	}
	if missingLinks > 0 {
		return issues, "missing links"
	}
	if permissionIssues > 0 {
		return issues, "permission issues"
	}

	return issues, "unknown issue"
}

// isInPackageDir checks if target path is within package directory.
func isInPackageDir(targetPath, packageDir string) bool {
	cleanTarget := filepath.Clean(targetPath)
	cleanPackageDir := filepath.Clean(packageDir)
	return strings.HasPrefix(cleanTarget, cleanPackageDir+string(filepath.Separator)) ||
		cleanTarget == cleanPackageDir
}
