package adopt

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yaklabco/dot/internal/adapters"
	"github.com/yaklabco/dot/internal/domain"
	"github.com/yaklabco/dot/pkg/dot"
)

func TestNewInteractiveAdopter(t *testing.T) {
	input := strings.NewReader("")
	output := &bytes.Buffer{}

	fs := adapters.NewMemFS()
	adopter := NewInteractiveAdopter(input, output, true, fs, "/tmp/test-config")

	assert.NotNil(t, adopter)
	assert.Equal(t, input, adopter.input)
	assert.Equal(t, output, adopter.output)
	assert.True(t, adopter.colorize)
}

func TestRun_NoCandidates(t *testing.T) {
	input := strings.NewReader("")
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()
	adopter := NewInteractiveAdopter(input, output, false, fs, "/tmp/test-config")

	ctx := context.Background()
	candidates := []DotfileCandidate{}

	groups, err := adopter.Run(ctx, candidates)

	require.NoError(t, err)
	assert.Nil(t, groups)
	assert.Contains(t, output.String(), "No adoptable dotfiles found")
}

func TestRun_NoSelection(t *testing.T) {
	input := strings.NewReader("\r")
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()
	adopter := NewInteractiveAdopter(input, output, false, fs, "/tmp/test-config")

	ctx := context.Background()
	now := time.Now()
	candidates := []DotfileCandidate{
		{
			Path:         "/home/user/.bashrc",
			RelPath:      ".bashrc",
			Size:         100,
			ModTime:      now,
			Category:     "shell",
			SuggestedPkg: "bash",
		},
	}

	groups, err := adopter.Run(ctx, candidates)

	require.NoError(t, err)
	assert.Nil(t, groups)
	assert.Contains(t, output.String(), "No files selected")
}

func TestRun_Cancellation(t *testing.T) {
	// User quits
	input := strings.NewReader("q")
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()
	adopter := NewInteractiveAdopter(input, output, false, fs, "/tmp/test-config")

	ctx := context.Background()
	now := time.Now()
	candidates := []DotfileCandidate{
		{
			Path:         "/home/user/.bashrc",
			RelPath:      ".bashrc",
			Size:         100,
			ModTime:      now,
			Category:     "shell",
			SuggestedPkg: "bash",
		},
	}

	groups, err := adopter.Run(ctx, candidates)

	require.NoError(t, err)
	assert.Nil(t, groups)
	assert.Contains(t, output.String(), "Adoption cancelled")
}

func selectAndReview(t *testing.T, client *dot.Client, answers string, names ...string) ([]AdoptGroup, string) {
	t.Helper()
	ctx := t.Context()
	fs := client.Config().FS
	require.NoError(t, fs.MkdirAll(ctx, "/home", 0755))
	for _, name := range names {
		require.NoError(t, fs.WriteFile(ctx, "/home/"+name, []byte(name), 0644))
	}
	candidates, err := DiscoverDotfiles(ctx, fs, DiscoveryOptions{}, client, "/home")
	require.NoError(t, err)
	require.Len(t, candidates, len(names))

	// Give the selector its own input so it cannot consume the line prompts' answers.
	var out bytes.Buffer
	items := make([]string, len(candidates))
	for i, candidate := range candidates {
		items[i] = candidate.RelPath
	}
	selector := NewArrowSelector(strings.NewReader("a\r"), &out, fs, "/home/.config/dot")
	selected, err := selector.SelectMultiple(items, candidates)
	require.NoError(t, err)
	require.Len(t, selected, len(names))

	adopter := NewInteractiveAdopter(strings.NewReader(answers), &out, false, fs, "/home/.config/dot").WithClient(client)
	groups, err := adopter.Review(ctx, candidates, selected)
	require.NoError(t, err)
	return groups, out.String()
}

func TestRun_FullWorkflow(t *testing.T) {
	client := adoptionClient(t, false)
	groups, out := selectAndReview(t, client, "\ny\n", ".bashrc", ".bash_profile")
	require.Len(t, groups, 1)
	group := groups[0]
	require.Equal(t, "bash", group.PackageName)
	require.ElementsMatch(t, []string{"/home/.bashrc", "/home/.bash_profile"}, group.Files)
	require.Contains(t, out, "Total: 2 files into 1 package")

	ctx := t.Context()
	fs := client.Config().FS
	require.False(t, fs.Exists(ctx, "/packages/bash"))
	require.NoError(t, client.AdoptBatch(ctx, map[string][]string{group.PackageName: group.Files}))
	for _, name := range []string{"bashrc", "bash_profile"} {
		path := "/home/." + name
		dest := "/packages/bash/dot-" + name
		require.Contains(t, out, "move file "+path+" -> "+dest)
		require.Contains(t, out, "create link "+path+" -> "+dest)
		link, err := fs.ReadLink(ctx, path)
		require.NoError(t, err)
		require.Equal(t, dest, domain.LinkDestination(fs, path, link))
		data, err := fs.ReadFile(ctx, dest)
		require.NoError(t, err)
		require.Equal(t, "."+name, string(data))
	}
}

func TestRun_EditPackageName(t *testing.T) {
	groups, out := selectAndReview(t, adoptionClient(t, false), "edit\ncustom-bash\ny\n", ".bashrc")
	require.Len(t, groups, 1)
	require.Equal(t, "custom-bash", groups[0].PackageName)
	require.Equal(t, []string{"/home/.bashrc"}, groups[0].Files)
	require.Contains(t, out, "create link /home/.bashrc -> /packages/custom-bash/dot-bashrc")
	require.NotContains(t, out, "/packages/bash/")
}

func TestRun_SkipPackage(t *testing.T) {
	groups, out := selectAndReview(t, adoptionClient(t, false), "n\ny\ny\n", ".bashrc", ".vimrc")
	require.Len(t, groups, 1)
	require.Equal(t, "vim", groups[0].PackageName)
	require.Equal(t, []string{"/home/.vimrc"}, groups[0].Files)
	require.Contains(t, out, "Total: 1 file into 1 package")
	require.Contains(t, out, "move file /home/.vimrc -> /packages/vim/dot-vimrc")
	require.NotContains(t, out, "move file /home/.bashrc")
}

func TestFormatSize(t *testing.T) {
	tests := []struct {
		name     string
		bytes    int64
		expected string
	}{
		{"bytes", 100, "100B"},
		{"kilobytes", 1024, "1.0KB"},
		{"megabytes", 1024 * 1024, "1.0MB"},
		{"gigabytes", 1024 * 1024 * 1024, "1.0GB"},
		{"terabytes", 1024 * 1024 * 1024 * 1024, "1.0TB"},
		{"fractional KB", 1536, "1.5KB"},
		{"fractional MB", 1024*1024 + 512*1024, "1.5MB"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatSize(tt.bytes)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestOrganizeIntoPackages_EmptyInput(t *testing.T) {
	input := strings.NewReader("\n") // Empty response triggers loop again, so we need at least one input
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()
	adopter := NewInteractiveAdopter(input, output, false, fs, "/tmp/test-config")

	now := time.Now()
	adopter.candidates = []DotfileCandidate{
		{
			Path:         "/home/user/.bashrc",
			RelPath:      ".bashrc",
			Size:         100,
			ModTime:      now,
			Category:     "shell",
			SuggestedPkg: "bash",
		},
	}

	// Providing empty input followed by 'y' to accept default
	input = strings.NewReader("\ny\n")
	adopter.input = input

	selections := []int{0}
	groups, err := adopter.organizeIntoPackages(selections)

	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Equal(t, "bash", groups[0].PackageName)
}

func TestConfirmAdoption_Accept(t *testing.T) {
	input := strings.NewReader("y\n")
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()
	adopter := NewInteractiveAdopter(input, output, false, fs, "/tmp/test-config")

	result := adopter.confirmAdoption()
	assert.True(t, result)
}

func TestConfirmAdoption_Reject(t *testing.T) {
	input := strings.NewReader("n\n")
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()
	adopter := NewInteractiveAdopter(input, output, false, fs, "/tmp/test-config")

	result := adopter.confirmAdoption()
	assert.False(t, result)
}

func TestConfirmAdoption_DefaultNo(t *testing.T) {
	input := strings.NewReader("\n") // Empty input should default to no
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()
	adopter := NewInteractiveAdopter(input, output, false, fs, "/tmp/test-config")

	result := adopter.confirmAdoption()
	assert.False(t, result)
}

func TestConfirmAdoption_DisplaysPreview(t *testing.T) {
	input := strings.NewReader("n\n")
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()
	adopter := NewInteractiveAdopter(input, output, false, fs, "/tmp/test-config")

	groups := []AdoptGroup{
		{
			PackageName: "bash",
			Files:       []string{"/home/user/.bashrc", "/home/user/.bash_profile"},
			Category:    "shell",
		},
		{
			PackageName: "vim",
			Files:       []string{"/home/user/.vimrc"},
			Category:    "editor",
		},
	}

	require.NoError(t, RenderPreview(t.Context(), output, nil, groups))
	adopter.confirmAdoption()

	outputStr := output.String()
	assert.Contains(t, outputStr, "Adoption Preview")
	assert.Contains(t, outputStr, "bash")
	assert.Contains(t, outputStr, "vim")
	assert.Contains(t, outputStr, "3 files")
	assert.Contains(t, outputStr, "2 packages")
	assert.Contains(t, outputStr, "Files will be moved")
}

func TestReviewMergesEditedNames(t *testing.T) {
	fs := adapters.NewMemFS()
	candidates := []DotfileCandidate{{Path: "/home/.bashrc", SuggestedPkg: "bash"}, {Path: "/home/.vimrc", SuggestedPkg: "vim"}}
	var out bytes.Buffer
	in := strings.NewReader("nonsense\ne\nsingle\ne\nsingle\ny\n")
	a := NewInteractiveAdopter(in, &out, false, fs, "/config")
	groups, err := a.Review(t.Context(), candidates, []int{0, 1})
	require.NoError(t, err)
	assert.Contains(t, out.String(), "Invalid choice")
	require.Len(t, groups, 1)
	require.Equal(t, "single", groups[0].PackageName)
	require.Equal(t, []string{"/home/.bashrc", "/home/.vimrc"}, groups[0].Files)
}

func TestReviewReservedNames(t *testing.T) {
	client := adoptionClient(t, false)
	fs := client.Config().FS
	ctx := t.Context()
	require.NoError(t, fs.MkdirAll(ctx, "/home/.dot", 0755))
	require.NoError(t, fs.WriteFile(ctx, "/home/.dot/data", []byte("test"), 0644))
	files, err := DiscoverDotfiles(ctx, fs, DiscoveryOptions{}, client, "/home")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "dot-files", files[0].SuggestedPkg)
	var out bytes.Buffer
	a := NewInteractiveAdopter(strings.NewReader("edit\ndot-config\ny\ny\n"), &out, false, fs, "/config").WithClient(client)
	groups, err := a.Review(ctx, files, []int{0})
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, "dot-files", groups[0].PackageName)
	require.Contains(t, out.String(), "reserved")
}

func TestReviewPreviewsExactPaths(t *testing.T) {
	client := adoptionClient(t, true)
	ctx := t.Context()
	fs := client.Config().FS
	require.NoError(t, fs.MkdirAll(ctx, "/home", 0755))
	require.NoError(t, fs.WriteFile(ctx, "/home/.bashrc", []byte("shell"), 0644))
	var out bytes.Buffer
	a := NewInteractiveAdopter(strings.NewReader("\n"), &out, false, fs, "/config").WithClient(client)
	groups, err := a.Review(ctx, []DotfileCandidate{{Path: "/home/.bashrc", SuggestedPkg: "bash"}}, []int{0})
	require.NoError(t, err)
	require.Empty(t, groups)
	assert.Contains(t, out.String(), "[DRY RUN]")
	assert.Contains(t, out.String(), "move file /home/.bashrc -> /packages/bash/dot-bashrc")
	assert.Contains(t, out.String(), "create link /home/.bashrc -> /packages/bash/dot-bashrc")
	assert.NotContains(t, out.String(), "Proceed with adoption")
}

func TestReviewRejectsOverlappingGroups(t *testing.T) {
	ctx := t.Context()
	for _, dryRun := range []bool{true, false} {
		client := adoptionClient(t, dryRun)
		fs := client.Config().FS
		require.NoError(t, fs.MkdirAll(ctx, "/home/.bundle", 0755))
		require.NoError(t, fs.WriteFile(ctx, "/home/.bundle/.vimrc", []byte("config"), 0644))
		files, err := DiscoverDotfiles(ctx, fs, DiscoveryOptions{ScanDirs: []string{"/home/.bundle"}}, client, "/home")
		require.NoError(t, err)
		require.Len(t, files, 2)
		var out bytes.Buffer
		a := NewInteractiveAdopter(strings.NewReader("\n\ny\n"), &out, false, fs, "/config").WithClient(client)
		groups, err := a.Review(ctx, files, []int{0, 1})
		require.ErrorContains(t, err, "overlapping adoption paths")
		require.Empty(t, groups)
		require.NotContains(t, out.String(), "Proceed with adoption")
		require.NotContains(t, out.String(), "Adoption Preview")
		require.True(t, fs.Exists(ctx, "/home/.bundle/.vimrc"))
		require.False(t, fs.Exists(ctx, "/packages/bundle"))
	}
}
