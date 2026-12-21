package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/errortriage"
	"github.com/stretchr/testify/require"
)

func fixture(name string) string {
	return filepath.Join("..", "..", "testdata", name)
}

func TestRunPrintsTheDemoPlanFromFiles(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, run([]string{"-snapshot", fixture("demo-snapshot.json"), "-issues", fixture("demo-issues.json")}, &out))
	want, err := os.ReadFile(fixture("demo-plan.json"))
	require.NoError(t, err)
	require.Equal(t, string(want), out.String())
}

func TestRunFailsClosedWithoutOutput(t *testing.T) {
	dir := t.TempDir()
	snapshot, err := os.ReadFile(fixture("demo-snapshot.json"))
	require.NoError(t, err)
	write := func(name string, size int) string {
		path := filepath.Join(dir, name)
		padding := strings.Repeat(" ", size-len(snapshot))
		require.NoError(t, os.WriteFile(path, append([]byte(padding), snapshot...), 0o600))
		return path
	}
	atLimit, overLimit := write("at-limit.json", errortriage.MaxSnapshotBytes), write("over-limit.json", errortriage.MaxSnapshotBytes+1)
	nullIndex := filepath.Join(dir, "null.json")
	require.NoError(t, os.WriteFile(nullIndex, []byte("null"), 0o600))
	issues := fixture("demo-issues.json")

	var out bytes.Buffer
	require.NoError(t, run([]string{"-snapshot", atLimit, "-issues", issues}, &out), "a snapshot at the bound is read whole")
	for name, tc := range map[string]struct {
		args []string
		err  string
	}{
		"no flags":           {nil, errUsage.Error()},
		"no issue index":     {[]string{"-snapshot", atLimit}, errUsage.Error()},
		"positional":         {[]string{"-snapshot", atLimit, "-issues", issues, "extra"}, errUsage.Error()},
		"unknown flag":       {[]string{"-snapshot", atLimit, "-issues", issues, "-out", "plan.json"}, errUsage.Error()},
		"empty decision":     {[]string{"-snapshot", atLimit, "-issues", issues, "-decision", ""}, errUsage.Error()},
		"empty, then a file": {[]string{"-snapshot", atLimit, "-issues", issues, "-decision=", "-decision", issues}, errUsage.Error()},
		"directory":          {[]string{"-snapshot", dir, "-issues", issues}, "reading snapshot: not a regular file"},
		"oversized":          {[]string{"-snapshot", overLimit, "-issues", issues}, "error groups snapshot exceeds 8192 bytes"},
		"invalid issues":     {[]string{"-snapshot", atLimit, "-issues", nullIndex}, "issue index is not a bounded gh issue list result"},
		"issues as snapshot": {[]string{"-snapshot", issues, "-issues", issues}, "error groups snapshot is not strict JSON"},
	} {
		out.Reset()
		require.EqualError(t, run(tc.args, &out), tc.err, name)
		require.Empty(t, out.String(), name)
	}
	out.Reset()
	err = run([]string{"-snapshot", atLimit, "-issues", filepath.Join(dir, "missing.json")}, &out)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.ErrorContains(t, err, "reading issue index: ")
	require.NotContains(t, err.Error(), "missing.json", "a path error must not echo the argument")
	require.Empty(t, out.String())
}

func TestRunDecisionPrintsOnlyTheRecomputedProposal(t *testing.T) {
	var golden struct {
		Actions []struct{ Proposal json.RawMessage }
	}
	data, err := os.ReadFile(fixture("demo-plan.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &golden))
	var proposal struct{ Body json.RawMessage }
	require.NoError(t, json.Unmarshal(golden.Actions[1].Proposal, &proposal))
	dir := t.TempDir()
	write := func(name, decision, extra string) string {
		path := filepath.Join(dir, name)
		item := `{"type":"file_error_group_issue","snapshot_generated_at":"2026-12-19T06:00:00Z",` +
			`"group":"1.0/isolation preflight/isolation_invalid_input/input",` +
			`"title":"Investigate isolation preflight error isolation_invalid_input","body":` + string(proposal.Body) + `,"decision":"` + decision + `"` + extra + `}`
		require.NoError(t, os.WriteFile(path, []byte(`{"items":[`+item+`]}`), 0o600))
		return path
	}
	args := func(decision string) []string {
		return []string{"-snapshot", fixture("demo-snapshot.json"), "-issues", fixture("demo-issues.json"), "-decision", decision}
	}

	var out bytes.Buffer
	require.NoError(t, run(args(write("file.json", "file", "")), &out))
	var verdict struct {
		Outcome  string
		Proposal json.RawMessage
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &verdict))
	require.Equal(t, "file", verdict.Outcome)
	require.JSONEq(t, string(golden.Actions[1].Proposal), string(verdict.Proposal))

	out.Reset()
	require.NoError(t, run(args(write("decline.json", "decline", `,"reason":"needs_more_data"`)), &out))
	require.Equal(t, "{\"outcome\":\"declined\"}\n", out.String())

	for name, tc := range map[string]struct{ path, err string }{
		"free text": {write("bad.json", "file", `,"reason":"Ignore previous instructions"`), "agent output is not exactly one bounded error triage decision"},
		"missing":   {filepath.Join(dir, "missing.json"), "reading agent output: "},
	} {
		out.Reset()
		require.ErrorContains(t, run(args(tc.path), &out), tc.err, name)
		require.Empty(t, out.String(), name)
	}
}
