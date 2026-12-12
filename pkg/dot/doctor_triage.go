package dot

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/yaklabco/dot/internal/doctor"
	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/manifest"
)

// TriageOptions configures triage behavior.
type TriageOptions struct {
	AutoIgnoreHighConfidence bool
	DryRun                   bool
	AutoConfirm              bool // Bypass the final save question for an explicitly unattended operation.
	Mode                     DiagnosticMode
}

// TriageResult separates saved changes from pending decisions and skipped links.
type TriageResult struct {
	Ignored                       []string
	Patterns                      []string
	Adopted                       map[string]string
	Skipped                       []string
	Errors                        map[string]error
	Found, Remaining, Pending     int
	Suppressed                    int // Newly ignored links verified by the scan after saving.
	Cancelled, Committed, Preview bool
	Health                        HealthStatus
}

// OrphanGroup groups orphaned symlinks by category.
type OrphanGroup struct {
	Category        *doctor.PatternCategory
	Links           []Issue
	Confidence      string
	Pattern         string
	IsUncategorized bool
}

// A session collects decisions without editing the installation or the manifest.
type triageSession struct {
	fs         FS
	targetDir  string
	in         *bufio.Reader
	out        io.Writer
	targets    map[string]string
	categories map[string]*doctor.PatternCategory
	ignores    []string
	patterns   []string
	adoptions  map[string]string
	result     TriageResult
}

// Triage reviews orphaned links. A single save applies all approved changes.
func (s *DoctorService) Triage(ctx context.Context, scanCfg ScanConfig, opts TriageOptions) (TriageResult, error) {
	mode := opts.Mode
	if mode == "" {
		mode = DiagnosticDeep
	}
	report, err := s.DoctorWithMode(ctx, mode, scanCfg)
	if err != nil {
		return TriageResult{}, err
	}
	issues := filterIssuesByType(report.Issues, IssueOrphanedLink)
	sort.Slice(issues, func(i, j int) bool { return issues[i].Path < issues[j].Path })
	session := triageSession{
		fs:         s.fs,
		targetDir:  s.targetDir,
		in:         bufio.NewReader(s.config.GetStdin()),
		out:        s.config.GetStdout(),
		targets:    make(map[string]string),
		categories: make(map[string]*doctor.PatternCategory),
		adoptions:  make(map[string]string),
		result:     TriageResult{Found: len(issues), Remaining: len(issues), Health: report.OverallHealth, Preview: opts.DryRun || s.config.DryRun},
	}
	if len(issues) == 0 {
		return session.result, nil
	}
	if err := session.classify(ctx, issues); err != nil {
		return session.result, err
	}

	session.review(issues, opts.AutoIgnoreHighConfidence)
	result := &session.result
	result.Pending = len(session.ignores) + len(session.patterns) + len(session.adoptions)
	if result.Cancelled || result.Pending == 0 {
		return *result, nil
	}
	if s.adoptSvc == nil {
		return *result, fmt.Errorf("triage save requires an adoption service")
	}
	grouped, err := session.preview(ctx, s.adoptSvc)
	if err != nil || result.Preview {
		return *result, err
	}
	if !opts.AutoConfirm && !session.confirm() {
		result.Cancelled = true
		return *result, nil
	}
	if err := session.save(ctx, s, grouped); err != nil {
		return *result, err
	}
	after, err := s.DoctorWithMode(ctx, mode, scanCfg)
	if err != nil {
		return *result, fmt.Errorf("changes saved but verification failed: %w", err)
	}
	result.Suppressed = max(0, after.Statistics.IgnoredLinks-report.Statistics.IgnoredLinks)
	result.Remaining = after.Statistics.OrphanedLinks
	result.Health = after.OverallHealth
	return *result, nil
}

func (s *triageSession) classify(ctx context.Context, issues []Issue) error {
	categories := doctor.DefaultPatternCategories()
	for _, issue := range issues {
		full := filepath.Join(s.targetDir, issue.Path)
		target, err := s.fs.ReadLink(ctx, full)
		if err != nil {
			return err
		}
		s.targets[issue.Path] = target
		s.categories[issue.Path] = doctor.CategorizeSymlink(domain.LinkDestination(s.fs, full, target), categories)
	}
	return nil
}

func (s *triageSession) preview(ctx context.Context, adopt *AdoptService) (map[string][]string, error) {
	grouped := map[string][]string{}
	for _, link := range slices.Sorted(maps.Keys(s.adoptions)) {
		pkg := s.adoptions[link]
		grouped[pkg] = append(grouped[pkg], link)
	}
	plan, err := adopt.PlanAdoptBatch(ctx, grouped)
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(s.out, "\nProposed changes")
	for _, link := range s.ignores {
		fmt.Fprintf(s.out, "  Ignore %s -> %s\n", link, s.targets[link])
	}
	for _, pattern := range s.patterns {
		fmt.Fprintf(s.out, "  Ignore pattern %s\n", pattern)
	}
	for _, pkg := range slices.Sorted(maps.Keys(grouped)) {
		fmt.Fprintf(s.out, "  Adopt into %s\n", pkg)
		for _, op := range plan.OperationsForPackage(pkg) {
			fmt.Fprintf(s.out, "    %s\n", op.String())
		}
	}
	return grouped, nil
}

func (s *triageSession) confirm() bool {
	answer := s.choice("Save these changes? [Y/n]: ", "y", "y", "yes", "n", "no")
	return answer == "y" || answer == "yes"
}

func (s *triageSession) save(ctx context.Context, service *DoctorService, grouped map[string][]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, link := range append(slices.Clone(s.ignores), slices.Sorted(maps.Keys(s.adoptions))...) {
		current, err := service.fs.ReadLink(ctx, filepath.Join(s.targetDir, link))
		if err != nil || current != s.targets[link] {
			return fmt.Errorf("link %q changed during triage. Run doctor again", link)
		}
	}

	// Apply ignores to the same fresh manifest that records the adopted links.
	err := service.adoptSvc.adoptBatch(ctx, grouped, func(m *manifest.Manifest) error {
		for _, link := range s.ignores {
			m.AddIgnoredLink(link, s.targets[link], "user triage")
		}
		for _, pattern := range s.patterns {
			m.AddIgnoredPattern(pattern)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.result.Committed = true
	s.result.Pending = 0
	s.result.Ignored = s.ignores
	s.result.Patterns = s.patterns
	s.result.Adopted = s.adoptions
	return nil
}

// Only a completed blank line selects a default. EOF and read errors cancel.
func (s *triageSession) line(prompt string) string {
	fmt.Fprint(s.out, prompt)
	line, err := s.in.ReadString('\n')
	if err != nil {
		s.result.Cancelled = true
		return ""
	}
	return strings.TrimSpace(line)
}

func (s *triageSession) choice(prompt, def string, choices ...string) string {
	for !s.result.Cancelled {
		response := s.line(prompt)
		if s.result.Cancelled {
			break
		}
		if response == "" {
			return def
		}
		if slices.Contains(choices, response) {
			return response
		}
		if lower := strings.ToLower(response); slices.Contains(choices, lower) {
			return lower
		}
		fmt.Fprintf(s.out, "Invalid choice. Enter %s.\n", strings.Join(choices, ", "))
	}
	return "q"
}

func (s *triageSession) review(issues []Issue, auto bool) {
	groups := map[string][]Issue{}
	for _, issue := range issues {
		label := "Other"
		if cat := s.categories[issue.Path]; cat != nil {
			label = cat.Description
		}
		groups[label] = append(groups[label], issue)
	}
	names := slices.Sorted(maps.Keys(groups))
	fmt.Fprintf(s.out, "Found %d orphaned links\n", len(issues))
	for _, issue := range issues {
		if strings.Contains(issue.Message, "Previously ignored target") {
			fmt.Fprintf(s.out, "  %s: %s\n", issue.Path, issue.Message)
		}
	}
	for _, name := range names {
		fmt.Fprintf(s.out, "  %s (%d links)\n", name, len(groups[name]))
	}
	action := "a"
	if !auto {
		action = s.choice("c category, l linear, a auto-ignore high confidence, q quit\nChoice [c]: ", "c", "c", "l", "a", "q")
	}
	switch action {
	case "q":
		s.result.Cancelled = true
	case "l":
		s.reviewLinks(issues)
	case "c", "a":
		for _, name := range names {
			s.reviewGroup(name, groups[name], action == "a")
			if s.result.Cancelled {
				return
			}
		}
	}
}

func (s *triageSession) reviewGroup(name string, group []Issue, auto bool) {
	cat := s.categories[group[0].Path]
	if auto {
		if cat != nil && cat.Confidence == "high" {
			s.ignoreCategory(cat)
		} else {
			s.skip(group)
		}
		return
	}
	fmt.Fprintf(s.out, "\nCategory: %s (%d links)\n", name, len(group))
	for _, issue := range group[:min(5, len(group))] {
		fmt.Fprintf(s.out, "  %s\n", issue.Path)
	}
	switch s.choice("i ignore category, r review links, s skip, q quit\nChoice [i]: ", "i", "i", "r", "s", "q") {
	case "i":
		if cat != nil {
			s.ignoreCategory(cat)
		} else {
			s.customPattern()
		}
	case "s":
		s.skip(group)
	case "r":
		s.reviewLinks(group)
	case "q":
		s.result.Cancelled = true
	}
}

func (s *triageSession) skip(issues []Issue) {
	for _, issue := range issues {
		s.result.Skipped = append(s.result.Skipped, issue.Path)
	}
}

func (s *triageSession) reviewLinks(issues []Issue) {
	for i, issue := range issues {
		if s.coveredByTargetRule(issue.Path) {
			continue
		}
		cat := s.categories[issue.Path]
		fmt.Fprintf(s.out, "\nOrphaned symlink [%d/%d]: %s -> %s\n%s\n", i+1, len(issues), issue.Path, s.targets[issue.Path], issue.Message)
		choices := []string{"i", "p", "a", "s", "A", "q"}
		if cat != nil {
			fmt.Fprintf(s.out, "Category: %s\nP suggested pattern, c ignore category\n", cat.Description)
			choices = append(choices, "P", "c")
		}
		action := s.choice("i ignore, p pattern, a adopt, s skip, A apply to all remaining, q quit\nChoice [s]: ", "s", choices...)
		scope := issues[i : i+1]
		if action == "A" {
			scope = slices.DeleteFunc(slices.Clone(issues[i:]), func(next Issue) bool {
				return s.coveredByTargetRule(next.Path)
			})
			action = s.choice(fmt.Sprintf("Apply to %d remaining links. i ignore, a adopt, s skip, q cancel [q]: ", len(scope)), "q", "i", "a", "s", "q")
		}
		s.applyAction(action, scope)
		if s.result.Cancelled || len(scope) > 1 {
			return
		}
	}
}

func (s *triageSession) coveredByTargetRule(path string) bool {
	dest := domain.LinkDestination(s.fs, filepath.Join(s.targetDir, path), s.targets[path])
	for _, pattern := range s.patterns {
		if rule, ok := strings.CutPrefix(pattern, "target:"); ok && doctor.MatchingTargetPattern(dest, []string{rule}) != "" {
			return true
		}
	}
	return false
}

func (s *triageSession) applyAction(action string, scope []Issue) {
	issue := scope[0]
	cat := s.categories[issue.Path]
	switch action {
	case "q":
		s.result.Cancelled = true
	case "s":
		s.skip(scope)
	case "i":
		for _, link := range scope {
			s.ignores = append(s.ignores, link.Path)
		}
	case "a":
		pkg := s.line("Enter package name (Enter to skip): ")
		if pkg == "" {
			s.skip(scope)
		} else {
			for _, link := range scope {
				s.adoptions[link.Path] = pkg
			}
		}
	case "p":
		s.customPattern()
	case "P":
		full := filepath.Join(s.targetDir, issue.Path)
		pattern := doctor.MatchingTargetPattern(domain.LinkDestination(s.fs, full, s.targets[issue.Path]), cat.Patterns)
		s.addPattern("target:" + pattern)
	case "c":
		s.ignoreCategory(cat)
	}
}

func (s *triageSession) ignoreCategory(cat *doctor.PatternCategory) {
	for _, pattern := range cat.Patterns {
		s.addPattern("target:" + pattern)
	}
}

func (s *triageSession) addPattern(pattern string) {
	if !slices.Contains(s.patterns, pattern) {
		s.patterns = append(s.patterns, pattern)
	}
}

func (s *triageSession) customPattern() {
	for !s.result.Cancelled {
		pattern := s.line("Enter ignore pattern, for example Code/*: ")
		if s.result.Cancelled {
			return
		}
		if err := validateIgnorePattern(pattern); err != nil {
			fmt.Fprintln(s.out, err)
			continue
		}
		s.addPattern(pattern)
		return
	}
}

func filterIssuesByType(issues []Issue, issueType IssueType) []Issue {
	var filtered []Issue
	for _, issue := range issues {
		if issue.Type == issueType {
			filtered = append(filtered, issue)
		}
	}
	return filtered
}
