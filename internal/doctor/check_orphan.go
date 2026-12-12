package doctor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/internal/ignore"
	"github.com/yaklabco/dot/internal/manifest"
)

// OrphanCheck scans for symlinks not managed by dot.
type OrphanCheck struct {
	fs            FSReader
	targetDir     string
	manifestSvc   ManifestLoader
	config        ScanConfig
	newTargetPath TargetPathCreator
}

// OrphanCheckOption configures an OrphanCheck instance.
type OrphanCheckOption func(*OrphanCheck)

// WithFS sets the filesystem abstraction for OrphanCheck.
func WithFS(fs FSReader) OrphanCheckOption {
	return func(c *OrphanCheck) { c.fs = fs }
}

// WithManifestLoader sets the manifest loader for OrphanCheck.
func WithManifestLoader(manifestSvc ManifestLoader) OrphanCheckOption {
	return func(c *OrphanCheck) { c.manifestSvc = manifestSvc }
}

// WithTargetDir sets the target directory for OrphanCheck.
func WithTargetDir(targetDir string) OrphanCheckOption {
	return func(c *OrphanCheck) { c.targetDir = targetDir }
}

// WithScanConfig sets the scan configuration for OrphanCheck.
func WithScanConfig(config ScanConfig) OrphanCheckOption {
	return func(c *OrphanCheck) { c.config = config }
}

// WithTargetPathCreator sets the target path creator for OrphanCheck.
func WithTargetPathCreator(newTargetPath TargetPathCreator) OrphanCheckOption {
	return func(c *OrphanCheck) { c.newTargetPath = newTargetPath }
}

// NewOrphanCheck creates a new OrphanCheck with the provided options.
func NewOrphanCheck(opts ...OrphanCheckOption) *OrphanCheck {
	c := &OrphanCheck{
		config: ScanConfig{
			Mode: ScanScoped,
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *OrphanCheck) Name() string {
	return "orphaned_links"
}

func (c *OrphanCheck) Description() string {
	return "Scans for symlinks that are not managed by dot"
}

// loadManifestOrEmpty loads manifest or returns empty if missing.
func (c *OrphanCheck) loadManifestOrEmpty(ctx context.Context) (manifest.Manifest, error) {
	targetPathResult := c.newTargetPath.NewTargetPath(c.targetDir)
	if !targetPathResult.IsOk() {
		return manifest.Manifest{}, targetPathResult.UnwrapErr()
	}

	manifestResult := c.manifestSvc.Load(ctx, targetPathResult.Unwrap())
	if manifestResult.IsOk() {
		return manifestResult.Unwrap(), nil
	}
	return manifest.Manifest{}, nil
}

// Keep traversal limits local to this manifest snapshot. A scoped scan starts
// at the target root and only descends through ancestors of managed links.
type orphanScan struct {
	*OrphanCheck
	managedDirs map[string]bool
}

func (c *OrphanCheck) prepareScan(m *manifest.Manifest) (orphanScan, []string) {
	scan := orphanScan{OrphanCheck: c}
	dirs := c.determineScanDirectories(m)
	if c.config.Mode != ScanScoped || len(c.config.ScopeToDirs) != 0 {
		return scan, c.normalizeAndDeduplicateDirs(dirs)
	}
	if len(dirs) == 0 {
		return scan, nil
	}
	scan.managedDirs = make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		scan.managedDirs[filepath.Join(c.targetDir, dir)] = true
	}
	return scan, []string{c.targetDir}
}

// performScan executes sequential or parallel directory scan.
func (c *orphanScan) performScan(ctx context.Context, rootDirs []string, m *manifest.Manifest, linkSet map[string]struct{}, ignoreSet *ignore.IgnoreSet) ([]Issue, DiagnosticStats) {
	workers := c.config.MaxWorkers
	if workers <= 0 {
		workers = runtime.NumCPU()
	}

	stats := DiagnosticStats{}
	localIssues := make([]Issue, 0)

	if workers == 1 || len(rootDirs) <= 1 {
		c.scanSequential(ctx, rootDirs, m, linkSet, ignoreSet, &localIssues, &stats)
	} else {
		c.scanParallel(ctx, rootDirs, workers, m, linkSet, ignoreSet, &localIssues, &stats)
	}

	return localIssues, stats
}

// scanSequential performs sequential directory scanning.
func (c *orphanScan) scanSequential(ctx context.Context, rootDirs []string, m *manifest.Manifest, linkSet map[string]struct{}, ignoreSet *ignore.IgnoreSet, localIssues *[]Issue, stats *DiagnosticStats) {
	for _, dir := range rootDirs {
		c.scanDirectory(ctx, dir, m, linkSet, ignoreSet, localIssues, stats)
	}
}

// scanParallel performs parallel directory scanning.
func (c *orphanScan) scanParallel(ctx context.Context, rootDirs []string, workers int, m *manifest.Manifest, linkSet map[string]struct{}, ignoreSet *ignore.IgnoreSet, localIssues *[]Issue, stats *DiagnosticStats) {
	resultChan := make(chan scanResult, len(rootDirs))
	dirChan := make(chan string, len(rootDirs))
	var wg sync.WaitGroup

	workerCtx, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go c.scanWorker(workerCtx, &wg, dirChan, resultChan, m, linkSet, ignoreSet)
	}

	go func() {
		for _, dir := range rootDirs {
			select {
			case dirChan <- dir:
			case <-workerCtx.Done():
				close(dirChan)
				return
			}
		}
		close(dirChan)
	}()

	go func() {
		wg.Wait()
		close(resultChan)
	}()

	for res := range resultChan {
		// Check if adding these issues would exceed MaxIssues
		if c.config.MaxIssues > 0 && len(*localIssues) >= c.config.MaxIssues {
			// Stop collecting, but continue draining channel
			cancelWorkers()
			continue
		}

		// Add issues, but cap to MaxIssues if specified
		if c.config.MaxIssues > 0 {
			remaining := c.config.MaxIssues - len(*localIssues)
			if remaining > 0 {
				if len(res.issues) <= remaining {
					*localIssues = append(*localIssues, res.issues...)
				} else {
					*localIssues = append(*localIssues, res.issues[:remaining]...)
					cancelWorkers() // Signal workers to stop
				}
			}
		} else {
			*localIssues = append(*localIssues, res.issues...)
		}

		stats.TotalLinks += res.stats.TotalLinks
		stats.BrokenLinks += res.stats.BrokenLinks
		stats.OrphanedLinks += res.stats.OrphanedLinks
		stats.IgnoredLinks += res.stats.IgnoredLinks
	}
}

// convertIssuesToDomain converts local issues to domain issues.
func convertIssuesToDomain(localIssues []Issue) []domain.Issue {
	domainIssues := make([]domain.Issue, 0, len(localIssues))
	for _, issue := range localIssues {
		severity := domain.IssueSeverityWarning
		if issue.Severity == domain.IssueSeverityError {
			severity = domain.IssueSeverityError
		}

		domainIssues = append(domainIssues, domain.Issue{
			Code:     string(issue.Type),
			Message:  issue.Message,
			Severity: severity,
			Path:     issue.Path,
			Context: map[string]any{
				"suggestion": issue.Suggestion,
			},
		})
	}
	return domainIssues
}

func (c *OrphanCheck) Run(ctx context.Context) (domain.CheckResult, error) {
	result := domain.CheckResult{
		CheckName: c.Name(),
		Status:    domain.CheckStatusPass,
		Issues:    make([]domain.Issue, 0),
		Stats:     make(map[string]any),
	}

	if c.config.Mode == ScanOff {
		result.Status = domain.CheckStatusSkipped
		return result, nil
	}

	m, err := c.loadManifestOrEmpty(ctx)
	if err != nil {
		return result, err
	}

	scan, rootDirs := c.prepareScan(&m)
	linkSet := c.buildManagedLinkSet(&m)
	ignoreSet := c.buildIgnoreSet(&m)

	localIssues, stats := scan.performScan(ctx, rootDirs, &m, linkSet, ignoreSet)

	result.Issues = convertIssuesToDomain(localIssues)
	result.Stats["orphaned_links"] = stats.OrphanedLinks
	result.Stats["ignored_links"] = stats.IgnoredLinks
	result.Stats["total_links"] = stats.TotalLinks
	result.Stats["broken_links"] = stats.BrokenLinks

	// Set status based on issue severity
	if len(result.Issues) > 0 {
		hasError := false
		for _, issue := range result.Issues {
			if issue.Severity == domain.IssueSeverityError {
				hasError = true
				break
			}
		}
		if hasError {
			result.Status = domain.CheckStatusFail
		} else {
			result.Status = domain.CheckStatusWarning
		}
	}

	return result, nil
}

// Helper methods ported from DoctorService

// Issue represents a diagnostic issue found during scanning.
type Issue struct {
	Severity   domain.IssueSeverity
	Type       IssueType
	Path       string
	Message    string
	Suggestion string
}

type scanResult struct {
	issues []Issue
	stats  DiagnosticStats
}

func (c *orphanScan) scanWorker(ctx context.Context, wg *sync.WaitGroup, dirChan chan string, resultChan chan scanResult, m *manifest.Manifest, linkSet map[string]struct{}, ignoreSet *ignore.IgnoreSet) {
	defer wg.Done()
	for dir := range dirChan {
		if ctx.Err() != nil {
			return
		}
		localIssues := []Issue{}
		localStats := DiagnosticStats{}
		c.scanDirectory(ctx, dir, m, linkSet, ignoreSet, &localIssues, &localStats)

		select {
		case resultChan <- scanResult{issues: localIssues, stats: localStats}:
		case <-ctx.Done():
			return
		}
	}
}

func (c *orphanScan) scanDirectory(ctx domain.Context, dir string, m *manifest.Manifest, linkSet map[string]struct{}, ignoreSet *ignore.IgnoreSet, issues *[]Issue, stats *DiagnosticStats) {
	// Recursive scan logic
	entries, err := c.fs.ReadDir(ctx, dir)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if entry.Name() == ".dot-manifest.json" {
			continue
		}

		fullPath := filepath.Join(dir, entry.Name())

		if entry.Type()&os.ModeSymlink != 0 {
			c.checkForOrphanedLink(ctx, fullPath, m, linkSet, ignoreSet, issues, stats)
		} else if entry.IsDir() {
			if c.managedDirs != nil && !c.managedDirs[fullPath] {
				continue
			}
			if c.shouldSkipDirectory(fullPath) {
				continue
			}
			// Check max depth
			depth := c.calculateDepth(fullPath)
			if c.config.MaxDepth > 0 && depth > c.config.MaxDepth {
				continue
			}
			c.scanDirectory(ctx, fullPath, m, linkSet, ignoreSet, issues, stats)
		}
	}
}

func (c *OrphanCheck) checkForOrphanedLink(ctx context.Context, fullPath string, m *manifest.Manifest, linkSet map[string]struct{}, ignoreSet *ignore.IgnoreSet, issues *[]Issue, stats *DiagnosticStats) {
	// Check if we've hit the MaxIssues limit
	if c.config.MaxIssues > 0 && len(*issues) >= c.config.MaxIssues {
		return
	}

	relPath, err := filepath.Rel(c.targetDir, fullPath)
	if err != nil {
		relPath = fullPath
	}

	normalizedRel := filepath.ToSlash(relPath)
	normalizedFull := filepath.ToSlash(fullPath)
	_, managedRel := linkSet[normalizedRel]
	_, managedFull := linkSet[normalizedFull]
	managed := managedRel || managedFull

	if managed {
		return
	}
	target, readErr := c.fs.ReadLink(ctx, fullPath)
	resolved := domain.LinkDestination(c.fs, fullPath, target)
	ignored, previous := checkOrphanIgnore(m, ignoreSet, relPath, target, resolved, readErr)
	if ignored {
		stats.IgnoredLinks++
		return
	}
	stats.TotalLinks++
	stats.OrphanedLinks++
	issue := Issue{Severity: domain.IssueSeverityWarning, Type: IssueOrphanedLink, Path: relPath, Message: "Symlink not managed by dot", Suggestion: "Use 'dot adopt' to bring under management"}
	if readErr == nil {
		if _, err := c.fs.Stat(ctx, resolved); err != nil && os.IsNotExist(err) {
			stats.BrokenLinks++
			issue.Severity = domain.IssueSeverityError
			issue.Message = "Unmanaged symlink with broken target: " + target
			issue.Suggestion = "Remove manually or fix target"
		}
	}
	issue.Message += previous
	*issues = append(*issues, issue)
}

// A changed link must be reviewed even when it also matches a broader rule.
func checkOrphanIgnore(m *manifest.Manifest, rules *ignore.IgnoreSet, path, target, resolved string, readErr error) (bool, string) {
	if m.Doctor != nil {
		if old, explicit := m.Doctor.IgnoredLinks[path]; explicit {
			if readErr == nil && old.Target == target {
				return true, ""
			}
			previous := fmt.Sprintf(". Previously ignored target %q changed to %q", old.Target, target)
			if old.Reason != "" {
				previous += ". Previous reason: " + old.Reason
			}
			return false, previous
		}
		if readErr == nil && MatchingTargetPattern(resolved, m.Doctor.IgnoredTargetPatterns) != "" {
			return true, ""
		}
	}
	return rules != nil && rules.ShouldIgnore(path), ""
}

func (c *OrphanCheck) determineScanDirectories(m *manifest.Manifest) []string {
	if len(c.config.ScopeToDirs) > 0 {
		return c.config.ScopeToDirs
	}
	if c.config.Mode == ScanScoped {
		return extractManagedDirectories(m)
	}
	return []string{c.targetDir}
}

func (c *OrphanCheck) normalizeAndDeduplicateDirs(dirs []string) []string {
	absDirs := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		fullPath := dir
		if c.config.Mode == ScanScoped {
			fullPath = filepath.Join(c.targetDir, dir)
		}
		absDirs = append(absDirs, fullPath)
	}
	return filterDescendants(absDirs)
}

func (c *OrphanCheck) buildManagedLinkSet(m *manifest.Manifest) map[string]struct{} {
	linkSet := make(map[string]struct{})
	for _, pkgInfo := range m.Packages {
		for _, link := range pkgInfo.Links {
			normalized := filepath.ToSlash(link)
			linkSet[normalized] = struct{}{}
		}
	}
	return linkSet
}

func (c *OrphanCheck) buildIgnoreSet(m *manifest.Manifest) *ignore.IgnoreSet {
	ignoreSet := ignore.NewIgnoreSet()
	if m.Doctor != nil {
		for _, pattern := range m.Doctor.IgnoredPatterns {
			_ = ignoreSet.Add(pattern)
		}
	}
	return ignoreSet
}

func (c *OrphanCheck) calculateDepth(path string) int {
	path = filepath.Clean(path)
	targetDir := filepath.Clean(c.targetDir)
	if path == targetDir {
		return 0
	}
	rel, err := filepath.Rel(targetDir, path)
	if err != nil || rel == "." {
		return 0
	}
	// Depth is number of separators + 1 (e.g. "a/b" has 1 separator, depth 2)
	return strings.Count(rel, string(filepath.Separator)) + 1
}

func (c *OrphanCheck) shouldSkipDirectory(path string) bool {
	base := filepath.Base(path)
	relative, err := filepath.Rel(c.targetDir, path)
	for _, pattern := range c.config.SkipPatterns {
		if base == pattern || (err == nil && filepath.ToSlash(relative) == pattern) {
			return true
		}
	}
	return false
}

// Helpers duplicated from doctor_service.go (since they weren't exported)
func extractManagedDirectories(m *manifest.Manifest) []string {
	dirSet := make(map[string]struct{})
	for _, pkgInfo := range m.Packages {
		for _, link := range pkgInfo.Links {
			dir := filepath.Dir(link)
			for dir != "." && dir != "/" && dir != "" {
				dirSet[dir] = struct{}{}
				dir = filepath.Dir(dir)
			}
			dirSet["."] = struct{}{}
		}
	}
	dirs := make([]string, 0, len(dirSet))
	for dir := range dirSet {
		dirs = append(dirs, dir)
	}
	return dirs
}

func filterDescendants(dirs []string) []string {
	if len(dirs) <= 1 {
		return dirs
	}
	cleaned := make([]string, len(dirs))
	for i, dir := range dirs {
		cleaned[i] = filepath.Clean(dir)
	}
	roots := make([]string, 0, len(cleaned))
	for _, dir := range cleaned {
		isDescendant := false
		for _, other := range cleaned {
			if dir == other {
				continue
			}
			rel, err := filepath.Rel(other, dir)
			if err == nil && rel != "." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, "..") {
				isDescendant = true
				break
			}
		}
		if !isDescendant {
			roots = append(roots, dir)
		}
	}
	return roots
}
