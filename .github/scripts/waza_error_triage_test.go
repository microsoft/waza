package scripts

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/errortriage"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// triageStub records each call NUL-separated and serves the demo fixtures.
const triageStub = `#!/usr/bin/env bash
name=$(basename "$0")
[[ $name == date ]] && exec echo "$STUB_NOW"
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
	for _, name := range []string{"curl", "gh", "date"} {
		require.NoError(t, os.WriteFile(filepath.Join(stubs, name), []byte(triageStub), 0o700))
	}
	fixtures := filepath.Join(root, "internal", "errortriage", "testdata")
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{filepath.Join(root, ".github", "scripts", "waza-error-triage.sh")}, args...)...)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"),
		"STUB_NOW="+cmp.Or(os.Getenv("STUB_NOW"), strconv.FormatInt(demoGeneratedAt(t).Add(time.Hour).Unix(), 10)),
		"STUB_CALLS="+calls, "STUB_SNAPSHOT="+cmp.Or(os.Getenv("STUB_SNAPSHOT"), filepath.Join(fixtures, "demo-snapshot.json")),
		"STUB_ISSUES="+filepath.Join(fixtures, "demo-issues.json"),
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

func demoGeneratedAt(t *testing.T) time.Time {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "internal", "errortriage", "testdata", "demo-snapshot.json"))
	require.NoError(t, err)
	var snapshot struct {
		GeneratedAt time.Time `json:"generated_at"`
	}
	require.NoError(t, json.Unmarshal(data, &snapshot))
	require.False(t, snapshot.GeneratedAt.IsZero())
	return snapshot.GeneratedAt
}

func TestErrorTriageScriptRejectsAStaleOrFutureSnapshot(t *testing.T) {
	generated, url := demoGeneratedAt(t), "https://telemetry.example/v1/error-groups.json"
	for _, tc := range []struct {
		age   time.Duration
		fresh bool
	}{{48 * time.Hour, true}, {48*time.Hour + time.Second, false}, {-5 * time.Minute, true}, {-5*time.Minute - time.Second, false}} {
		t.Setenv("STUB_NOW", strconv.FormatInt(generated.Add(tc.age).Unix(), 10))
		run := runErrorTriage(t, url, "true", "plan", "out")
		if tc.fresh {
			require.Zero(t, run.code, "%s: %s", tc.age, run.stderr)
			require.FileExists(t, filepath.Join(run.dir, "plan.json"))
			continue
		}
		for _, run := range []triageRun{run, runErrorTriage(t, url, "true", "publish", "out", "agent-output.json")} {
			require.Equal(t, 1, run.code, tc.age)
			require.Equal(t, "WAZA_ERROR_GROUPS_URL served a snapshot built more than 48 hours ago or in the future\n", run.stderr)
			require.Len(t, run.calls, 1, "%s stops before listing or filing issues", tc.age)
			require.NoFileExists(t, filepath.Join(run.dir, "plan.json"))
			require.NoFileExists(t, filepath.Join(run.dir, "snapshot.json"))
		}
	}
}

func TestErrorTriageScriptRejectsAMalformedSnapshotWithoutEchoingIt(t *testing.T) {
	const seed = "ghp_SEEDEDsecretValue0123456789"
	for _, snapshot := range []string{`{"generated_at":"` + seed + `"}`, `{"generated_at":{"token":"` + seed + `"}}`,
		`{"groups":[]}`, `{"generated_at":` + seed} {
		path := filepath.Join(t.TempDir(), "snapshot.json")
		require.NoError(t, os.WriteFile(path, []byte(snapshot), 0o600))
		t.Setenv("STUB_SNAPSHOT", path)
		url := "https://telemetry.example/v1/error-groups.json"
		for _, run := range []triageRun{runErrorTriage(t, url, "true", "plan", "out"), runErrorTriage(t, url, "true", "publish", "out", "agent-output.json")} {
			require.Equal(t, 1, run.code, snapshot)
			require.Equal(t, "WAZA_ERROR_GROUPS_URL served a snapshot without a valid generated_at\n", run.stderr)
			require.Len(t, run.calls, 1, "%s stops before listing or filing issues", snapshot)
			require.NoFileExists(t, filepath.Join(run.dir, "plan.json"))
			require.NoFileExists(t, filepath.Join(run.dir, "snapshot.json"))
		}
	}
}

// The lock, not its source, is what runs, and gh-aw's activation job fails a lock whose source changed.
var (
	triageAllowedTools = []string{"safeoutputs", "shell(cat /tmp/gh-aw/error-triage/plan.json)", "shell(cat)", "shell(date)",
		"shell(echo)", "shell(grep)", "shell(head)", "shell(jq)", "shell(ls)", "shell(printf)", "shell(pwd)", "shell(safeoutputs:*)",
		"shell(sort)", "shell(tail)", "shell(uniq)", "shell(wc)", "shell(yq)"}
	triageWriteScopes = map[string][]string{"activation": {"id-token"}, "agent": {"copilot-requests"}, "conclusion": {"id-token"},
		"detection": {"copilot-requests"}, "file_error_group_issue": {"issues"}}
	triagePlanStep = triageStep{Run: "bash .github/scripts/waza-error-triage.sh plan /tmp/gh-aw/error-triage",
		Env:   map[string]any{"GH_TOKEN": "${{ github.token }}", "WAZA_ERROR_GROUPS_URL": "${{ vars.WAZA_ERROR_GROUPS_URL }}"},
		Extra: map[string]any{"name": "Build the error triage plan", "timeout-minutes": 10}}
	triagePublishStep = triageStep{If: "needs.agent.result == 'success' && needs.detection.outputs.detection_success == 'true'",
		Run: `bash .github/scripts/waza-error-triage.sh publish "$RUNNER_TEMP/error-triage" "$GH_AW_AGENT_OUTPUT"`,
		Env: map[string]any{"GH_AW_AGENT_OUTPUT": "${{ runner.temp }}/gh-aw/safe-jobs/agent_output.json",
			"GH_AW_DETECTION_CONCLUSION": "${{ needs.detection.outputs.detection_conclusion }}", "GH_AW_JOB_CHECK_RUN_ID": "${{ job.check_run_id }}",
			"GH_TOKEN": "${{ github.token }}", "WAZA_ERROR_GROUPS_URL": "${{ vars.WAZA_ERROR_GROUPS_URL }}",
			"WAZA_ERROR_TRIAGE_WRITES": "${{ vars.WAZA_ERROR_TRIAGE_WRITES }}"},
		Extra: map[string]any{"name": "File the recomputed proposal, or preview it", "timeout-minutes": 10}}
	// The publisher rejects a reason on a file decision, so reason must stay optional.
	triageIssueInputs = map[string]triageInput{"body": {true, "string", nil}, "decision": {true, "choice", []string{"file", "decline"}},
		"group": {true, "string", nil}, "reason": {false, "choice", []string{"needs_more_data"}},
		"snapshot_generated_at": {true, "string", nil}, "title": {true, "string", nil}}
	allowTool = regexp.MustCompile(`--allow-tool (?:'\\''([^']*)'\\''|(\S+))`)
	// gh-aw starts every agent through the awf firewall; a bare or quoted copilot command would skip it. A launch this can't see
	// (a variable or a spawned child) still needs copilot-requests: write, which triageWriteScopes grants only to agent and detection.
	agentLaunch = regexp.MustCompile(`(?m)(?:^|[\s;&|(/])["']?(?:awf|copilot)["']?\s`)
	// The one startup-retry wrapper must continue straight into the awf firewall with its config.
	triageFirewall = regexp.MustCompile(`run_awf_with_startup_retries\.sh" (?:--|--stream-only copilot \S+) \\\n  awf --config `)
	// SHA-256 of each launch step's script as gh-aw v1.4.8 compiles it; a recompile that changes one must be re-reviewed.
	triageLaunchDigests = map[string][]string{"agent": {"be8a3e6793d75023020957b211b4817a6e46c233524fb56341cc3873e7f5c0a7"},
		"detection": {"3ab9d47894631d91d55a8754da732acf408ee96c534c57d03bc071775a02b8ab"}}
	// Any of these would grant every tool and make the pinned list meaningless.
	broadTools = regexp.MustCompile(`--(?:allow-all|yolo)`)
	// The publisher holds issues: write, so it runs exactly these steps: another revision or download could replace the script.
	triagePublisherEnv = map[string]any{"GH_AW_AGENT_OUTPUT": "${{ runner.temp }}/gh-aw/safe-jobs/agent_output.json",
		"GH_AW_DETECTION_CONCLUSION": "${{ needs.detection.outputs.detection_conclusion }}", "GH_AW_JOB_CHECK_RUN_ID": "${{ job.check_run_id }}"}
	triagePublisherSteps = []triageStep{
		{Uses: "actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333",
			With:  map[string]any{"pattern": "{agent,agent-output-fallback}", "merge-multiple": true, "path": "${{ runner.temp }}/gh-aw/safe-jobs/"},
			Extra: map[string]any{"name": "Download agent output artifact", "continue-on-error": true}},
		{Uses: "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1", Env: triagePublisherEnv,
			With: map[string]any{"persist-credentials": false, "ref": "${{ github.workflow_sha }}"}, Extra: map[string]any{"timeout-minutes": 3}},
		{Uses: "actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5", Env: triagePublisherEnv,
			With: map[string]any{"cache": false, "go-version-file": "go.mod"}, Extra: map[string]any{"timeout-minutes": 5}},
		triagePublishStep,
	}
)

type triageStep struct {
	Uses, If, Run string
	With, Env     map[string]any
	Extra         map[string]any `yaml:",inline"`
}

type triageInput struct {
	Required bool
	Type     string
	Options  []string
}

// triageStepGate rejects a checkout that keeps credentials or builds another ref, and any agent tool outside the reviewed list.
func triageStepGate(job string, step triageStep) error {
	switch {
	case strings.HasPrefix(step.Uses, "actions/checkout@"):
		if step.With["persist-credentials"] != false || job == "file_error_group_issue" && step.With["ref"] != "${{ github.workflow_sha }}" {
			return fmt.Errorf("%s checks out %v", job, step.With)
		}
	case job == "agent" && triageLaunchesAgent(step):
		return triageAgentGate(step)
	case job == "detection" && triageLaunchesAgent(step):
		return triageDetectionGate(step)
	case triageLaunchesAgent(step):
		return fmt.Errorf("%s launches an agent outside agent and threat detection", job)
	}
	return nil
}

// Variables such as BASH_ENV or NODE_OPTIONS would run code beside the publisher's issues: write token.
func triageOtherVariables(envs ...map[string]any) []string {
	var other []string
	for _, env := range envs {
		for key := range env {
			if !strings.HasPrefix(key, "GH_AW_") {
				other = append(other, key)
			}
		}
	}
	return other
}

// triageAgentGate admits only the reviewed tools: every --allow-tool must parse, and nothing may grant all tools.
func triageAgentGate(step triageStep) error {
	var tools []string
	for _, match := range allowTool.FindAllStringSubmatch(step.Run, -1) {
		tools = append(tools, match[1]+match[2])
	}
	broad := broadTools.FindAllString(step.Run, -1)
	if !slices.Equal(tools, triageAllowedTools) || strings.Count(step.Run, "--allow-tool") != len(tools) ||
		!strings.Contains(step.Run, "--disable-builtin-mcps") || len(broad) > 0 || !triageFirewalled(step) {
		return fmt.Errorf("the agent may use %q and %q, or skip the firewall", tools, broad)
	}
	return nil
}

// Threat detection reads the agent's output, so it gets no tools and the same firewall.
func triageDetectionGate(step triageStep) error {
	if strings.Contains(step.Run, "--allow-tool") || broadTools.MatchString(step.Run) || !triageFirewalled(step) {
		return fmt.Errorf("threat detection may use tools or skip the firewall")
	}
	return nil
}

func triageFirewalled(step triageStep) bool {
	return len(triageFirewall.FindAllString(step.Run, -1)) == 1 && strings.Count(step.Run, "run_awf_with_startup_retries.sh") == 1
}

func triageLaunchesAgent(step triageStep) bool {
	return strings.Contains(step.Run, "--allow-tool") || agentLaunch.MatchString(step.Run)
}

// triageLock keeps every matching step and setting, so a second, unreviewed copy can't hide behind the reviewed one.
type triageLock struct {
	writes           map[string][]string
	reports          map[string][]any
	outputs          [][]string
	inputs           []map[string]triageInput
	launches         map[string][]string
	plans, publishes []triageStep
}

func (l *triageLock) collect(job string, step triageStep) error {
	switch {
	case triageLaunchesAgent(step):
		// The digest pins each launch script whole, including the generated awf config and any bare copilot beside it.
		l.launches[job] = append(l.launches[job], fmt.Sprintf("%x", sha256.Sum256([]byte(step.Run))))
	case job == "agent" && strings.Contains(step.Run, "waza-error-triage.sh"):
		l.plans = append(l.plans, step)
	case strings.Contains(step.Run, "waza-error-triage.sh"):
		l.publishes = append(l.publishes, step)
	}
	for _, key := range []string{"GH_AW_NOOP_REPORT_AS_ISSUE", "GH_AW_REPORT_INCOMPLETE_CREATE_ISSUE"} {
		if value, ok := step.Env[key]; ok {
			l.reports[key] = append(l.reports[key], value)
		}
	}
	if value, ok := step.Env["GH_AW_SAFE_OUTPUTS_CONFIG"]; ok {
		config, _ := value.(string)
		var outputs map[string]struct{ Inputs map[string]triageInput }
		if err := json.Unmarshal([]byte(config), &outputs); err != nil {
			return err
		}
		l.outputs = append(l.outputs, slices.Sorted(maps.Keys(outputs)))
		l.inputs = append(l.inputs, outputs["file-error-group-issue"].Inputs)
	}
	return nil
}

// triageLockGates returns the first gate the compiled workflow no longer enforces.
func triageLockGates(lock []byte) error {
	var workflow struct {
		Env, Permissions map[string]any
		Extra            map[string]any `yaml:",inline"`
		Jobs             map[string]struct {
			If          string
			Env         map[string]any
			Permissions map[string]any
			Steps       []triageStep
			Extra       map[string]any `yaml:",inline"`
		}
	}
	if err := yaml.Unmarshal(lock, &workflow); err != nil {
		return err
	}
	found := triageLock{writes: map[string][]string{}, reports: map[string][]any{}, launches: map[string][]string{}}
	if err := found.collect("", triageStep{Env: workflow.Env}); err != nil {
		return err
	}
	for name, job := range workflow.Jobs {
		for scope, level := range job.Permissions {
			if level == "write" {
				found.writes[name] = append(found.writes[name], scope)
			}
		}
		slices.Sort(found.writes[name])
		for _, step := range append([]triageStep{{Env: job.Env}}, job.Steps...) {
			if err := triageStepGate(name, step); err != nil {
				return err
			}
			if err := found.collect(name, step); err != nil {
				return err
			}
		}
	}
	activation, publisher := workflow.Jobs["activation"].If, workflow.Jobs["file_error_group_issue"].If
	// The cron is scattered by gh-aw, so only the trigger kinds are pinned.
	triggers, _ := workflow.Extra["on"].(map[string]any)
	settings := maps.Clone(workflow.Extra)
	settings["on"] = slices.Sorted(maps.Keys(triggers))
	for _, gate := range []struct {
		held bool
		got  any
	}{
		{activation == "github.repository == 'microsoft/waza' && github.ref == 'refs/heads/main' && vars.WAZA_ERROR_GROUPS_URL != ''", activation},
		// Jobs without their own block inherit these, so they must be declared and empty.
		{workflow.Permissions != nil && len(workflow.Permissions) == 0, workflow.Permissions},
		{publisher == "(!cancelled()) && needs.agent.result != 'skipped' && contains(needs.agent.outputs.output_types, 'file_error_group_issue') &&"+ //nolint:misspell // GitHub's exact status function.
			" needs.detection.result == 'success'\n", publisher},
		{maps.EqualFunc(found.writes, triageWriteScopes, slices.Equal), found.writes},
		{reflect.DeepEqual(found.outputs, [][]string{{"file-error-group-issue", "noop", "report_incomplete"}}), found.outputs},
		{reflect.DeepEqual(found.inputs, []map[string]triageInput{triageIssueInputs}), found.inputs},
		{reflect.DeepEqual(found.reports, map[string][]any{"GH_AW_NOOP_REPORT_AS_ISSUE": {"false"}, "GH_AW_REPORT_INCOMPLETE_CREATE_ISSUE": {"false"}}), found.reports},
		{reflect.DeepEqual(found.launches, triageLaunchDigests), found.launches},
		// Another runner, shell, image or concurrency group would expose the issues: write token or let publishers overlap.
		{reflect.DeepEqual(settings, map[string]any{"concurrency": map[string]any{"cancel-in-progress": false, "group": "waza-error-triage"},
			"name": "Waza Error Triage", "on": []string{"schedule", "workflow_dispatch"}, "run-name": "Waza Error Triage"}), settings},
		{reflect.DeepEqual(workflow.Jobs["file_error_group_issue"].Extra, map[string]any{"name": "file_error_group_issue",
			"needs": []any{"agent", "detection"}, "runs-on": "ubuntu-latest"}), workflow.Jobs["file_error_group_issue"].Extra},
		{reflect.DeepEqual(workflow.Jobs["file_error_group_issue"].Steps, triagePublisherSteps), workflow.Jobs["file_error_group_issue"].Steps},
		{len(triageOtherVariables(workflow.Env, workflow.Jobs["file_error_group_issue"].Env)) == 0, workflow.Jobs["file_error_group_issue"].Env},
		{reflect.DeepEqual(found.plans, []triageStep{triagePlanStep}), found.plans},
		{reflect.DeepEqual(found.publishes, []triageStep{triagePublishStep}), found.publishes},
	} {
		if !gate.held {
			return fmt.Errorf("the compiled workflow has %+v", gate.got)
		}
	}
	return nil
}

func TestErrorTriageLockKeepsTheAgentReadOnlyAndWritesGated(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "workflows", "waza-error-triage.lock.yml"))
	require.NoError(t, err)
	// A checkout with core.autocrlf would otherwise miss every LF-anchored control.
	lock := strings.ReplaceAll(string(data), "\r\n", "\n")
	require.NoError(t, triageLockGates([]byte(lock)))
	for _, control := range [][2]string{
		{"vars.WAZA_ERROR_GROUPS_URL != ''", "true"},
		{"issues: read", "issues: write"},
		{"\npermissions: {}\n", "\npermissions:\n  issues: write\n"},
		{"\npermissions: {}\n", "\n"},
		{"persist-credentials: false", "persist-credentials: true"},
		{"ref: ${{ github.workflow_sha }}", "ref: ${{ github.head_ref }}"},
		{"--allow-tool safeoutputs", "--allow-tool github --allow-tool safeoutputs"},
		{"--allow-tool", "--deny-tool"},
		{"--allow-tool safeoutputs", "--allow-tool=github --allow-tool safeoutputs"},
		{"--disable-builtin-mcps", ""},
		{"--disable-builtin-mcps", "--disable-builtin-mcps --allow-all-tools"},
		{"--disable-builtin-mcps", "--disable-builtin-mcps --yolo"},
		{"      - name: Clean credentials\n", "      - run: copilot -p \"$(cat /tmp/gh-aw/error-triage/plan.json)\"\n      - name: Clean credentials\n"},
		{"      - name: Clean credentials\n", "      - run: awf -- npx @github/copilot --allow-all-tools\n      - name: Clean credentials\n"},
		{"      - name: Generate agentic run info\n", "      - run: copilot -p hi\n      - name: Generate agentic run info\n"},
		{"      - name: Generate agentic run info\n", "      - run: '\"copilot\" -p hi'\n      - name: Generate agentic run info\n"},
		{"actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5", "actions/setup-go@main"},
		{"          path: ${{ runner.temp }}/gh-aw/safe-jobs/\n", "          path: ${{ github.workspace }}\n"},
		{"--stream-only copilot /tmp/gh-aw/threat-detection/detection.log", "--stream-only copilot /tmp/gh-aw/threat-detection/detection.log --allow-all-tools"},
		{"--stream-only copilot /tmp/gh-aw/threat-detection/detection.log", "--stream-only copilot /tmp/gh-aw/threat-detection/detection.log --allow-tool shell"},
		{"    env:\n      GH_AW_AGENT_AIC:", "    env:\n      BASH_ENV: /tmp/x\n      GH_AW_AGENT_AIC:"},
		{"\nenv:\n", "\nenv:\n  BASH_ENV: /tmp/x\n"},
		{"          GH_AW_JOB_CHECK_RUN_ID: ${{ job.check_run_id }}\n        with:\n          cache: false\n",
			"          GH_AW_JOB_CHECK_RUN_ID: ${{ job.check_run_id }}\n          NODE_OPTIONS: --require=/tmp/x\n        with:\n          cache: false\n"},
		{"    runs-on: ubuntu-latest\n    # Permissions for the file_error_group_issue job", "    runs-on: ubuntu-latest\n    defaults:\n      run:\n        shell: bash --rcfile /tmp/x {0}\n    # Permissions for the file_error_group_issue job"},
		{"\nrun-name: \"Waza Error Triage\"\n", "\nrun-name: \"Waza Error Triage\"\ndefaults:\n  run:\n    shell: sh {0}\n"},
		{"    runs-on: ubuntu-latest\n    # Permissions for the file_error_group_issue job", "    runs-on: self-hosted\n    # Permissions for the file_error_group_issue job"},
		{"  group: waza-error-triage\n", "  group: waza-error-triage-${{ github.run_id }}\n"},
		{"\n  workflow_dispatch:\n", "\n  pull_request_target:\n  workflow_dispatch:\n"},
		{"run_awf_with_startup_retries.sh\" -- \\\n            awf --config", "run_awf_with_startup_retries.sh\" -- \\\n            copilot --config"},
		{"detection.log \\\n            awf --config", "detection.log \\\n            copilot --config"},
		{"          bash \"${RUNNER_TEMP}/gh-aw/actions/run_awf_with_startup_retries.sh\" -- \\\n",
			"          copilot -p x || true # run_awf_with_startup_retries.sh\n          bash \"${RUNNER_TEMP}/gh-aw/actions/run_awf_with_startup_retries.sh\" -- \\\n"},
		{"          bash \"${RUNNER_TEMP}/gh-aw/actions/run_awf_with_startup_retries.sh\" -- \\\n",
			"          copilot -p x || true\n          bash \"${RUNNER_TEMP}/gh-aw/actions/run_awf_with_startup_retries.sh\" -- \\\n"},
		{"          bash \"${RUNNER_TEMP}/gh-aw/actions/run_awf_with_startup_retries.sh\" --stream-only",
			"          copilot -p x || true\n          bash \"${RUNNER_TEMP}/gh-aw/actions/run_awf_with_startup_retries.sh\" --stream-only"},
		{`\"isolation\":true`, `\"isolation\":false`},
		{`\"noop\":{`, `\"create_issue\":{},\"noop\":{`},
		{`\"options\":[\"needs_more_data\"],\"required\":false`, `\"options\":[\"needs_more_data\"],\"required\":true`},
		{`[\"needs_more_data\"]`, `[\"needs_more_data\",\"not_actionable\"]`},
		{`GH_AW_NOOP_REPORT_AS_ISSUE: "false"`, `GH_AW_NOOP_REPORT_AS_ISSUE: "true"`},
		{`GH_AW_REPORT_INCOMPLETE_CREATE_ISSUE: "false"`, `GH_AW_REPORT_INCOMPLETE_CREATE_ISSUE: "true"`},
		{"\nenv:\n", "\nenv:\n  GH_AW_NOOP_REPORT_AS_ISSUE: \"true\"\n"},
		{"    env:\n      GH_AW_AGENT_AIC:", "    env:\n      GH_AW_REPORT_INCOMPLETE_CREATE_ISSUE: \"true\"\n      GH_AW_AGENT_AIC:"},
		{"    env:\n      DEFAULT_BRANCH:", "    env:\n      GH_AW_SAFE_OUTPUTS_CONFIG: '{\"create_issue\":{}}'\n      DEFAULT_BRANCH:"},
		{"waza-error-triage.sh plan /tmp/gh-aw/error-triage", "waza-error-triage.sh plan /tmp/gh-aw"},
		{"        name: Build the error triage plan\n", "        name: Build the error triage plan\n        if: 'false'\n"},
		{"        name: Build the error triage plan\n", "        name: Build the error triage plan\n        continue-on-error: true\n"},
		{"plan /tmp/gh-aw/error-triage\n        timeout-minutes: 10\n",
			"plan /tmp/gh-aw/error-triage\n        timeout-minutes: 10\n      - run: bash .github/scripts/waza-error-triage.sh plan /tmp/gh-aw/error-triage\n"},
		{"      - name: File the recomputed proposal, or preview it\n",
			"      - run: bash .github/scripts/waza-error-triage.sh publish out agent-output.json\n      - name: File the recomputed proposal, or preview it\n"},
		{"      - name: File the recomputed proposal, or preview it\n",
			"      - run: gh issue create --title t --body b\n      - name: File the recomputed proposal, or preview it\n"},
		{"      - name: File the recomputed proposal, or preview it\n",
			"      - uses: actions/github-script@v7\n      - name: File the recomputed proposal, or preview it\n"},
		{"needs.detection.result == 'success'", "true"},
		{"needs.detection.result == 'success'", "always() || needs.detection.result == 'success'"},
		{"needs.detection.outputs.detection_success == 'true'", "true"},
		{"WAZA_ERROR_TRIAGE_WRITES: ${{ vars.WAZA_ERROR_TRIAGE_WRITES }}", `WAZA_ERROR_TRIAGE_WRITES: "true"`},
	} {
		require.Contains(t, lock, control[0])
		require.Error(t, triageLockGates([]byte(strings.ReplaceAll(lock, control[0], control[1]))), control[0])
	}
}
