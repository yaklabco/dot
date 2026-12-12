package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/yaklabco/dot/pkg/dot"
	"github.com/yaklabco/dot/tests/integration/testutil"
)

// Build lazily so other integration tests and short runs need no CLI build.
// Running the compiled binary lets us check its own signals and exit status.
var cliBuildDir string

var buildCLI = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "dot-integration-cli-*")
	if err != nil {
		return "", err
	}
	cliBuildDir = dir
	binary := filepath.Join(dir, "dot")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-p=1", "-ldflags=-X main.version=1.2.3", "-o", binary, "../../cmd/dot")
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build dot: %w\n%s", err, output)
	}
	return binary, nil
})

func TestMain(m *testing.M) {
	code := m.Run()
	if cliBuildDir != "" {
		if err := os.RemoveAll(cliBuildDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
	}
	os.Exit(code)
}

type cliFixture struct {
	*testutil.TestEnvironment
	binary, home string
	env, flags   []string
	stdin        io.Reader
}

func newCLI(t *testing.T) *cliFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping CLI integration tests in short mode")
	}
	binary, err := buildCLI()
	require.NoError(t, err)
	env := testutil.NewTestEnvironment(t)
	home := t.TempDir()
	// Only the build needs the caller's Go environment. The child must never
	// inherit DOT_* overrides, paths to user state or color preferences.
	return &cliFixture{
		TestEnvironment: env,
		binary:          binary,
		home:            home,
		flags:           []string{"--dir", env.PackageDir, "--target", env.TargetDir},
		env: []string{
			"HOME=" + home,
			"USERPROFILE=" + home,
			"APPDATA=" + filepath.Join(home, "config"),
			"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
			"XDG_DATA_HOME=" + filepath.Join(home, "data"),
			"XDG_STATE_HOME=" + filepath.Join(home, "state"),
			"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
			"DOT_UPDATE_CHECK_ON_STARTUP=false",
			"PATH=" + os.Getenv("PATH"),
			"GOMAXPROCS=1",
		},
	}
}

func (f *cliFixture) command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, f.binary, slices.Concat(f.flags, args)...)
	cmd.Dir, cmd.Env, cmd.Stdin = f.home, f.env, f.stdin
	return cmd
}

func (f *cliFixture) run(t *testing.T, exit int, args ...string) (string, string) {
	t.Helper()
	cmd := f.command(t, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if exit == 0 {
		require.NoError(t, err, "%v\n%s\n%s", args, stdout.String(), stderr.String())
	} else {
		var failure *exec.ExitError
		require.ErrorAs(t, err, &failure, "%v unexpectedly succeeded: %s", args, stdout.String())
		require.Equal(t, exit, failure.ExitCode(), "%v\n%s", args, stderr.String())
	}
	return stdout.String(), stderr.String()
}

func (f *cliFixture) createVim() {
	f.CreateSimplePackage("vim", "dot-vimrc", "set nocompatible")
}

func (f *cliFixture) manifest() string {
	return filepath.Join(f.home, "data", "dot", "manifest", ".dot-manifest.json")
}

func (f *cliFixture) assertLink(t *testing.T, pkg, source, destination string) {
	t.Helper()
	link := filepath.Join(f.TargetDir, destination)
	target, err := filepath.Rel(filepath.Dir(link), filepath.Join(f.PackageDir, pkg, source))
	require.NoError(t, err)
	testutil.AssertLink(t, link, target)
	require.FileExists(t, link)
}

func TestCLI_VersionCommand(t *testing.T) {
	stdout, stderr := newCLI(t).run(t, 0, "--version")
	assert.Contains(t, stdout, "1.2.3")
	assert.Empty(t, stderr)
}

func TestCLI_HelpCommand(t *testing.T) {
	stdout, stderr := newCLI(t).run(t, 0, "help")
	assert.Contains(t, stdout, "USAGE")
	assert.Contains(t, stdout, "manage")
	assert.Contains(t, stdout, "--target")
	assert.Empty(t, stderr)
}

func TestCLI_StatusCommand(t *testing.T) {
	f := newCLI(t)
	stdout, stderr := f.run(t, 0, "status")
	assert.Contains(t, stdout, "No packages installed")
	assert.Contains(t, stdout, f.PackageDir)
	assert.Contains(t, stdout, f.TargetDir)
	assert.Empty(t, stderr)
}

func TestCLI_ManageCommand(t *testing.T) {
	f := newCLI(t)
	f.createVim()
	stdout, _ := f.run(t, 0, "manage", "vim")
	assert.Contains(t, strings.ToLower(stdout), "managed")
	f.assertLink(t, "vim", "dot-vimrc", "vim/.vimrc")
	testutil.AssertFile(t, filepath.Join(f.TargetDir, "vim", ".vimrc"), "set nocompatible")
	require.FileExists(t, f.manifest())
}

func TestCLI_DryRunFlag(t *testing.T) {
	f := newCLI(t)
	f.createVim()
	before := testutil.CaptureState(t, f.TargetDir)
	stdout, _ := f.run(t, 0, "manage", "vim", "--dry-run")
	assert.Contains(t, stdout, "Dry run")
	assert.Contains(t, stdout, filepath.Join(f.TargetDir, "vim", ".vimrc"))
	testutil.AssertStateUnchanged(t, before, testutil.CaptureState(t, f.TargetDir))
	require.NoFileExists(t, f.manifest())
}

func TestCLI_VerboseFlag(t *testing.T) {
	f := newCLI(t)
	f.createVim()
	_, stderr := f.run(t, 0, "manage", "vim", "--verbose")
	assert.Contains(t, stderr, "Resolved configuration")
	assert.Contains(t, stderr, f.PackageDir)
	assert.Contains(t, stderr, f.TargetDir)
	f.assertLink(t, "vim", "dot-vimrc", "vim/.vimrc")
}

func TestCLI_ListCommand(t *testing.T) {
	f := newCLI(t)
	f.createVim()
	// The library fixture writes its manifest in the target directory.
	client := testutil.NewTestClient(t, f.TestEnvironment)
	require.NoError(t, client.Manage(f.Context(), "vim"))
	f.env = append(f.env, "DOT_DIRECTORIES_MANIFEST="+f.TargetDir)
	stdout, _ := f.run(t, 0, "list")
	assert.Contains(t, stdout, "vim")
	assert.Contains(t, stdout, "1 healthy")
}

func TestCLI_DoctorCommand(t *testing.T) {
	f := newCLI(t)
	empty, _ := f.run(t, 0, "doctor")
	assert.Contains(t, empty, "No links tracked")
	f.createVim()
	f.run(t, 0, "manage", "vim")
	stdout, _ := f.run(t, 0, "doctor", "--format", "json")
	var report struct {
		Health     string              `json:"overall_health"`
		Statistics dot.DiagnosticStats `json:"statistics"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &report))
	assert.Equal(t, "healthy", report.Health)
	assert.Equal(t, 1, report.Statistics.TotalLinks)
	assert.Zero(t, report.Statistics.BrokenLinks)

	require.NoError(t, os.Remove(filepath.Join(f.TargetDir, "vim", ".vimrc")))
	stdout, _ = f.run(t, 2, "doctor", "--format", "json")
	require.NoError(t, json.Unmarshal([]byte(stdout), &report))
	assert.Equal(t, "errors", report.Health)
	assert.Equal(t, 1, report.Statistics.BrokenLinks)
}

func TestCLI_MultiplePackages(t *testing.T) {
	f := newCLI(t)
	f.createVim()
	f.CreateSimplePackage("zsh", "dot-zshrc", "export EDITOR=vim")
	f.run(t, 0, "manage", "vim", "zsh")
	f.assertLink(t, "vim", "dot-vimrc", "vim/.vimrc")
	f.assertLink(t, "zsh", "dot-zshrc", "zsh/.zshrc")
}

func TestCLI_InvalidArguments(t *testing.T) {
	stdout, stderr := newCLI(t).run(t, 1, "invalidcommand")
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "unknown command")
	assert.Contains(t, stderr, "invalidcommand")
}

func TestCLI_MissingRequiredFlags(t *testing.T) {
	stdout, stderr := newCLI(t).run(t, 1, "manage")
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "requires at least 1 arg")
	assert.Contains(t, stderr, "dot manage PACKAGE")
}

func TestCLI_ConfigFile(t *testing.T) {
	f := newCLI(t)
	f.createVim()
	f.flags = nil
	path := filepath.Join(f.home, "custom.yaml")
	settings := fmt.Sprintf("directories:\n  package: %q\n  target: %q\ndotfile:\n  package_name_mapping: false\n", f.PackageDir, f.TargetDir)
	require.NoError(t, os.WriteFile(path, []byte(settings), 0600))
	f.env = append(f.env, "DOT_CONFIG="+path)
	f.run(t, 0, "manage", "vim")
	f.assertLink(t, "vim", "dot-vimrc", ".vimrc")
	stdout, _ := f.run(t, 0, "status")
	assert.Contains(t, stdout, "\n    .vimrc\n")
}

func TestCLI_OutputFormats(t *testing.T) {
	f := newCLI(t)
	f.createVim()
	f.run(t, 0, "manage", "vim")
	for _, format := range []string{"text", "json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			stdout, stderr := f.run(t, 0, "status", "--format", format)
			require.Empty(t, stderr)
			var status dot.Status
			switch format {
			case "text":
				assert.Contains(t, stdout, "vim")
				assert.Contains(t, stdout, "Links: 1")
				return
			case "json":
				require.NoError(t, json.Unmarshal([]byte(stdout), &status))
			case "yaml":
				require.NoError(t, yaml.Unmarshal([]byte(stdout), &status))
			}
			require.Len(t, status.Packages, 1)
			assert.Equal(t, "vim", status.Packages[0].Name)
			assert.True(t, status.Packages[0].IsHealthy)
			assert.Equal(t, f.TargetDir, status.Packages[0].TargetDir)
			assert.Equal(t, filepath.Join(f.PackageDir, "vim"), status.Packages[0].PackageDir)
			assert.Equal(t, []string{filepath.Join("vim", ".vimrc")}, status.Packages[0].Links)
		})
	}
}

func TestCLI_PipelineInput(t *testing.T) {
	f := newCLI(t)
	f.run(t, 0, "config", "init")
	f.stdin = strings.NewReader("yes\n")
	stdout, stderr := f.run(t, 0, "config", "upgrade")
	assert.Contains(t, stderr, "Back up and upgrade")
	assert.Contains(t, stdout, "Backup saved to")
}

func TestCLI_ExitCodes(t *testing.T) {
	f := newCLI(t)
	t.Run("success", func(t *testing.T) {
		stdout, _ := f.run(t, 0, "--version")
		assert.Contains(t, stdout, "1.2.3")
	})
	t.Run("invalid command", func(t *testing.T) {
		_, stderr := f.run(t, 1, "notacommand")
		assert.Contains(t, stderr, "notacommand")
	})
}

func TestCLI_SignalHandling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.Process.Signal does not support os.Interrupt on Windows")
	}
	f := newCLI(t)
	f.run(t, 0, "config", "init")
	cmd := f.command(t, "config", "upgrade")
	input, err := cmd.StdinPipe()
	require.NoError(t, err)
	defer input.Close()
	diagnostics, err := cmd.StderrPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	// Wait for the prompt to guarantee the signal handler is installed.
	prompt, err := bufio.NewReader(diagnostics).ReadString(']')
	require.NoError(t, err, prompt)
	require.Contains(t, prompt, "[y/N]")
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	var failure *exec.ExitError
	require.ErrorAs(t, cmd.Wait(), &failure)
	require.Equal(t, 130, failure.ExitCode())
	require.NoDirExists(t, filepath.Join(f.home, "config", "dot", "backups"))
}

func TestCLI_EnvironmentVariables(t *testing.T) {
	f := newCLI(t)
	f.flags = nil
	f.createVim()
	f.env = append(f.env, "DOT_PACKAGE_DIR="+f.PackageDir, "DOT_DIRECTORIES_TARGET="+f.TargetDir)
	f.run(t, 0, "manage", "vim")
	f.assertLink(t, "vim", "dot-vimrc", "vim/.vimrc")
	stdout, _ := f.run(t, 0, "status")
	assert.Contains(t, stdout, "\n    "+filepath.Join("vim", ".vimrc")+"\n")
}

func TestCLI_ColorOutput(t *testing.T) {
	f := newCLI(t)
	f.createVim()
	f.run(t, 0, "manage", "vim")
	colored, _ := f.run(t, 0, "status", "--color", "always")
	require.Contains(t, colored, "\x1b[")
	f.env = append(f.env, "NO_COLOR=1")
	plain, _ := f.run(t, 0, "status", "--color", "always")
	assert.Contains(t, plain, "vim")
	assert.NotContains(t, plain, "\x1b[")
}

func TestCLI_LongRunningOperation(t *testing.T) {
	f := newCLI(t)
	packages := make([]string, 20)
	for i := range packages {
		packages[i] = fmt.Sprintf("pkg-%02d", i)
		f.CreateSimplePackage(packages[i], "nested/dot-file", "content")
	}
	f.run(t, 0, append([]string{"manage"}, packages...)...)
	for _, pkg := range packages {
		f.assertLink(t, pkg, "nested/dot-file", filepath.Join(pkg, "nested", ".file"))
	}
}

func TestCLI_InteractivePrompts(t *testing.T) {
	f := newCLI(t)
	f.stdin = strings.NewReader("")
	stdout, _ := f.run(t, 0, "status")
	require.Contains(t, stdout, "No packages installed")
	f.run(t, 0, "config", "init")
	f.stdin = strings.NewReader("yes\n")
	_, stderr := f.run(t, 1, "--batch", "config", "upgrade")
	require.Contains(t, stderr, "--yes")
	require.NotContains(t, stderr, "[y/N]")
	require.NoDirExists(t, filepath.Join(f.home, "config", "dot", "backups"))
}
