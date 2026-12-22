package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/snapshot"
	"github.com/stretchr/testify/require"
)

func writeSnapshot(t *testing.T, dir, name string, snap snapshot.Snapshot) string {
	t.Helper()
	path := filepath.Join(dir, name)
	b, err := json.MarshalIndent(snap, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, b, 0o644))
	return path
}

func parseSnapshotForReplay(t *testing.T, snap snapshot.Snapshot) *snapshot.Snapshot {
	t.Helper()
	data, err := json.Marshal(snap)
	require.NoError(t, err)
	parsed, err := snapshot.ParseSnapshot(data, "replay test")
	require.NoError(t, err)
	return parsed
}

// makeSnap returns a minimal-but-valid 1.0 snapshot for testing.
func makeSnap(status models.Status, withInconsistentGrader bool, events ...models.ToolEvent) snapshot.Snapshot {
	s := snapshot.Snapshot{
		SchemaVersion: snapshot.CurrentSchemaVersion,
		Kind:          snapshot.Kind,
		WazaVersion:   "test",
		CreatedAt:     time.Now().UTC(),
		Task:          snapshot.SnapshotTask{TestID: "demo"},
		ToolEvents:    events,
		Result: snapshot.SnapshotResult{
			Status:      status,
			Validations: map[string]models.GraderResults{},
		},
		Env: snapshot.SnapshotEnv{AllowList: []string{}, Captured: map[string]string{}},
	}
	if withInconsistentGrader {
		s.Result.Validations["bad"] = models.GraderResults{
			Passed: true, Score: 0, Weight: 1,
		}
	} else {
		s.Result.Validations["good"] = models.GraderResults{
			Passed: true, Score: 1, Weight: 1,
		}
	}
	return s
}

func TestReplayModelReplayPasses(t *testing.T) {
	dir := t.TempDir()
	snap := makeSnap(models.StatusPassed, false,
		models.ToolEvent{Sequence: 1, Turn: 1, ToolName: "read_file"},
		models.ToolEvent{Sequence: 2, Turn: 1, ToolName: "write_file"},
	)
	path := writeSnapshot(t, dir, "snap.json", snap)

	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{path})

	require.NoError(t, cmd.Execute())
	require.Contains(t, out.String(), "OK model-replay")
}

func TestReplayHelpStatesUnsupportedLiveMode(t *testing.T) {
	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--help"})
	require.NoError(t, cmd.Execute())
	require.Contains(t, out.String(), "live          Unsupported; returns exit code 2.")
	require.Contains(t, out.String(), "No live replay behavior or delivery date is promised.")
	require.Contains(t, out.String(), "load / parse / snapshot IO / JSON output / unsupported or unknown mode error")
	require.Contains(t, out.String(), "only ordered tool names and arguments")
	require.NotContains(t, out.String(), "(planned)")
	require.Contains(t, cmd.Flags().Lookup("mode").Usage, "live (unsupported; exits 2)")
}

func TestReplayModelReplayDetectsInconsistency(t *testing.T) {
	dir := t.TempDir()
	snap := makeSnap(models.StatusPassed, true,
		models.ToolEvent{Sequence: 1, Turn: 1, ToolName: "x"},
	)
	path := writeSnapshot(t, dir, "snap.json", snap)

	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{path})

	err := cmd.Execute()
	require.Error(t, err)
	var exit *ExitCodeError
	require.True(t, errors.As(err, &exit))
	require.Equal(t, 1, exit.Code)
}

func TestReplayModelReplaySequenceDiagnostics(t *testing.T) {
	tests := []struct {
		name      string
		sequences []int
		wantKinds []string
		wantPass  bool
	}{
		{name: "ordered", sequences: []int{1, 2}, wantPass: true},
		{name: "reordered", sequences: []int{2, 1}, wantKinds: []string{"sequence_order"}},
		{name: "duplicate", sequences: []int{1, 1}, wantKinds: []string{"sequence_duplicate", "sequence_gap"}},
		{name: "gap", sequences: []int{1, 3}, wantKinds: []string{"sequence_gap"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := make([]models.ToolEvent, len(tt.sequences))
			for i, sequence := range tt.sequences {
				events[i].Sequence = sequence
			}
			original := append([]models.ToolEvent(nil), events...)
			snap := snapshot.Snapshot{ToolEvents: events}

			report := buildModelReplayReport(&snap, false)
			var gotKinds []string
			for _, issue := range report.Issues {
				gotKinds = append(gotKinds, issue.Kind)
			}
			require.Equal(t, tt.wantKinds, gotKinds)
			require.Equal(t, tt.wantPass, report.Pass)
			require.Equal(t, original, snap.ToolEvents)
		})
	}
}

func TestReplayModelReplayRejectsReorderedSequence(t *testing.T) {
	dir := t.TempDir()
	snap := makeSnap(models.StatusPassed, false,
		models.ToolEvent{Sequence: 2, Turn: 1, ToolName: "second"},
		models.ToolEvent{Sequence: 1, Turn: 1, ToolName: "first"},
	)
	path := writeSnapshot(t, dir, "snap.json", snap)

	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{path})

	err := cmd.Execute()
	require.Error(t, err)
	var exit *ExitCodeError
	require.True(t, errors.As(err, &exit))
	require.Equal(t, 1, exit.Code)
	require.Contains(t, out.String(), "sequence_order")
}

func TestReplayStrictStatusConsistencyUsesRecordedFinalValidations(t *testing.T) {
	failedValidation := map[string]models.GraderResults{
		"quality": {Name: "quality", Passed: false, Score: 0, Weight: 1},
	}
	tests := []struct {
		name        string
		status      models.Status
		validations map[string]models.GraderResults
		checkpoints []models.CheckpointOutcome
		strict      bool
		wantKinds   []string
	}{
		{name: "passed with failed validation", status: models.StatusPassed, validations: failedValidation, strict: true, wantKinds: []string{"status_inconsistency"}},
		{name: "passed with failed checkpoint", status: models.StatusPassed, checkpoints: []models.CheckpointOutcome{{AfterTurn: 2, Status: models.StatusFailed}}, strict: true, wantKinds: []string{"status_inconsistency"}},
		{name: "passed with checkpoint error", status: models.StatusPassed, checkpoints: []models.CheckpointOutcome{{AfterTurn: 2, Status: models.StatusError}}, strict: true, wantKinds: []string{"status_inconsistency"}},
		{name: "passed with skipped checkpoint", status: models.StatusPassed, checkpoints: []models.CheckpointOutcome{{AfterTurn: 2, Status: models.StatusSkipped}}, strict: true},
		{name: "missing validation evidence", status: models.StatusPassed, strict: true},
		{name: "failed status with failed validation", status: models.StatusFailed, validations: failedValidation, strict: true},
		{name: "skipped status", status: models.StatusSkipped, validations: failedValidation, strict: true},
		{name: "operational error status", status: models.StatusError, validations: failedValidation, strict: true},
		{name: "non-strict mode", status: models.StatusPassed, validations: failedValidation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := snapshot.Snapshot{
				Result: snapshot.SnapshotResult{
					Status:      tt.status,
					Validations: tt.validations,
				},
				Checkpoints: tt.checkpoints,
			}
			report := buildModelReplayReport(parseSnapshotForReplay(t, snap), tt.strict)
			var gotKinds []string
			for _, issue := range report.Issues {
				gotKinds = append(gotKinds, issue.Kind)
				if issue.Kind == "status_inconsistency" && issue.Grader != "" {
					require.Equal(t, "quality", issue.Grader)
				}
			}
			require.Equal(t, tt.wantKinds, gotKinds)
			require.Equal(t, len(tt.wantKinds) == 0, report.Pass)
		})
	}
}

func TestReplayStrictStatusDoesNotInferMissingPassedField(t *testing.T) {
	snap, err := snapshot.ParseSnapshot([]byte(`{"schemaVersion":"1.1","kind":"task-snapshot","result":{"status":"passed","validations":{"quality":{}}}}`), "missing-passed-test")
	require.NoError(t, err)

	report := buildModelReplayReport(snap, true)
	require.True(t, report.Pass)
	require.Empty(t, report.Issues)
}

func TestReplayStrictValidationDoesNotInferMissingScore(t *testing.T) {
	snap, err := snapshot.ParseSnapshot([]byte(`{"schemaVersion":"1.1","kind":"task-snapshot","result":{"status":"passed","validations":{"quality":{"passed":true,"weight":1}}}}`), "missing-score-test")
	require.NoError(t, err)

	report := buildModelReplayReport(snap, true)
	require.True(t, report.Pass)
	require.Empty(t, report.Issues)
}

func TestSnapshotWriterPreservesUnavailableValidationFields(t *testing.T) {
	tests := []struct {
		name        string
		snapshot    string
		field       string
		wantRaw     string
		wantPresent bool
	}{
		{
			name:        "omitted passed",
			snapshot:    `{"schemaVersion":"1.1","kind":"task-snapshot","task":{"testId":"task","runNumber":1},"result":{"status":"passed","validations":{"quality":{"score":0,"weight":1}}}}`,
			field:       "passed",
			wantPresent: false,
		},
		{
			name:        "null passed",
			snapshot:    `{"schemaVersion":"1.1","kind":"task-snapshot","task":{"testId":"task","runNumber":1},"result":{"status":"passed","validations":{"quality":{"passed":null,"score":0,"weight":1}}}}`,
			field:       "passed",
			wantRaw:     "null",
			wantPresent: true,
		},
		{
			name:        "omitted score",
			snapshot:    `{"schemaVersion":"1.1","kind":"task-snapshot","task":{"testId":"task","runNumber":1},"result":{"status":"passed","validations":{"quality":{"passed":true,"weight":1}}}}`,
			field:       "score",
			wantPresent: false,
		},
		{
			name:        "null score",
			snapshot:    `{"schemaVersion":"1.1","kind":"task-snapshot","task":{"testId":"task","runNumber":1},"result":{"status":"passed","validations":{"quality":{"passed":true,"score":null,"weight":1}}}}`,
			field:       "score",
			wantRaw:     "null",
			wantPresent: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := snapshot.ParseSnapshot([]byte(tt.snapshot), tt.name)
			require.NoError(t, err)
			path, err := snapshot.NewWriter(t.TempDir()).Write(parsed)
			require.NoError(t, err)
			data, err := os.ReadFile(path)
			require.NoError(t, err)

			var roundTrip struct {
				Result struct {
					Validations map[string]map[string]json.RawMessage `json:"validations"`
				} `json:"result"`
			}
			require.NoError(t, json.Unmarshal(data, &roundTrip))
			raw, present := roundTrip.Result.Validations["quality"][tt.field]
			require.Equal(t, tt.wantPresent, present)
			if tt.wantPresent {
				require.Equal(t, tt.wantRaw, string(raw))
			}

			reloaded, err := snapshot.ParseSnapshot(data, tt.name+"-round-trip")
			require.NoError(t, err)
			report := buildModelReplayReport(reloaded, true)
			require.True(t, report.Pass)
			require.Empty(t, report.Issues)
		})
	}
}

func TestReplayStrictConsistencyCLIUsesOnlyRecordedEvidence(t *testing.T) {
	tests := []struct {
		name      string
		snapshot  string
		wantIssue string
	}{
		{
			name:     "missing passed",
			snapshot: `{"schemaVersion":"1.1","kind":"task-snapshot","result":{"status":"passed","validations":{"quality":{"score":0,"weight":1}}}}`,
		},
		{
			name:     "missing score",
			snapshot: `{"schemaVersion":"1.1","kind":"task-snapshot","result":{"status":"passed","validations":{"quality":{"passed":true,"weight":1}}}}`,
		},
		{
			name:     "null passed",
			snapshot: `{"schemaVersion":"1.1","kind":"task-snapshot","result":{"status":"passed","validations":{"quality":{"passed":null,"score":0,"weight":1}}}}`,
		},
		{
			name:     "null score",
			snapshot: `{"schemaVersion":"1.1","kind":"task-snapshot","result":{"status":"passed","validations":{"quality":{"passed":true,"score":null,"weight":1}}}}`,
		},
		{
			name:      "explicit zero score",
			snapshot:  `{"schemaVersion":"1.1","kind":"task-snapshot","result":{"status":"passed","validations":{"quality":{"passed":true,"score":0,"weight":1}}}}`,
			wantIssue: "validation_inconsistency",
		},
		{
			name:      "out-of-order events",
			snapshot:  `{"schemaVersion":"1.1","kind":"task-snapshot","toolEvents":[{"sequence":2},{"sequence":1}],"result":{"status":"passed"}}`,
			wantIssue: "sequence_order",
		},
		{
			name:      "failed checkpoint",
			snapshot:  `{"schemaVersion":"1.1","kind":"task-snapshot","checkpoints":[{"after_turn":2,"status":"failed"}],"result":{"status":"passed"}}`,
			wantIssue: "status_inconsistency",
		},
		{
			name:      "error checkpoint",
			snapshot:  `{"schemaVersion":"1.1","kind":"task-snapshot","checkpoints":[{"after_turn":2,"status":"error"}],"result":{"status":"passed"}}`,
			wantIssue: "status_inconsistency",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "snapshot.json")
			require.NoError(t, os.WriteFile(path, []byte(tt.snapshot), 0o600))

			cmd := newReplayCommand()
			var out bytes.Buffer
			var stderr bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			cmd.SetArgs([]string{"--json", path})

			err := cmd.Execute()
			if tt.wantIssue == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				var exit *ExitCodeError
				require.True(t, errors.As(err, &exit))
				require.Equal(t, 1, exit.Code)
			}

			var report ModelReplayReport
			require.NoError(t, json.Unmarshal(out.Bytes(), &report))
			require.Equal(t, tt.wantIssue == "", report.Pass)
			if tt.wantIssue != "" {
				require.Len(t, report.Issues, 1)
				require.Equal(t, tt.wantIssue, report.Issues[0].Kind)
			} else {
				require.Empty(t, report.Issues)
			}
		})
	}
}

func TestReplayStrictStatusInconsistencyReturnsDivergence(t *testing.T) {
	dir := t.TempDir()
	snap := makeSnap(models.StatusPassed, false)
	snap.Result.Validations = map[string]models.GraderResults{
		"quality": {Name: "quality", Passed: false, Score: 0, Weight: 1},
	}
	path := writeSnapshot(t, dir, "snap.json", snap)

	cmd := newReplayCommand()
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{path, "--json"})

	err := cmd.Execute()
	require.Error(t, err)
	var exit *ExitCodeError
	require.True(t, errors.As(err, &exit))
	require.Equal(t, 1, exit.Code)
	var report ModelReplayReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	require.False(t, report.Pass)
	require.Len(t, report.Issues, 1)
	require.Equal(t, "status_inconsistency", report.Issues[0].Kind)
}

func TestReplayJSONOutput(t *testing.T) {
	dir := t.TempDir()
	snap := makeSnap(models.StatusPassed, false,
		models.ToolEvent{Sequence: 1, Turn: 1, ToolName: "x"},
	)
	path := writeSnapshot(t, dir, "snap.json", snap)

	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--json", path})
	require.NoError(t, cmd.Execute())

	var report ModelReplayReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	require.True(t, report.Pass)
	require.Equal(t, 1, report.ToolEvents)
	require.Equal(t, snapshot.ModeModelReplay, report.Mode)
}

func TestReplayBisectDetectsDivergence(t *testing.T) {
	dir := t.TempDir()
	a := makeSnap(models.StatusPassed, false,
		models.ToolEvent{Sequence: 1, Turn: 1, ToolName: "x"},
		models.ToolEvent{Sequence: 2, Turn: 1, ToolName: "y"},
	)
	b := makeSnap(models.StatusPassed, false,
		models.ToolEvent{Sequence: 1, Turn: 1, ToolName: "x"},
		models.ToolEvent{Sequence: 2, Turn: 1, ToolName: "z"},
	)
	pa := writeSnapshot(t, dir, "a.json", a)
	pb := writeSnapshot(t, dir, "b.json", b)

	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--bisect", pb, pa})
	err := cmd.Execute()
	require.Error(t, err)
	var exit *ExitCodeError
	require.True(t, errors.As(err, &exit))
	require.Equal(t, 1, exit.Code)
	require.Contains(t, out.String(), "DIVERGENCE in ordered tool names and arguments\nfirst divergent turn: 1\n")
}

func TestReplayBisectMatch(t *testing.T) {
	dir := t.TempDir()
	a := makeSnap(models.StatusPassed, false)
	b := makeSnap(models.StatusFailed, false)
	b.Task.TestID = "different-task"
	b.Result.FinalOutput = "different output"
	b.Result.Validations["good"] = models.GraderResults{Passed: false, Score: 0, Weight: 1}
	a.EvalID, b.EvalID = "before-run", "after-run"
	pa := writeSnapshot(t, dir, "a.json", a)
	pb := writeSnapshot(t, dir, "b.json", b)

	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{pa, "--bisect", pb})
	require.NoError(t, cmd.Execute())
	require.Equal(t, "OK ordered tool names and arguments match\n", out.String())

	out.Reset()
	cmd = newReplayCommand()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{pa, "--bisect", pb, "--json"})
	require.NoError(t, cmd.Execute())
	expected, err := json.Marshal(map[string]any{
		"match": true, "comparison_scope": "tool_names_and_arguments",
		"baseline": pa, "replayed": pb, "divergences": nil,
	})
	require.NoError(t, err)
	require.JSONEq(t, string(expected), out.String())
}

func TestReplayBisectJSONDivergence(t *testing.T) {
	first := models.ToolEvent{Sequence: 1, Turn: 1, ToolName: "read", Args: map[string]any{"path": "a"}}
	changed := first
	changed.Args = map[string]any{"path": "b"}
	tests := []struct {
		name  string
		left  []models.ToolEvent
		right []models.ToolEvent
		kind  snapshot.DivergenceKind
	}{
		{name: "arguments", left: []models.ToolEvent{first}, right: []models.ToolEvent{changed}, kind: snapshot.DivToolArgs},
		{name: "event count", right: []models.ToolEvent{first}, kind: snapshot.DivLengthMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			a := writeSnapshot(t, dir, "a.json", makeSnap(models.StatusPassed, false, tt.left...))
			b := writeSnapshot(t, dir, "b.json", makeSnap(models.StatusPassed, false, tt.right...))
			cmd := newReplayCommand()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{a, "--bisect", b, "--json"})
			var exit *ExitCodeError
			require.ErrorAs(t, cmd.Execute(), &exit)
			require.Equal(t, 1, exit.Code)

			var result struct {
				snapshot.CompareResult
				Scope string `json:"comparison_scope"`
				Turn  int    `json:"first_divergent_turn"`
			}
			require.NoError(t, json.Unmarshal(out.Bytes(), &result))
			require.False(t, result.Match)
			require.Equal(t, "tool_names_and_arguments", result.Scope)
			require.Equal(t, a, result.BaselinePath)
			require.Equal(t, b, result.ReplayedPath)
			require.Equal(t, 1, result.Turn)
			require.Len(t, result.Divergences, 1)
			require.Equal(t, tt.kind, result.Divergences[0].Kind)
			require.Zero(t, result.Divergences[0].FirstDivergentIndex)
		})
	}
}

func TestReplayRejectsIncompatibleMajor(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "snap.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"schemaVersion":"2.0","kind":"task-snapshot"}`), 0o644))

	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{path})
	err := cmd.Execute()
	require.Error(t, err)
	var exit *ExitCodeError
	require.True(t, errors.As(err, &exit))
	require.Equal(t, 2, exit.Code)
}

func TestReplayLiveModeNotImplemented(t *testing.T) {
	dir := t.TempDir()
	snap := makeSnap(models.StatusPassed, false)
	path := writeSnapshot(t, dir, "snap.json", snap)

	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--mode", "live", path})
	err := cmd.Execute()
	require.Error(t, err)
	var exit *ExitCodeError
	require.True(t, errors.As(err, &exit))
	require.Equal(t, 2, exit.Code)
}

func TestReplayRejectsNonSnapshotJSON(t *testing.T) {
	dir := t.TempDir()
	emptyPath := filepath.Join(dir, "empty.json")
	require.NoError(t, os.WriteFile(emptyPath, []byte(`{}`), 0o644))

	resultsPath := filepath.Join(dir, "results.json")
	require.NoError(t, os.WriteFile(resultsPath, []byte(`{"schemaVersion":"1.4","eval_id":"run-1","tasks":[]}`), 0o644))

	promptPath := filepath.Join(dir, "prompt.json")
	require.NoError(t, os.WriteFile(promptPath, []byte(`{"prompt":null}`), 0o644))
	envPath := filepath.Join(dir, "env.json")
	require.NoError(t, os.WriteFile(envPath, []byte(`{"env":{}}`), 0o644))

	realPath := writeSnapshot(t, dir, "real.json", makeSnap(models.StatusPassed, false))

	cases := []struct {
		name string
		args []string
	}{
		{name: "empty object", args: []string{emptyPath}},
		{name: "empty object json", args: []string{emptyPath, "--json"}},
		{name: "results file", args: []string{resultsPath}},
		{name: "real bisect empty", args: []string{realPath, "--bisect", emptyPath}},
		{name: "empty bisect empty", args: []string{emptyPath, "--bisect", emptyPath}},
		{name: "null prompt", args: []string{promptPath}},
		{name: "empty environment", args: []string{envPath}},
		{name: "null prompt on bisect left", args: []string{promptPath, "--bisect", realPath}},
		{name: "empty environment on bisect right", args: []string{realPath, "--bisect", envPath}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newReplayCommand()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			require.Error(t, err)
			var exit *ExitCodeError
			require.True(t, errors.As(err, &exit))
			require.Equal(t, 2, exit.Code)
			require.NotContains(t, out.String(), "OK")
			require.NotContains(t, out.String(), "snapshots match")
		})
	}
}

func TestReplayAcceptsLegacySnapshotWithoutKind(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "..", "internal", "testdata", "compatibility", "v1", "snapshot-1.0.json"))
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(fixture, &fields))
	require.JSONEq(t, `"task-snapshot"`, string(fields["kind"]))
	delete(fields, "kind")
	legacy, err := json.Marshal(fields)
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "legacy.json")
	require.NoError(t, os.WriteFile(path, legacy, 0o644))
	cmd := newReplayCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{path})
	require.NoError(t, cmd.Execute())
	require.Contains(t, out.String(), "OK model-replay")
}
