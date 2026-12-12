package dot_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yaklabco/dot/pkg/dot"
)

func triageFixture(t *testing.T, input string, count int) (*dot.Client, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	root := t.TempDir()
	source, target := filepath.Join(root, "packages"), filepath.Join(root, "home")
	path := filepath.Join(target, ".cargo", "bin", "tool")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.MkdirAll(source, 0755))
	require.NoError(t, os.WriteFile(path, []byte("test"), 0644))
	for _, name := range []string{".tool", ".ztool"}[:count] {
		require.NoError(t, os.Symlink(path, filepath.Join(target, name)))
	}
	client, err := dot.NewClient(dot.Config{PackageDir: source, TargetDir: target, Logger: dot.NewNoopLogger(), FS: dot.NewOSFilesystem(), Stdin: strings.NewReader(input), Stdout: &out})
	require.NoError(t, err)
	return client, &out
}

func TestTriageCommitsOnlyOnApproval(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int
	}{
		{"y\n", 1}, {"\n", 1}, {"n\n", 0}, {"", 0},
	} {
		t.Run(tc.input, func(t *testing.T) {
			client, out := triageFixture(t, "l\na\napps\ni\n"+tc.input, 2)
			ctx := t.Context()
			result, err := client.Triage(ctx, dot.DeepScanConfig(3), dot.TriageOptions{})
			require.NoError(t, err)
			require.Contains(t, out.String(), "Save these changes")
			require.Len(t, result.Adopted, tc.want)
			packages, err := client.List(ctx)
			require.NoError(t, err)
			require.Len(t, packages, tc.want)
			links, _, err := client.DoctorListIgnored(ctx)
			require.NoError(t, err)
			require.Len(t, links, tc.want)
			if tc.want == 0 {
				require.NoDirExists(t, filepath.Join(client.Config().PackageDir, "apps"))
				require.NoFileExists(t, filepath.Join(client.Config().TargetDir, ".dot-manifest.json"))
			}
		})
	}
}

func TestTriageDecisionInput(t *testing.T) {
	for _, tc := range []struct {
		input                   string
		count, ignored, skipped int
	}{
		{"l\ni\n", 1, 0, 0}, {"l\n \n", 1, 0, 1}, {"invalid\nl\nA\ni\ny\n", 2, 2, 0}, {"l\nA\nq\n", 2, 0, 0},
	} {
		t.Run(tc.input, func(t *testing.T) {
			client, out := triageFixture(t, tc.input, tc.count)
			result, err := client.Triage(t.Context(), dot.DeepScanConfig(3), dot.TriageOptions{})
			require.NoError(t, err)
			if strings.Contains(tc.input, "A") {
				require.Contains(t, out.String(), "Apply to 2")
				require.NotContains(t, out.String(), "Enter package name")
			}
			require.Len(t, result.Ignored, tc.ignored)
			require.Len(t, result.Skipped, tc.skipped)
			links, _, err := client.DoctorListIgnored(t.Context())
			require.NoError(t, err)
			require.Len(t, links, tc.ignored)
		})
	}
}

func TestTriageCategory(t *testing.T) {
	for _, input := range []string{"l\nP\ny\n", "l\nc\ny\n", "\n \ny\n", "a\ny\n", "y\n"} {
		t.Run(input, func(t *testing.T) {
			ctx := t.Context()
			client, out := triageFixture(t, input, 1)
			target := client.Config().TargetDir
			path := filepath.Join(target, ".tool")
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.Symlink(".cargo/bin/tool", path))
			result, err := client.Triage(ctx, dot.DeepScanConfig(3), dot.TriageOptions{AutoIgnoreHighConfidence: input == "y\n"})
			require.NoError(t, err)
			require.NotContains(t, out.String(), "Enter ignore pattern")
			require.True(t, result.Committed)
			require.Zero(t, result.Remaining)
			report, err := client.DoctorWithScan(ctx, dot.DeepScanConfig(3))
			require.NoError(t, err)
			require.Empty(t, report.Issues)
			_, rules, err := client.DoctorListIgnored(ctx)
			require.NoError(t, err)
			require.Contains(t, rules, "target:*/.cargo/bin/*")
			for _, rule := range rules {
				require.NoError(t, client.DoctorUnignorePattern(ctx, rule))
			}
			report, err = client.DoctorWithScan(ctx, dot.DeepScanConfig(3))
			require.NoError(t, err)
			require.Equal(t, 1, report.Statistics.OrphanedLinks)
		})
	}
}

func TestTriageChangedIgnore(t *testing.T) {
	client, out := triageFixture(t, "l\ni\ny\n", 1)
	ctx := t.Context()
	path := filepath.Join(client.Config().TargetDir, ".tool")
	require.NoError(t, client.DoctorIgnoreLink(ctx, ".tool", "local settings"))
	before, err := client.DoctorWithScan(ctx, dot.DeepScanConfig(3))
	require.NoError(t, err)
	require.Equal(t, 1, before.Statistics.IgnoredLinks)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.WriteFile(path+"-new", []byte("changed"), 0644))
	require.NoError(t, os.Symlink(path+"-new", path))
	after, err := client.DoctorWithScan(ctx, dot.DeepScanConfig(3))
	require.NoError(t, err)
	require.Len(t, after.Issues, 1)
	require.Contains(t, after.Issues[0].Message, "local settings")
	result, err := client.Triage(ctx, dot.DeepScanConfig(3), dot.TriageOptions{})
	require.NoError(t, err)
	require.Contains(t, out.String(), "local settings")
	require.True(t, result.Committed)
	require.Zero(t, result.Remaining)
}

func TestTriageAutoPreview(t *testing.T) {
	for _, dry := range []bool{true, false} {
		client, _ := triageFixture(t, "", 1)
		result, err := client.Triage(t.Context(), dot.DeepScanConfig(3), dot.TriageOptions{DryRun: dry, AutoIgnoreHighConfidence: true})
		require.NoError(t, err)
		require.Equal(t, dry, result.Preview)
		require.Equal(t, !dry, result.Cancelled)
		require.False(t, result.Committed)
		require.NoFileExists(t, filepath.Join(client.Config().TargetDir, ".dot-manifest.json"))
	}
}
