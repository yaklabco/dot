package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Exercise the same process boundary as the installed binary. TestMain's
// cleanup is bypassed by os.Exit, so the parent owns the temporary home.
func TestCLIProcess(t *testing.T) {
	if os.Getenv("DOT_TEST_PROCESS") != "1" {
		return
	}
	os.Args = append([]string{"dot"}, os.Args[slices.Index(os.Args, "--")+1:]...)
	os.Exit(run())
}

func cliSubprocess(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, exe, append([]string{"-test.run=^TestCLIProcess$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "DOT_TEST_PROCESS=1", "DOT_UPDATE_CHECK_ON_STARTUP=false", "TMPDIR="+t.TempDir())
	return cmd
}

func TestCLIProfilesStartAfterParsing(t *testing.T) {
	isolatedConfig(t)
	cpu, mem := "cpu.prof", "heap.prof"
	out, err := cliSubprocess(t, "--cpu-profile", cpu, "--mem-profile", mem, "status").CombinedOutput()
	require.NoError(t, err, string(out))
	for _, path := range []string{cpu, mem} {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		r, err := gzip.NewReader(bytes.NewReader(data))
		require.NoError(t, err)
		profile, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NotEmpty(t, profile)
		require.NoError(t, r.Close())
	}
}

func TestCLIProfileInitializationFailureStopsAction(t *testing.T) {
	for _, tc := range [][]string{{"--pprof", "bad-address"}, {"--cpu-profile", "missing/cpu.prof"}, {"--mem-profile", "missing/heap.prof"}} {
		t.Run(tc[0], func(t *testing.T) {
			path := isolatedConfig(t)
			out, err := cliSubprocess(t, append(tc, "config", "init")...).CombinedOutput()
			require.Error(t, err)
			require.Contains(t, string(out), tc[0])
			require.NoFileExists(t, path)
		})
	}
}

func TestCLIFailuresEmitOneParseableDiagnostic(t *testing.T) {
	isolatedConfig(t)
	require.NoError(t, os.MkdirAll("repo", 0700))
	for _, tc := range [][]string{{"manage", "missing"}, {"manage", "--bad-flag", "missing"}, {"manage"}, {"--dr-run", "manage", "abc"}} {
		cmd := cliSubprocess(t, append([]string{"--log-json", "--verbose", "--dir", filepath.Join(os.Getenv("HOME"), "repo")}, tc...)...)
		var diag bytes.Buffer
		cmd.Stderr = &diag
		err := cmd.Run()
		require.Error(t, err)
		count := 0
		for _, line := range strings.Split(strings.TrimSpace(diag.String()), "\n") {
			var record struct {
				Level string
				Msg   string
			}
			require.NoError(t, json.Unmarshal([]byte(line), &record), diag.String())
			if record.Level == "ERROR" {
				count++
				require.NotEmpty(t, record.Msg)
				if tc[0] == "--dr-run" {
					require.Contains(t, record.Msg, "--dr-run")
					require.Contains(t, record.Msg, "--dry-run")
				}
			}
		}
		require.Equal(t, 1, count, diag.String())
	}
}

func TestCLIUsageSuggestions(t *testing.T) {
	isolatedConfig(t)
	for _, tc := range []struct {
		args           []string
		token, example string
	}{
		{[]string{"--dr-run", "manage", "abc"}, "--dr-run", "--dry-run"},
		{[]string{"manag"}, "manag", "manage"},
		{[]string{"completion", "wrong"}, "wrong", "completion bash"},
		{[]string{"config", "ge"}, "ge", "config get"},
		{[]string{"help", "manag"}, "manag", "manage"},
		{[]string{"manage"}, "requires", "manage dot-vim"},
	} {
		t.Run(strings.Join(tc.args, "_"), func(t *testing.T) {
			out, err := cliSubprocess(t, tc.args...).CombinedOutput()
			require.Error(t, err)
			require.Contains(t, string(out), tc.token)
			require.Contains(t, string(out), tc.example)
			require.NotContains(t, string(out), "Global Flags")
			require.Equal(t, 1, strings.Count(string(out), "Error:"))
		})
	}
}

func TestVerboseDiagnosticsIncludeResolution(t *testing.T) {
	user := isolatedConfig(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(user), 0700))
	require.NoError(t, os.WriteFile(user, []byte("directories: {package: repo}\n"), 0600))
	require.NoError(t, os.Mkdir("repo", 0700))
	cmd := cliSubprocess(t, "-v", "--log-json", "list")
	var diag bytes.Buffer
	cmd.Stderr = &diag
	require.NoError(t, cmd.Run())
	require.Contains(t, diag.String(), user)
	require.Contains(t, diag.String(), filepath.Join(os.Getenv("HOME"), "repo"))
	require.Contains(t, diag.String(), "target")
	for _, line := range strings.Split(strings.TrimSpace(diag.String()), "\n") {
		require.True(t, json.Valid([]byte(line)))
	}
}

func TestJSONDiagnosticsForConflictAndConfigWarnings(t *testing.T) {
	isolatedConfig(t)
	require.NoError(t, os.MkdirAll("repo/vim", 0700))
	require.NoError(t, os.MkdirAll("vim", 0700))
	require.NoError(t, os.WriteFile("repo/vim/vimrc", []byte("source"), 0600))
	require.NoError(t, os.WriteFile("vim/vimrc", []byte("local"), 0600))
	for _, args := range [][]string{{"manage", "vim"}, {"config", "set", "symlinks.folding", "false"}} {
		t.Run(args[0], func(t *testing.T) {
			cmd := cliSubprocess(t, append([]string{"--log-json", "-v", "--dir", "repo"}, args...)...)
			var diag bytes.Buffer
			cmd.Stderr = &diag
			err := cmd.Run()
			if args[0] == "manage" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			var failures int
			for _, line := range strings.Split(strings.TrimSpace(diag.String()), "\n") {
				var record struct{ Level string }
				require.NoError(t, json.Unmarshal([]byte(line), &record), diag.String())
				if record.Level == "ERROR" {
					failures++
				}
			}
			if args[0] == "manage" {
				require.Equal(t, 1, failures, diag.String())
			}
		})
	}
}
