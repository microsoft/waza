package scripts

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// fakeGitHubAPI replaces gh. It serves the fixture named after the whole call
// (see ghFixtureKey) and fails like an HTTP error when that fixture is absent.
// A run download is keyed without its --dir, where it puts release-readiness.json.
const fakeGitHubAPI = `
gh() {
  local call="$*"
  [ "$1 $2" != "run download" ] || call="${call% --dir *}"
  printf '%s\n' "$call" >> "$GH_LOG"
  local fixture="$GH_FIXTURES/${call//[^A-Za-z0-9.-]/_}"
  if [ ! -f "$fixture" ]; then echo 'gh: Bad Gateway (HTTP 502)' >&2; return 1; fi
  if [ "$1 $2" = "run download" ]; then cp "$fixture" "${@: -1}/release-readiness.json"; else cat "$fixture"; fi
}
`

var ghFixtureKey = regexp.MustCompile(`[^A-Za-z0-9.-]`)

const (
	trackerList     = "api --paginate repos/microsoft/waza/issues?state=open&labels=agent:tracking&per_page=100"
	trackerEvents   = "api --paginate repos/microsoft/waza/issues/1500/events?per_page=100"
	trackerMarkers  = "Scope.\n\n<!-- waza-release-scope:1448,1447 -->\n<!-- waza-release-verified:1447@2026-12-23T15:20:49Z,1448@2026-12-23T16:00:00Z -->"
	trackerApproved = `{"number":1500,"scope":[1447,1448],"verified":["1447@2026-12-23T15:20:49Z","1448@2026-12-23T16:00:00Z"],"ready":true,"ready_event_id":9}`
)

func TestReleaseQualificationRecordsReadiness(t *testing.T) {
	var workflow struct{ Jobs map[string]yaml.Node }
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release-qualification.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	node := workflow.Jobs["readiness"]
	var job releaseJob
	if err := node.Decode(&job); err != nil {
		t.Fatal(err)
	}
	want := releaseJob{
		Name: "Record release readiness", RunsOn: "ubuntu-latest", Needs: []string{"source"}, TimeoutMinutes: 10,
		If:          "needs.source.outputs.release_stage == 'candidate'",
		Permissions: map[string]string{"contents": "read", "issues": "read"},
		Steps: []releaseStep{
			{Name: "Check out workflow source", Uses: "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1",
				With: map[string]string{"ref": "${{ github.sha }}", "persist-credentials": "false"}},
			{Name: "Read the release tracker", Env: map[string]string{"GH_TOKEN": "${{ secrets.GITHUB_TOKEN }}",
				"SOURCE_SHA": "${{ needs.source.outputs.source_sha }}", "VERSION": "${{ needs.source.outputs.version }}"},
				Run: `bash .github/scripts/release_readiness.sh receipt "$VERSION" "$SOURCE_SHA" "$RUNNER_TEMP/release-readiness.json"`},
			{Name: "Upload readiness receipt", Uses: "actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9",
				With: map[string]string{"if-no-files-found": "error", "retention-days": "90",
					"name": "release-readiness-${{ needs.source.outputs.source_sha }}-${{ github.run_id }}-${{ github.run_attempt }}",
					"path": "${{ runner.temp }}/release-readiness.json"}},
		},
	}
	if !reflect.DeepEqual(job, want) {
		t.Fatalf("candidate qualification must record the tracker read-only, once per candidate run attempt:\n%#v", job)
	}
}

func TestReleaseReadinessTracker(t *testing.T) {
	approved := readinessIssue(1500, "Release v0.43.0", trackerMarkers, "agent:tracking", "release:ready")
	unapproved := readinessIssue(1500, "Release v0.43.0", trackerMarkers, "agent:tracking")
	other := readinessIssue(1490, "Release v0.42.9", trackerMarkers, "agent:tracking", "release:ready")
	pull := readinessIssue(1501, "Release v0.43.0", "", "agent:tracking")
	pull["pull_request"] = map[string]any{"url": "https://api.github.com/repos/microsoft/waza/pulls/1501"}
	approvals := ghPages(t, []map[string]any{labelEvent(5, "labeled", "release:ready"), labelEvent(7, "unlabeled", "release:ready")},
		[]map[string]any{labelEvent(9, "labeled", "release:ready"), labelEvent(11, "labeled", "type:roadmap")})
	listing := func(issues ...map[string]any) map[string]string {
		return map[string]string{trackerList: ghPages(t, issues), trackerEvents: approvals}
	}
	duplicate := readinessIssue(1500, "Release v0.43.0", trackerMarkers+"\n<!-- waza-release-scope:1447 -->", "release:ready")
	unverified := readinessIssue(1500, "Release v0.43.0", "<!-- waza-release-scope:1447,1448 -->", "release:ready")
	unnumbered := readinessIssue(1500, "Release v0.43.0", trackerMarkers, "agent:tracking", "release:ready")
	unnumbered["number"] = "1500"
	// A string ID would sort above every number, and a missing one below them.
	spoofed, unidentified, fractional := labelEvent(9, "labeled", "release:ready"), labelEvent(9, "labeled", "release:ready"), labelEvent(9, "labeled", "release:ready")
	spoofed["id"], fractional["id"] = "spoofed", 9.5
	delete(unidentified, "id")
	events := func(event map[string]any) map[string]string {
		return map[string]string{trackerList: ghPages(t, []map[string]any{approved}),
			trackerEvents: ghPages(t, []map[string]any{labelEvent(5, "labeled", "release:ready"), event})}
	}
	for _, test := range []struct {
		name, stdout, annotation string
		fixtures                 map[string]string
		code                     int
		calls                    []string
	}{
		{name: "ready tracker across pages", stdout: trackerApproved, calls: []string{trackerList, trackerEvents},
			fixtures: map[string]string{trackerList: ghPages(t, []map[string]any{other, approved}, []map[string]any{pull}), trackerEvents: approvals}},
		{name: "not ready", fixtures: listing(unapproved), calls: []string{trackerList},
			stdout: strings.Replace(trackerApproved, `"ready":true,"ready_event_id":9`, `"ready":false,"ready_event_id":null`, 1)},
		{name: "ready without a label event", calls: []string{trackerList, trackerEvents},
			fixtures: map[string]string{trackerList: ghPages(t, []map[string]any{approved}), trackerEvents: "[]"},
			stdout:   strings.Replace(trackerApproved, `"ready_event_id":9`, `"ready_event_id":null`, 1)},
		{name: "approval removed after the listing", calls: []string{trackerList, trackerEvents}, fixtures: events(labelEvent(10, "unlabeled", "release:ready")),
			stdout: strings.Replace(trackerApproved, `"ready_event_id":9`, `"ready_event_id":null`, 1)},
		{name: "no tracker", fixtures: listing(other, pull), calls: []string{trackerList}, stdout: "null"},
		{name: "two trackers", fixtures: listing(approved, unapproved), calls: []string{trackerList}, stdout: "null"},
		{name: "duplicate scope marker", fixtures: listing(duplicate), calls: []string{trackerList}, stdout: "null"},
		{name: "missing verified marker", fixtures: listing(unverified), calls: []string{trackerList}, stdout: "null"},
		{name: "issue list error", code: 2, calls: []string{trackerList},
			annotation: "::error::Cannot read release readiness: cannot list agent:tracking issues"},
		{name: "empty issue list", code: 2, calls: []string{trackerList}, fixtures: map[string]string{trackerList: ""},
			annotation: "::error::Cannot read release readiness: cannot read agent:tracking issues"},
		{name: "issue list object page", code: 2, calls: []string{trackerList}, fixtures: map[string]string{trackerList: `{"1500":` + strings.Trim(ghPages(t, []map[string]any{approved}), "[]") + "}"}, annotation: "::error::Cannot read release readiness: cannot read agent:tracking issues"},
		{name: "event list error", code: 2, calls: []string{trackerList, trackerEvents},
			fixtures:   map[string]string{trackerList: ghPages(t, []map[string]any{approved})},
			annotation: "::error::Cannot read release readiness: cannot list events of #1500"},
		{name: "empty event list", code: 2, calls: []string{trackerList, trackerEvents},
			fixtures:   map[string]string{trackerList: ghPages(t, []map[string]any{approved}), trackerEvents: ""},
			annotation: "::error::Cannot read release readiness: cannot read events of #1500"},
		{name: "tracker number not an integer", code: 2, calls: []string{trackerList}, fixtures: listing(unnumbered),
			annotation: "::error::Cannot read release readiness: cannot read agent:tracking issues"},
		{name: "string approval event ID", code: 2, calls: []string{trackerList, trackerEvents}, fixtures: events(spoofed),
			annotation: "::error::Cannot read release readiness: cannot read events of #1500"},
		{name: "missing approval event ID", code: 2, calls: []string{trackerList, trackerEvents}, fixtures: events(unidentified),
			annotation: "::error::Cannot read release readiness: cannot read events of #1500"},
		{name: "fractional approval event ID", code: 2, calls: []string{trackerList, trackerEvents}, fixtures: events(fractional),
			annotation: "::error::Cannot read release readiness: cannot read events of #1500"},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, stdout, stderr, calls := runReadiness(t, test.fixtures, "tracker", "0.43.0")
			want := test.stdout
			if want != "" {
				want += "\n"
			}
			if code != test.code || stdout != want || annotations(stderr) != test.annotation || !reflect.DeepEqual(calls, test.calls) {
				t.Fatalf("exit %d, stdout %q, gh %q\nstderr: %s", code, stdout, calls, stderr)
			}
			if test.code != 0 {
				receiptFailsClosed(t, test.fixtures, test.annotation)
			}
		})
	}
}

func TestReleaseReadinessReceipt(t *testing.T) {
	sha := strings.Repeat("a", 40)
	approved := readinessIssue(1500, "Release v0.43.0", trackerMarkers, "agent:tracking", "release:ready")
	for _, test := range []struct{ name, tracker, issues string }{
		{name: "approved tracker", tracker: trackerApproved, issues: ghPages(t, []map[string]any{approved})},
		{name: "no tracker is recorded, not inferred", tracker: "null", issues: "[]"},
	} {
		t.Run(test.name, func(t *testing.T) {
			receipt := filepath.Join(t.TempDir(), "release-readiness.json")
			fixtures := map[string]string{trackerList: test.issues, trackerEvents: `[{"id":9,"event":"labeled","label":{"name":"release:ready"}}]`}
			code, stdout, stderr, _ := runReadiness(t, fixtures, "receipt", "0.43.0", sha, filepath.ToSlash(receipt))
			data, err := os.ReadFile(receipt)
			if err != nil || code != 0 || stdout != "Recorded readiness for 0.43.0 at "+sha+": "+test.tracker+"\n" {
				t.Fatalf("exit %d, stdout %q, read error %v\nstderr: %s", code, stdout, err, stderr)
			}
			var got, want any
			wantJSON := `{"kind":"waza.release-readiness","schema_version":"1.0","repository":"microsoft/waza","source_sha":"` + sha +
				`","version":"0.43.0","tracker":` + test.tracker + `}`
			if json.Unmarshal(data, &got) != nil || json.Unmarshal([]byte(wantJSON), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("receipt = %s", data)
			}
		})
	}
}

func TestReleaseReadinessRejectsInput(t *testing.T) {
	sha := strings.Repeat("a", 40)
	t.Run("abbreviated source", func(t *testing.T) {
		receipt := filepath.Join(t.TempDir(), "release-readiness.json")
		code, _, stderr, calls := runReadiness(t, nil, "receipt", "0.43.0", sha[:12], filepath.ToSlash(receipt))
		if _, err := os.Stat(receipt); code != 2 || calls != nil || !os.IsNotExist(err) ||
			annotations(stderr) != "::error::Cannot read release readiness: the source must be a full lowercase 40-character commit SHA" {
			t.Fatalf("exit %d, gh %q, receipt %v\nstderr: %s", code, calls, err, stderr)
		}
	})
	for _, args := range [][]string{{}, {"tracker"}, {"receipt", "0.43.0", sha}, {"status", "0.43.0"}} {
		code, stdout, stderr, calls := runReadiness(t, nil, args...)
		if code != 2 || stdout != "" || calls != nil ||
			stderr != "Usage: release_readiness.sh tracker VERSION | receipt VERSION SOURCE_SHA FILE (with GITHUB_REPOSITORY set)\n" {
			t.Fatalf("usage %q: exit %d, stdout %q, gh %q, stderr %q", args, code, stdout, calls, stderr)
		}
	}
}

// receiptFailsClosed checks that receipt mode fails the same read without writing a receipt.
func receiptFailsClosed(t *testing.T, fixtures map[string]string, annotation string) {
	t.Helper()
	receipt := filepath.Join(t.TempDir(), "release-readiness.json")
	code, stdout, stderr, _ := runReadiness(t, fixtures, "receipt", "0.43.0", strings.Repeat("a", 40), filepath.ToSlash(receipt))
	if _, err := os.Stat(receipt); code != 2 || stdout != "" || !os.IsNotExist(err) || annotations(stderr) != annotation {
		t.Fatalf("receipt: exit %d, stdout %q, receipt %v\nstderr: %s", code, stdout, err, stderr)
	}
}

func readinessIssue(number int, title, body string, labels ...string) map[string]any {
	named := make([]map[string]any, 0, len(labels))
	for _, label := range labels {
		named = append(named, map[string]any{"name": label})
	}
	return map[string]any{"number": number, "title": title, "body": body, "labels": named}
}

func labelEvent(id int, event, label string) map[string]any {
	return map[string]any{"id": id, "event": event, "label": map[string]any{"name": label}}
}

// ghPages renders pages the way gh api --paginate prints them: one JSON
// document per page, concatenated.
func ghPages(t *testing.T, pages ...[]map[string]any) string {
	t.Helper()
	var out strings.Builder
	for _, page := range pages {
		data, err := json.Marshal(append([]map[string]any{}, page...))
		if err != nil {
			t.Fatal(err)
		}
		out.Write(data)
	}
	return out.String()
}

// serveGitHub serves fixtures to fakeGitHubAPI from scratch and returns the
// environment that installs it and a reader of the logged gh calls.
func serveGitHub(t *testing.T, scratch string, fixtures map[string]string) (env []string, calls func() []string) {
	t.Helper()
	served, bashEnv, log := filepath.Join(scratch, "fixtures"), filepath.Join(scratch, "bash-env"), filepath.Join(scratch, "gh.log")
	if err := os.MkdirAll(served, 0o700); err != nil {
		t.Fatal(err)
	}
	for call, body := range fixtures {
		writeReleaseFile(t, filepath.Join(served, ghFixtureKey.ReplaceAllString(call, "_")), []byte(body))
	}
	writeReleaseFile(t, bashEnv, []byte(fakeGitHubAPI))
	env = []string{"BASH_ENV=" + filepath.ToSlash(bashEnv), "GH_LOG=" + filepath.ToSlash(log), "GH_FIXTURES=" + filepath.ToSlash(served)}
	return env, func() []string {
		logged, err := os.ReadFile(log)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if text := strings.TrimSuffix(string(logged), "\n"); text != "" {
			return strings.Split(text, "\n")
		}
		return nil
	}
}

// runReadiness runs release_readiness.sh with fakeGitHubAPI serving fixtures,
// keyed by the whole gh call, and returns the exit code, output and gh calls.
func runReadiness(t *testing.T, fixtures map[string]string, args ...string) (code int, stdout, stderr string, calls []string) {
	t.Helper()
	scratch := t.TempDir()
	env, logged := serveGitHub(t, scratch, fixtures)
	script := filepath.Join(scratch, "release_readiness.sh")
	writeReleaseFile(t, script, readReleaseScript(t, "release_readiness.sh"))
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{filepath.ToSlash(script)}, args...)...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = scratch, &out, &errOut
	cmd.Env = append(append(os.Environ(), env...), "GITHUB_REPOSITORY=microsoft/waza")
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errOut.String(), logged()
}
