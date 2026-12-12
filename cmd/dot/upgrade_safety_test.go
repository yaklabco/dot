package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yaklabco/dot/internal/updater"
	"github.com/yaklabco/dot/pkg/dot"
)

func recordingUpgrade(t *testing.T, manager string) string {
	t.Helper()
	isolatedConfig(t)
	t.Setenv("DOT_UPDATE_PACKAGE_MANAGER", manager)
	t.Setenv("DOT_UPDATE_CHECK_ON_STARTUP", "false")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	log := filepath.Join(bin, "calls")
	t.Setenv("DOT_RECORD_FILE", log)
	const script = "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$DOT_RECORD_FILE\"\nexit \"${DOT_EXIT_CODE:-0}\"\n"
	for _, name := range []string{"sudo", "pacman", "brew", "apt", "apt-get", "yum", "dnf", "zypper"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(script), 0700))
	}
	old := checkRelease
	checkRelease = func(*dot.ExtendedConfig, string) (*dot.GitHubRelease, bool, error) {
		return &dot.GitHubRelease{TagName: "v2.0.0", HTMLURL: "https://example.invalid/release"}, true, nil
	}
	t.Cleanup(func() { checkRelease = old })
	return log
}

func TestUpgradeDryRunNeverInvokesManager(t *testing.T) {
	for _, name := range []string{"brew", "apt", "yum", "dnf", "pacman", "zypper", "auto", "manual"} {
		t.Run(name, func(t *testing.T) {
			log := recordingUpgrade(t, name)
			out, _, err := runSettingsCLI("--dry-run", "upgrade", "--yes")
			require.NoError(t, err)
			require.NoFileExists(t, log)
			require.NotContains(t, out, "Upgrade completed")
			if name == "manual" {
				require.Contains(t, out, "https://example.invalid/release")
			} else {
				require.Contains(t, out, "Upgrade command")
			}
		})
	}
}

func TestUpgradeRejectsInvalidConfigurationAndArguments(t *testing.T) {
	log := recordingUpgrade(t, "invalid")
	_, _, err := runSettingsCLI("upgrade", "--yes")
	require.ErrorContains(t, err, "update.package_manager")
	require.NoFileExists(t, log)
	t.Setenv("DOT_UPDATE_PACKAGE_MANAGER", "brew")
	_, _, err = runSettingsCLI("upgrade", "extra", "--yes")
	require.ErrorContains(t, err, "extra")
	require.NoFileExists(t, log)
}

func TestUpgradeAvoidsAutomaticSystemUpdates(t *testing.T) {
	log := recordingUpgrade(t, "pacman")
	out, _, err := runSettingsCLI("upgrade", "--yes")
	require.NoError(t, err)
	require.NoFileExists(t, log)
	require.Contains(t, out, "full system")
	require.Contains(t, out, "https://example.invalid/release")
	require.NotContains(t, out, "--noconfirm")
}

func TestUpgradeRequiresExplicitChoiceInBatch(t *testing.T) {
	log := recordingUpgrade(t, "brew")
	_, _, err := runSettingsCLI("--batch", "upgrade")
	require.ErrorContains(t, err, "--yes")
	require.NoFileExists(t, log)
	t.Setenv("DOT_EXIT_CODE", "7")
	out, _, err := runSettingsCLI("--batch", "upgrade", "--yes")
	require.ErrorContains(t, err, "exit status 7")
	require.NotContains(t, out, "completed")
}

func TestUpgradeActionableErrors(t *testing.T) {
	isolatedConfig(t)
	_, _, err := runSettingsCLI("upgrade", "--check-only")
	require.ErrorContains(t, err, "development build")
}

func TestUpgradeErrorDetailsRequireVerbose(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		want    string
	}{
		{"connection", &url.Error{Op: "Get", URL: "https://example.invalid", Err: errors.New("offline")}, "connection"},
		{"service", errors.New("temporary service failure"), "try again"},
		{"no release", updater.ErrNoRelease, "update.include_prerelease"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recordingUpgrade(t, "brew")
			checkRelease = func(*dot.ExtendedConfig, string) (*dot.GitHubRelease, bool, error) { return nil, false, tc.failure }
			_, _, err := runSettingsCLI("upgrade", "--check-only")
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), tc.failure.Error())
			_, _, err = runSettingsCLI("upgrade", "--check-only", "--verbose")
			require.ErrorContains(t, err, tc.failure.Error())
		})
	}
}

func TestBackgroundChecksSkipNonInteractiveCommands(t *testing.T) {
	isolatedConfig(t)
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer proxy.Close()
	t.Setenv("DOT_NETWORK_HTTPS_PROXY", proxy.URL)
	t.Setenv("DOT_UPDATE_CHECK_ON_STARTUP", "true")
	for _, args := range [][]string{{"list", "--format", "json"}, {"status", "--batch", "--format", "json"}, {"completion", "bash"}, {"__complete", "manage", ""}, {"config", "get", "output.format", "--quiet"}} {
		root := NewRootCommand("v1.0.0", "none", "")
		var out, diag bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&diag)
		root.SetArgs(args)
		require.NoError(t, root.Execute())
		require.NotContains(t, out.String(), "New version")
		if args[0] == "completion" {
			require.Contains(t, out.String(), "__start_dot")
		}
		if slices.Contains(args, "json") {
			require.True(t, json.Valid(out.Bytes()), out.String())
		}
	}
	require.Zero(t, calls.Load())
}
