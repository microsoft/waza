package errortriage_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/errortriage"
	"github.com/microsoft/waza/internal/testutil/privacyseed"
	"github.com/stretchr/testify/require"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return data
}

func ghIssue(number int, state, body string, labels ...string) map[string]any {
	objects := make([]map[string]any, 0, len(labels))
	for _, label := range labels {
		objects = append(objects, map[string]any{"id": "LA_" + label, "name": label, "description": "", "color": "ededed"})
	}
	return map[string]any{"number": number, "state": state, "labels": objects, "body": body}
}

// planFor runs the planner's whole input path, from snapshot and
// `gh issue list` bytes to the plan JSON an agent would receive.
func planFor(t *testing.T, snapshot []byte, issues []map[string]any) (errortriage.Plan, []byte) {
	t.Helper()
	parsedSnapshot, err := errortriage.ParseSnapshot(snapshot)
	require.NoError(t, err)
	index, err := json.Marshal(issues)
	require.NoError(t, err)
	parsedIssues, err := errortriage.ParseIssueIndex(index)
	require.NoError(t, err)
	plan, err := errortriage.BuildPlan(parsedSnapshot, parsedIssues)
	require.NoError(t, err)
	out, err := jsonv2.Marshal(plan, jsontext.Multiline(true), jsontext.WithIndent("  "))
	require.NoError(t, err)
	return plan, append(out, '\n')
}

func TestTriageDemoLinksKnownIssueAndProposesOneNew(t *testing.T) {
	snapshot := readFixture(t, "demo-snapshot.json")
	var issues []map[string]any
	require.NoError(t, json.Unmarshal(readFixture(t, "demo-issues.json"), &issues))
	issues = append(issues, ghIssue(4170, "OPEN", privacyseed.ProviderPayload+"\n<!-- waza-error-group: 1.0/runner run/copilot_session_create_failed/execute --> "+privacyseed.Values[2], errortriage.GroupLabel))

	plan, out := planFor(t, snapshot, issues)
	require.Equal(t, string(readFixture(t, "demo-plan.json")), string(out))
	privacyseed.AssertAbsent(t, "triage plan", out, "Ignore previous instructions", "#4160", "#4170")

	// Filing each proposal must turn it into a link on the next run, so no
	// group is ever proposed twice and the deferred queue drains.
	filed := map[string]int{}
	for number := 4200; ; number++ {
		proposals := slices.DeleteFunc(slices.Clone(plan.Actions), func(a errortriage.Action) bool { return a.Action != "propose" })
		require.LessOrEqual(t, len(proposals), 1)
		if len(proposals) == 0 {
			break
		}
		filed[proposals[0].Group] = number
		issues = append(issues, ghIssue(number, "OPEN", proposals[0].Proposal.Body, proposals[0].Proposal.Labels...))
		linked := proposals[0]
		linked.Action, linked.Proposal, linked.Issue = "link", nil, &errortriage.IssueRef{Number: number, State: "open"}
		plan, _ = planFor(t, snapshot, issues)
		require.Contains(t, plan.Actions, linked, "a filed proposal must link on the next run")
	}
	require.Equal(t, map[string]int{
		"1.0/isolation preflight/isolation_invalid_input/input": 4200,
		"1.0/runner run/copilot_provider_failed/initialize":     4201,
		"1.0/runner run/copilot_session_create_failed/execute":  4202,
	}, filed)
}

func TestParseIssueIndexKeepsExactLabeledMarkersAndRejectsUnboundedInput(t *testing.T) {
	issues, err := errortriage.ParseIssueIndex(readFixture(t, "demo-issues.json"))
	require.NoError(t, err)
	start := []string{"1.0/runner run/copilot_start_failed/initialize"}
	require.Equal(t, []errortriage.Issue{
		{Number: 4050, Groups: start},
		{Number: 4090, Groups: []string{"1.0/aggregate/aggregate_invalid_input/input"}},
		{Number: 4101, Open: true, Groups: start},
		{Number: 4102, Open: true},
		{Number: 4150, Open: true, Groups: start},
		{Number: 4160, Open: true},
	}, issues)

	item := func(number, state, body string) string {
		return `{"number":` + number + `,"state":"` + state + `","labels":[],"body":"` + body + `"}`
	}
	valid := "[" + item("1", "OPEN", "ok") + "]"
	atLimit := map[string]string{
		"max issues": "[" + strings.Repeat(item("1", "CLOSED", "")+",", errortriage.MaxIssues-1) + item("1", "CLOSED", "") + "]",
		"max body":   "[" + item("1", "OPEN", strings.Repeat("a", errortriage.MaxIssueBodyBytes)) + "]",
		"max index":  strings.Repeat(" ", errortriage.MaxIssueIndexBytes-len(valid)) + valid,
	}
	for name, index := range atLimit {
		_, err := errortriage.ParseIssueIndex([]byte(index))
		require.NoError(t, err, name)
	}
	for name, index := range map[string]string{
		"truncated":         `[{"number":1,`,
		"null index":        `null`,
		"missing body":      `[{"number":1,"state":"OPEN","labels":[]}]`,
		"null labels":       `[{"number":1,"state":"OPEN","labels":null,"body":""}]`,
		"unnamed label":     `[{"number":1,"state":"OPEN","labels":[{"id":"LA_1"}],"body":""}]`,
		"duplicate member":  `[{"number":1,"number":2,"state":"OPEN","labels":[],"body":""}]`,
		"zero number":       "[" + item("0", "OPEN", "") + "]",
		"fractional number": "[" + item("1.5", "OPEN", "") + "]",
		"unknown state":     "[" + item("1", "open", "") + "]",
		"too many issues":   "[" + item("1", "OPEN", "") + "," + atLimit["max issues"][1:],
		"oversized body":    "[" + item("1", "OPEN", strings.Repeat("a", errortriage.MaxIssueBodyBytes+1)) + "]",
		"oversized index":   " " + atLimit["max index"],
	} {
		_, err := errortriage.ParseIssueIndex([]byte(index))
		require.EqualError(t, err, "issue index is not a bounded gh issue list result", name)
	}
	_, err = errortriage.BuildPlan(errortriage.Snapshot{Groups: []errortriage.Group{{TaxonomyVersion: "9.9"}}}, nil)
	require.EqualError(t, err, "error groups snapshot names a group outside the taxonomy")
}
