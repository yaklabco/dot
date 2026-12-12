package scanner

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/ignore"
)

// ScanConfig contains configuration options for scanning.
type ScanConfig struct {
	// PerPackageIgnore enables loading .dotignore files from packages
	PerPackageIgnore bool

	// MaxFileSize is the maximum file size in bytes (0 = no limit)
	MaxFileSize int64

	// Interactive enables interactive prompts for large files
	Interactive bool

	// PromptOutput receives large-file prompts, defaulting to os.Stderr.
	PromptOutput io.Writer
}

// ScanPackage scans a single package directory.
// Returns a Package containing the package metadata and file tree.
//
// The scanner:
// 1. Verifies package directory exists
// 2. Scans the directory tree
// 3. Applies ignore patterns (filtered during tree scan)
// 4. Returns Package with tree
func ScanPackage(ctx context.Context, fs domain.FSReader, path domain.PackagePath, name string, ignoreSet *ignore.IgnoreSet) domain.Result[domain.Package] {
	return ScanPackageWithConfig(ctx, fs, path, name, ignoreSet, ScanConfig{})
}

// ScanPackageWithConfig scans a package with enhanced configuration options.
// Supports per-package .dotignore files, size filtering, and interactive prompts.
func ScanPackageWithConfig(ctx context.Context, fs domain.FSReader, path domain.PackagePath, name string, globalIgnoreSet *ignore.IgnoreSet, cfg ScanConfig) domain.Result[domain.Package] {
	// Check if package exists
	if !fs.Exists(ctx, path.String()) {
		return domain.Err[domain.Package](domain.ErrPackageNotFound{
			Package: name,
		})
	}

	packageIgnoreSet, err := packageRules(ctx, fs, path.String(), globalIgnoreSet, cfg.PerPackageIgnore)
	if err != nil {
		return domain.Err[domain.Package](err)
	}

	// Create prompter if size limit is enabled
	var prompter LargeFilePrompter
	if cfg.MaxFileSize > 0 {
		if cfg.Interactive && IsInteractive() {
			input, cleanup := terminal.InterruptibleInput(ctx, os.Stdin)
			defer cleanup()
			if cfg.PromptOutput == nil {
				cfg.PromptOutput = os.Stderr
			}
			prompter = NewInteractivePrompterWithIO(input, cfg.PromptOutput)
		} else {
			prompter = NewBatchPrompter()
		}
	}

	// Scan the package directory tree with config
	pkgFilePath := domain.NewFilePath(path.String()).Unwrap()
	var decisions []domain.ScanDecision
	var treeResult domain.Result[domain.Node]

	if cfg.MaxFileSize > 0 || prompter != nil {
		// Use size-aware scanning
		treeResult = ScanTreeWithConfig(ctx, fs, pkgFilePath, cfg.MaxFileSize, reportingPrompter{prompter, &decisions})
	} else {
		// Use standard scanning (backward compatible)
		treeResult = ScanTree(ctx, fs, pkgFilePath)
	}

	if err := ctx.Err(); err != nil {
		return domain.Err[domain.Package](err)
	}
	if treeResult.IsErr() {
		return domain.Err[domain.Package](treeResult.UnwrapErr())
	}

	tree := treeResult.Unwrap()

	// Filter tree based on ignore patterns
	filtered := filterTree(tree, packageIgnoreSet, &decisions)
	if len(decisions) == 0 && len(CollectFiles(filtered)) == 0 {
		decisions = append(decisions, domain.ScanDecision{Path: path.String(), Outcome: "empty"})
	}

	return domain.Ok(domain.Package{
		Name:      name,
		Path:      path,
		Tree:      &filtered,
		Decisions: decisions,
	})
}

func packageRules(ctx context.Context, fs domain.FSReader, root string, global *ignore.IgnoreSet, perPackage bool) (*ignore.IgnoreSet, error) {
	rules := ignore.NewIgnoreSet()
	for _, pattern := range global.Patterns() {
		rules.AddPattern(pattern)
	}
	if !perPackage {
		return rules, nil
	}
	if err := rules.AddFrom(".dotignore", "dot metadata"); err != nil {
		return nil, err
	}
	patterns, err := ignore.LoadDotignoreWithInheritance(ctx, fs, root, root)
	if err != nil {
		return nil, fmt.Errorf("load .dotignore: %w", err)
	}
	for _, pattern := range patterns {
		if err := rules.AddFrom(pattern, ".dotignore"); err != nil {
			return nil, fmt.Errorf("invalid pattern %q in .dotignore: %w", pattern, err)
		}
	}
	return rules, nil
}

type reportingPrompter struct {
	LargeFilePrompter
	decisions *[]domain.ScanDecision
}

func (p reportingPrompter) ShouldInclude(path string, size, limit int64) bool {
	if p.LargeFilePrompter != nil && p.LargeFilePrompter.ShouldInclude(path, size, limit) {
		return true
	}
	*p.decisions = append(*p.decisions, domain.ScanDecision{Path: path, Outcome: "oversized", Source: fmt.Sprintf("%d bytes exceeds %d bytes", size, limit)})
	return false
}

// filterTree records the deciding rule as part of filtering, so reporting
// cannot disagree with the tree used for planning.
func filterTree(node domain.Node, set *ignore.IgnoreSet, decisions *[]domain.ScanDecision) domain.Node {
	path := node.Path.String()
	if match := set.LastMatch(path); match != nil {
		outcome := "ignored"
		if match.IsNegation() {
			outcome = "included"
		}
		*decisions = append(*decisions, domain.ScanDecision{Path: path, Outcome: outcome, Pattern: match.String(), Source: match.Source})
		if !match.IsNegation() {
			return domain.Node{}
		}
	}
	if node.IsSymlink() {
		*decisions = append(*decisions, domain.ScanDecision{Path: path, Outcome: "unsupported", Source: "symlink"})
	}
	if node.IsDir() {
		var children []domain.Node
		for _, child := range node.Children {
			filtered := filterTree(child, set, decisions)
			if filtered.Path.String() != "" {
				children = append(children, filtered)
			}
		}
		node.Children = children
	}
	return node
}

// FilterTreeForTest exports filterTree for testing purposes.
func FilterTreeForTest(node domain.Node, set *ignore.IgnoreSet) domain.Node {
	var decisions []domain.ScanDecision
	return filterTree(node, set, &decisions)
}
