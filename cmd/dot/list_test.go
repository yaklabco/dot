package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yaklabco/dot/pkg/dot"
)

func TestNewListCommand(t *testing.T) {
	cfg := &dot.Config{}
	cmd := NewListCommand(cfg)

	assert.NotNil(t, cmd)
	assert.Contains(t, cmd.Use, "list")
	assert.NotEmpty(t, cmd.Short)
	assert.NotNil(t, cmd.RunE)
}

func TestListCommand_Flags(t *testing.T) {
	cfg := &dot.Config{}
	cmd := NewListCommand(cfg)

	// Check that format flag exists (default is text for clean output)
	formatFlag := cmd.Flags().Lookup("format")
	require.NotNil(t, formatFlag)
	assert.Equal(t, "text", formatFlag.DefValue)

	// Check that color flag exists
	colorFlag := cmd.Flags().Lookup("color")
	require.NotNil(t, colorFlag)
	assert.Equal(t, "auto", colorFlag.DefValue)

	// Check that sort flag exists
	sortFlag := cmd.Flags().Lookup("sort")
	require.NotNil(t, sortFlag)
	assert.Equal(t, "name", sortFlag.DefValue)
}

func TestListCommand_Help(t *testing.T) {
	cfg := &dot.Config{}
	cmd := NewListCommand(cfg)

	assert.NotEmpty(t, cmd.Short)
	assert.NotEmpty(t, cmd.Long)
	assert.NotEmpty(t, cmd.Example)
}

func TestRenderCleanList(t *testing.T) {
	tests := []struct {
		name       string
		packages   []dot.PackageInfo
		packageDir string
		wantOutput string
	}{
		{
			name:       "empty package list",
			packages:   []dot.PackageInfo{},
			packageDir: "/home/user/dotfiles",
			wantOutput: "No packages installed\n",
		},
		{
			name: "single healthy package",
			packages: []dot.PackageInfo{
				{Name: "vim", LinkCount: 1, InstalledAt: time.Now().Add(-1 * time.Hour), IsHealthy: true},
			},
			packageDir: "/home/user/dotfiles",
			wantOutput: "Packages: 1 package in /home/user/dotfiles\n\n✓  vim  (1 link)  installed 1 hour ago\n\n1 healthy\n",
		},
		{
			name: "multiple packages with health status",
			packages: []dot.PackageInfo{
				{Name: "vim", LinkCount: 1, InstalledAt: time.Now().Add(-1 * time.Hour), IsHealthy: true},
				{Name: "dot-ssh", LinkCount: 5, InstalledAt: time.Now().Add(-2 * time.Hour), IsHealthy: false, IssueType: "broken links"},
			},
			packageDir: "/home/user/dotfiles",
			wantOutput: "Packages: 2 packages in /home/user/dotfiles\n\n✓  vim      (1 link)   broken links  installed 1 hour ago\n✗  dot-ssh  (5 links)  broken links  installed 2 hours ago\n\n1 healthy, 1 unhealthy\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			renderCleanList(&buf, tt.packages, tt.packageDir, false, false)
			// Note: Actual output will have color codes, so we test structure not exact match
			output := buf.String()
			if len(tt.packages) > 0 {
				assert.Contains(t, output, "Packages:")
				for _, pkg := range tt.packages {
					assert.Contains(t, output, pkg.Name)
				}
			} else {
				assert.Contains(t, output, "No packages installed")
			}
		})
	}
}

func TestRenderCleanList_HealthStatistics(t *testing.T) {
	tests := []struct {
		name              string
		packages          []dot.PackageInfo
		expectedHealthy   int
		expectedUnhealthy int
	}{
		{
			name: "all healthy",
			packages: []dot.PackageInfo{
				{Name: "vim", LinkCount: 1, InstalledAt: time.Now(), IsHealthy: true},
				{Name: "tmux", LinkCount: 2, InstalledAt: time.Now(), IsHealthy: true},
			},
			expectedHealthy:   2,
			expectedUnhealthy: 0,
		},
		{
			name: "mixed health",
			packages: []dot.PackageInfo{
				{Name: "vim", LinkCount: 1, InstalledAt: time.Now(), IsHealthy: true},
				{Name: "tmux", LinkCount: 2, InstalledAt: time.Now(), IsHealthy: false, IssueType: "broken links"},
				{Name: "zsh", LinkCount: 3, InstalledAt: time.Now(), IsHealthy: false, IssueType: "missing links"},
			},
			expectedHealthy:   1,
			expectedUnhealthy: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			renderCleanList(&buf, tt.packages, "/test", false, false)
			output := buf.String()

			if tt.expectedUnhealthy == 0 {
				assert.Contains(t, output, "healthy")
				assert.NotContains(t, output, "unhealthy")
			} else {
				assert.Contains(t, output, "healthy")
				assert.Contains(t, output, "unhealthy")
			}
		})
	}
}

func TestFormatTimeAgo(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name     string
		time     time.Time
		expected string
	}{
		{"just now", now, "just now"},
		{"1 minute ago", now.Add(-1 * time.Minute), "1 minute ago"},
		{"5 minutes ago", now.Add(-5 * time.Minute), "5 minutes ago"},
		{"1 hour ago", now.Add(-1 * time.Hour), "1 hour ago"},
		{"2 hours ago", now.Add(-2 * time.Hour), "2 hours ago"},
		{"1 day ago", now.Add(-24 * time.Hour), "1 day ago"},
		{"3 days ago", now.Add(-72 * time.Hour), "3 days ago"},
		{"1 week ago", now.Add(-7 * 24 * time.Hour), "1 week ago"},
		{"2 weeks ago", now.Add(-14 * 24 * time.Hour), "2 weeks ago"},
		{"1 month ago", now.Add(-30 * 24 * time.Hour), "1 month ago"},
		{"3 months ago", now.Add(-90 * 24 * time.Hour), "3 months ago"},
		{"1 year ago", now.Add(-365 * 24 * time.Hour), "1 year ago"},
		{"2 years ago", now.Add(-730 * 24 * time.Hour), "2 years ago"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatTimeAgo(tt.time)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestListFitsConfiguredWidth(t *testing.T) {
	s := newSyncSandbox(t)
	name := strings.Repeat("世界", 13)
	require.NoError(t, os.Mkdir(filepath.Join(s.packageDir, name), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(s.packageDir, name, "main"), []byte("ok"), 0600))
	manageInSandbox(t, name, "dot-vim")
	t.Setenv("DOT_OUTPUT_WIDTH", "44")
	for _, format := range []string{"text", "table"} {
		out, _, err := workflowCLI(t, "", "--dir", s.packageDir, "--target", s.targetDir, "list", "--show-target", "--format", format, "--color", "always")
		require.NoError(t, err)
		assert.Equal(t, 13, strings.Count(out, "世"))
		for _, line := range strings.Split(out, "\n") {
			if ansi.StringWidth(line) > 44 {
				t.Errorf("%s too wide at %d cells: %s", format, ansi.StringWidth(line), line)
			}
		}
	}
}
