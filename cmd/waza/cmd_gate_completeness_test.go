package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	gateFailedTrials = `[{"run_number":1,"status":"failed"},{"run_number":2,"status":"failed"}]`
	gateFailedTask   = `{"test_id":"task-a","status":"failed","runs":` + gateFailedTrials + `}`
)

func runCompletenessGate(t *testing.T, fields, format string, flags ...string) (string, int) {
	t.Helper()
	dir := t.TempDir()
	baseline, candidate := filepath.Join(dir, "baseline.json"), filepath.Join(dir, "candidate.json")
	require.NoError(t, os.WriteFile(baseline, []byte(`{"summary":{"success_rate":0},"tasks":[`+gateFailedTask+`]}`), 0o600))
	body := fmt.Sprintf(`{"summary":{"success_rate":0},%s}`, fields)
	require.NoError(t, os.WriteFile(candidate, []byte(body), 0o600))
	cmd := newGateCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(append([]string{"--baseline", baseline, "--current", candidate, "--format", format}, flags...))
	code := gateExitCode(t, cmd.Execute())
	return out.String(), code
}

func TestGate_RequireComplete(t *testing.T) {
	const known = `"config":{"runs_per_test":2},`
	for _, tt := range []struct {
		name, fields, status, reason string
		expected, tasks, trials      int
	}{
		{"completed quality failure", known + `"tasks":[` + gateFailedTask + `]`, "complete", "", 2, 1, 2},
		{"trial error under passing task", known + `"tasks":[{"test_id":"a","status":"passed","runs":[{"run_number":1,"status":"error"},{"run_number":2,"status":"passed"}]}]`, "operational_failure", "task_or_trial_error", 2, 1, 2},
		{"empty execution", known + `"tasks":[]`, "incomplete_execution", "empty_execution", 2, 0, 0},
		{"omitted tasks", `"config":{"runs_per_test":2}`, "completeness_unavailable", "task_records_unavailable", 2, 0, 0},
		{"null tasks", known + `"tasks":null`, "completeness_unavailable", "task_records_unavailable", 2, 0, 0},
		{"explicit empty trials", known + `"tasks":[{"test_id":"a","status":"passed","runs":[]}]`, "incomplete_execution", "trial_coverage_mismatch", 2, 1, 0},
		{"trial deficit", known + `"tasks":[{"test_id":"a","status":"passed","runs":[{"run_number":1,"status":"passed"}]}]`, "incomplete_execution", "trial_coverage_mismatch", 2, 1, 1},
		{"oversupplied other task", known + `"tasks":[{"test_id":"a","status":"passed","runs":[{"run_number":1,"status":"passed"}]},{"test_id":"b","status":"passed","runs":[{"run_number":1,"status":"passed"},{"run_number":2,"status":"passed"},{"run_number":3,"status":"passed"}]}]`, "incomplete_execution", "trial_coverage_mismatch", 2, 2, 4},
		{"duplicate trial", known + `"tasks":[{"test_id":"a","status":"passed","runs":[{"run_number":1,"status":"passed"},{"run_number":1,"status":"passed"}]}]`, "incomplete_execution", "trial_coverage_mismatch", 2, 1, 2},
		{"duplicate task", known + `"tasks":[` + gateFailedTask + `,` + gateFailedTask + `]`, "incomplete_execution", "invalid_task_identity", 2, 2, 4},
		{"skipped trial", known + `"tasks":[{"test_id":"a","status":"passed","runs":[{"run_number":1,"status":"skipped"},{"run_number":2,"status":"passed"}]}]`, "incomplete_execution", "skipped_work", 2, 1, 2},
		{"partial result", known + `"metadata":{"incomplete":true},"tasks":[` + gateFailedTask + `]`, "incomplete_execution", "marked_incomplete", 2, 1, 2},
		{"trigger detail error", known + `"trigger_results":[{"error_msg":"private detail"}],"tasks":[` + gateFailedTask + `]`, "operational_failure", "trigger_error", 2, 1, 2},
		{"unknown expected count", `"config":{"runs_per_test":null},"tasks":[` + gateFailedTask + `]`, "completeness_unavailable", "expected_trials_unavailable", 0, 1, 2},
		{"unrecorded trials", known + `"tasks":[{"test_id":"a","status":"passed"}]`, "completeness_unavailable", "trial_records_unavailable", 2, 1, 0},
		{"unknown trial status", known + `"tasks":[{"test_id":"a","status":"passed","runs":[{"run_number":1},{"run_number":2,"status":"passed"}]}]`, "completeness_unavailable", "status_unavailable", 2, 1, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, code := runCompletenessGate(t, tt.fields, "json", "--require-complete")
			var report struct {
				Outcome      string `json:"outcome"`
				Completeness *struct {
					Status         string   `json:"status"`
					Reasons        []string `json:"reasons"`
					ObservedTasks  int      `json:"observed_tasks"`
					ObservedTrials int      `json:"observed_trials"`
					Expected       *int     `json:"expected_trials_per_task"`
				} `json:"operational_completeness"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &report))
			c := report.Completeness
			require.NotNil(t, c)
			require.Equal(t, tt.status, c.Status)
			require.Equal(t, tt.tasks, c.ObservedTasks)
			require.Equal(t, tt.trials, c.ObservedTrials)
			if tt.expected == 0 {
				require.Nil(t, c.Expected)
			} else {
				require.NotNil(t, c.Expected)
				require.Equal(t, tt.expected, *c.Expected)
			}
			if tt.reason == "" {
				require.Empty(t, c.Reasons)
				require.Equal(t, "pass", report.Outcome)
				require.Zero(t, code)
			} else {
				require.Contains(t, c.Reasons, tt.reason)
				require.Equal(t, tt.status, report.Outcome)
				require.Equal(t, 1, code)
				require.NotContains(t, out, "private detail")
			}
		})
	}
}

func TestGate_RequireCompleteRenderingAndPrecedence(t *testing.T) {
	const fields = `"config":{"runs_per_test":2},"tasks":[{"test_id":"a","golden":true,"status":"error","runs":[{"run_number":1,"status":"error"}]}]`
	for _, format := range []string{"human", "markdown", "github-actions"} {
		t.Run(format, func(t *testing.T) {
			summary := filepath.Join(t.TempDir(), "step-summary")
			t.Setenv("GITHUB_STEP_SUMMARY", summary)
			out, code := runCompletenessGate(t, fields, format, "--require-complete")
			require.Equal(t, 2, code)
			outputs := []string{out}
			if format == "github-actions" {
				require.Contains(t, out, "::error title=Waza operational completeness::")
				body, err := os.ReadFile(summary)
				require.NoError(t, err)
				outputs = append(outputs, string(body))
			}
			for _, rendered := range outputs {
				require.Regexp(t, `operational_failure: 1 task row\(s\), 1 trial record\(s\); 2 expected per task \(task_or_trial_error, trial_coverage_mismatch\)`, rendered)
			}
		})
	}
	out, code := runCompletenessGate(t, fields, "json", "--golden-must-pass=false")
	require.Zero(t, code)
	require.NotContains(t, out, `"operational_completeness"`)
}

func TestGate_RequireCompletePreservesQualityRegression(t *testing.T) {
	dir := t.TempDir()
	bp := writeRawGateFile(t, dir, "baseline.json", func(w map[string]any) {
		delete(w, "config")
	})
	cp := filepath.Join(dir, "current.json")
	result := `{"config":{"runs_per_test":2},"summary":{"success_rate":0},"tasks":[` + gateFailedTask + `]}`
	require.NoError(t, os.WriteFile(cp, []byte(result), 0o600))
	cmd := newGateCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--baseline", bp, "--current", cp, "--require-complete", "--format", "json"})
	require.Equal(t, 1, gateExitCode(t, cmd.Execute()))
	var report GateReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	require.Equal(t, "regression", report.Outcome)
	require.NotNil(t, report.OperationalCompleteness)
	require.Equal(t, "complete", report.OperationalCompleteness.Status)
}
