package scripts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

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
	if !reflect.DeepEqual(setup.Permissions, map[string]string{"contents": "read", "actions": "read", "issues": "read"}) ||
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
	for _, name := range []string{"release_tag_admission.sh", "release_candidate_check.sh", "release_readiness.sh"} {
		writeReleaseFile(t, filepath.Join(scripts, name), readReleaseScript(t, name))
	}
	return repo
}

func runsQuery(sha string) string {
	return "api repos/microsoft/waza/actions/workflows/release-qualification.yml/runs?head_sha=" + sha +
		"&event=workflow_dispatch&status=success&per_page=100"
}

// TestReleaseTagAdmission covers qualification on a prerelease, which needs no
// release tracker; TestReleaseTagAdmissionReadiness covers stable tags.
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
	served := func(runs string) map[string]string { return map[string]string{runsQuery(sha): runs} }
	queried := []string{runsQuery(sha)}
	const tag = "v0.44.0-beta.1"
	unqualified := "::error::Tag " + tag + " refused: no successful candidate Release Qualification run exists for " + sha
	for _, test := range []struct {
		name, tag, source, stdout, stderr string
		fixtures                          map[string]string
		code                              int
		calls                             []string
	}{
		{name: "newest successful dispatch", tag: tag, source: sha, calls: queried,
			fixtures: served(runsJSON(t, append([]map[string]any{ok(501, 5, 1), ok(702, 7, 2)}, noise...)...)),
			stdout: "Tag " + tag + " qualified by Release Qualification run 702 attempt 2: https://github.com/microsoft/waza/actions/runs/702\n" +
				"Prerelease " + tag + " needs no release tracker approval.\n"},
		{name: "only a failed run", tag: tag, source: sha, calls: queried, code: 1, fixtures: served(runsJSON(t, noise[0])), stderr: unqualified},
		{name: "no run", tag: tag, source: sha, calls: queried, code: 1, fixtures: served(runsJSON(t)), stderr: unqualified},
		{name: "other event, commit or workflow", tag: tag, source: sha, calls: queried, code: 1, fixtures: served(runsJSON(t, noise[1:]...)), stderr: unqualified},
		{name: "API error", tag: tag, source: sha, calls: queried, code: 2,
			stderr: "::error::Cannot admit tag " + tag + ": cannot list Release Qualification runs for " + sha},
		{name: "unreadable response", tag: tag, source: sha, calls: queried, code: 2, fixtures: served(`{"message":"Not Found"}`),
			stderr: "::error::Cannot admit tag " + tag + ": cannot read Release Qualification runs for " + sha},
		{name: "incomplete newest run", tag: tag, source: sha, calls: queried, code: 2, fixtures: served(runsJSON(t, ok(501, 5, 1), incomplete)),
			stderr: "::error::Cannot admit tag " + tag + ": cannot read Release Qualification runs for " + sha},
		{name: "unnumbered newest run", tag: tag, source: sha, calls: queried, code: 2, fixtures: served(runsJSON(t, ok(501, 5, 1), unnumbered)),
			stderr: "::error::Cannot admit tag " + tag + ": cannot read Release Qualification runs for " + sha},
		{name: "not on main first-parent history", tag: tag, source: side, code: 1,
			stderr: "::error::Tag " + tag + " refused: " + side + " is not a release candidate on main: it is not on the first-parent history of refs/remotes/origin/main (" + sha + ")"},
		{name: "version mismatch", tag: "v0.44.0", source: sha, code: 1,
			stderr: "::error::Tag v0.44.0 refused: version.txt at " + sha + " is not 0.44.0"},
		{name: "abbreviated source", tag: tag, source: sha[:12], code: 2,
			stderr: "::error::Cannot admit tag " + tag + ": the source must be a full lowercase 40-character commit SHA"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := runTagAdmission(t, repo.dir, run, test.tag, test.source, test.fixtures)
			if got.code != test.code || got.stdout != test.stdout || !reflect.DeepEqual(got.calls, test.calls) || annotations(got.stderr) != test.stderr {
				t.Fatalf("exit %d, stdout %q, gh %q\nstderr: %s", got.code, got.stdout, got.calls, got.stderr)
			}
			if test.stderr == unqualified && !strings.Contains(got.stderr, "\n  gh workflow run release-qualification.yml --repo microsoft/waza --ref main -f candidate_sha="+sha+"\n") {
				t.Fatalf("refusal must print the dispatch command:\n%s", got.stderr)
			}
		})
	}
	t.Run("usage", func(t *testing.T) {
		got := runTagAdmission(t, repo.dir, `bash .github/scripts/release_tag_admission.sh "$GITHUB_REF_NAME"`, tag, sha, nil)
		if got.code != 2 || got.stdout != "" || got.stderr != "Usage: release_tag_admission.sh vX.Y.Z SOURCE_SHA (with GITHUB_REPOSITORY set)\n" {
			t.Fatalf("usage: exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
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
	qualified := map[string]string{runsQuery(sha): runsJSON(t, qualificationRun(702, 7, 1, sha, "workflow_dispatch", "success", qualificationPath))}
	got := runTagAdmission(t, repo.dir, run, "v0.43.0", sha, qualified)
	if want := "::error::Tag v0.43.0 refused: " + sha + " is not a release candidate on main: " +
		"its version.txt differs from refs/remotes/origin/main's, so newer release metadata has landed"; got.code != 1 || got.stdout != "" || len(got.calls) != 0 || annotations(got.stderr) != want {
		t.Fatalf("superseded candidate: exit %d, stdout %q, gh %q\nstderr: %s", got.code, got.stdout, got.calls, got.stderr)
	}
	if err := os.Remove(filepath.Join(repo.dir, ".github", "scripts", "release_candidate_check.sh")); err != nil {
		t.Fatal(err)
	}
	got = runTagAdmission(t, repo.dir, run, "v0.43.0", sha, qualified)
	if prefix := "::error::Cannot admit tag v0.43.0: cannot check " + sha + " against main: "; got.code != 2 || got.stdout != "" || len(got.calls) != 0 ||
		!strings.HasPrefix(annotations(got.stderr), prefix) || strings.Contains(annotations(got.stderr), "\n") {
		t.Fatalf("missing candidate check: exit %d, stdout %q, gh %q\nstderr: %s", got.code, got.stdout, got.calls, got.stderr)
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

type tagAdmission struct {
	code                    int
	stdout, stderr, summary string
	calls                   []string
}

// runTagAdmission runs the admission command in dir with fakeGitHubAPI serving
// fixtures, and returns the exit code, output, job summary and gh calls.
func runTagAdmission(t *testing.T, dir, run, tag, source string, fixtures map[string]string) tagAdmission {
	t.Helper()
	scratch := t.TempDir()
	env, logged := serveGitHub(t, scratch, fixtures)
	summary := filepath.Join(scratch, "summary.md")
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(t.Context(), "bash", "-c", run)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &out, &errOut
	cmd.Env = append(append(os.Environ(), env...), "GIT_CONFIG_NOSYSTEM=1", "GITHUB_REPOSITORY=microsoft/waza",
		"GITHUB_REF_NAME="+tag, "GITHUB_SHA="+source, "GITHUB_STEP_SUMMARY="+filepath.ToSlash(summary))
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(summary)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return tagAdmission{code: cmd.ProcessState.ExitCode(), stdout: out.String(), stderr: errOut.String(), summary: string(written), calls: logged()}
}

func readinessReceipt(sha, version, tracker string) string {
	return fmt.Sprintf(`{"kind":"waza.release-readiness","schema_version":"1.0","repository":"microsoft/waza","source_sha":%q,"version":%q,"tracker":%s}`,
		sha, version, tracker)
}

// artifactsPage renders one page of a run's artifact listing.
func artifactsPage(t *testing.T, live []string, expired ...string) string {
	t.Helper()
	items := []map[string]any{}
	for _, name := range live {
		items = append(items, map[string]any{"name": name, "expired": false})
	}
	for _, name := range expired {
		items = append(items, map[string]any{"name": name, "expired": true})
	}
	data, err := json.Marshal(map[string]any{"total_count": len(items), "artifacts": items})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func trackerComment(id int, login, association, body string) map[string]any {
	return map[string]any{"id": id, "node_id": fmt.Sprintf("IC_%d", id), "user": map[string]any{"login": login, "type": "User"}, "author_association": association,
		"body": body, "html_url": fmt.Sprintf("https://github.com/microsoft/waza/issues/1500#issuecomment-%d", id)}
}

// TestReleaseTagAdmissionReadiness pins lesson L56 on a qualified stable tag:
// the tracker must be approved exactly as the newest readiness receipt of the
// admitted run, up to the admitted attempt, recorded it, or carry an admin or
// maintainer override.
func TestReleaseTagAdmissionReadiness(t *testing.T) {
	run := tagAdmissionStep(t)
	// An unrelated merge is main's head, so admission takes the metadata-commit
	// rule. Newer release metadata, even a prerelease, would supersede the commit.
	repo := tagAdmissionRepo(t, "")
	sha, other := repo.commits["metadata"], strings.Repeat("b", 40)
	const (
		artifacts     = "api --paginate repos/microsoft/waza/actions/runs/702/artifacts?per_page=100"
		comments      = "api --paginate repos/microsoft/waza/issues/1500/comments?per_page=100"
		milestoneList = "api --paginate repos/microsoft/waza/milestones?state=all&per_page=100"
		members       = "api --paginate repos/microsoft/waza/issues?milestone=5&state=open&per_page=100"
		expanded      = `{"number":1500,"scope":[1447,1448,1449],"verified":["1447@2026-12-23T15:20:49Z","1448@2026-12-23T16:00:00Z","1449@2026-12-24T09:00:00Z"],"ready":true,"ready_event_id":12}`
	)
	// inMilestone lists the open issues of milestone 5 over two pages: numbers,
	// plus the tracker, a roadmap issue and a pull request, which no scope holds.
	inMilestone := func(numbers ...int) string {
		pull := readinessIssue(1501, "Fix", "")
		pull["pull_request"] = map[string]any{"url": "https://api.github.com/repos/microsoft/waza/pulls/1501"}
		issues := []map[string]any{readinessIssue(1500, "Release v0.43.0", "", "agent:tracking"), readinessIssue(1502, "Roadmap", "", "type:roadmap"), pull}
		for _, number := range numbers {
			issues = append(issues, readinessIssue(number, "Work", ""))
		}
		return ghPages(t, issues[:2], issues[2:])
	}
	milestones := ghPages(t, []map[string]any{{"number": 4, "title": "v0.42.9"}}, []map[string]any{{"number": 5, "title": "v0.43.0"}})
	receipt := func(attempt int) string { return fmt.Sprintf("release-readiness-%s-702-%d", sha, attempt) }
	download := func(attempt int) string { return "run download 702 --repo microsoft/waza --name " + receipt(attempt) }
	role := func(login string) string {
		return "api repos/microsoft/waza/collaborators/" + login + "/permission --jq .role_name"
	}
	state := func(id int) string {
		return fmt.Sprintf(`api graphql -f id=IC_%d -f query=query($id: ID!) { node(id: $id) { ... on IssueComment { isMinimized lastEditedAt } } } --jq .data.node | "\(.isMinimized) \(.lastEditedAt != null)"`, id)
	}
	expandedMarkers := "<!-- waza-release-scope:1449,1447,1448 -->\n<!-- waza-release-verified:1447@2026-12-23T15:20:49Z,1448@2026-12-23T16:00:00Z,1449@2026-12-24T09:00:00Z -->"
	approved := readinessIssue(1500, "Release v0.43.0", trackerMarkers, "agent:tracking", "release:ready")
	reapproved := readinessIssue(1500, "Release v0.43.0", expandedMarkers, "agent:tracking", "release:ready")
	unapproved := readinessIssue(1500, "Release v0.43.0", trackerMarkers, "agent:tracking")
	runs := runsJSON(t, qualificationRun(702, 7, 10, sha, "workflow_dispatch", "success", qualificationPath))
	served := func(issue map[string]any, extra map[string]string) map[string]string {
		fixtures := map[string]string{runsQuery(sha): runs, trackerList: ghPages(t, []map[string]any{issue}),
			trackerEvents: ghPages(t, []map[string]any{labelEvent(9, "labeled", "release:ready")}), milestoneList: milestones, members: inMilestone(1447, 1448)}
		if issue["body"] == expandedMarkers {
			fixtures[trackerEvents] = ghPages(t, []map[string]any{labelEvent(9, "labeled", "release:ready"),
				labelEvent(10, "unlabeled", "release:ready"), labelEvent(12, "labeled", "release:ready")})
			fixtures[members] = inMilestone(1447, 1448, 1449)
		}
		maps.Copy(fixtures, extra)
		return fixtures
	}
	without := func(fixtures map[string]string, call string) map[string]string {
		delete(fixtures, call)
		return fixtures
	}
	// Attempt 10 qualified: 9 sorts after it as text, 13 is newer, 11 expired, 12 is another commit's.
	listing := artifactsPage(t, []string{receipt(9), receipt(13)}) + artifactsPage(t, []string{receipt(10), "release-readiness-" + other + "-702-12"}, receipt(11))
	marker := "<!-- waza-release-override:v1 sha=" + sha + " scope=1447,1448 -->"
	bot := trackerComment(315, "release-bot[bot]", "NONE", marker+"\nShip it.")
	bot["user"] = map[string]any{"login": "release-bot[bot]", "type": "Bot"}
	// The newest are an edited comment, reasons that are only HTML comments and a bot's; a marker
	// indented four spaces is code. A contributor and a writer are not admins or maintainers.
	ignored := []map[string]any{trackerComment(319, "drive-by", "NONE", marker+"\nShip it now."),
		trackerComment(318, "maint", "MEMBER", marker+"\nShip it."), trackerComment(317, "maint", "MEMBER", marker+"\n"+
			strings.Replace(marker, "1447,1448", "1447", 1)), trackerComment(316, "maint", "MEMBER", marker+"\n<!-- reason pending -->"), bot,
		trackerComment(302, "writer", "COLLABORATOR", marker+"\nPlease ship."),
		trackerComment(303, "maint", "MEMBER", strings.Replace(marker, "1447,1448", "1447", 1)+"\nShip the smaller scope."),
		trackerComment(304, "maint", "MEMBER", "    "+marker+"\nShip it."), trackerComment(305, "drive-by", "CONTRIBUTOR", marker+"\nShip it."),
		trackerComment(306, "maint", "MEMBER", "> "+marker+"\n> Ship it.\nNot yet."), trackerComment(307, "maint", "MEMBER", "```\n"+marker+"\n```\nUse this marker."),
		trackerComment(308, "maint", "MEMBER", "Ship it "+marker), trackerComment(309, "maint", "MEMBER", marker+"\n> Ship it."),
		trackerComment(310, "maint", "MEMBER", marker+"\nShip it."), trackerComment(313, "maint", "MEMBER", "````\n```\n"+marker+"\nShip it.\n````"),
		trackerComment(314, "maint", "MEMBER", "~~~\n~~~ not a close\n"+marker+"\nShip it.\n~~~")}
	// A role is read once per author, and a comment's state only for an admin or maintainer.
	withdrawn := map[string]string{role("drive-by"): "read\n", role("maint"): "maintain\n", state(318): "false true\n", state(310): "true false\n",
		role("writer"): "write\n"}
	skipped := []string{comments, role("drive-by"), role("maint"), state(318), state(310), role("writer")}
	servedOverrides := func(extra map[string]string) map[string]string {
		for call, body := range withdrawn {
			extra[call] = body
		}
		return served(unapproved, extra)
	}
	// Copied from the refusal, indented, after a line that starts with inline code, by a
	// maintainer whose private organization membership GitHub reports as a contribution.
	maintOverride := trackerComment(301, "maint", "CONTRIBUTOR",
		"```gh issue edit 1449 --milestone v0.44.0``` ran.\r\n  "+marker+"\r\n#1449 moves to v0.44.0.\r\nThe scope comment is updated.\r\n")
	// A string ID would sort as the newest comment; a spaced login would shift the fields read after it.
	unnumbered, spaced := trackerComment(311, "maint", "MEMBER", marker+"\nShip it."), trackerComment(312, "maint", "MEMBER", marker+"\nShip it.")
	unnumbered["id"], spaced["user"] = "spoofed", map[string]any{"login": "maint er", "type": "User"}
	qualified := "Tag v0.43.0 qualified by Release Qualification run 702 attempt 10: https://github.com/microsoft/waza/actions/runs/702\n"
	admitted := qualified + "Tag v0.43.0 admitted: release tracker #1500 is approved as Release Qualification run 702 recorded it\n"
	refused, broken := "::error::Tag v0.43.0 refused: ", "::error::Cannot admit tag v0.43.0: "
	base := []string{runsQuery(sha), trackerList}
	read := []string{runsQuery(sha), trackerList, trackerEvents, milestoneList, members, artifacts}
	listed := read[:5:5]
	scoped := []string{runsQuery(sha), trackerList, milestoneList, members}
	for _, test := range []struct {
		name, stdout, stderr, scope, summary string
		fixtures                             map[string]string
		code                                 int
		calls                                []string
	}{
		{name: "approved as recorded", stdout: admitted, calls: append(read, download(10)),
			fixtures: served(approved, map[string]string{artifacts: listing, download(10): readinessReceipt(sha, "0.43.0", trackerApproved)})},
		{name: "scope expansion drops the approval", code: 1, stdout: qualified, calls: append(scoped, comments), scope: "1447,1448,1449",
			stderr:   refused + "release tracker #1500 is not approved with release:ready",
			fixtures: served(readinessIssue(1500, "Release v0.43.0", expandedMarkers, "agent:tracking"), map[string]string{comments: "[]"})},
		{name: "scope expansion re-approved with a stale receipt", code: 1, stdout: qualified, calls: append(read, download(9), comments), scope: "1447,1448,1449",
			stderr: refused + "release tracker #1500 changed after " + receipt(9) + " recorded it",
			fixtures: served(reapproved, map[string]string{artifacts: artifactsPage(t, []string{receipt(9)}),
				download(9): readinessReceipt(sha, "0.43.0", trackerApproved), comments: "[]"})},
		{name: "scope expansion with a refreshed receipt", stdout: admitted, calls: append(read, download(10)),
			fixtures: served(reapproved, map[string]string{artifacts: listing, download(10): readinessReceipt(sha, "0.43.0", expanded)})},
		{name: "no readiness receipt", code: 1, stdout: qualified, calls: append(read, comments), scope: "1447,1448",
			stderr: refused + "Release Qualification run 702 has no readiness receipt for " + sha,
			fixtures: served(approved, map[string]string{artifacts: artifactsPage(t, []string{"release-readiness-" + other + "-702-12"}, receipt(11)),
				comments: "[]"})},
		{name: "receipt for another commit", code: 1, stdout: qualified, calls: append(read, download(10), comments), scope: "1447,1448",
			stderr: refused + receipt(10) + " does not record microsoft/waza 0.43.0 at " + sha,
			fixtures: served(approved, map[string]string{artifacts: listing, download(10): readinessReceipt(other, "0.43.0", trackerApproved),
				comments: "[]"})},
		{name: "receipt without a tracker", code: 1, stdout: qualified, calls: append(read, download(10), comments), scope: "1447,1448",
			stderr:   refused + "release tracker #1500 changed after " + receipt(10) + " recorded it",
			fixtures: served(approved, map[string]string{artifacts: listing, download(10): readinessReceipt(sha, "0.43.0", "null"), comments: "[]"})},
		{name: "maintainer override", calls: append(append(scoped, skipped...), state(301)),
			stdout: qualified + "Tag v0.43.0 admitted by maint's override on release tracker #1500: https://github.com/microsoft/waza/issues/1500#issuecomment-301\n",
			summary: "### Release tracker override\n\nTag `v0.43.0` at `" + sha + "` was admitted by @maint's [override](https://github.com/microsoft/waza/issues/1500#issuecomment-301) " +
				"on #1500 although release tracker #1500 is not approved with release:ready.\n\n" +
				"```gh issue edit 1449 --milestone v0.44.0``` ran.\n#1449 moves to v0.44.0.\nThe scope comment is updated.\n",
			fixtures: servedOverrides(map[string]string{comments: ghPages(t, append([]map[string]any{maintOverride}, ignored...)),
				state(301): "false false\n"})},
		{name: "overrides that do not qualify", code: 1, stdout: qualified, calls: append(scoped, skipped...),
			scope: "1447,1448", stderr: refused + "release tracker #1500 is not approved with release:ready",
			fixtures: servedOverrides(map[string]string{comments: ghPages(t, ignored)})},
		{name: "override with an unscoped milestone issue", code: 1, stdout: qualified, calls: scoped,
			stderr: refused + "open issues #1449 in milestone v0.43.0 are outside the scope of release tracker #1500; run the release planner, then approve and qualify again; see docs/RELEASE.md",
			fixtures: servedOverrides(map[string]string{members: inMilestone(1447, 1448, 1449), comments: ghPages(t, []map[string]any{maintOverride}),
				state(301): "false false\n"})},
		{name: "no tracker", code: 1, stdout: qualified, calls: base, fixtures: map[string]string{runsQuery(sha): runs, trackerList: "[]"},
			stderr: refused + "no single open Release v0.43.0 issue labeled agent:tracking records its scope and verification; see docs/RELEASE.md"},
		{name: "tracker read error", code: 2, stdout: qualified, calls: base, fixtures: map[string]string{runsQuery(sha): runs},
			stderr: "::error::Cannot read release readiness: cannot list agent:tracking issues\n" + broken + "cannot read the release tracker"},
		{name: "artifact list error", code: 2, stdout: qualified, calls: read, fixtures: served(approved, nil),
			stderr: broken + "cannot list the artifacts of Release Qualification run 702"},
		{name: "empty artifact list", code: 2, stdout: qualified, calls: read, fixtures: served(approved, map[string]string{artifacts: ""}),
			stderr: broken + "cannot read the artifacts of Release Qualification run 702"},
		{name: "receipt download error", code: 2, stdout: qualified, calls: append(read, download(10)), fixtures: served(approved, map[string]string{artifacts: listing}),
			stderr: broken + "cannot download " + receipt(10)},
		{name: "unreadable receipt", code: 2, stdout: qualified, calls: append(read, download(10)), stderr: broken + "cannot read " + receipt(10),
			fixtures: served(approved, map[string]string{artifacts: listing, download(10): readinessReceipt(sha, "0.43.0", "null")[:40]})},
		{name: "receipt with two values", code: 2, stdout: qualified, calls: append(read, download(10)), stderr: broken + "cannot read " + receipt(10),
			fixtures: served(approved, map[string]string{artifacts: listing, download(10): readinessReceipt(sha, "0.43.0", "null") + readinessReceipt(sha, "0.43.0", trackerApproved)})},
		{name: "comment list error", code: 2, stdout: qualified, calls: append(scoped, comments), fixtures: served(unapproved, nil),
			stderr: broken + "cannot list the comments of release tracker #1500"},
		{name: "empty comment list", code: 2, stdout: qualified, calls: append(scoped, comments), fixtures: served(unapproved, map[string]string{comments: ""}),
			stderr: broken + "cannot read the comments of release tracker #1500"},
		{name: "minimized lookup error", code: 2, stdout: qualified, calls: append(scoped, comments, role("maint"), state(301)),
			fixtures: served(unapproved, map[string]string{comments: ghPages(t, []map[string]any{maintOverride}), role("maint"): "maintain\n"}),
			stderr:   broken + "cannot read whether comment 301 is minimized or edited"},
		{name: "minimized state unknown", code: 2, stdout: qualified, calls: append(scoped, comments, role("maint"), state(301)),
			fixtures: served(unapproved, map[string]string{comments: ghPages(t, []map[string]any{maintOverride}), role("maint"): "maintain\n", state(301): "null false\n"}),
			stderr:   broken + "cannot read whether comment 301 is minimized or edited"},
		{name: "override comment without a numeric ID", code: 2, stdout: qualified, calls: append(scoped, comments),
			fixtures: served(unapproved, map[string]string{comments: ghPages(t, []map[string]any{maintOverride, unnumbered})}),
			stderr:   broken + "cannot read the comments of release tracker #1500"},
		{name: "override comment with a spaced login", code: 2, stdout: qualified, calls: append(scoped, comments),
			fixtures: served(unapproved, map[string]string{comments: ghPages(t, []map[string]any{maintOverride, spaced})}),
			stderr:   broken + "cannot read the comments of release tracker #1500"},
		{name: "role lookup error", code: 2, stdout: qualified, calls: append(scoped, comments, role("maint")),
			fixtures: served(unapproved, map[string]string{comments: ghPages(t, []map[string]any{maintOverride})}),
			stderr:   broken + "cannot read the repository role of maint"},
		{name: "role without a name", code: 2, stdout: qualified, calls: append(scoped, comments, role("maint")),
			fixtures: served(unapproved, map[string]string{comments: ghPages(t, []map[string]any{maintOverride}), role("maint"): "\n"}),
			stderr:   broken + "cannot read the repository role of maint"},
		{name: "issue added to the milestone after planning", code: 1, stdout: qualified, calls: listed, fixtures: served(approved, map[string]string{members: inMilestone(1449, 1447, 1448)}),
			stderr: refused + "open issues #1449 in milestone v0.43.0 are outside the scope of release tracker #1500; run the release planner, then approve and qualify again; see docs/RELEASE.md"},
		{name: "no milestone", code: 1, stdout: qualified, calls: listed[:4], fixtures: served(approved, map[string]string{milestoneList: ghPages(t, []map[string]any{{"number": 4, "title": "v0.42.9"}})}),
			stderr: refused + "no v0.43.0 milestone holds the scope of release tracker #1500; see docs/RELEASE.md"},
		{name: "milestone list error", code: 2, stdout: qualified, calls: listed[:4], fixtures: without(served(approved, nil), milestoneList), stderr: broken + "cannot list milestones"},
		{name: "unreadable milestones", code: 2, stdout: qualified, calls: listed[:4], fixtures: served(approved, map[string]string{milestoneList: ""}), stderr: broken + "cannot read milestones"},
		{name: "milestone issue list error", code: 2, stdout: qualified, calls: listed, fixtures: without(served(approved, nil), members),
			stderr: broken + "cannot list the open issues of milestone v0.43.0"},
		{name: "unreadable milestone issues", code: 2, stdout: qualified, calls: listed, fixtures: served(approved, map[string]string{members: `{"message":"Not Found"}`}),
			stderr: broken + "cannot read the open issues of milestone v0.43.0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := runTagAdmission(t, repo.dir, run, "v0.43.0", sha, test.fixtures)
			if got.code != test.code || got.stdout != test.stdout || annotations(got.stderr) != test.stderr ||
				got.summary != test.summary || !reflect.DeepEqual(got.calls, test.calls) {
				t.Fatalf("exit %d, stdout %q, summary %q, gh %q\nstderr: %s", got.code, got.stdout, got.summary, got.calls, got.stderr)
			}
			guidance := "\nreadiness receipt records the approval, then rerun this workflow run:\n" +
				"  gh workflow run release-qualification.yml --repo microsoft/waza --ref main -f candidate_sha=" + sha + "\n" +
				"Or an admin or maintainer comments on #1500 with a reason and this marker:\n" +
				"  <!-- waza-release-override:v1 sha=" + sha + " scope=" + test.scope + " -->\n" +
				"If main has moved on, dispatch from release-candidate/v0.43.0 instead; see docs/RELEASE.md.\n"
			if test.scope != "" && !strings.Contains(got.stderr, guidance) {
				t.Fatalf("refusal must print how to requalify or override for scope %s:\n%s", test.scope, got.stderr)
			}
		})
	}
}
