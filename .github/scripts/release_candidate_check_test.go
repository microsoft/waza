package scripts

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// candidateRepo is a real main history for release_candidate_check.sh, with
// each commit recorded by name.
type candidateRepo struct {
	dir     string
	commits map[string]string
}

func newCandidateRepo(t *testing.T) *candidateRepo {
	t.Helper()
	repo := &candidateRepo{dir: t.TempDir(), commits: map[string]string{}}
	publicationGit(t, repo.dir, "init", "-q", "--initial-branch=main")
	publicationGit(t, repo.dir, "config", "user.name", "release fixture")
	publicationGit(t, repo.dir, "config", "user.email", "release@example.invalid")
	publicationGit(t, repo.dir, "config", "core.autocrlf", "false")
	repo.commit(t, "initial", "version.txt", "0.42.0")
	return repo
}

func (r *candidateRepo) commit(t *testing.T, name, file, content string) {
	t.Helper()
	writeReleaseFile(t, filepath.Join(r.dir, file), []byte(content+"\n"))
	publicationGit(t, r.dir, "add", file)
	publicationGit(t, r.dir, "commit", "-qm", name)
	r.commits[name] = publicationGit(t, r.dir, "rev-parse", "HEAD")
}

// mergeSide lands a side-branch commit on main through a merge commit, so the
// side commit is reachable from main but not on its first-parent history.
func (r *candidateRepo) mergeSide(t *testing.T, name, file, content string) {
	t.Helper()
	publicationGit(t, r.dir, "checkout", "-q", "-b", "side-"+name)
	r.commit(t, name, file, content)
	publicationGit(t, r.dir, "checkout", "-q", "main")
	publicationGit(t, r.dir, "merge", "-q", "--no-ff", "-m", "merge "+name, "side-"+name)
	r.commits["merge "+name] = publicationGit(t, r.dir, "rev-parse", "HEAD")
}

func TestReleaseCandidateCheck(t *testing.T) {
	script, err := filepath.Abs("release_candidate_check.sh")
	if err != nil {
		t.Fatal(err)
	}
	refused := func(reason string) string { return "refused: " + reason + "\n" }
	for _, test := range []struct {
		name string
		// build extends main after the 0.42.0 initial commit and returns the
		// candidate and the reason fragment expected on stderr.
		build    func(t *testing.T, r *candidateRepo) (candidate, stderr string)
		mainRef  string
		wantCode int
		wantOut  string
	}{
		{name: "main head", wantOut: "rule=main-head\n", build: func(t *testing.T, r *candidateRepo) (string, string) {
			r.commit(t, "metadata", "version.txt", "0.43.0")
			return r.commits["metadata"], ""
		}},
		{name: "metadata commit behind unrelated commits and a merge", wantOut: "rule=metadata-commit\n", build: func(t *testing.T, r *candidateRepo) (string, string) {
			r.commit(t, "metadata", "version.txt", "0.43.0")
			r.commit(t, "fix", "notes.txt", "fix")
			r.mergeSide(t, "feature", "feature.txt", "feature")
			return r.commits["metadata"], ""
		}},
		{name: "older than the last version change", wantCode: 1, build: func(t *testing.T, r *candidateRepo) (string, string) {
			r.commit(t, "metadata", "version.txt", "0.43.0")
			r.commit(t, "bump", "version.txt", "0.43.1")
			r.commit(t, "restore", "version.txt", "0.43.0")
			return r.commits["metadata"], refused("it is not the newest first-parent commit that changed version.txt (" + r.commits["restore"] + ")")
		}},
		{name: "not on first-parent history", wantCode: 1, build: func(t *testing.T, r *candidateRepo) (string, string) {
			r.mergeSide(t, "metadata", "version.txt", "0.43.0")
			return r.commits["metadata"], refused("it is not on the first-parent history of main (" + r.commits["merge metadata"] + ")")
		}},
		{name: "main carries newer release metadata", wantCode: 1, build: func(t *testing.T, r *candidateRepo) (string, string) {
			r.commit(t, "metadata", "version.txt", "0.43.0")
			r.commit(t, "next", "version.txt", "0.43.1")
			return r.commits["metadata"], refused("its version.txt differs from main's, so newer release metadata has landed")
		}},
		{name: "abbreviated candidate", wantCode: 1, build: func(t *testing.T, r *candidateRepo) (string, string) {
			return r.commits["initial"][:12], refused("the candidate must be a full lowercase 40-character commit SHA")
		}},
		{name: "unknown commit", wantCode: 1, build: func(t *testing.T, r *candidateRepo) (string, string) {
			return strings.Repeat("e", 40), refused("it is not on the first-parent history of main (" + r.commits["initial"] + ")")
		}},
		{name: "unresolvable main", mainRef: "refs/heads/missing", wantCode: 2, build: func(t *testing.T, r *candidateRepo) (string, string) {
			return r.commits["initial"], ": refs/heads/missing does not resolve to a commit\n"
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := newCandidateRepo(t)
			candidate, reason := test.build(t, repo)
			mainRef := test.mainRef
			if mainRef == "" {
				mainRef = "main"
			}
			code, stdout, stderr := runCandidateCheck(t, repo.dir, filepath.ToSlash(script), candidate, mainRef)
			if code != test.wantCode || stdout != test.wantOut {
				t.Fatalf("exit %d, stdout %q; want %d, %q\nstderr: %s", code, stdout, test.wantCode, test.wantOut, stderr)
			}
			if reason == "" && stderr != "" || reason != "" && (!strings.HasSuffix(stderr, reason) || strings.Count(stderr, "\n") != 1) {
				t.Fatalf("stderr = %q; want one line ending %q", stderr, reason)
			}
		})
	}
	t.Run("usage", func(t *testing.T) {
		code, stdout, stderr := runCandidateCheck(t, t.TempDir(), filepath.ToSlash(script), strings.Repeat("a", 40))
		if code != 2 || stdout != "" || stderr != "Usage: release_candidate_check.sh CANDIDATE_SHA MAIN_REF\n" {
			t.Fatalf("usage: exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	})
}

func runCandidateCheck(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), "bash", args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1"), &stdout, &stderr
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()
}

// TestReleaseQualificationAdmitsMovedMainCandidate runs the production candidate
// step: a release-metadata commit dispatched from its pinned branch qualifies
// after unrelated work lands on main, but not after newer release metadata.
func TestReleaseQualificationAdmitsMovedMainCandidate(t *testing.T) {
	var workflow runnerReferenceWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release-qualification.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	step := findStep(workflow.Jobs["source"].Steps, "Resolve candidate identity")
	const guard = `rule="$(bash .github/scripts/release_candidate_check.sh "$CANDIDATE_SHA" refs/remotes/origin/main)"`
	if step == nil || strings.Count(step.Run, guard) != 1 {
		t.Fatal("candidate identity must run the shared candidate rule exactly once")
	}
	for _, test := range []struct {
		name, next, run string
		admitted        bool
	}{
		{name: "unrelated merge after metadata", run: step.Run, admitted: true},
		{name: "newer metadata on main", next: "0.43.1", run: step.Run},
		// Control: without the rule, the same stale candidate is admitted.
		{name: "removed candidate rule", next: "0.43.1", run: strings.Replace(step.Run, guard, "rule=removed", 1), admitted: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			metadata, log, recorded, runErr := runMovedMainCandidate(t, test.run, test.next)
			if !test.admitted {
				if runErr == nil || len(recorded) != 0 || !strings.Contains(string(log), "refused: its version.txt differs from refs/remotes/origin/main's") {
					t.Fatalf("stale candidate: %v, identity %q\n%s", runErr, recorded, log)
				}
				return
			}
			want := "source_sha=" + metadata + "\nversion=0.43.0\nrelease_stage=candidate\n"
			if runErr != nil || string(recorded) != want {
				t.Fatalf("candidate: %v, identity %q; want %q\n%s", runErr, recorded, want, log)
			}
			if test.next == "" && !strings.Contains(string(log), "Candidate "+metadata+" admitted by rule=metadata-commit\n") {
				t.Fatalf("candidate must be admitted as the metadata commit:\n%s", log)
			}
		})
	}
}

// runMovedMainCandidate runs the candidate step for a 0.43.0 metadata commit,
// dispatched from release-candidate/v0.43.0 after an unrelated merge and, when
// next is set, after newer release metadata. A tag shadows origin/main.
func runMovedMainCandidate(t *testing.T, run, next string) (metadata string, log, recorded []byte, runErr error) {
	t.Helper()
	repo := newCandidateRepo(t)
	repo.commit(t, "metadata", "version.txt", "0.43.0")
	repo.mergeSide(t, "feature", "feature.txt", "feature")
	if next != "" {
		repo.commit(t, "next", "version.txt", next)
	}
	metadata = repo.commits["metadata"]
	publicationGit(t, repo.dir, "remote", "add", "origin", repo.dir)
	publicationGit(t, repo.dir, "tag", "origin/main", metadata)
	publicationGit(t, repo.dir, "checkout", "-q", "--detach", metadata)
	scripts := filepath.Join(repo.dir, ".github", "scripts")
	if err := os.MkdirAll(scripts, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"release_candidate_check.sh", "release_version_check.sh"} {
		writeReleaseFile(t, filepath.Join(scripts, name), readReleaseScript(t, name))
	}
	output := filepath.Join(t.TempDir(), "github-output")
	cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", run)
	cmd.Dir = repo.dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GITHUB_OUTPUT="+filepath.ToSlash(output),
		"EVENT_NAME=workflow_dispatch", "EVENT_REF=refs/heads/release-candidate/v0.43.0",
		"EVENT_SHA="+metadata, "CANDIDATE_SHA="+metadata)
	log, runErr = cmd.CombinedOutput()
	recorded, err := os.ReadFile(output)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return metadata, log, recorded, runErr
}

// readReleaseScript returns a release script from this directory, byte for byte.
func readReleaseScript(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
