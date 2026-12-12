//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/require"
)

func TestLargeFilePromptUsesJSONDiagnostics(t *testing.T) {
	isolatedConfig(t)
	require.NoError(t, os.MkdirAll("repo/vim", 0700))
	require.NoError(t, os.WriteFile("repo/vim/vimrc", []byte("set number"), 0600))
	master, slave, err := pty.Open()
	require.NoError(t, err)
	defer master.Close()
	defer slave.Close()

	cmd := cliSubprocess(t, "--log-json", "--dry-run", "-d", "repo", "--max-file-size", "1B", "manage", "vim")
	var diagnostics bytes.Buffer
	cmd.Stdin, cmd.Stderr = slave, &diagnostics
	_, err = master.WriteString("i\n")
	require.NoError(t, err)
	plan, err := cmd.Output()
	require.NoError(t, err, diagnostics.String())
	require.Contains(t, string(plan), "vimrc")
	require.NotContains(t, string(plan), "Choice [s]")
	var prompt strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(diagnostics.String()), "\n") {
		var record struct{ Msg string }
		require.NoError(t, json.Unmarshal([]byte(line), &record), diagnostics.String())
		prompt.WriteString(record.Msg)
	}
	require.Contains(t, prompt.String(), "vimrc")
	require.Contains(t, prompt.String(), "Choice [s]")
	require.NoDirExists(t, "vim")
}

func TestSingleInterruptWhileWaitingForLargeFile(t *testing.T) {
	isolatedConfig(t)
	require.NoError(t, os.MkdirAll("repo/vim", 0700))
	require.NoError(t, os.WriteFile("repo/vim/vimrc", []byte("set number"), 0600))
	master, slave, err := pty.Open()
	require.NoError(t, err)
	defer master.Close()
	defer slave.Close()

	cmd := cliSubprocess(t, "-d", "repo", "--max-file-size", "1B", "manage", "vim")
	cmd.Stdin = slave
	stderr, err := cmd.StderrPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	r := bufio.NewReader(stderr)
	for {
		line, err := r.ReadString(':')
		require.NoError(t, err)
		if strings.Contains(line, "Choice [s]") {
			break
		}
	}
	requireSingleInterrupt(t, cmd)
	require.NoDirExists(t, "vim")
}

func TestSingleInterruptDuringLinkReview(t *testing.T) {
	for _, stage := range []string{"triage", "adoption"} {
		t.Run(stage, func(t *testing.T) {
			h := newInteractionHome(t)
			args := []string{"--dir", h.source, "--target", h.target, "--no-color"}
			if stage == "triage" {
				h.foreignLink(t, ".tool")
				args = append(args, "doctor", "--scan-mode=deep", "--triage")
			} else {
				require.NoError(t, os.WriteFile(filepath.Join(h.target, ".vimrc"), []byte("set number"), 0600))
				args = append(args, "adopt")
			}
			cmd := cliSubprocess(t, args...)
			cmd.Env = append(cmd.Env, "TERM=tmux-256color", "NO_COLOR=1")
			term, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 20, Cols: 80})
			require.NoError(t, err)
			defer term.Close()
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			r := bufio.NewReader(term)
			waitFor := func(text string) {
				t.Helper()
				var output strings.Builder
				for !strings.Contains(output.String(), text) {
					ch, err := r.ReadByte()
					require.NoError(t, err, output.String())
					output.WriteByte(ch)
				}
			}
			if stage == "triage" {
				waitFor("Choice [c]")
				_, err = term.WriteString("l\ni\n")
				require.NoError(t, err)
				waitFor("Save these changes?")
			} else {
				waitFor("Enter review")
				_, err = term.WriteString(" \r")
				require.NoError(t, err)
				waitFor("Accept package name?")
				_, err = term.WriteString("\n")
				require.NoError(t, err)
				waitFor("Proceed with adoption?")
			}
			requireSingleInterrupt(t, cmd)
			require.NoFileExists(t, filepath.Join(os.Getenv("XDG_DATA_HOME"), "dot", "manifest", ".dot-manifest.json"))
			require.NoDirExists(t, filepath.Join(h.source, "vim"))
		})
	}
}

func requireSingleInterrupt(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit)
		require.Equal(t, 130, exit.ExitCode())
	case <-time.After(2 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatal("a single interrupt left the prompt blocked")
	}
}
