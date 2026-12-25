package scripts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// fakeRunsAPI replaces gh for release_tag_admission.sh. It accepts only the
// exact candidate-runs query and serves $RUNS, or fails when $RUNS is absent.
const fakeRunsAPI = `
gh() {
  printf '%s\n' "$*" >> "$GH_LOG"
  [ "$*" = "api repos/microsoft/waza/actions/workflows/release-qualification.yml/runs?head_sha=$GITHUB_SHA&event=workflow_dispatch&status=success&per_page=100" ] || return 64
  if [ ! -f "$RUNS" ]; then echo 'gh: Bad Gateway (HTTP 502)' >&2; return 1; fi
  cat "$RUNS"
}
`

const qualificationPath = ".github/workflows/release-qualification.yml"

func qualificationRun(id, number, attempt int, sha, event, conclusion, path string) map[string]any {
	return map[string]any{"id": id, "run_number": number, "run_attempt": attempt, "head_sha": sha, "event": event,
		"conclusion": conclusion, "path": path, "html_url": fmt.Sprintf("https://github.com/microsoft/waza/actions/runs/%d", id)}
}

// tagAdmissionStep pins setup-version: read-only permissions, a full-history
// checkout, then tag admission on pushes only, before version detection.
func tagAdmissionStep(t *testing.T) string {
	t.Helper()
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	setup := workflow.Jobs["setup-version"]
	names := make([]string, 0, len(setup.Steps))
	for _, step := range setup.Steps {
		names = append(names, step.Name)
	}
	admission := releaseSteps(setup)["Require candidate qualification"]
	if !reflect.DeepEqual(setup.Permissions, map[string]string{"contents": "read", "actions": "read"}) ||
		strings.Join(names, "|") != "Check out version admission|Require candidate qualification|Determine Version" ||
		setup.Steps[0].With["fetch-depth"] != "0" || !reflect.DeepEqual(admission, releaseStep{
		Name: "Require candidate qualification", If: "github.event_name == 'push'", Shell: "bash",
		Env: map[string]string{"GH_TOKEN": "${{ secrets.GITHUB_TOKEN }}"},
		Run: `bash .github/scripts/release_tag_admission.sh "$GITHUB_REF_NAME" "$GITHUB_SHA"`,
	}) {
		t.Fatalf("setup-version must admit a pushed tag before version detection: %#v %v", setup.Permissions, names)
	}
	return admission.Run
}

// tagAdmissionRepo returns a main history with the 0.43.0 metadata commit and
// a merged side commit, then, unless head is empty, a commit setting
// version.txt to head; the admission scripts are installed.
func tagAdmissionRepo(t *testing.T, head string) *candidateRepo {
	t.Helper()
	repo := newCandidateRepo(t)
	repo.commit(t, "metadata", "version.txt", "0.43.0")
	repo.mergeSide(t, "side", "side.txt", "side")
	if head != "" {
		repo.commit(t, "head", "version.txt", head)
	}
	publicationGit(t, repo.dir, "remote", "add", "origin", repo.dir)
	scripts := filepath.Join(repo.dir, ".github", "scripts")
	if err := os.MkdirAll(scripts, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"release_tag_admission.sh", "release_candidate_check.sh"} {
		writeReleaseFile(t, filepath.Join(scripts, name), readReleaseScript(t, name))
	}
	return repo
}

func runsQuery(sha string) string {
	return "api repos/microsoft/waza/actions/workflows/release-qualification.yml/runs?head_sha=" + sha +
		"&event=workflow_dispatch&status=success&per_page=100"
}

func TestReleaseTagAdmission(t *testing.T) {
	run := tagAdmissionStep(t)
	repo := tagAdmissionRepo(t, "0.44.0-beta.1")
	sha, side := repo.commits["head"], repo.commits["side"]
	other := strings.Repeat("b", 40)
	ok := func(id, number, attempt int) map[string]any {
		return qualificationRun(id, number, attempt, sha, "workflow_dispatch", "success", qualificationPath)
	}
	noise := []map[string]any{
		qualificationRun(903, 9, 1, sha, "workflow_dispatch", "failure", qualificationPath),
		qualificationRun(1004, 10, 1, sha, "push", "success", qualificationPath),
		qualificationRun(1105, 11, 1, other, "workflow_dispatch", "success", qualificationPath),
		qualificationRun(1206, 12, 1, sha, "workflow_dispatch", "success", ".github/workflows/release.yml"),
	}
	incomplete, unnumbered := ok(808, 8, 1), ok(909, 9, 1)
	delete(incomplete, "html_url")
	delete(unnumbered, "run_number")
	query := runsQuery(sha)
	const tag = "v0.44.0-beta.1"
	unqualified := "::error::Tag " + tag + " refused: no successful candidate Release Qualification run exists for " + sha
	for _, test := range []struct {
		name, tag, source, runs, stdout, stderr string
		code                                    int
		queried                                 bool
	}{
		{name: "newest successful dispatch", tag: tag, source: sha, queried: true,
			runs:   runsJSON(t, append([]map[string]any{ok(501, 5, 1), ok(702, 7, 2)}, noise...)...),
			stdout: "Tag " + tag + " admitted by Release Qualification run 702 attempt 2: https://github.com/microsoft/waza/actions/runs/702\n"},
		{name: "only a failed run", tag: tag, source: sha, queried: true, code: 1, runs: runsJSON(t, noise[0]), stderr: unqualified},
		{name: "no run", tag: tag, source: sha, queried: true, code: 1, runs: runsJSON(t), stderr: unqualified},
		{name: "other event, commit or workflow", tag: tag, source: sha, queried: true, code: 1, runs: runsJSON(t, noise[1:]...), stderr: unqualified},
		{name: "API error", tag: tag, source: sha, queried: true, code: 2,
			stderr: "::error::Cannot admit tag " + tag + ": cannot list Release Qualification runs for " + sha},
		{name: "unreadable response", tag: tag, source: sha, queried: true, code: 2, runs: `{"message":"Not Found"}`,
			stderr: "::error::Cannot admit tag " + tag + ": cannot read Release Qualification runs for " + sha},
		{name: "incomplete newest run", tag: tag, source: sha, queried: true, code: 2, runs: runsJSON(t, ok(501, 5, 1), incomplete),
			stderr: "::error::Cannot admit tag " + tag + ": cannot read Release Qualification runs for " + sha},
		{name: "unnumbered newest run", tag: tag, source: sha, queried: true, code: 2, runs: runsJSON(t, ok(501, 5, 1), unnumbered),
			stderr: "::error::Cannot admit tag " + tag + ": cannot read Release Qualification runs for " + sha},
		{name: "not on main first-parent history", tag: tag, source: side, code: 1,
			stderr: "::error::Tag " + tag + " refused: " + side + " is not a release candidate on main: it is not on the first-parent history of refs/remotes/origin/main (" + sha + ")"},
		{name: "version mismatch", tag: "v0.44.0", source: sha, code: 1,
			stderr: "::error::Tag v0.44.0 refused: version.txt at " + sha + " is not 0.44.0"},
		{name: "abbreviated source", tag: tag, source: sha[:12], code: 2,
			stderr: "::error::Cannot admit tag " + tag + ": the source must be a full lowercase 40-character commit SHA"},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, stdout, stderr, calls := runTagAdmission(t, repo.dir, run, test.tag, test.source, test.runs)
			wantCalls := ""
			if test.queried {
				wantCalls = query + "\n"
			}
			if code != test.code || stdout != test.stdout || calls != wantCalls || annotations(stderr) != test.stderr {
				t.Fatalf("exit %d, stdout %q, gh %q\nstderr: %s", code, stdout, calls, stderr)
			}
			if test.stderr == unqualified && !strings.Contains(stderr, "\n  gh workflow run release-qualification.yml --repo microsoft/waza --ref main -f candidate_sha="+sha+"\n") {
				t.Fatalf("refusal must print the dispatch command:\n%s", stderr)
			}
		})
	}
	t.Run("usage", func(t *testing.T) {
		code, stdout, stderr, _ := runTagAdmission(t, repo.dir, `bash .github/scripts/release_tag_admission.sh "$GITHUB_REF_NAME"`, tag, sha, "")
		if code != 2 || stdout != "" || stderr != "Usage: release_tag_admission.sh vX.Y.Z SOURCE_SHA (with GITHUB_REPOSITORY set)\n" {
			t.Fatalf("usage: exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	})
}

// A qualified commit stops being taggable once newer release metadata lands on
// main, even though its qualification run still exists.
func TestReleaseTagAdmissionRequiresCurrentCandidate(t *testing.T) {
	run := tagAdmissionStep(t)
	repo := tagAdmissionRepo(t, "0.44.0")
	sha := repo.commits["metadata"]
	// Neither a stale origin/main naming the qualified commit, with no fetch
	// refspec configured to refresh it, nor a tag shadowing that name admits it.
	publicationGit(t, repo.dir, "config", "--unset-all", "remote.origin.fetch")
	publicationGit(t, repo.dir, "update-ref", "refs/remotes/origin/main", sha)
	publicationGit(t, repo.dir, "tag", "origin/main", sha)
	qualified := runsJSON(t, qualificationRun(702, 7, 1, sha, "workflow_dispatch", "success", qualificationPath))
	code, stdout, stderr, calls := runTagAdmission(t, repo.dir, run, "v0.43.0", sha, qualified)
	if want := "::error::Tag v0.43.0 refused: " + sha + " is not a release candidate on main: " +
		"its version.txt differs from refs/remotes/origin/main's, so newer release metadata has landed"; code != 1 || stdout != "" || calls != "" || annotations(stderr) != want {
		t.Fatalf("superseded candidate: exit %d, stdout %q, gh %q\nstderr: %s", code, stdout, calls, stderr)
	}
	if err := os.Remove(filepath.Join(repo.dir, ".github", "scripts", "release_candidate_check.sh")); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr, calls = runTagAdmission(t, repo.dir, run, "v0.43.0", sha, qualified)
	if prefix := "::error::Cannot admit tag v0.43.0: cannot check " + sha + " against main: "; code != 2 || stdout != "" || calls != "" ||
		!strings.HasPrefix(annotations(stderr), prefix) || strings.Contains(annotations(stderr), "\n") {
		t.Fatalf("missing candidate check: exit %d, stdout %q, gh %q\nstderr: %s", code, stdout, calls, stderr)
	}
}

// An unrelated merge after the release metadata does not strand its tag.
func TestReleaseTagAdmissionAdmitsMetadataCommit(t *testing.T) {
	repo := tagAdmissionRepo(t, "")
	sha := repo.commits["metadata"]
	runs := runsJSON(t, qualificationRun(702, 7, 1, sha, "workflow_dispatch", "success", qualificationPath))
	code, stdout, stderr, calls := runTagAdmission(t, repo.dir, tagAdmissionStep(t), "v0.43.0", sha, runs)
	if want := "Tag v0.43.0 admitted by Release Qualification run 702 attempt 1: https://github.com/microsoft/waza/actions/runs/702\n"; code != 0 ||
		stdout != want || calls != runsQuery(sha)+"\n" || annotations(stderr) != "" {
		t.Fatalf("metadata commit: exit %d, stdout %q, gh %q\nstderr: %s", code, stdout, calls, stderr)
	}
}

// annotations returns the ::error:: lines, which must be the script's only
// annotations; gh and jq may print their own diagnostics around them.
func annotations(stderr string) string {
	var lines []string
	for _, line := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(line, "::error::") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func runsJSON(t *testing.T, runs ...map[string]any) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"total_count": len(runs), "workflow_runs": append([]map[string]any{}, runs...)})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// runTagAdmission runs the admission command in dir with the fake runs API,
// serving runs unless it is empty, and returns the exit code, output and gh calls.
func runTagAdmission(t *testing.T, dir, run, tag, source, runs string) (code int, stdout, stderr, calls string) {
	t.Helper()
	scratch := t.TempDir()
	bashEnv, log, served := filepath.Join(scratch, "bash-env"), filepath.Join(scratch, "gh.log"), filepath.Join(scratch, "runs.json")
	writeReleaseFile(t, bashEnv, []byte(fakeRunsAPI))
	if runs != "" {
		writeReleaseFile(t, served, []byte(runs))
	}
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(t.Context(), "bash", "-c", run)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &out, &errOut
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "BASH_ENV="+filepath.ToSlash(bashEnv), "GH_LOG="+filepath.ToSlash(log),
		"RUNS="+filepath.ToSlash(served), "GITHUB_REPOSITORY=microsoft/waza", "GITHUB_REF_NAME="+tag, "GITHUB_SHA="+source)
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	logged, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errOut.String(), string(logged)
}
