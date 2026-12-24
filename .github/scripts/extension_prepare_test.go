package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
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

type extensionPrepareRun struct {
	version, manifest, changelog, state, kit, inject, source string
}

type extensionPrepareResult struct {
	dir, sha, calls, notes string
	output                 []byte
	err                    error
}

// runExtensionPrepare runs the real extension_prepare.sh for version 1.2.3 in a scratch checkout.
func runExtensionPrepare(t *testing.T, run extensionPrepareRun) extensionPrepareResult {
	t.Helper()
	script, err := filepath.Abs("extension_prepare.sh")
	if err != nil {
		t.Fatal(err)
	}
	result := extensionPrepareResult{dir: t.TempDir()}
	result.sha = initReleaseTestRepository(t, result.dir, nil)
	source := result.sha
	if run.source != "" {
		source = run.source
	}
	for name, content := range map[string]string{"version.txt": run.version, "extension.yaml": run.manifest, "CHANGELOG.md": run.changelog} {
		writeReleaseFile(t, filepath.Join(result.dir, name), []byte(content))
	}
	scratch := t.TempDir()
	bashEnv, log := filepath.Join(scratch, "bash-env"), filepath.Join(scratch, "azd.log")
	writeReleaseFile(t, bashEnv, []byte(fakeExtensionKit+run.inject))
	result.notes = filepath.Join(scratch, "notes.md")
	cmd := exec.CommandContext(t.Context(), "bash", filepath.ToSlash(script), "1.2.3", source, filepath.ToSlash(result.notes))
	cmd.Dir = result.dir
	cmd.Env = append(os.Environ(), "BASH_ENV="+filepath.ToSlash(bashEnv), "AZD_LOG="+filepath.ToSlash(log),
		"STATE="+run.state, "KIT_REPORTED="+run.kit)
	result.output, result.err = cmd.CombinedOutput()
	calls, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	result.calls = string(calls)
	return result
}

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

func validExtensionPrepare(kit string) extensionPrepareRun {
	return extensionPrepareRun{version: "1.2.3\n", manifest: "version: 1.2.3\n", changelog: "## [1.2.3]\n\n- notes\n", kit: kit}
}

func TestExtensionPrepare(t *testing.T) {
	kit := extensionKitVersion(t)
	for _, tc := range []struct {
		name, state, kit, version, changelog, source string
		calls                                        int
	}{
		{name: "valid", calls: 6},
		{name: "unverified-kit", kit: "9" + kit, calls: 3},
		{name: "kit-output-error", state: "kit-output-error", calls: 3},
		{name: "install-error", state: "install-error", calls: 2},
		{name: "build-error", state: "build-error", calls: 5},
		{name: "no-packages", state: "no-packages", calls: 6},
		{name: "oversized-notes", changelog: "## [1.2.3]\n\n" + strings.Repeat("x", maxReleaseNotesBytes) + "\n"},
		{name: "missing-notes", changelog: "## [1.2.2]\n\n- older\n"},
		{name: "unreleased-version", version: "1.2.4\n"},
		{name: "wrong-source", source: strings.Repeat("0", 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := validExtensionPrepare(kit)
			run.state, run.source = tc.state, tc.source
			for field, value := range map[*string]string{&run.kit: tc.kit, &run.version: tc.version, &run.changelog: tc.changelog} {
				if value != "" {
					*field = value
				}
			}
			result := runExtensionPrepare(t, run)
			want := []string{"config set alpha.extensions on", "extension install microsoft.azd.extensions --source azd --version " + kit,
				"x version", "x build --all --skip-install", fmt.Sprintf("build admission=1 source=%s", result.sha), "x pack -o ./artifacts"}
			if calls := strings.Join(want[:tc.calls], "\n"); strings.TrimSuffix(result.calls, "\n") != calls {
				t.Fatalf("azd calls:\n%s\nwant:\n%s\noutput:\n%s", result.calls, calls, result.output)
			}
			if (result.err == nil) != (tc.name == "valid") {
				t.Fatalf("extension prep %s: %v\n%s", tc.name, result.err, result.output)
			}
			if tc.name == "valid" {
				if notes, err := os.ReadFile(result.notes); err != nil || string(notes) != "- notes\n" {
					t.Fatalf("bounded notes = %q, %v", notes, err)
				}
			}
		})
	}
}

var extensionDryRunSteps = []string{"Check out validated source", "Require exact, clean source", "Set dashboard artifact path",
	"Download exact-source dashboard", "Set up Go", "Download dashboard checker dependency", "Install exact-source dashboard",
	"Require built dashboard output", "Require clean packaged source", "Install Azure Developer CLI", "Prepare extension packages"}

var extensionPublication = regexp.MustCompile(`azd x (release|publish)|gh release|git/refs|git (tag|push)`)

// validateExtensionDryRun admits the Release Qualification job that runs the
// release-extension preparation, unpublished, in both candidate and tag stages.
func validateExtensionDryRun(source []byte) error {
	var workflow struct{ Jobs map[string]yaml.Node }
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	node, ok := workflow.Jobs["extension-dry-run"]
	if !ok {
		return fmt.Errorf("Release Qualification must run the extension dry run")
	}
	var job releaseJob
	if err := node.Decode(&job); err != nil {
		return err
	}
	if job.If != "" || job.ContinueOnError || !reflect.DeepEqual(job.Needs, []string{"source", "validation"}) ||
		!reflect.DeepEqual(job.Permissions, map[string]string{"contents": "read"}) {
		return fmt.Errorf("extension dry run must run read-only after source validation in every stage")
	}
	if !reflect.DeepEqual(job.Env, map[string]string{
		"SOURCE_SHA": "${{ needs.source.outputs.source_sha }}", "VERSION": "${{ needs.source.outputs.version }}",
		"RELEASE_DASHBOARD_MANIFEST_SHA256": "${{ needs.validation.outputs.dashboard_manifest_sha256 }}",
		"RELEASE_DASHBOARD_RUN_ATTEMPT":     "${{ needs.validation.outputs.dashboard_run_attempt }}",
		"RELEASE_LOGIC":                     ".github/scripts",
	}) {
		return fmt.Errorf("extension dry run must bind the exact source, version and dashboard handoff: %v", job.Env)
	}
	if err := orderedReleaseSteps(job, extensionDryRunSteps); err != nil {
		return err
	}
	steps := releaseSteps(job)
	if steps["Check out validated source"].With["ref"] != "${{ needs.source.outputs.source_sha }}" ||
		!strings.Contains(steps["Require exact, clean source"].Run, `test "$(git rev-parse HEAD)" = "$SOURCE_SHA"`) ||
		steps["Download exact-source dashboard"].With["name"] != "${{ needs.validation.outputs.dashboard_artifact_name }}" {
		return fmt.Errorf("extension dry run must build the validated source and dashboard")
	}
	for _, step := range job.Steps {
		if extensionPublication.MatchString(step.Run) {
			return fmt.Errorf("extension dry run step %s must not publish", step.Name)
		}
	}
	return validateExtensionPrepare(job, steps)
}

func TestExtensionDryRunSharesPublicationPrep(t *testing.T) {
	// validateExtensionTail requires the same extensionPrepareCommand in release.yml.
	source := string(readReleaseWorkflow(t, "release-qualification.yml"))
	if err := validateExtensionDryRun([]byte(source)); err != nil {
		t.Fatalf("positive production workflow: %v", err)
	}
	head, tail, found := strings.Cut(source, "\n  extension-dry-run:\n")
	if !found {
		t.Fatal("missing extension dry-run job")
	}
	prep := "      - name: Prepare extension packages\n"
	for _, tc := range []struct{ name, old, new string }{
		{"candidate-only", "    timeout-minutes: 30\n", "    timeout-minutes: 30\n    if: needs.source.outputs.release_stage == 'candidate'\n"},
		{"tolerated-job", "    timeout-minutes: 30\n", "    timeout-minutes: 30\n    continue-on-error: true\n"},
		{"write-permission", "      contents: read\n", "      contents: write\n"},
		{"token", "    env:\n", "    env:\n      GH_TOKEN: ${{ github.token }}\n"},
		{"wrong-ref", "ref: ${{ needs.source.outputs.source_sha }}", "ref: main"},
		{"tolerated-prep", prep, prep + "        continue-on-error: true\n"},
		{"drifted-prep", `"$RUNNER_TEMP/extension-release-notes.md"`, `"$RUNNER_TEMP/notes.md"`},
		{"inline-kit", prep, "      - name: Inline build\n        run: azd x build --all --skip-install\n" + prep},
		{"publication", prep, "      - name: Publish\n        run: azd x release --repo microsoft/waza\n" + prep},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := head + "\n  extension-dry-run:\n" + strings.Replace(tail, tc.old, tc.new, 1)
			if changed == source {
				t.Fatal("mutation did not change the production workflow")
			}
			if err := validateExtensionDryRun([]byte(changed)); err == nil {
				t.Fatal("extension dry-run contract admitted the mutation")
			}
		})
	}
}
