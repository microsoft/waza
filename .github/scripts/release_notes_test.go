package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Linux MAX_ARG_STRLEN: azd x release passes the notes to gh as one argument.
const (
	maxReleaseArgumentBytes = 131072
	maxReleaseNotesBytes    = 65536
	extensionReleaseNotes   = "$RUNNER_TEMP/extension-release-notes.md"
)

var wholeChangelogNotes = regexp.MustCompile(`(?i)--(?:notes|body)(?:-file)?[\s=]+["']?(?:\$\(cat\s+)?[^\s"')]*CHANGELOG`)

func validateExtensionReleaseNotes(job releaseJob) error {
	releases := 0
	for _, step := range job.Steps {
		if !strings.Contains(step.Run, "azd x release") {
			continue
		}
		releases++
		if strings.Count(step.Run, "--notes-file") != 1 ||
			!strings.Contains(step.Run, `--notes-file "`+extensionReleaseNotes+`"`) ||
			strings.Contains(step.Run, "CHANGELOG") {
			return fmt.Errorf("%s must publish only the prepared bounded notes %s", step.Name, extensionReleaseNotes)
		}
	}
	if releases != 1 {
		return fmt.Errorf("extension release must have exactly one azd x release step, found %d", releases)
	}
	return nil
}

func TestWorkflowsNeverPublishWholeChangelog(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "workflows", "*.y*ml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows inspected: %v", err)
	}
	for _, file := range files {
		if match := wholeChangelogNotes.FindString(string(readNormalizedReleaseWorkflow(t, file))); match != "" {
			t.Errorf("%s passes the whole CHANGELOG as release text: %q", file, match)
		}
	}
	for _, near := range []string{`--notes-file "./CHANGELOG.md"`, `--body-file CHANGELOG.md`, `--notes "$(cat CHANGELOG.md)"`} {
		if !wholeChangelogNotes.MatchString(near) {
			t.Errorf("rule must reject %q", near)
		}
	}
	if wholeChangelogNotes.MatchString(`--notes-file "` + extensionReleaseNotes + `"`) {
		t.Error("rule must admit the prepared notes")
	}
}

func TestExtensionReleaseNotesStepContract(t *testing.T) {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	job := workflow.Jobs["release-extension"]
	if err := validateExtensionReleaseNotes(job); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []struct{ from, to string }{
		{`--notes-file "` + extensionReleaseNotes + `"`, `--notes-file "./CHANGELOG.md"`},
		{`--notes-file "` + extensionReleaseNotes + `" \`, `\`},
	} {
		changed := job
		changed.Steps = append([]releaseStep(nil), job.Steps...)
		for i, step := range changed.Steps {
			if step.Name == "Release Extension" {
				changed.Steps[i].Run = strings.Replace(step.Run, mutation.from, mutation.to, 1)
				if changed.Steps[i].Run == step.Run {
					t.Fatalf("mutation %q was not applied", mutation.to)
				}
			}
		}
		if validateExtensionReleaseNotes(changed) == nil {
			t.Errorf("release notes contract admitted %q", mutation.to)
		}
	}
}

// runReleaseNotesStep executes the notes extraction exactly as extension_prepare.sh invokes it.
func runReleaseNotesStep(t *testing.T, version string, changelog []byte, existing bool) ([]byte, string, error) {
	t.Helper()
	run := `bash .github/scripts/release_notes.sh "$VERSION" CHANGELOG.md "` + extensionReleaseNotes + `"`
	prepare, err := os.ReadFile("extension_prepare.sh")
	if err != nil || !strings.Contains(string(prepare), `bash "$scripts/release_notes.sh" "$version" CHANGELOG.md "$notes"`) {
		t.Fatalf("extension_prepare.sh must prepare notes with release_notes.sh: %v", err)
	}
	script, err := os.ReadFile("release_notes.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".github", "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeReleaseFile(t, filepath.Join(dir, ".github", "scripts", "release_notes.sh"), script)
	writeReleaseFile(t, filepath.Join(dir, "CHANGELOG.md"), changelog)
	notes := filepath.Join(dir, "runner-temp", "extension-release-notes.md")
	if err := os.MkdirAll(filepath.Dir(notes), 0o700); err != nil {
		t.Fatal(err)
	}
	if existing {
		writeReleaseFile(t, notes, []byte("stale notes\n"))
	}
	cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-e", "-c", run)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "VERSION="+version, "RUNNER_TEMP=runner-temp")
	output, runErr := cmd.CombinedOutput()
	entries, err := os.ReadDir(filepath.Dir(notes))
	if err != nil {
		t.Fatal(err)
	}
	if runErr != nil && len(entries) != 0 {
		t.Fatalf("failed preparation left notes or scratch files: %v\n%s", entries, output)
	}
	if runErr != nil {
		return nil, string(output), runErr
	}
	got, err := os.ReadFile(notes)
	if err != nil {
		t.Fatal(err)
	}
	return got, string(output), nil
}

func TestExtensionReleaseNotesFromRepositoryChangelog(t *testing.T) {
	version, err := os.ReadFile(filepath.Join("..", "..", "version.txt"))
	if err != nil {
		t.Fatal(err)
	}
	changelog, err := os.ReadFile(filepath.Join("..", "..", "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	notes, output, err := runReleaseNotesStep(t, strings.TrimSpace(string(version)), changelog, false)
	if err != nil {
		t.Fatalf("current release has no publishable notes: %v\n%s", err, output)
	}
	if len(notes) == 0 || len(notes) > maxReleaseNotesBytes || 2*maxReleaseNotesBytes > maxReleaseArgumentBytes {
		t.Fatalf("release notes are %d bytes; must be non-empty and at most %d", len(notes), maxReleaseNotesBytes)
	}
	if strings.Contains(string(notes), "\n## [") || strings.HasPrefix(string(notes), "## [") {
		t.Fatal("release notes must contain only the released version's section")
	}
}

func TestExtensionReleaseNotesExtraction(t *testing.T) {
	const changelog = "# Changelog\n\n## [Unreleased]\n\n## [1.2.70] - 2026-01-03\n\n- wrong seventy\n\n" +
		"## [1.2.7-rc.1] - 2026-01-02\n\n- wrong prerelease\n\n## [1.2.7] - 2026-01-01\n\n### Fixed\n\n- right one\n\n" +
		"## [1.2.6]\n\n- previous\n\n## [1.2.5] - 2025-12-01\n\n## [1.0.0] - 2025-01-01\n\n- oldest\n\n" +
		"[1.0.0]:\thttps://example.invalid/v1.0.0\n"
	limit := strings.Repeat("x", maxReleaseNotesBytes-1) + "\n"
	for _, tc := range []struct {
		name, version, changelog, want string
		existing                       bool
	}{
		{name: "section", version: "1.2.7", changelog: changelog, want: "### Fixed\n\n- right one\n"},
		{name: "crlf", version: "1.2.7", changelog: strings.ReplaceAll(changelog, "\n", "\r\n"), want: "### Fixed\n\n- right one\n"},
		{name: "bare-heading", version: "1.2.6", changelog: changelog, want: "- previous\n"},
		{name: "oldest-stops-at-links", version: "1.0.0", changelog: changelog, want: "- oldest\n"},
		{name: "replaces-existing", version: "1.2.7", changelog: changelog, want: "### Fixed\n\n- right one\n", existing: true},
		{name: "seventy-is-not-seven", version: "1.2.70", changelog: changelog, want: "- wrong seventy\n"},
		{name: "missing", version: "1.2.8", changelog: changelog},
		{name: "empty", version: "1.2.5", changelog: changelog, existing: true},
		{name: "duplicate", version: "1.2.7", changelog: changelog + "## [1.2.7]\n\n- again\n"},
		{name: "oversize", version: "9.9.9", changelog: "## [9.9.9]\n\nx" + limit},
		{name: "size-limit-control", version: "9.9.9", changelog: "## [9.9.9]\n\n" + limit, want: limit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			notes, output, err := runReleaseNotesStep(t, tc.version, []byte(tc.changelog), tc.existing)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("notes admitted: %q", notes)
				}
				if !strings.Contains(output, "## ["+tc.version+"]") {
					t.Fatalf("failure must name the version section:\n%s", output)
				}
				return
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, output)
			}
			if string(notes) != tc.want {
				t.Fatalf("notes = %q, want %q", notes, tc.want)
			}
		})
	}
}
