package scripts

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// fakeRecoveryAPI replaces gh for extension_recovery_admission.sh and the
// release_published.sh it runs. Only the exact expected calls are accepted.
const fakeRecoveryAPI = `
run() { printf '{"status":"%s","html_url":"https://github.com/microsoft/waza/actions/runs/%s"}' "$2" "$1"; }
gh() {
  case "$*" in
    "release download $TAG --repo microsoft/waza --pattern waza-*.source-sha.txt --dir "*)
      call="$*"
      printf '%s\n' "${call% --dir *} --dir" >> "$GH_LOG"
      dir="${call##* --dir }"
      printf '%s\n' "$dir" > "$DOWNLOAD_DIR_LOG"
      [ "$STATE" != download-error ] || { echo 'gh: Bad Gateway (HTTP 502)' >&2; return 1; }
      [ "$STATE" != extra ] || printf '%s\n' "$SOURCE" > "$dir/waza-freebsd-amd64.source-sha.txt"
      for binary in $BINARIES; do
        sha="$SOURCE"
        [ "$STATE:$binary" != "mismatch:waza-darwin-arm64" ] || sha="$OTHER"
        [ "$STATE:$binary" = "missing:waza-linux-arm64" ] || printf '%s\n' "$sha" > "$dir/$binary.source-sha.txt"
      done
      return
      ;;
  esac
  printf '%s\n' "$*" >> "$GH_LOG"
  case "$*" in
    "api repos/microsoft/waza/releases/tags/$TAG")
      case "$STATE" in
        unpublished) echo 'gh: Not Found (HTTP 404)' >&2; return 1 ;;
        published-error) echo 'gh: Bad Gateway (HTTP 502)' >&2; return 1 ;;
        *) cat "$RELEASE_JSON" ;;
      esac
      ;;
    "api repos/microsoft/waza/git/ref/tags/$TAG --jq .object.type + \" \" + .object.sha")
      case "$STATE" in
        ref-error) echo 'gh: Bad Gateway (HTTP 502)' >&2; return 1 ;;
        annotated) printf 'tag %s\n' "$OTHER" ;;
        tree) printf 'tree %s\n' "$SOURCE" ;;
        *) printf 'commit %s\n' "$SOURCE" ;;
      esac
      ;;
    "api repos/microsoft/waza/git/tags/$OTHER --jq .object.type + \" \" + .object.sha") printf 'commit %s\n' "$SOURCE" ;;
    "api --paginate repos/microsoft/waza/releases?per_page=100 --jq .[] | select(.draft == false and .prerelease == false) | .tag_name")
      # The extension release and a stable-looking prerelease tag sort after the CLI tag but never count.
      case "$STATE" in
        superseded) printf 'azd-ext-microsoft-azd-waza_1.2.3\nv1.2.10\nv1.2.3\n' ;;
        releases-error) echo 'gh: Bad Gateway (HTTP 502)' >&2; return 1 ;;
        *) printf 'azd-ext-microsoft-azd-waza_1.2.3\nv1.3.0-rc.1\n%s\nv1.2.2\n' "$TAG" ;;
      esac
      ;;
    "api repos/microsoft/waza/actions/workflows/release.yml/runs?head_sha=$SOURCE&event=push&per_page=100")
      case "$STATE" in
        runs-error) echo 'gh: Bad Gateway (HTTP 502)' >&2; return 1 ;;
        active) printf '{"workflow_runs":[%s,%s,%s]}\n' "$(run 1 completed)" "$(run 2 queued)" "$(run 3 in_progress)" ;;
        *) printf '{"workflow_runs":[%s]}\n' "$(run 1 completed)" ;;
      esac
      ;;
    *) return 64 ;;
  esac
}
`

func TestExtensionRecoveryAdmission(t *testing.T) {
	script, err := filepath.Abs("extension_recovery_admission.sh")
	if err != nil {
		t.Fatal(err)
	}
	release, binaries := recoveryRelease(t)
	source, other := strings.Repeat("a", 40), strings.Repeat("b", 40)
	published := "api repos/microsoft/waza/releases/tags/v1.2.3"
	lookup := `api repos/microsoft/waza/git/ref/tags/v1.2.3 --jq .object.type + " " + .object.sha`
	peel := "api repos/microsoft/waza/git/tags/" + other + ` --jq .object.type + " " + .object.sha`
	download := "release download v1.2.3 --repo microsoft/waza --pattern waza-*.source-sha.txt --dir"
	latest := "api --paginate repos/microsoft/waza/releases?per_page=100 --jq " +
		".[] | select(.draft == false and .prerelease == false) | .tag_name"
	runs := "api repos/microsoft/waza/actions/workflows/release.yml/runs?head_sha=" + source + "&event=push&per_page=100"
	for _, tc := range []struct {
		state, tag, ref string
		reason          string
		code            int
		calls           []string
	}{
		{"lightweight", "v1.2.3", "refs/heads/main", "", 0, []string{published, lookup, download, latest, runs}},
		{"annotated", "v1.2.3", "refs/heads/main", "", 0, []string{published, lookup, peel, download, latest, runs}},
		{"branch", "v1.2.3", "refs/heads/release", "dispatch from refs/heads/main", 1, nil},
		{"prerelease", "v1.2.3-rc.1", "refs/heads/main", "release_published.sh exited 2", 2, nil},
		{"unpublished", "v1.2.3", "refs/heads/main", "the CLI release is not published", 1, []string{published}},
		{"published-error", "v1.2.3", "refs/heads/main", "release_published.sh exited 2", 2, []string{published}},
		{"ref-error", "v1.2.3", "refs/heads/main", "cannot read the tag", 2, []string{published, lookup}},
		{"tree", "v1.2.3", "refs/heads/main", "the tag resolves to 'tree " + source + "'", 1, []string{published, lookup}},
		{"download-error", "v1.2.3", "refs/heads/main", "cannot download the CLI source-sha assets", 2, []string{published, lookup, download}},
		{"mismatch", "v1.2.3", "refs/heads/main", "waza-darwin-arm64 was built from '" + other + "'", 1, []string{published, lookup, download}},
		{"missing", "v1.2.3", "refs/heads/main", "waza-linux-arm64.source-sha.txt is missing", 1, []string{published, lookup, download}},
		{"extra", "v1.2.3", "refs/heads/main", "waza-freebsd-amd64.source-sha.txt is not the source-sha asset of a listed CLI binary", 1,
			[]string{published, lookup, download}},
		{"superseded", "v1.2.3", "refs/heads/main", "the newest published CLI release is 'v1.2.10'; only it can be recovered", 1,
			[]string{published, lookup, download, latest}},
		{"releases-error", "v1.2.3", "refs/heads/main", "cannot list releases", 2, []string{published, lookup, download, latest}},
		{"active", "v1.2.3", "refs/heads/main", "release.yml is still running for v1.2.3 (https://github.com/microsoft/waza/actions/runs/2 " +
			"https://github.com/microsoft/waza/actions/runs/3); wait for it to finish", 1, []string{published, lookup, download, latest, runs}},
		{"runs-error", "v1.2.3", "refs/heads/main", "cannot list release.yml runs for " + source, 2, []string{published, lookup, download, latest, runs}},
	} {
		t.Run(tc.state, func(t *testing.T) {
			stdout, stderr, calls, status := runRecoveryAdmission(t, script, release, []string{tc.tag}, "GITHUB_REF="+tc.ref,
				"STATE="+tc.state, "TAG="+tc.tag, "SOURCE="+source, "OTHER="+other, "BINARIES="+strings.Join(binaries, " "))
			want := "version=1.2.3\ntag=v1.2.3\nsource_sha=" + source + "\n"
			if tc.code != 0 {
				want = ""
			}
			// A refusal and a failure to decide are distinct outcomes.
			reason := map[int]string{1: "refused: ", 2: "cannot be admitted: "}[tc.code] + tc.reason
			if status != tc.code || stdout != want || !strings.Contains(stderr, reason) {
				t.Fatalf("admission exit %d with stdout %q, want exit %d with %q and %q\n%s",
					status, stdout, tc.code, want, reason, stderr)
			}
			if !reflect.DeepEqual(calls, tc.calls) {
				t.Fatalf("gh calls = %q, want %q", calls, tc.calls)
			}
		})
	}
	t.Run("usage", func(t *testing.T) {
		if _, _, _, status := runRecoveryAdmission(t, script, release, nil); status != 2 {
			t.Fatalf("admission without a tag exited %d, want 2 for bad usage", status)
		}
	})
}

// recoveryRelease returns a published release listing every required asset and
// the CLI binaries whose source-sha assets admission checks.
func recoveryRelease(t *testing.T) ([]byte, []string) {
	t.Helper()
	listed, err := os.ReadFile(filepath.Join("..", "release-published-assets.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var assets []map[string]string
	var binaries []string
	for _, line := range strings.Split(strings.ReplaceAll(string(listed), "\r", ""), "\n") {
		name := strings.TrimSpace(line)
		if name == "" || strings.HasPrefix(name, "#") {
			continue
		}
		assets = append(assets, map[string]string{"name": name, "state": "uploaded"})
		if strings.HasPrefix(name, "waza-") {
			binaries = append(binaries, name)
		}
	}
	if len(binaries) != 6 {
		t.Fatalf("release-published-assets.txt lists %d CLI binaries, want 6", len(binaries))
	}
	release, err := json.Marshal(map[string]any{"tag_name": "v1.2.3", "draft": false, "prerelease": false, "assets": assets})
	if err != nil {
		t.Fatal(err)
	}
	return release, binaries
}

// runRecoveryAdmission runs the script against fakeRecoveryAPI and returns its
// output, the gh calls and its exit status. It fails the test if the script
// leaves a download directory behind in its private TMPDIR.
func runRecoveryAdmission(t *testing.T, script string, release []byte, args []string, env ...string) (string, string, []string, int) {
	t.Helper()
	scratch := t.TempDir()
	tmp, log, dirLog := filepath.Join(scratch, "tmp"), filepath.Join(scratch, "gh.log"), filepath.Join(scratch, "dir.log")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	writeReleaseFile(t, filepath.Join(scratch, "bash-env"), []byte(fakeRecoveryAPI))
	writeReleaseFile(t, filepath.Join(scratch, "release.json"), release)
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{filepath.ToSlash(script)}, args...)...)
	cmd.Env = append(append(os.Environ(), "BASH_ENV="+filepath.ToSlash(filepath.Join(scratch, "bash-env")),
		"GH_LOG="+filepath.ToSlash(log), "DOWNLOAD_DIR_LOG="+filepath.ToSlash(dirLog), "TMPDIR="+filepath.ToSlash(tmp),
		"RELEASE_JSON="+filepath.ToSlash(filepath.Join(scratch, "release.json")), "GITHUB_REPOSITORY=microsoft/waza"), env...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	status := 0
	if err := cmd.Run(); err != nil {
		exit := (*exec.ExitError)(nil)
		if !errors.As(err, &exit) {
			t.Fatal(err)
		}
		status = exit.ExitCode()
	}
	// Git Bash may rewrite C:/ paths as /c/, so match the unique scratch segments.
	private := "/" + filepath.Base(filepath.Dir(scratch)) + "/" + filepath.Base(scratch) + "/tmp/"
	if dir, err := os.ReadFile(dirLog); err == nil && !strings.Contains(string(dir), private) {
		t.Fatalf("download directory %s is outside the script's TMPDIR %s", dir, tmp)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Fatalf("admission left %d temporary entries: %v", len(left), err)
	}
	return stdout.String(), stderr.String(), recoveryCalls(t, log), status
}

func recoveryCalls(t *testing.T, log string) []string {
	t.Helper()
	calls, err := os.ReadFile(log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(calls), "\n"), "\n")
}

// fakeAdmission stands in for extension_recovery_admission.sh when the real
// "Determine Version" step runs in dispatch mode.
const fakeAdmission = `test "$#" -eq 1 && test "$1" = v1.2.3 || exit 9
[ "$STATE" = admitted ] || exit 1
printf 'version=1.2.3\ntag=%s\nsource_sha=%s\n' "$1" "$SOURCE"
`

func TestReleaseRecoveryDispatchRunsAdmission(t *testing.T) {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	// Admission lists release.yml runs (actions: read), tag admission reads the
	// release tracker (issues: read), and setup-version writes nothing.
	want := map[string]string{"contents": "read", "actions": "read", "issues": "read"}
	if setup := workflow.Jobs["setup-version"]; !reflect.DeepEqual(setup.Permissions, want) {
		t.Fatalf("setup-version permissions = %v, want %v", setup.Permissions, want)
	}
	run := releaseSteps(workflow.Jobs["setup-version"])["Determine Version"].Run
	source := strings.Repeat("a", 40)
	for state, want := range map[string]string{"admitted": "version=1.2.3\ntag=v1.2.3\nsource_sha=" + source + "\n", "refused": ""} {
		t.Run(state, func(t *testing.T) {
			dir := t.TempDir()
			scripts := filepath.Join(dir, ".github", "scripts")
			if err := os.MkdirAll(scripts, 0o700); err != nil {
				t.Fatal(err)
			}
			writeReleaseFile(t, filepath.Join(scripts, "extension_recovery_admission.sh"), []byte(fakeAdmission))
			output := filepath.Join(dir, "github-output")
			// A dispatch runs on main, so falling through to tag-push detection would fail.
			cmd := exec.CommandContext(t.Context(), "bash", "-c", run)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GITHUB_EVENT_NAME=workflow_dispatch", "GITHUB_REF_NAME=main",
				"RECOVER_EXTENSION_TAG=v1.2.3", "STATE="+state, "SOURCE="+source, "GITHUB_OUTPUT="+filepath.ToSlash(output))
			stdout, err := cmd.CombinedOutput()
			recorded, readErr := os.ReadFile(output)
			if (err == nil) != (want != "") || readErr != nil || string(recorded) != want {
				t.Fatalf("dispatch %s: %v, outputs %q, want %q: %v\n%s", state, err, recorded, want, readErr, stdout)
			}
		})
	}
}
