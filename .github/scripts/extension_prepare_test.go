package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeExtensionKit replaces azd for extension_prepare.sh through BASH_ENV and logs every call.
const fakeExtensionKit = `
azd() {
  printf '%s\n' "$*" >> "$AZD_LOG"
  case "$1 $2" in
    'config set') ;;
    'extension install') [ "$STATE" != install-error ] || return 73 ;;
    'x version')
      printf 'Version: %s\nCommit: recorded\n' "$KIT_REPORTED"
      [ "$STATE" != kit-output-error ] || return 73
      ;;
    'x build')
      printf 'build admission=%s source=%s\n' "${REQUIRE_RELEASE_ADMISSION:-}" "${GITHUB_SHA:-}" >> "$AZD_LOG"
      [ "$STATE" != build-error ] || return 73
      ;;
    'x pack')
      if [ "$STATE" != no-packages ]; then mkdir -p artifacts && printf zip > artifacts/microsoft-azd-waza-linux-amd64.zip; fi
      ;;
    *) return 64 ;;
  esac
}
`

var extensionKitPin = regexp.MustCompile(`(?m)^readonly kit_version="((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*))"$`)

func extensionKitVersion(t *testing.T) string {
	t.Helper()
	source, err := os.ReadFile("extension_prepare.sh")
	if err != nil {
		t.Fatal(err)
	}
	pins := extensionKitPin.FindAllStringSubmatch(string(source), -1)
	if len(pins) != 1 {
		t.Fatalf("extension_prepare.sh must declare exactly one exact Extensions Kit pin, found %d", len(pins))
	}
	return pins[0][1]
}

func TestExtensionPrepare(t *testing.T) {
	script, err := filepath.Abs("extension_prepare.sh")
	if err != nil {
		t.Fatal(err)
	}
	kit := extensionKitVersion(t)
	for _, tc := range []struct {
		name, state, kit, source string
		calls                    int
	}{
		{name: "valid", calls: 6},
		{name: "unverified-kit", kit: "9" + kit, calls: 3},
		{name: "kit-output-error", state: "kit-output-error", calls: 3},
		{name: "install-error", state: "install-error", calls: 2},
		{name: "build-error", state: "build-error", calls: 5},
		{name: "no-packages", state: "no-packages", calls: 6},
		{name: "wrong-source", source: strings.Repeat("0", 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, scratch := t.TempDir(), t.TempDir()
			sha := initReleaseTestRepository(t, dir, nil)
			source, reported := sha, kit
			if tc.source != "" {
				source = tc.source
			}
			if tc.kit != "" {
				reported = tc.kit
			}
			bashEnv, log := filepath.Join(scratch, "bash-env"), filepath.Join(scratch, "azd.log")
			writeReleaseFile(t, bashEnv, []byte(fakeExtensionKit))
			cmd := exec.CommandContext(t.Context(), "bash", filepath.ToSlash(script), source)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "BASH_ENV="+filepath.ToSlash(bashEnv), "AZD_LOG="+filepath.ToSlash(log),
				"STATE="+tc.state, "KIT_REPORTED="+reported)
			output, err := cmd.CombinedOutput()
			calls, readErr := os.ReadFile(log)
			if readErr != nil && !os.IsNotExist(readErr) {
				t.Fatal(readErr)
			}
			want := []string{"config set alpha.extensions on", "extension install microsoft.azd.extensions --source azd --version " + kit,
				"x version", "x build --all --skip-install", fmt.Sprintf("build admission=1 source=%s", sha), "x pack -o ./artifacts"}
			if expected := strings.Join(want[:tc.calls], "\n"); strings.TrimSuffix(string(calls), "\n") != expected {
				t.Fatalf("azd calls:\n%s\nwant:\n%s\noutput:\n%s", calls, expected, output)
			}
			if (err == nil) != (tc.name == "valid") {
				t.Fatalf("extension prep %s: %v\n%s", tc.name, err, output)
			}
		})
	}
}
