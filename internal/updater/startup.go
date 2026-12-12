package updater

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/yaklabco/dot/internal/cli/terminal"
	"github.com/yaklabco/dot/internal/config"
	"golang.org/x/term"
)

// StartupChecker performs update checks at application startup.
type StartupChecker struct {
	currentVersion string
	config         *config.ExtendedConfig
	stateManager   *StateManager
	checker        *VersionChecker
	output         io.Writer
	useColor       bool
}

// NewStartupChecker creates a new startup checker.
func NewStartupChecker(currentVersion string, cfg *config.ExtendedConfig, configDir string, output io.Writer) *StartupChecker {
	return &StartupChecker{
		currentVersion: currentVersion,
		config:         cfg,
		stateManager:   NewStateManager(configDir),
		checker:        NewVersionCheckerWithConfig(cfg.Update.Repository, &cfg.Network),
		output:         output,
		useColor:       detectColor(output),
	}
}

// CheckResult contains the result of an update check.
type CheckResult struct {
	UpdateAvailable bool
	LatestVersion   string
	ReleaseURL      string
	SkipCheck       bool
}

// Check performs a startup update check if configured and due.
func (sc *StartupChecker) Check() (*CheckResult, error) {
	// If checking is disabled, skip
	if !sc.config.Update.CheckOnStartup {
		return &CheckResult{SkipCheck: true}, nil
	}

	// Check if we should perform a check based on frequency
	cf := sc.config.Update.CheckFrequency
	if cf < 0 {
		// Disabled via frequency (-1)
		return &CheckResult{SkipCheck: true}, nil
	}

	var shouldCheck bool
	if cf == 0 {
		// Always check (0 means check every time)
		shouldCheck = true
	} else {
		// Use frequency-based checking
		frequency := time.Duration(cf) * time.Hour
		var err error
		shouldCheck, err = sc.stateManager.ShouldCheck(frequency)
		if err != nil {
			// Don't fail startup on state file errors
			return &CheckResult{SkipCheck: true}, nil
		}
	}

	if !shouldCheck {
		return &CheckResult{SkipCheck: true}, nil
	}

	// Perform the check
	latestRelease, hasUpdate, err := sc.checker.CheckForUpdate(
		sc.currentVersion,
		sc.config.Update.IncludePrerelease,
	)
	if err != nil {
		// Don't fail startup on check errors - just skip silently
		return &CheckResult{SkipCheck: true}, nil
	}

	// Cache only a successful check. Failed refreshes leave the last known
	// release intact so a local operation never depends on the network.
	state, err := sc.stateManager.Load()
	if err == nil {
		state.LastCheck = time.Now()
		state.Repository = sc.config.Update.Repository
		state.Prerelease = sc.config.Update.IncludePrerelease
		state.LatestVersion = latestRelease.TagName
		state.ReleaseURL = latestRelease.HTMLURL
		_ = sc.stateManager.Save(state)
	}

	if !hasUpdate {
		return &CheckResult{
			UpdateAvailable: false,
			SkipCheck:       false,
		}, nil
	}

	return &CheckResult{
		UpdateAvailable: true,
		LatestVersion:   latestRelease.TagName,
		ReleaseURL:      latestRelease.HTMLURL,
		SkipCheck:       false,
	}, nil
}

// NotifyAndRefresh displays the most recent applicable result immediately.
// The refresh runs only for as long as the foreground process is alive.
func (sc *StartupChecker) NotifyAndRefresh() {
	if !sc.config.Update.CheckOnStartup || sc.config.Update.CheckFrequency < 0 {
		return
	}
	state, err := sc.stateManager.Load()
	if err == nil && state.Repository == sc.config.Update.Repository && state.Prerelease == sc.config.Update.IncludePrerelease {
		latest, latestErr := ParseVersion(state.LatestVersion)
		current, currentErr := ParseVersion(sc.currentVersion)
		if latestErr == nil && currentErr == nil && latest.IsNewerThan(current) {
			sc.ShowNotification(&CheckResult{UpdateAvailable: true, LatestVersion: state.LatestVersion, ReleaseURL: state.ReleaseURL})
		}
	}
	go func() { _, _ = sc.Check() }()
}

// Color codes for terminal output
const (
	colorCyan   = "\033[38;5;109m" // Muted cyan for accents
	colorGreen  = "\033[38;5;71m"  // Muted green for success
	colorYellow = "\033[38;5;179m" // Muted yellow for version highlight
	colorGray   = "\033[38;5;245m" // Muted gray for box
	colorBold   = "\033[1m"
	colorReset  = "\033[0m"
)

// detectColor determines if color output should be enabled for the given writer
func detectColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	// Check if the writer has an Fd() (e.g., *os.File)
	if f, ok := w.(interface{ Fd() uintptr }); ok {
		return term.IsTerminal(terminal.FdInt(f.Fd()))
	}
	return false
}

// colorize applies color if enabled
func (sc *StartupChecker) colorize(color, text string) string {
	if !sc.useColor {
		return text
	}
	return color + text + colorReset
}

// ShowNotification displays an update notification to the user.
func (sc *StartupChecker) ShowNotification(result *CheckResult) {
	if result.SkipCheck || !result.UpdateAvailable {
		return
	}

	// Truncate version strings if too long (use rune-based slicing for UTF-8 safety)
	current := sc.currentVersion
	if len([]rune(current)) > 20 {
		runes := []rune(current)
		current = string(runes[:17]) + "..."
	}
	latest := result.LatestVersion
	if len([]rune(latest)) > 20 {
		runes := []rune(latest)
		latest = string(runes[:17]) + "..."
	}

	// Simple, clean notification format
	fmt.Fprintf(sc.output, "\n")

	// Title with subtle emphasis
	title := sc.colorize(colorCyan, "New version available:")
	fmt.Fprintf(sc.output, "%s %s → %s\n",
		title,
		sc.colorize(colorGray, current),
		sc.colorize(colorGreen, latest))

	// Upgrade message
	upgradeCmd := sc.colorize(colorCyan, "dot upgrade")
	fmt.Fprintf(sc.output, "Run %s to update\n", upgradeCmd)

	fmt.Fprintf(sc.output, "\n")
}

// stripANSI removes ANSI escape codes for length calculation
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inEscape := false
	for _, r := range s {
		if r == '\033' {
			inEscape = true
			continue
		}
		if inEscape {
			if r == 'm' {
				inEscape = false
			}
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
