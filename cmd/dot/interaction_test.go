package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type interactionHome struct {
	target string
	source string
}

func newInteractionHome(t *testing.T) interactionHome {
	t.Helper()
	base := t.TempDir()
	h := interactionHome{target: filepath.Join(base, "target"), source: filepath.Join(base, "source")}
	for _, dir := range []string{h.target, h.source} {
		require.NoError(t, os.MkdirAll(dir, 0755))
	}
	t.Setenv("HOME", h.target)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(h.target, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(h.target, ".local", "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(h.target, ".cache"))
	return h
}

func (h interactionHome) run(t *testing.T, in string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root := NewRootCommand("test", "abc", "")
	root.SetIn(strings.NewReader(in))
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"--dir", h.source, "--target", h.target}, args...))
	_, err := executeCommand(t.Context(), root)
	return out.String(), err
}

func TestCommandAdoptionPreview(t *testing.T) {
	h := newInteractionHome(t)
	path := filepath.Join(h.target, ".vimrc")
	require.NoError(t, os.WriteFile(path, []byte("config"), 0644))
	out, err := h.run(t, "", "--dry-run", "adopt", ".vimrc")
	require.NoError(t, err)
	require.Contains(t, out, "[DRY RUN]")
	dest := filepath.Join(h.source, "dot-vimrc", "dot-vimrc")
	require.Contains(t, out, "move file "+path+" -> "+dest)
	require.Contains(t, out, "create link "+path+" -> "+dest)
	require.Contains(t, out, "1 file into 1 package\n")
	require.NoFileExists(t, dest)
}

func TestAdoptionReservedNames(t *testing.T) {
	h := newInteractionHome(t)
	for path, pkg := range map[string]string{".config": "config-files", "dot-config": "config-files", "dot": "dot-files", ".dot": "dot-files"} {
		require.NoError(t, os.MkdirAll(filepath.Join(h.target, path), 0755))
		require.NoError(t, os.WriteFile(filepath.Join(h.target, path, "data"), []byte("test"), 0644))
		out, err := h.run(t, "", "--dry-run", "adopt", path)
		require.NoError(t, err)
		require.Contains(t, out, "Package: "+pkg+"\n")
		require.Contains(t, out, filepath.Join(h.source, pkg))
	}
	out, err := h.run(t, "", "adopt", "--help")
	require.NoError(t, err)
	require.Contains(t, out, "reserved")
	require.Contains(t, out, "config-files")
}

func TestAdoptionUndo(t *testing.T) {
	h := newInteractionHome(t)
	path := filepath.Join(h.target, ".vimrc")
	require.NoError(t, os.WriteFile(path, []byte("config"), 0644))
	out, err := h.run(t, "", "adopt", ".vimrc")
	require.NoError(t, err)
	require.Contains(t, out, "dot unmanage dot-vimrc --dir "+h.source+" --target "+h.target)
	out, err = h.run(t, "", "adopt", "--help")
	require.NoError(t, err)
	require.Contains(t, out, "dot-vimrc")
	require.Contains(t, out, "suggests")
}

func TestAdoptionOptionValidation(t *testing.T) {
	h := newInteractionHome(t)
	for _, limit := range []string{"-1", "-2MB", "NaN", "3junk", "1e309"} {
		_, err := h.run(t, "", "adopt", "--max-size="+limit)
		require.ErrorContains(t, err, "--max-size")
	}
	_, err := h.run(t, "", "--batch", "adopt")
	require.ErrorContains(t, err, "--batch")
}

func TestDoctorIgnorePreview(t *testing.T) {
	h := newInteractionHome(t)
	require.NoError(t, os.Symlink("local", filepath.Join(h.target, ".foreign")))
	for _, args := range [][]string{{".foreign"}, {"--pattern", "Code/*"}} {
		out, err := h.run(t, "", append([]string{"--dry-run", "doctor", "ignore"}, args...)...)
		require.NoError(t, err)
		require.Contains(t, out, "Would ignore")
		out, err = h.run(t, "", "doctor", "ignores")
		require.NoError(t, err)
		require.Contains(t, out, "No ignored")
		_, err = h.run(t, "", append([]string{"doctor", "ignore"}, args...)...)
		require.NoError(t, err)
		out, err = h.run(t, "", append([]string{"--dry-run", "doctor", "unignore"}, args...)...)
		require.NoError(t, err)
		require.Contains(t, out, "Would unignore")
		out, err = h.run(t, "", "doctor", "ignores")
		require.NoError(t, err)
		require.Contains(t, out, args[len(args)-1])
		_, err = h.run(t, "", append([]string{"doctor", "unignore"}, args...)...)
		require.NoError(t, err)
	}
}

func TestDoctorValidatedIgnores(t *testing.T) {
	h := newInteractionHome(t)
	path := filepath.Join(h.target, ".foreign")
	require.NoError(t, os.Symlink("local", path))
	_, err := h.run(t, "", "doctor", "ignore", "--pattern", "[")
	require.ErrorContains(t, err, "Code/*")
	for _, invalid := range []string{"../foreign", filepath.Join(h.source, "foreign")} {
		_, err = h.run(t, "", "doctor", "ignore", invalid)
		require.ErrorContains(t, err, "target")
	}
	_, err = h.run(t, "", "doctor", "ignore", path, "--reason", "local")
	require.NoError(t, err)
	out, err := h.run(t, "", "doctor", "ignores")
	require.NoError(t, err)
	require.Contains(t, out, ".foreign -> local")
	require.NotContains(t, out, h.target)
	_, err = h.run(t, "", "doctor", "unignore", path)
	require.NoError(t, err)
}

func (h interactionHome) foreignLink(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(h.target, ".cargo", "bin", "tool")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, []byte("tool"), 0644))
	require.NoError(t, os.Symlink(path, filepath.Join(h.target, name)))
	return path
}

func TestTriageSave(t *testing.T) {
	for _, tc := range []struct {
		answer string
		commit bool
	}{
		{"n\n", false}, {"", false}, {"y\n", true}, {" \n", true},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			h := newInteractionHome(t)
			foreign := h.foreignLink(t, ".tool")
			h.foreignLink(t, ".ztool")
			out, err := h.run(t, "l\na\napps\ni\n"+tc.answer, "doctor", "--scan-mode", "deep", "--triage")
			require.NoError(t, err)
			link, err := os.Readlink(filepath.Join(h.target, ".tool"))
			require.NoError(t, err)
			list, err := h.run(t, "", "list")
			require.NoError(t, err)
			diag, err := h.run(t, "", "doctor", "--scan-mode", "deep")
			require.NoError(t, err)
			if tc.commit {
				require.NotEqual(t, foreign, link)
				require.Contains(t, list, "apps")
				require.Contains(t, diag, "Healthy")
				require.NotContains(t, diag, ".tool")
				require.Contains(t, out, "saved")
			} else {
				require.Equal(t, foreign, link)
				require.NoDirExists(t, filepath.Join(h.source, "apps"))
				require.NotContains(t, list, "apps")
				require.Contains(t, diag, ".tool")
				require.Contains(t, diag, ".ztool")
				require.Contains(t, out, "cancelled")
				require.NotContains(t, out, "links ignored")
			}
		})
	}
}

func TestTriageLostInput(t *testing.T) {
	for _, input := range []string{"l\ni\n", "invalid\nq\n", "l\ns\n", "l\n   \n", "q\n"} {
		h := newInteractionHome(t)
		h.foreignLink(t, ".tool")
		out, err := h.run(t, input, "doctor", "--scan-mode", "deep", "--triage")
		require.NoError(t, err)
		require.Contains(t, out, "1 outstanding")
		require.NotContains(t, out, "No orphaned")
		if strings.Contains(input, "invalid") {
			require.Contains(t, out, "Invalid choice")
		}
		ignored, err := h.run(t, "", "doctor", "ignores")
		require.NoError(t, err)
		require.Contains(t, ignored, "No ignored")
	}
}

func TestTriagePreview(t *testing.T) {
	h := newInteractionHome(t)
	h.foreignLink(t, ".tool")
	manifest := filepath.Join(os.Getenv("XDG_DATA_HOME"), "dot", "manifest", ".dot-manifest.json")
	out, err := h.run(t, "", "-n", "--batch", "doctor", "--triage", "--auto-ignore", "--scan-mode=deep")
	require.NoError(t, err)
	require.Contains(t, out, "target:*/.cargo/bin/*")
	require.NotContains(t, out, "Save these changes")
	require.NoFileExists(t, manifest)
	for _, choice := range []string{"i\n", "a\napps\n"} {
		out, err := h.run(t, "l\n"+choice, "-n", "doctor", "--scan-mode", "deep", "--triage")
		require.NoError(t, err)
		require.Contains(t, out, "[DRY RUN]")
		require.Contains(t, out, ".tool")
		require.NotContains(t, out, "Save these changes?")
		require.NotContains(t, out, "saved")
		require.NoDirExists(t, filepath.Join(h.source, "apps"))
	}
	ignored, err := h.run(t, "", "doctor", "ignores")
	require.NoError(t, err)
	require.Contains(t, ignored, "No ignored")
	require.NoFileExists(t, manifest)
	_, err = h.run(t, "", "doctor", "ignore", "--pattern", "Code/*")
	require.NoError(t, err)
	before, err := os.ReadFile(manifest)
	require.NoError(t, err)
	out, err = h.run(t, "l\np\n[\n*.tool\n", "-n", "doctor", "--triage", "--scan-mode=deep")
	require.NoError(t, err)
	require.Contains(t, out, "Code/*")
	require.Contains(t, out, "Ignore pattern *.tool")
	after, err := os.ReadFile(manifest)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestTriageCoveredLinks(t *testing.T) {
	for _, action := range []string{"P", "c"} {
		h := newInteractionHome(t)
		h.foreignLink(t, ".tool")
		h.foreignLink(t, ".ztool")
		out, err := h.run(t, "l\n"+action+"\ny\n", "doctor", "--scan-mode=deep", "--triage")
		require.NoError(t, err)
		require.Contains(t, out, "Changes saved")
		require.Contains(t, out, "2 ignored")
		require.Contains(t, out, "0 outstanding")
	}
}

func TestTriageGuards(t *testing.T) {
	h := newInteractionHome(t)
	for _, flag := range []string{"--batch", "--mode=bad", "--format=json", "--format=yaml", "--scan-mode=off", "--max-depth=-1"} {
		out, err := h.run(t, "", "doctor", "--triage", flag)
		require.Error(t, err, flag)
		require.NotContains(t, out, "Choice [")
	}
	_, err := h.run(t, "", "doctor", "--auto-ignore")
	require.ErrorContains(t, err, "--triage")
	h.foreignLink(t, ".tool")
	for _, answer := range []string{"q\n", "l\ns\n", "l\ni\nn\n", "l\ni\ny\n"} {
		holder := &DoctorResultHolder{}
		root := NewRootCommand("test", "abc", "")
		root.SetIn(strings.NewReader(answer))
		root.SetOut(&bytes.Buffer{})
		root.SetArgs([]string{"--dir", h.source, "--target", h.target, "doctor", "--triage", "--scan-mode", "deep"})
		_, err := executeCommand(WithDoctorResultHolder(t.Context(), holder), root)
		require.NoError(t, err)
		require.True(t, holder.Executed)
		if strings.HasSuffix(answer, "y\n") {
			require.Equal(t, 0, DoctorExitCode(holder.Status))
		} else {
			require.Equal(t, 1, DoctorExitCode(holder.Status))
		}
	}
}

func (h interactionHome) install(t *testing.T, name string, files ...string) {
	t.Helper()
	root := filepath.Join(h.source, name)
	require.NoError(t, os.MkdirAll(root, 0755))
	for _, file := range files {
		require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(file), 0644))
	}
	_, err := h.run(t, "", "manage", name)
	require.NoError(t, err)
}

func TestWrongSibling(t *testing.T) {
	h := newInteractionHome(t)
	h.install(t, "p", "a", "b")
	link := filepath.Join(h.target, "p", "a")
	require.NoError(t, os.Remove(link))
	want := filepath.Join(h.source, "p", "a")
	got := filepath.Join(h.source, "p", "b")
	relative, err := filepath.Rel(filepath.Dir(link), got)
	require.NoError(t, err)
	require.NoError(t, os.Symlink(relative, link))
	for _, cmd := range [][]string{{"list"}, {"doctor", "--mode=deep"}, {"status"}, {"doctor", "--format=json"}, {"list", "--format=json"}, {"status", "--format=json"}} {
		out, err := h.run(t, "", cmd...)
		require.NoError(t, err)
		require.Contains(t, out, want)
		require.Contains(t, out, got)
	}
}

func TestStatusLinkFailures(t *testing.T) {
	h := newInteractionHome(t)
	h.install(t, "dev box", "a", "b", "c")
	for _, name := range []string{"a", "b"} {
		require.NoError(t, os.Remove(filepath.Join(h.target, "dev box", name)))
	}
	require.NoError(t, os.WriteFile(filepath.Join(h.target, "dev box", "b"), []byte("file"), 0644))
	out, err := h.run(t, "", "status")
	require.NoError(t, err)
	require.Contains(t, out, "a  [broken_link] Link does not exist")
	require.Contains(t, out, "b  [wrong_target] Expected symlink")
	out, err = h.run(t, "", "doctor")
	require.NoError(t, err)
	require.Contains(t, out, "dot remanage 'dev box' --dir "+h.source+" --target "+h.target)
}

func TestDoctorRepairNestedPackage(t *testing.T) {
	h := newInteractionHome(t)
	const pkg = "team/dev box"
	h.install(t, pkg, "a")
	link := filepath.Join(h.target, pkg, "a")
	require.NoError(t, os.Remove(link))
	out, err := h.run(t, "", "doctor")
	require.NoError(t, err)
	require.Contains(t, out, "dot remanage 'team/dev box' --dir "+h.source+" --target "+h.target)
	_, err = h.run(t, "", "remanage", pkg)
	require.NoError(t, err)
	got, err := filepath.EvalSymlinks(link)
	require.NoError(t, err)
	want, err := filepath.EvalSymlinks(filepath.Join(h.source, pkg, "a"))
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestUntrackedPackageLink(t *testing.T) {
	h := newInteractionHome(t)
	for _, base := range []string{h.source, h.target} {
		require.NoError(t, os.MkdirAll(filepath.Join(base, "dev box"), 0755))
	}
	src := filepath.Join(h.source, "dev box", "a")
	require.NoError(t, os.WriteFile(src, []byte("config"), 0644))
	require.NoError(t, os.Symlink(src, filepath.Join(h.target, "dev box", "a")))
	out, err := h.run(t, "", "doctor", "--scan-mode=deep")
	require.NoError(t, err)
	require.Contains(t, out, "dot manage 'dev box' --dir "+h.source+" --target "+h.target)
	require.NotContains(t, out, "dot adopt")
	_, err = h.run(t, "", "manage", "dev box")
	require.NoError(t, err)
	out, err = h.run(t, "", "doctor", "--scan-mode=deep")
	require.NoError(t, err)
	require.Contains(t, out, "Healthy")
}

func TestStatusDuplicateFilters(t *testing.T) {
	h := newInteractionHome(t)
	h.install(t, "beta", "a")
	h.install(t, "alpha", "b")
	for _, format := range []string{"text", "json", "yaml"} {
		out, err := h.run(t, "", "status", "--format", format, "beta", "alpha", "beta", "unknown", "unknown")
		require.ErrorContains(t, err, "not found")
		require.Equal(t, 1, strings.Count(out+err.Error(), "unknown"))
		require.Less(t, strings.Index(out, "beta"), strings.Index(out, "alpha"))
		if format != "text" {
			var status struct {
				Packages []struct{ Name string }
				NotFound []string `json:"not_found" yaml:"not_found"`
			}
			if format == "json" {
				require.NoError(t, json.Unmarshal([]byte(out), &status))
			} else {
				require.NoError(t, yaml.Unmarshal([]byte(out), &status))
			}
			require.Len(t, status.Packages, 2)
			require.Equal(t, "beta", status.Packages[0].Name)
			require.Equal(t, []string{"unknown"}, status.NotFound)
		} else {
			require.Equal(t, 1, strings.Count(out, "beta\n"))
		}
	}
}

func TestQueryPreferences(t *testing.T) {
	h := newInteractionHome(t)
	h.install(t, "a", "test")
	h.install(t, "z", "one", "two")
	require.NoError(t, os.Remove(filepath.Join(h.target, "a", "test")))
	h.foreignLink(t, ".tool")
	config := filepath.Join(h.target, ".config", "dot", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(config), 0755))
	require.NoError(t, os.WriteFile(config, []byte("output:\n  format: json\ndoctor:\n  check_broken_links: false\n  check_orphaned: false\npackages:\n  sort_by: links\n"), 0644))
	for _, cmd := range []string{"list", "status", "doctor"} {
		out, err := h.run(t, "", cmd)
		require.NoError(t, err)
		require.True(t, json.Valid([]byte(out)), out)
		if cmd == "doctor" {
			require.Contains(t, out, `"overall_health": "healthy"`)
			require.NotContains(t, out, "does not exist")
			require.NotContains(t, out, ".tool")
		}
		if cmd == "list" {
			require.Less(t, strings.Index(out, `"name": "z"`), strings.Index(out, `"name": "a"`))
		}
		out, err = h.run(t, "", cmd, "--format", "text")
		require.NoError(t, err)
		require.False(t, json.Valid([]byte(out)))
	}
	out, err := h.run(t, "", "doctor", "--scan-mode", "deep")
	require.NoError(t, err)
	require.Contains(t, out, ".tool")
}

func TestQueryOptionErrors(t *testing.T) {
	h := newInteractionHome(t)
	for _, cmd := range [][]string{{"list", "bad"}, {"doctor", "bad"}, {"list", "--sort=foo"}, {"status", "--color=foo"}, {"doctor", "--color=foo"}, {"list", "--color=foo"}, {"doctor", "--max-depth=-1"}} {
		_, err := h.run(t, "", cmd...)
		require.Error(t, err, cmd)
		if strings.Contains(cmd[1], "=") {
			require.Contains(t, err.Error(), strings.Split(cmd[1], "=")[0])
		}
	}
}

func TestListColorPreference(t *testing.T) {
	h := newInteractionHome(t)
	h.install(t, "p", "test")
	t.Setenv("NO_COLOR", "")
	for _, args := range [][]string{{"--color=always"}, {"--color=never"}, {"--color=always", "--no-color"}, {"--color=always", "--format=json"}} {
		out, err := h.run(t, "", append([]string{"list"}, args...)...)
		require.NoError(t, err)
		require.Equal(t, len(args) == 1 && args[0] == "--color=always", strings.Contains(out, "\x1b["))
	}
	t.Setenv("NO_COLOR", "1")
	out, err := h.run(t, "", "list", "--color=always")
	require.NoError(t, err)
	require.NotContains(t, out, "\x1b[")
}

func TestEmptyQuery(t *testing.T) {
	h := newInteractionHome(t)
	for _, cmd := range []string{"list", "status", "doctor"} {
		out, err := h.run(t, "", cmd)
		require.NoError(t, err)
		require.Contains(t, out, h.source)
		require.Contains(t, out, "dot adopt --dry-run")
		out, err = h.run(t, "", cmd, "--format=json")
		require.NoError(t, err)
		require.True(t, json.Valid([]byte(out)))
		require.NotContains(t, out, "dot adopt")
	}
}

func TestQuietQuery(t *testing.T) {
	h := newInteractionHome(t)
	h.install(t, "p", "a")
	for _, cmd := range []string{"list", "status", "doctor"} {
		out, err := h.run(t, "", "--quiet", cmd)
		require.NoError(t, err)
		require.Empty(t, out)
		out, err = h.run(t, "", "--batch", cmd)
		require.NoError(t, err)
		require.NotEmpty(t, out)
	}
}

func TestDoctorScope(t *testing.T) {
	h := newInteractionHome(t)
	h.install(t, "p", "a")
	for _, scope := range []string{"off", "scoped", "deep"} {
		out, err := h.run(t, "", "doctor", "--detailed", "--mode=fast", "--scan-mode", scope, "--max-depth=1")
		require.NoError(t, err)
		require.Contains(t, out, "Checks: fast")
		require.Contains(t, out, "Orphan scan: "+scope)
		if scope == "deep" {
			require.Contains(t, out, "depth 1")
		} else {
			require.Contains(t, out, "--max-depth applies only to deep")
		}
	}
	out, err := h.run(t, "", "doctor", "--scan-mode=off")
	require.NoError(t, err)
	require.Contains(t, out, "Orphan scan: off")
}

func TestDoctorScopeCoverage(t *testing.T) {
	h := newInteractionHome(t)
	h.foreignLink(t, ".tool")
	empty, err := h.run(t, "", "doctor", "--detailed")
	require.NoError(t, err)
	require.Contains(t, empty, "no tracked links")
	require.Contains(t, empty, "--scan-mode deep")
	require.NotContains(t, empty, ".tool")
	h.install(t, "p", "a")
	for _, path := range []string{"top-link", "p/nearby", "other/unrelated", "p/nested/unrelated", ".local/share/skipped", "go/pkg/skipped", ".config/Code/skipped", "go/src/visible"} {
		full := filepath.Join(h.target, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0755))
		require.NoError(t, os.Symlink(filepath.Join(h.source, "p", "a"), full))
	}
	t.Run("scoped", func(t *testing.T) {
		out, err := h.run(t, "", "doctor", "--scan-mode=scoped", "--detailed")
		require.NoError(t, err)
		require.Contains(t, out, "top-link")
		require.Contains(t, out, "p/nearby")
		require.NotContains(t, out, "unrelated")
		require.NotContains(t, out, "go/src/visible")
		require.Contains(t, out, "target root")
		require.Contains(t, out, "depth 3")
	})
	t.Run("deep", func(t *testing.T) {
		out, err := h.run(t, "", "doctor", "--scan-mode=deep", "--detailed")
		require.NoError(t, err)
		require.Contains(t, out, "other/unrelated")
		require.Contains(t, out, "p/nested/unrelated")
		require.Contains(t, out, "go/src/visible")
		require.NotContains(t, out, "/skipped")
	})
}
