package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeTagAPI replaces gh for extension_tag.sh through BASH_ENV. Only the exact
// create-ref, ref-lookup and release-lookup calls are accepted.
const fakeTagAPI = `
gh() {
  printf '%s\n' "$*" >> "$GH_LOG"
  case "$*" in
    "api --method POST repos/microsoft/waza/git/refs -f ref=refs/tags/$TAG -f sha=$SOURCE --jq .object.sha")
      case "$STATE" in
        absent) printf '%s\n' "$SOURCE" ;;
        created-mismatch) printf '%s\n' "$OTHER" ;;
        created-output-error) printf '%s\n' "$SOURCE"; return 1 ;;
        create-denied) echo 'gh: Resource not accessible by integration (HTTP 403)' >&2; return 1 ;;
        *) echo 'gh: Reference already exists (HTTP 422)' >&2; return 1 ;;
      esac
      ;;
    "api repos/microsoft/waza/git/ref/tags/$TAG --jq .object.type + \" \" + .object.sha")
      case "$STATE" in
        create-denied) echo 'gh: Not Found (HTTP 404)' >&2; return 1 ;;
        ref-error) echo 'gh: Bad Gateway (HTTP 502)' >&2; return 1 ;;
        other|created-mismatch) printf 'commit %s\n' "$OTHER" ;;
        annotated) printf 'tag %s\n' "$SOURCE" ;;
        *) printf 'commit %s\n' "$SOURCE" ;;
      esac
      ;;
    "api repos/microsoft/waza/releases/tags/$TAG")
      case "$STATE" in
        released) printf '{"tag_name":"%s"}\n' "$TAG" ;;
        release-error) echo 'gh: Bad Gateway (HTTP 502)' >&2; return 1 ;;
        *) echo 'gh: Not Found (HTTP 404)' >&2; return 1 ;;
      esac
      ;;
    *) return 64 ;;
  esac
}
`

func TestExtensionTag(t *testing.T) {
	script, err := filepath.Abs("extension_tag.sh")
	if err != nil {
		t.Fatal(err)
	}
	source, other := strings.Repeat("a", 40), strings.Repeat("b", 40)
	tag := "azd-ext-microsoft-azd-waza_1.2.3"
	create := "api --method POST repos/microsoft/waza/git/refs -f ref=refs/tags/" + tag + " -f sha=" + source + " --jq .object.sha"
	lookup := "api repos/microsoft/waza/git/ref/tags/" + tag + ` --jq .object.type + " " + .object.sha`
	release := "api repos/microsoft/waza/releases/tags/" + tag
	for _, tc := range []struct {
		state, output string
		calls         []string
	}{
		{"absent", "extension_tag=created", []string{create}},
		{"existing", "extension_tag=reused", []string{create, lookup, release}},
		{"created-output-error", "extension_tag=reused", []string{create, lookup, release}},
		{"released", "", []string{create, lookup, release}},
		{"release-error", "", []string{create, lookup, release}},
		{"other", "", []string{create, lookup}},
		{"created-mismatch", "", []string{create, lookup}},
		{"annotated", "", []string{create, lookup}},
		{"create-denied", "", []string{create, lookup}},
		{"ref-error", "", []string{create, lookup}},
	} {
		t.Run(tc.state, func(t *testing.T) {
			scratch := t.TempDir()
			bashEnv, log := filepath.Join(scratch, "bash-env"), filepath.Join(scratch, "gh.log")
			writeReleaseFile(t, bashEnv, []byte(fakeTagAPI))
			cmd := exec.CommandContext(t.Context(), "bash", filepath.ToSlash(script), "1.2.3", source)
			cmd.Env = append(os.Environ(), "BASH_ENV="+filepath.ToSlash(bashEnv), "GH_LOG="+filepath.ToSlash(log),
				"GITHUB_REPOSITORY=microsoft/waza", "STATE="+tc.state, "SOURCE="+source, "OTHER="+other, "TAG="+tag)
			var stdout strings.Builder
			cmd.Stdout = &stdout
			err := cmd.Run()
			calls, readErr := os.ReadFile(log)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if got := strings.TrimSuffix(string(calls), "\n"); got != strings.Join(tc.calls, "\n") {
				t.Fatalf("gh calls:\n%s\nwant:\n%s", got, strings.Join(tc.calls, "\n"))
			}
			if (err == nil) != (tc.output != "") || strings.TrimSuffix(stdout.String(), "\n") != tc.output {
				t.Fatalf("extension tag %s: %v, stdout %q, want %q", tc.state, err, stdout.String(), tc.output)
			}
		})
	}
}
