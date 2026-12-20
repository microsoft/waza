package scripts

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/errortriage"
	"github.com/stretchr/testify/require"
)

// triageStub records each call NUL-separated and serves the demo fixtures.
const triageStub = `#!/usr/bin/env bash
name=$(basename "$0")
printf '%s\0' "$name" "$@" >"$STUB_CALLS/$(($(ls "$STUB_CALLS" | wc -l)))"
if [[ $name == curl ]]; then
  while [[ $1 != --output ]]; do shift; done
  cp "$STUB_SNAPSHOT" "$2"
elif [[ $1 == issue && $2 == list ]]; then
  cat "$STUB_ISSUES"
fi
`

type triageRun struct {
	code           int
	stderr, report string
	calls          [][]string
	dir            string
}

func runErrorTriage(t *testing.T, url, writes string, args ...string) triageRun {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the error triage workflow runs this script on Ubuntu")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	work := t.TempDir()
	stubs, calls, planner := filepath.Join(work, "stubs"), filepath.Join(work, "calls"), filepath.Join(work, "planner")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", planner, "./internal/errortriage/cmd/error-triage-plan")
	build.Dir = root
	out, err := build.CombinedOutput()
	require.NoError(t, err, "%s", out)
	for _, dir := range []string{stubs, calls} {
		require.NoError(t, os.Mkdir(dir, 0o700))
	}
	for _, name := range []string{"curl", "gh"} {
		require.NoError(t, os.WriteFile(filepath.Join(stubs, name), []byte(triageStub), 0o700))
	}
	fixtures := filepath.Join(root, "internal", "errortriage", "testdata")
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{filepath.Join(root, ".github", "scripts", "waza-error-triage.sh")}, args...)...)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"),
		"STUB_CALLS="+calls, "STUB_SNAPSHOT="+filepath.Join(fixtures, "demo-snapshot.json"), "STUB_ISSUES="+filepath.Join(fixtures, "demo-issues.json"),
		"WAZA_ERROR_GROUPS_URL="+url, "WAZA_ERROR_TRIAGE_WRITES="+writes, "WAZA_ERROR_TRIAGE_PLANNER="+planner,
		"GITHUB_REPOSITORY=microsoft/waza", "GITHUB_STEP_SUMMARY="+filepath.Join(work, "summary.md"))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	run := triageRun{stderr: stderr.String(), dir: filepath.Join(work, "out")}
	if exitErr := (*exec.ExitError)(nil); err != nil {
		require.ErrorAs(t, err, &exitErr)
		run.code = exitErr.ExitCode()
	}
	entries, err := os.ReadDir(calls)
	require.NoError(t, err)
	for i := range entries {
		data, err := os.ReadFile(filepath.Join(calls, string(rune('0'+i))))
		require.NoError(t, err)
		run.calls = append(run.calls, strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"))
	}
	if data, err := os.ReadFile(filepath.Join(work, "summary.md")); err == nil {
		run.report = string(data)
	}
	return run
}

func TestErrorTriageScriptFetchesOnlyFromACredentialFreeHTTPSURL(t *testing.T) {
	for _, url := range []string{"", "http://telemetry.example/groups.json", "https://reader:pw@telemetry.example/groups.json",
		"https://telemetry.example/groups.json?sig=secret", "https://telemetry.example/groups.json#top",
		"https://telemetry.example/a b", "https://telemetry.example/groups.json\nhttps://other.example/"} {
		run := runErrorTriage(t, url, "", "plan", "out")
		require.Equal(t, 1, run.code, url)
		require.Equal(t, "WAZA_ERROR_GROUPS_URL must be an https URL without credentials, query or fragment\n", run.stderr, url)
		require.Empty(t, run.calls, "%q is rejected before any fetch", url)
	}
	for _, args := range [][]string{{"plan"}, {"plan", "out", "extra"}, {"publish", "out"}, {"apply", "out"}} {
		run := runErrorTriage(t, "https://telemetry.example/g.json", "", args...)
		require.Equal(t, 2, run.code, "%q is a usage error", args)
		require.Empty(t, run.calls, "%q", args)
	}

	url := "https://telemetry.example:8443/v1/error-groups.json"
	run := runErrorTriage(t, url, "", "plan", "out")
	require.Zero(t, run.code, run.stderr)
	require.Equal(t, [][]string{
		{"curl", "--fail", "--silent", "--show-error", "--proto", "=https", "--max-redirs", "0", "--max-time", "30", "--max-filesize", "8192", "--output", "out/snapshot.json", url},
		{"gh", "issue", "list", "--repo", "microsoft/waza", "--state", "all", "--label", errortriage.GroupLabel, "--limit", "1001", "--json", "number,state,labels"},
	}, run.calls)
	plan, err := os.ReadFile(filepath.Join(run.dir, "plan.json"))
	require.NoError(t, err)
	golden, err := os.ReadFile(filepath.Join("..", "..", "internal", "errortriage", "testdata", "demo-plan.json"))
	require.NoError(t, err)
	require.Equal(t, string(golden), string(plan))
	for _, raw := range []string{"snapshot.json", "issues.json"} {
		require.NoFileExists(t, filepath.Join(run.dir, raw), "the agent reads only the plan")
	}
}

func TestErrorTriageScriptFilesOnlyTheRecomputedProposal(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "internal", "errortriage", "testdata", "demo-plan.json"))
	require.NoError(t, err)
	var plan errortriage.Plan
	require.NoError(t, json.Unmarshal(data, &plan))
	proposal := plan.Actions[1].Proposal
	body, err := json.Marshal(proposal.Body)
	require.NoError(t, err)
	outputs, written := t.TempDir(), 0
	decide := func(title, decision, extra string) string {
		written++
		output := filepath.Join(outputs, strconv.Itoa(written)+".json")
		item := `{"type":"file_error_group_issue","snapshot_generated_at":"` + plan.SnapshotGeneratedAt + `","group":"` +
			plan.Actions[1].Group + `","title":"` + title + `","body":` + string(body) + `,"decision":"` + decision + `"` + extra + `}`
		require.NoError(t, os.WriteFile(output, []byte(`{"items":[`+item+`]}`), 0o600))
		return output
	}
	create := []string{"gh", "issue", "create", "--repo", "microsoft/waza", "--title", proposal.Title,
		"--body", proposal.Body, "--label", proposal.Labels[0], "--label", proposal.Labels[1]}
	url := "https://telemetry.example/v1/error-groups.json"

	run := runErrorTriage(t, url, "true", "publish", "out", decide(proposal.Title, "file", ""))
	require.Zero(t, run.code, run.stderr)
	require.Len(t, run.calls, 3)
	require.Equal(t, create, run.calls[2])
	for name, tc := range map[string]struct{ writes, output, report string }{
		"writes off":  {"", decide(proposal.Title, "file", ""), "## Error triage: file\nWrites are off. This issue would be filed:\n### " + proposal.Title},
		"writes TRUE": {"TRUE", decide(proposal.Title, "file", ""), "Writes are off."},
		"declined": {"true", decide(proposal.Title, "decline", `,"reason":"needs_more_data"`),
			"## Error triage: declined\nDeclined as needs_more_data. The proposal was:\n### " + proposal.Title + "\n\n" + proposal.Body + "\n\nLabels: "},
		"edited title": {"true", decide("Investigate anything", "file", ""), "## Error triage: stale\n"},
	} {
		run := runErrorTriage(t, url, tc.writes, "publish", "out", tc.output)
		require.Zero(t, run.code, "%s: %s", name, run.stderr)
		require.Len(t, run.calls, 2, "%s files nothing", name)
		require.Contains(t, run.report, tc.report, name)
	}
	run = runErrorTriage(t, url, "true", "publish", "out", decide(proposal.Title, "file", `,"reason":null`))
	require.Equal(t, 1, run.code)
	require.Len(t, run.calls, 2, "malformed agent output files nothing")
}
