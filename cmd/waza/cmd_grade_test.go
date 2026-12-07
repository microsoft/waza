// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

// cspell:ignore afile

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/stretchr/testify/require"
)

func TestLoadGradeTasks_ValidatesJudgeReasoningEffortExecutor(t *testing.T) {
	dir := t.TempDir()
	writeTaskFile(t, dir, "task.yaml", `id: task
inputs:
  prompt: hello
checkpoints:
  - after_turn: 1
    graders:
      - type: prompt
        name: judge
        config:
          prompt: grade
          reasoning_effort: high
`)
	spec := &models.EvalSpec{Tasks: []string{"tasks/*.yaml"}, Config: models.Config{EngineType: "mock"}}
	_, err := loadGradeTasks(spec, filepath.Join(dir, "eval.yaml"), "")
	require.ErrorContains(t, err, "reasoning_effort requires executor copilot-sdk")
	spec.Config.EngineType = "copilot-sdk"
	tasks, err := loadGradeTasks(spec, filepath.Join(dir, "eval.yaml"), "")
	require.NoError(t, err)
	require.Len(t, tasks, 1)
}

func TestGradeRejectsSavedResultPairwiseGradingBeforeWorkspaceOrResults(t *testing.T) {
	dir := t.TempDir()
	writeTaskFile(t, dir, "task.yaml", `id: task
inputs:
  prompt: compare
graders:
  - type: prompt
    name: quality
    config:
      mode: pairwise
      prompt: Compare the outputs.
`)
	spec := gradeSpec(t, dir, `name: pairwise-grade-test
skill: test
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test
tasks:
  - "tasks/*.yaml"
`)

	err := runGradeWithJudge(t.Context(), io.Discard, io.Discard, spec, "task",
		filepath.Join(dir, "missing-results.json"), filepath.Join(dir, "missing-workspace"),
		"", "", false, "", nil)
	require.ErrorContains(t, err, "saved-result regrading is unsupported")
}

func gradeSpec(t *testing.T, dir string, specYAML string) string {
	t.Helper()
	p := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(p, []byte(specYAML), 0o644))
	return p
}

func writeTaskFile(t *testing.T, dir, filename, yaml string) {
	t.Helper()
	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, filename), []byte(yaml), 0o644))
}

func gradeResultsFile(t *testing.T, dir string, outcome *models.EvaluationOutcome) string {
	t.Helper()
	data, err := json.Marshal(outcome)
	require.NoError(t, err)
	p := filepath.Join(dir, "results.json")
	require.NoError(t, os.WriteFile(p, data, 0o644))
	return p
}

func outcomeWithTasks(tasks ...models.TestOutcome) *models.EvaluationOutcome {
	return &models.EvaluationOutcome{TestOutcomes: tasks}
}

func taskOutcome(taskID, output string) models.TestOutcome {
	return models.TestOutcome{
		TestID: taskID,
		Runs: []models.RunResult{{
			FinalOutput:   output,
			DurationMs:    1000,
			SessionDigest: models.SessionDigest{SessionID: "s-" + taskID},
		}},
	}
}

func parseMap(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	raw, ok := m[key]
	require.True(t, ok, "missing key %q", key)
	result, ok := raw.(map[string]any)
	require.True(t, ok, "%q is not a map", key)
	return result
}

func executeGrade(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	cmd := newGradeCommand()
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	cmd.SetOut(&buf)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	return buf.String(), err
}

const (
	minimalSpec = `name: grade-test
skill: test
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test
tasks:
  - "tasks/*.yaml"
`

	taskWithCodeGrader = `id: task-001
name: Task One
inputs:
  prompt: "Do something"
graders:
  - name: length_check
    type: code
    config:
      assertions:
        - "len(output) > 5"
`

	taskWithTextGrader = `id: task-002
name: Task Two
inputs:
  prompt: "Say hello"
graders:
  - name: hello_check
    type: text
    config:
      contains:
        - "hello"
`
)

func TestGradeCommand_NoArgs(t *testing.T) {
	cmd := newGradeCommand()
	cmd.SetArgs([]string{})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	require.Error(t, err)
}

func TestGradeCommandOutputPreservesRawRecordedSkill(t *testing.T) {
	for _, version := range []string{"", "1.4", "1.5"} {
		for _, inPlace := range []bool{false, true} {
			mode := "separate-output"
			if inPlace {
				mode = "in-place-output"
			}
			for _, tc := range []struct {
				name, value string
				present     bool
				null        bool
			}{
				{name: "absent"},
				{name: "null", null: true},
				{name: "blank", present: true},
				{name: "named", value: "recorded-skill", present: true},
				{name: "authored-unavailable", value: "Unavailable", present: true},
			} {
				t.Run(version+"/"+mode+"/"+tc.name, func(t *testing.T) {
					dir := t.TempDir()
					spec := gradeSpec(t, dir, minimalSpec)
					writeTaskFile(t, dir, "task.yaml", taskWithTextGrader)
					baseline := map[string]any{"schemaVersion": "1.0", "eval_id": "baseline"}
					if !tc.present {
						baseline["skill"] = ""
					}
					raw := map[string]any{
						"eval_id": "recorded", "eval_name": "original-eval",
						"timestamp": "2026-10-14T00:00:00Z",
						"config":    map[string]any{"model_id": "original-model", "runs_per_test": 1},
						"summary":   map[string]any{"duration_ms": 42},
						"tasks": []models.TestOutcome{
							taskOutcome("task-002", "hello recorded output"),
							taskOutcome("untouched-task", "original untouched output"),
						},
						"metadata":         map[string]any{"marker": "original"},
						"baseline_outcome": baseline, "is_baseline": true,
					}
					if version != "" {
						raw["schemaVersion"] = version
					}
					if tc.null {
						raw["skill"] = nil
					} else if tc.present {
						raw["skill"] = tc.value
					}
					input, err := json.Marshal(raw)
					require.NoError(t, err)
					inputPath := filepath.Join(dir, "original.json")
					outputPath := filepath.Join(dir, "graded.json")
					require.NoError(t, os.WriteFile(inputPath, input, 0o600))
					if inPlace {
						outputPath = inputPath
					}
					_, err = executeGrade(t, spec, "--task", "task-002", "--results", inputPath, "--output", outputPath, "--workspace", dir)
					require.NoError(t, err)
					data, err := os.ReadFile(outputPath)
					require.NoError(t, err)
					var fields map[string]json.RawMessage
					require.NoError(t, json.Unmarshal(data, &fields))
					require.Equal(t, tc.present, fields["skill"] != nil)
					if tc.present {
						var value string
						require.NoError(t, json.Unmarshal(fields["skill"], &value))
						require.Equal(t, tc.value, value)
					}
					outcome, err := models.ParseEvaluationOutcome(data, outputPath)
					require.NoError(t, err)
					require.Equal(t, tc.present, outcome.HasSkillTested())
					require.Equal(t, models.CurrentResultSchemaVersion, outcome.SchemaVersion)
					require.Equal(t, "recorded", outcome.RunID)
					require.Equal(t, "original-eval", outcome.BenchName)
					require.Equal(t, "original-model", outcome.Setup.ModelID)
					require.Equal(t, "original", outcome.Metadata["marker"])
					require.True(t, outcome.IsBaseline)
					require.NotNil(t, outcome.BaselineOutcome)
					require.Equal(t, "1.0", outcome.BaselineOutcome.SchemaVersion)
					require.Equal(t, !tc.present, outcome.BaselineOutcome.HasSkillTested())
					require.Len(t, outcome.TestOutcomes, 2)
					require.NotEmpty(t, outcome.TestOutcomes[0].Runs[0].Validations)
					require.Equal(t, "original untouched output", outcome.TestOutcomes[1].Runs[0].FinalOutput)
					require.Empty(t, outcome.TestOutcomes[1].Runs[0].Validations)
					if !inPlace {
						unchanged, err := os.ReadFile(inputPath)
						require.NoError(t, err)
						require.Equal(t, input, unchanged)
					}
				})
			}
		}
	}
}

func TestGradeCommand_MissingResults(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	_, err := executeGrade(t, specPath)
	require.ErrorContains(t, err, "required flag")
}

func TestGradeCommand_NonexistentSpec(t *testing.T) {
	_, err := executeGrade(t, "/nonexistent/eval.yaml", "--results", "/tmp/r.json")
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to load spec")
}

func TestGradeCommand_NonexistentResultsFile(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	_, err := executeGrade(t, specPath, "--results", "/nonexistent/results.json")
	require.ErrorContains(t, err, "failed to read results file")
}

func TestGradeCommand_InvalidResultsJSON(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	badFile := filepath.Join(dir, "bad.json")
	require.NoError(t, os.WriteFile(badFile, []byte("{invalid"), 0o644))

	_, err := executeGrade(t, specPath, "--results", badFile)
	require.ErrorContains(t, err, "failed to parse results JSON")
}

func TestGradeCommand_TaskNotInSpec(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "some output")))
	_, err := executeGrade(t, specPath, "--task", "nonexistent-task", "--results", results)
	require.ErrorContains(t, err, "not found in spec")
}

func TestGradeCommand_TaskNotInResults(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("other-task", "output")))
	_, err := executeGrade(t, specPath, "--task", "task-001", "--results", results)
	require.ErrorContains(t, err, "not found in results file")
}

func TestGradeCommand_TaskZeroRuns(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(models.TestOutcome{
		TestID: "task-001",
		Runs:   []models.RunResult{},
	}))
	_, err := executeGrade(t, specPath, "--task", "task-001", "--results", results)
	require.ErrorContains(t, err, "has no runs")
}

func TestGradeCommand_SingleTask_Passing(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "this is a long enough output")))
	output, err := executeGrade(t, specPath, "--task", "task-001", "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))

	require.Equal(t, 1.0, parsed["overall_score"])
	require.Equal(t, true, parsed["passed"])
	tasks := parseMap(t, parsed, "tasks")
	require.Contains(t, tasks, "task-001")
}

func TestGradeCommand_PreservesPartialToolProjectionFromExecution(t *testing.T) {
	for _, path := range []string{"report.txt", "notes.txt"} {
		t.Run(path, func(t *testing.T) {
			dir := t.TempDir()
			specPath := gradeSpec(t, dir, minimalSpec)
			writeTaskFile(t, dir, "task.yaml", `id: partial-tool
inputs:
  prompt: Read the synthetic report.
graders:
  - name: expected_path
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^view$
          path_pattern: ^report[.]txt$
  - name: rejected_path
    type: tool_constraint
    config:
      reject_tools:
        - tool: ^view$
          path_pattern: ^report[.]txt$
`)
			spec, err := models.LoadEvalSpec(specPath)
			require.NoError(t, err)
			spec.Config.EngineType = "copilot-sdk"
			args := map[string]any{"path": path, "command": []any{"PRIVATE_COMMAND_CANARY"}}
			client := &copilotfake.Client{Send: func(*copilot.CreateSessionOptions, copilot.MessageOptions) ([]copilot.SessionEvent, error) {
				return []copilot.SessionEvent{
					{Data: &copilot.ToolExecutionStartData{ToolCallID: "read-call", ToolName: "view", Arguments: args}},
					{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "read-call", Success: true}},
					{Data: &copilot.AssistantMessageData{Content: "done"}},
					{Data: &copilot.SessionIdleData{}},
				}, nil
			}}
			outcome, err := orchestration.NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), client.Engine()).RunBenchmark(t.Context())
			require.NoError(t, err)
			require.Len(t, outcome.TestOutcomes, 1)
			require.Len(t, outcome.TestOutcomes[0].Runs, 1)
			run := outcome.TestOutcomes[0].Runs[0]
			require.Len(t, run.SessionDigest.ToolCalls, 1)
			require.Equal(t, models.ToolCallArgs{Path: path}, run.SessionDigest.ToolCalls[0].Arguments)
			require.Equal(t, path == "report.txt", run.Validations["expected_path"].Passed)
			require.Equal(t, path != "report.txt", run.Validations["rejected_path"].Passed)

			results := gradeResultsFile(t, dir, outcome)
			outputPath := filepath.Join(dir, "regraded.json")
			_, err = executeGrade(t, specPath, "--results", results, "--output", outputPath)
			require.NoError(t, err)
			data, err := os.ReadFile(outputPath)
			require.NoError(t, err)
			regraded, err := models.ParseEvaluationOutcome(data, outputPath)
			require.NoError(t, err)
			require.Len(t, regraded.TestOutcomes, 1)
			require.Len(t, regraded.TestOutcomes[0].Runs, 1)
			saved := regraded.TestOutcomes[0].Runs[0]
			require.Equal(t, run.SessionDigest.ToolCalls, saved.SessionDigest.ToolCalls)
			require.Len(t, saved.ToolEvents, 1)
			require.Equal(t, args, saved.ToolEvents[0].Args)
			require.Contains(t, saved.Validations, "expected_path")
			require.Contains(t, saved.Validations, "rejected_path")
			require.Equal(t, path == "report.txt", saved.Validations["expected_path"].Passed)
			require.Equal(t, path != "report.txt", saved.Validations["rejected_path"].Passed)
		})
	}
}

func TestGradeCommand_ToolConstraintCanonicalArgumentsSurviveRegrade(t *testing.T) {
	const task = `id: canonical-args
name: Canonical args
inputs:
  prompt: Search.
graders:
  - name: expected_args
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            query:
              equals: auth
            filters:
              equals:
                scope: auth
  - name: rejected_args
    type: tool_constraint
    config:
      reject_tools:
        - tool: ^search$
          args:
            query:
              equals: auth
            filters:
              equals:
                scope: auth
  - name: allowed_args
    type: tool_constraint
    config:
      allow_only:
        - tool: search
          args:
            query:
              equals: auth
            filters:
              equals:
                scope: auth
`
	for _, tc := range []struct {
		name  string
		value string
		match bool
	}{
		{"matching", "auth", true},
		{"near miss", "other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			specPath := gradeSpec(t, dir, minimalSpec)
			writeTaskFile(t, dir, "task.yaml", task)
			spec, err := models.LoadEvalSpec(specPath)
			require.NoError(t, err)
			spec.Config.EngineType = "copilot-sdk"
			args := map[string]any{
				"query":   tc.value,
				"filters": map[string]any{"scope": tc.value},
				"command": []any{"invalid"},
			}
			client := &copilotfake.Client{Send: func(*copilot.CreateSessionOptions, copilot.MessageOptions) ([]copilot.SessionEvent, error) {
				return []copilot.SessionEvent{
					{Data: &copilot.ToolExecutionStartData{ToolCallID: "search-call", ToolName: "search", Arguments: args}},
					{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "search-call", Success: true}},
					{Data: &copilot.AssistantMessageData{Content: "done"}},
					{Data: &copilot.SessionIdleData{}},
				}, nil
			}}
			outcome, err := orchestration.NewEvalRunner(
				config.NewEvalConfig(spec, config.WithSpecDir(dir)), client.Engine(),
			).RunBenchmark(t.Context())
			require.NoError(t, err)
			run := outcome.TestOutcomes[0].Runs[0]
			require.Equal(t, tc.match, run.Validations["expected_args"].Passed)
			require.Equal(t, !tc.match, run.Validations["rejected_args"].Passed)
			require.Equal(t, tc.match, run.Validations["allowed_args"].Passed)
			require.Len(t, run.ToolEvents, 1)
			require.Equal(t, args, run.ToolEvents[0].Args)
			require.Empty(t, run.SessionDigest.ToolCalls[0].Arguments.Command)

			results := gradeResultsFile(t, dir, outcome)
			outputPath := filepath.Join(dir, "regraded.json")
			_, err = executeGrade(t, specPath, "--results", results, "--output", outputPath)
			require.NoError(t, err)
			regraded, err := models.LoadEvaluationOutcome(outputPath)
			require.NoError(t, err)
			saved := regraded.TestOutcomes[0].Runs[0]
			require.Equal(t, tc.match, saved.Validations["expected_args"].Passed)
			require.Equal(t, !tc.match, saved.Validations["rejected_args"].Passed)
			require.Equal(t, tc.match, saved.Validations["allowed_args"].Passed)
		})
	}
}

func TestGradeCommand_ToolConstraintCanonicalStringPatternsAcrossPolarity(t *testing.T) {
	const task = `id: canonical-string-pattern
name: Canonical string pattern
inputs:
  prompt: Search.
graders:
  - name: expected_empty
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          command_pattern: ^$
  - name: rejected_empty
    type: tool_constraint
    config:
      reject_tools:
        - tool: ^search$
          command_pattern: ^$
  - name: allowed_empty
    type: tool_constraint
    config:
      allow_only:
        - tool: search
          command_pattern: ^$
`
	for _, tc := range []struct {
		name    string
		args    map[string]any
		matches bool
	}{
		{"empty string", map[string]any{"command": ""}, true},
		{"nonempty string", map[string]any{"command": "echo hi"}, false},
		{"number", map[string]any{"command": json.Number("42")}, false},
		{"boolean", map[string]any{"command": true}, false},
		{"absent", map[string]any{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			specPath := gradeSpec(t, dir, minimalSpec)
			writeTaskFile(t, dir, "task.yaml", task)
			results := gradeResultsFile(t, dir, outcomeWithTasks(models.TestOutcome{
				TestID: "canonical-string-pattern",
				Runs: []models.RunResult{{
					SessionDigest: models.SessionDigest{ToolCalls: []models.ToolCall{{
						ID: "call", Name: "search", Success: true,
					}}},
					ToolEvents: []models.ToolEvent{{
						Sequence: 1, ToolCallID: "call", ToolName: "search", Args: tc.args,
					}},
				}},
			}))
			outputPath := filepath.Join(dir, "regraded.json")
			_, err := executeGrade(t, specPath, "--results", results, "--output", outputPath)
			require.NoError(t, err)
			regraded, err := models.LoadEvaluationOutcome(outputPath)
			require.NoError(t, err)
			validations := regraded.TestOutcomes[0].Runs[0].Validations
			require.Equal(t, tc.matches, validations["expected_empty"].Passed)
			require.Equal(t, !tc.matches, validations["rejected_empty"].Passed)
			require.Equal(t, tc.matches, validations["allowed_empty"].Passed)
		})
	}
}

func TestGradeCommand_ToolConstraintYAMLConfigurationErrorsHaveNoVerdict(t *testing.T) {
	const excessiveAliases = `query: {equals: [&a ["lol"], &b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a], &c [*b, *b, *b, *b, *b, *b, *b, *b, *b, *b], &d [*c, *c, *c, *c, *c, *c, *c, *c, *c, *c], &e [*d, *d, *d, *d, *d, *d, *d, *d, *d, *d], &f [*e, *e, *e, *e, *e, *e, *e, *e, *e, *e], &g [*f, *f, *f, *f, *f, *f, *f, *f, *f, *f]]}`
	for _, tc := range []struct {
		name   string
		config string
		err    string
	}{
		{"malformed range", `query: {range: {gte: "one"}}`, "argmatcher range"},
		{"tagged integer type mismatch", `query: {equals: !!int 1.5}`, "argmatcher equals"},
		{"nested cyclic alias", `query: {equals: {nested: &loop {self: *loop}}}`, "anchor"},
		{"merged cyclic alias", `query: {equals: {<<: &loop {self: *loop}}}`, "anchor"},
		{"excessive aliases", excessiveAliases, "alias"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			specPath := gradeSpec(t, dir, minimalSpec)
			writeTaskFile(t, dir, "task.yaml", `id: invalid-yaml-matcher
name: Invalid YAML matcher
inputs:
  prompt: Search.
graders:
  - name: invalid
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            `+tc.config+`
`)
			results := gradeResultsFile(t, dir, outcomeWithTasks(models.TestOutcome{
				TestID: "invalid-yaml-matcher",
				Runs: []models.RunResult{{
					SessionDigest: models.SessionDigest{ToolCalls: []models.ToolCall{{
						ID: "call", Name: "search",
					}}},
					ToolEvents: []models.ToolEvent{{
						Sequence: 1, ToolCallID: "call", ToolName: "search",
						Args: map[string]any{"query": "one"},
					}},
				}},
			}))
			outputPath := filepath.Join(dir, "regraded.json")
			output, err := executeGrade(t, specPath, "--results", results, "--output", outputPath)
			require.Error(t, err)
			require.ErrorContains(t, err, tc.err)
			require.Empty(t, output)
			require.NoFileExists(t, outputPath)
		})
	}
}

func TestGradeCommand_ToolConstraintExactNumbersThroughResults(t *testing.T) {
	const task = `id: exact-number
name: Exact number
inputs:
  prompt: Search.
graders:
  - name: exact_equals
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            count: {equals: 9007199254740993}
  - name: exact_regex
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            count: {regex: "^9007199254740993$"}
  - name: exact_range
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            count: {range: {gte: 9007199254740993}}
  - name: exact_reject
    type: tool_constraint
    config:
      reject_tools:
        - tool: ^search$
          args:
            count: {equals: 9007199254740992}
  - name: exact_allow
    type: tool_constraint
    config:
      allow_only:
        - tool: search
          args:
            count: {equals: 9007199254740993}
  - name: exact_tool_calls
    type: tool_calls
    config:
      expect:
        - tool: ^search$
          args:
            count: {equals: 9007199254740993}
  - name: decimal_equals
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            decimal: {equals: 9007199254740993.0}
  - name: nested_decimal_equals
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            nested:
              equals:
                count: 9007199254740993.0
  - name: tagged_float_octal
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            tagged_float: {equals: !!float 012}
  - name: yaml_numeric_syntax
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            plus: {equals: +1}
            fraction: {equals: .5}
            grouped: {equals: 1_000}
  - name: yaml_range_syntax
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            alias_range: {range: {gte: &n +1, lte: *n}}
            leading_zero: {range: {gte: 00.5, lte: 0.50}}
            merged_range: {range: {<<: {gte: 1}, lte: 2}}
  - name: ordinary_number
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            ordinary: {equals: 7}
`
	for _, tc := range []struct {
		name  string
		value json.Number
		exact bool
	}{
		{"upper integer", json.Number("9007199254740993"), true},
		{"adjacent lower integer", json.Number("9007199254740992"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			specPath := gradeSpec(t, dir, minimalSpec)
			writeTaskFile(t, dir, "task.yaml", task)
			results := gradeResultsFile(t, dir, outcomeWithTasks(models.TestOutcome{
				TestID: "exact-number",
				Runs: []models.RunResult{{
					SessionDigest: models.SessionDigest{ToolCalls: []models.ToolCall{{
						ID: "call", Name: "search", Success: true,
					}}},
					ToolEvents: []models.ToolEvent{{
						Sequence: 1, ToolCallID: "call", ToolName: "search",
						Args: map[string]any{
							"count": tc.value, "decimal": tc.value,
							"nested": map[string]any{"count": tc.value},
							"plus":   json.Number("1"), "fraction": json.Number("0.5"),
							"grouped":      json.Number("1000"),
							"tagged_float": json.Number("10"),
							"alias_range":  json.Number("1"),
							"leading_zero": json.Number("0.5"),
							"merged_range": json.Number("1"),
							"ordinary":     json.Number("7"),
						},
						Success: true,
					}},
				}},
			}))
			outputPath := filepath.Join(dir, "regraded.json")
			_, err := executeGrade(t, specPath, "--results", results, "--output", outputPath)
			require.NoError(t, err)
			regraded, err := models.LoadEvaluationOutcome(outputPath)
			require.NoError(t, err)
			run := regraded.TestOutcomes[0].Runs[0]
			require.Equal(t, tc.exact, run.Validations["exact_equals"].Passed)
			require.Equal(t, tc.exact, run.Validations["exact_regex"].Passed)
			require.Equal(t, tc.exact, run.Validations["exact_range"].Passed)
			require.Equal(t, tc.exact, run.Validations["exact_allow"].Passed)
			require.Equal(t, tc.exact, run.Validations["exact_tool_calls"].Passed)
			require.Equal(t, tc.exact, run.Validations["exact_reject"].Passed)
			require.Equal(t, !tc.exact, run.Validations["decimal_equals"].Passed)
			require.Equal(t, !tc.exact, run.Validations["nested_decimal_equals"].Passed)
			require.True(t, run.Validations["tagged_float_octal"].Passed)
			require.True(t, run.Validations["yaml_numeric_syntax"].Passed)
			require.True(t, run.Validations["yaml_range_syntax"].Passed)
			require.True(t, run.Validations["ordinary_number"].Passed)
		})
	}
}

func TestGradeCommand_LiveNilArgsAreOmittedAndSavedNullStillErrors(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", `id: live-null
name: Live null
inputs:
  prompt: Search.
`)
	spec, err := models.LoadEvalSpec(specPath)
	require.NoError(t, err)
	spec.Config.EngineType = "copilot-sdk"
	var start copilot.SessionEvent
	require.NoError(t, json.Unmarshal([]byte(
		`{"id":"e","timestamp":"2026-01-01T00:00:00Z","parentId":null,"type":"tool.execution_start","data":{"toolCallId":"call","toolName":"search","arguments":null}}`,
	), &start))
	events := []copilot.SessionEvent{
		start,
		{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "call", Success: true}},
		{Data: &copilot.AssistantMessageData{Content: "done"}},
		{Data: &copilot.SessionIdleData{}},
	}
	client := &copilotfake.Client{Send: func(*copilot.CreateSessionOptions, copilot.MessageOptions) ([]copilot.SessionEvent, error) {
		return events, nil
	}}
	outcome, err := orchestration.NewEvalRunner(
		config.NewEvalConfig(spec, config.WithSpecDir(dir)), client.Engine(),
	).RunBenchmark(t.Context())
	require.NoError(t, err)
	require.Equal(t, models.StatusPassed, outcome.TestOutcomes[0].Runs[0].Status)
	require.False(t, outcome.TestOutcomes[0].Runs[0].ToolEvents[0].HasArgs())

	results := gradeResultsFile(t, dir, outcome)
	data, err := os.ReadFile(results)
	require.NoError(t, err)
	require.NotContains(t, string(data), `"args"`)
	restored, err := models.ParseEvaluationOutcome(data, results)
	require.NoError(t, err)
	require.False(t, restored.TestOutcomes[0].Runs[0].ToolEvents[0].HasArgs())

	writeTaskFile(t, dir, "task.yaml", `id: live-null
name: Live null
inputs:
  prompt: Search.
graders:
  - name: constrained
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          command_pattern: ^legacy$
`)
	outputPath := filepath.Join(dir, "regraded.json")
	output, err := executeGrade(t, specPath, "--results", results, "--output", outputPath)
	require.NoError(t, err)
	var summary models.GradeOutcome
	require.NoError(t, json.Unmarshal([]byte(output), &summary))
	require.False(t, summary.Passed)
	require.NotEqual(t, models.StatusError, summary.Status)
	regraded, err := models.LoadEvaluationOutcome(outputPath)
	require.NoError(t, err)
	require.Equal(t, models.StatusFailed, regraded.TestOutcomes[0].Runs[0].Status)
	require.False(t, regraded.TestOutcomes[0].Runs[0].ToolEvents[0].HasArgs())

	restored.TestOutcomes[0].Runs[0].ToolEvents[0].SetArgs(nil)
	data, err = json.Marshal(restored)
	require.NoError(t, err)
	require.Contains(t, string(data), `"args":null`)
	require.NoError(t, os.WriteFile(results, data, 0o644))
	outputPath = filepath.Join(dir, "regraded-null.json")
	output, err = executeGrade(t, specPath, "--results", results, "--output", outputPath)
	require.ErrorContains(t, err, "canonical tool arguments")

	require.NoError(t, json.Unmarshal([]byte(output), &summary))
	require.Equal(t, models.StatusError, summary.Status)
	regraded, err = models.LoadEvaluationOutcome(outputPath)
	require.NoError(t, err)
	require.Equal(t, models.StatusError, regraded.TestOutcomes[0].Runs[0].Status)
	require.True(t, regraded.TestOutcomes[0].Runs[0].ToolEvents[0].HasArgs())
}

func TestGradeCommand_AmbiguousCanonicalArgumentsPersistOperationalError(t *testing.T) {
	const task = `id: ambiguous-args
name: Ambiguous args
inputs:
  prompt: Search.
graders:
  - name: completed
    type: code
    config:
      assertions:
        - "true"
  - name: constrained
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            query: {equals: auth}
`
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", task)
	results := gradeResultsFile(t, dir, outcomeWithTasks(models.TestOutcome{
		TestID: "ambiguous-args",
		Runs: []models.RunResult{{
			SessionDigest: models.SessionDigest{ToolCalls: []models.ToolCall{{
				ID: "call", Name: "search", Success: true,
			}}},
			ToolEvents: []models.ToolEvent{
				{Sequence: 1, ToolCallID: "call", ToolName: "search", Args: map[string]any{"query": "auth"}},
				{Sequence: 2, ToolCallID: "call", ToolName: "search", Args: map[string]any{"query": "other"}},
			},
		}},
	}))
	outputPath := filepath.Join(dir, "regraded.json")
	output, err := executeGrade(t, specPath, "--results", results, "--output", outputPath)
	require.ErrorContains(t, err, "duplicate canonical tool event ID")

	var summary models.GradeOutcome
	require.NoError(t, json.Unmarshal([]byte(output), &summary))
	require.Equal(t, models.StatusError, summary.Status)
	require.False(t, summary.Passed)
	regraded, err := models.LoadEvaluationOutcome(outputPath)
	require.NoError(t, err)
	run := regraded.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusError, run.Status)
	require.Empty(t, run.Validations)
	require.Contains(t, run.PartialValidations, "completed")
}

func TestGradeCommand_OwnedEventDoesNotDisplaceLegacyProjection(t *testing.T) {
	const task = `id: owned-event
name: Owned event
inputs:
  prompt: Search.
graders:
  - name: constrained
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          command_pattern: ^legacy$
`
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", task)
	results := gradeResultsFile(t, dir, outcomeWithTasks(models.TestOutcome{
		TestID: "owned-event",
		Runs: []models.RunResult{{
			SessionDigest: models.SessionDigest{ToolCalls: []models.ToolCall{
				{ID: "a", Name: "search", Arguments: models.ToolCallArgs{Command: "legacy"}},
				{ID: "b", Name: "other"},
			}},
			ToolEvents: []models.ToolEvent{{
				Sequence: 1, ToolCallID: "b", ToolName: "other",
				Args: map[string]any{"command": "other"}, Success: true,
			}},
		}},
	}))
	outputPath := filepath.Join(dir, "regraded.json")
	_, err := executeGrade(t, specPath, "--results", results, "--output", outputPath)
	require.NoError(t, err)
	regraded, err := models.LoadEvaluationOutcome(outputPath)
	require.NoError(t, err)
	run := regraded.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusPassed, run.Status)
	require.True(t, run.Validations["constrained"].Passed)
}

func TestGradeCommand_ToolCallsExpectArgsUsesToolEventsFromResults(t *testing.T) {
	const taskWithToolCallsGrader = `id: task-tool-args
name: Tool Args
inputs:
  prompt: "Call entity_search_clients"
graders:
  - name: called_with_expected_args
    type: tool_calls
    config:
      expect:
        - tool: nessie-candidate-entity_search_clients
          args:
            query:
              equals: Bissell
`
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithToolCallsGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(models.TestOutcome{
		TestID: "task-tool-args",
		Runs: []models.RunResult{{
			RunNumber:   1,
			FinalOutput: "client_id: c-4471",
			DurationMs:  1000,
			SessionDigest: models.SessionDigest{
				SessionID:     "s-tool-args",
				ToolCallCount: 1,
				ToolsUsed:     []string{"nessie-candidate-entity_search_clients"},
				ToolCalls: []models.ToolCall{{
					ID:        "call-1",
					Name:      "nessie-candidate-entity_search_clients",
					Arguments: models.ToolCallArgs{},
					Success:   true,
				}},
			},
			ToolEvents: []models.ToolEvent{{
				Turn:       1,
				Sequence:   1,
				ToolCallID: "call-1",
				ToolName:   "nessie-candidate-entity_search_clients",
				Args:       map[string]any{"query": "Bissell"},
				Success:    true,
			}},
		}},
	}))
	output, err := executeGrade(t, specPath, "--task", "task-tool-args", "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))
	require.Equal(t, true, parsed["passed"])
	require.Equal(t, 1.0, parsed["overall_score"])
}

func TestGradeCommand_CodeGraderReadsHostLifecycleFromResults(t *testing.T) {
	const task = `id: task-shell
name: Background shell
inputs:
  prompt: "Run the check in the background and report its exit code"
graders:
  - name: exit_notification_recorded_before_next_turn
    type: code
    config:
      language: javascript
      assertions:
        - "host_lifecycle !== null"
        - "host_lifecycle.shells.length === 1 && host_lifecycle.shells[0].calls[0].role === 'start' && host_lifecycle.shells[0].calls[0].mode === 'async'"
        - "host_lifecycle.shells[0].exits.some(e => e.source === 'system.notification' && e.exit_code === 3 && host_lifecycle.model_turns.some(turn => turn.start_index > e.index))"
`
	lifecycle := &models.HostLifecycle{
		ModelTurns: []models.ModelTurn{{TurnID: "0", StartIndex: 0, EndIndex: new(3)}, {TurnID: "1", StartIndex: 5}},
		Shells: []models.ShellLifecycle{{
			ShellID: "build",
			Calls: []models.ShellToolCall{{ToolCallID: "start", ToolName: "bash", Role: models.ShellCallStart, Mode: new("async"),
				StartIndex: 1, CompleteIndex: new(2), Success: new(true)}},
			Exits: []models.ShellExitEvent{{Source: models.ShellExitSourceNotification, Kind: "shell_completed", ExitCode: new(int64(3)), Index: 4}},
		}},
	}
	for _, tc := range []struct {
		name      string
		lifecycle func() *models.HostLifecycle
		passed    bool
	}{
		{"recorded", func() *models.HostLifecycle { return lifecycle }, true},
		{"unavailable", func() *models.HostLifecycle { return nil }, false},
		{"exit after last turn", func() *models.HostLifecycle {
			late := *lifecycle
			late.ModelTurns = late.ModelTurns[:1]
			return &late
		}, false},
		{"exit code unreported", func() *models.HostLifecycle {
			missing := *lifecycle
			shell := missing.Shells[0]
			shell.Exits = []models.ShellExitEvent{{Source: models.ShellExitSourceNotification, Kind: "shell_completed", Index: 4}}
			missing.Shells = []models.ShellLifecycle{shell}
			return &missing
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			specPath := gradeSpec(t, dir, minimalSpec)
			writeTaskFile(t, dir, "task.yaml", task)
			recorded := tc.lifecycle()
			results := gradeResultsFile(t, dir, outcomeWithTasks(models.TestOutcome{
				TestID: "task-shell",
				Runs: []models.RunResult{{
					RunNumber: 1, FinalOutput: "exit code 3", DurationMs: 1000,
					SessionDigest: models.SessionDigest{SessionID: "s-shell"},
					HostLifecycle: recorded,
				}},
			}))
			outputPath := filepath.Join(dir, "graded.json")
			output, err := executeGrade(t, specPath, "--task", "task-shell", "--results", results, "--output", outputPath)
			require.NoError(t, err)
			var parsed map[string]any
			require.NoError(t, json.Unmarshal([]byte(output), &parsed))
			require.Equal(t, tc.passed, parsed["passed"])

			graded, err := models.LoadEvaluationOutcome(outputPath)
			require.NoError(t, err)
			require.Len(t, graded.TestOutcomes, 1)
			require.Len(t, graded.TestOutcomes[0].Runs, 1)
			require.Equal(t, recorded, graded.TestOutcomes[0].Runs[0].HostLifecycle, "regrade must preserve recorded lifecycle evidence and its absence")
		})
	}
}

func TestGradeCommand_SingleTask_Failing(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "hi")))
	output, err := executeGrade(t, specPath, "--task", "task-001", "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))

	require.Equal(t, 0.0, parsed["overall_score"])
	require.Equal(t, false, parsed["passed"])
}

func TestGradeCommand_AllTasks(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task1.yaml", taskWithCodeGrader)
	writeTaskFile(t, dir, "task2.yaml", taskWithTextGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(
		taskOutcome("task-001", "this is a long enough output"),
		taskOutcome("task-002", "hello world"),
	))
	output, err := executeGrade(t, specPath, "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))

	require.Equal(t, true, parsed["passed"])
	require.InDelta(t, 1.0, parsed["overall_score"], 0.001)

	tasks := parseMap(t, parsed, "tasks")
	require.Len(t, tasks, 2)
	require.Contains(t, tasks, "task-001")
	require.Contains(t, tasks, "task-002")
}

func TestGradeCommand_AllTasks_MixedPassFail(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task1.yaml", taskWithCodeGrader)
	writeTaskFile(t, dir, "task2.yaml", taskWithTextGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(
		taskOutcome("task-001", "this is long enough"), // passes code grader
		taskOutcome("task-002", "goodbye world"),       // fails text grader (no "hello")
	))
	output, err := executeGrade(t, specPath, "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))

	require.Equal(t, false, parsed["passed"])

	tasks := parseMap(t, parsed, "tasks")
	t1 := parseMap(t, tasks, "task-001")
	t2 := parseMap(t, tasks, "task-002")
	require.Equal(t, true, t1["passed"])
	require.Equal(t, false, t2["passed"])
}

func TestGradeCommand_AggregatesAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, `name: grade-test
skill: test
version: "1.0"
config:
  trials_per_task: 2
  timeout_seconds: 30
  executor: mock
  model: test
tasks:
  - "tasks/*.yaml"
`)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(models.TestOutcome{
		TestID: "task-001",
		Runs: []models.RunResult{
			{
				RunNumber:     1,
				FinalOutput:   "this is a long enough output",
				DurationMs:    1000,
				SessionDigest: models.SessionDigest{SessionID: "s-task-001-1"},
			},
			{
				RunNumber:     2,
				FinalOutput:   "no",
				DurationMs:    1000,
				SessionDigest: models.SessionDigest{SessionID: "s-task-001-2"},
			},
		},
	}))

	output, err := executeGrade(t, specPath, "--task", "task-001", "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))
	require.InDelta(t, 0.5, parsed["overall_score"], 0.001)
	require.Equal(t, false, parsed["passed"])

	tasks := parseMap(t, parsed, "tasks")
	task := parseMap(t, tasks, "task-001")
	require.InDelta(t, 0.5, task["overall_score"], 0.001)
	require.Equal(t, false, task["passed"])
	graderAvgs := parseMap(t, task, "grader_averages")
	require.InDelta(t, 0.5, graderAvgs["length_check"], 0.001)
}

func TestGradeCommand_SkipsDisabledTasks(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "enabled.yaml", taskWithCodeGrader)
	writeTaskFile(t, dir, "disabled.yaml", `id: task-disabled
name: Disabled Task
enabled: false
inputs:
  prompt: "Do nothing"
graders:
  - name: disabled_check
    type: text
    config:
      contains:
        - "never used"
`)

	results := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "this is a long enough output")))
	output, err := executeGrade(t, specPath, "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))
	tasks := parseMap(t, parsed, "tasks")
	require.Len(t, tasks, 1)
	require.Contains(t, tasks, "task-001")
	require.NotContains(t, tasks, "task-disabled")
}

func TestGradeCommand_GlobalGraders(t *testing.T) {
	const specWithGlobal = `name: grade-test
skill: test
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test
graders:
  - type: text
    name: no_errors
    config:
      regex_not_match:
        - "(?i)fatal error"
tasks:
  - "tasks/*.yaml"
`
	const plainTask = `id: task-001
name: Task One
inputs:
  prompt: "Do something"
`
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, specWithGlobal)
	writeTaskFile(t, dir, "task.yaml", plainTask)

	results := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "all good")))
	output, err := executeGrade(t, specPath, "--task", "task-001", "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))
	require.Equal(t, true, parsed["passed"])

	tasks := parseMap(t, parsed, "tasks")
	task := parseMap(t, tasks, "task-001")
	graderAvgs := parseMap(t, task, "grader_averages")
	_, hasNoErrors := graderAvgs["no_errors"]
	require.True(t, hasNoErrors, "global grader result should appear in output")
}

func TestGradeCommand_GlobalGraderFailing(t *testing.T) {
	const specWithGlobal = `name: grade-test
skill: test
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test
graders:
  - type: text
    name: no_errors
    config:
      regex_not_match:
        - "(?i)fatal error"
tasks:
  - "tasks/*.yaml"
`
	const plainTask = `id: task-001
name: Task One
inputs:
  prompt: "Do something"
`
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, specWithGlobal)
	writeTaskFile(t, dir, "task.yaml", plainTask)

	results := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "Fatal Error occurred")))
	output, err := executeGrade(t, specPath, "--task", "task-001", "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))
	require.Equal(t, false, parsed["passed"])
}

func TestGradeCommand_CodeExplainerIntegration(t *testing.T) {
	evalPath := filepath.Join("../..", "examples", "code-explainer", "eval.yaml")
	if _, err := os.Stat(evalPath); err != nil {
		t.Skip("examples/code-explainer/eval.yaml not found")
	}

	dir := t.TempDir()
	results := gradeResultsFile(t, dir, outcomeWithTasks(
		taskOutcome("explain-python-recursion-001",
			"This recursive factorial function uses recursion with a base case where n <= 1"),
	))

	output, err := executeGrade(t, evalPath, "--task", "explain-python-recursion-001", "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))
	require.Equal(t, true, parsed["passed"])
	require.Equal(t, 1.0, parsed["overall_score"])
}

func TestGradeCommand_Verbose(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "long enough output here")))

	var errBuf bytes.Buffer
	cmd := newGradeCommand()
	cmd.SetArgs([]string{specPath, "--task", "task-001", "--results", results, "-v"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(&errBuf)

	err := cmd.Execute()
	require.NoError(t, err)
	require.Contains(t, errBuf.String(), "grading task-001")
}

func TestGradeCommand_OutputStructure(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	results := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "sufficient output text")))
	output, err := executeGrade(t, specPath, "--results", results)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &parsed))

	_, hasScore := parsed["overall_score"]
	_, hasPassed := parsed["passed"]
	_, hasTasks := parsed["tasks"]
	require.True(t, hasScore, "output must contain overall_score")
	require.True(t, hasPassed, "output must contain passed")
	require.True(t, hasTasks, "output must contain tasks")

	tasks := parseMap(t, parsed, "tasks")
	for _, v := range tasks {
		taskMap, ok := v.(map[string]any)
		require.True(t, ok)
		_, hasTaskScore := taskMap["overall_score"]
		_, hasTaskPassed := taskMap["passed"]
		require.True(t, hasTaskScore, "each task must have overall_score")
		require.True(t, hasTaskPassed, "each task must have passed")
	}
}

func TestGradeCommand_OutputFlag_WritesEvaluationOutcome(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)

	resultsPath := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "this is a long enough output")))
	outputFile := filepath.Join(dir, "graded.json")

	_, err := executeGrade(t, specPath, "--results", resultsPath, "--output", outputFile)
	require.NoError(t, err)

	data, err := os.ReadFile(outputFile)
	require.NoError(t, err)

	var outcome models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(data, &outcome))

	require.Len(t, outcome.TestOutcomes, 1)
	require.Equal(t, "task-001", outcome.TestOutcomes[0].TestID)
	require.Equal(t, models.StatusPassed, outcome.TestOutcomes[0].Status)
	require.NotEmpty(t, outcome.TestOutcomes[0].Runs)
	require.NotEmpty(t, outcome.TestOutcomes[0].Runs[0].Validations)
	require.NotNil(t, outcome.TestOutcomes[0].Stats, "graded outcome must have computed stats")
	require.InDelta(t, 1.0, outcome.TestOutcomes[0].Stats.PassRate, 0.001)

	require.Equal(t, 1, outcome.Digest.TotalTests)
	require.Equal(t, 1, outcome.Digest.Succeeded)
	require.Equal(t, 0, outcome.Digest.Failed)
	require.InDelta(t, 1.0, outcome.Digest.SuccessRate, 0.001)
	require.InDelta(t, 1.0, outcome.Digest.AggregateScore, 0.001)
}

func TestGradeCommand_OutputFlag_PreservesUnmodifiedTasks(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task1.yaml", taskWithCodeGrader)
	// Even if task2 is in eval.yaml, if we specify --task task-001, we should preserve task-002
	writeTaskFile(t, dir, "task2.yaml", taskWithTextGrader)

	// Create a results file with two tasks
	resultsPath := gradeResultsFile(t, dir, outcomeWithTasks(
		taskOutcome("task-001", "this is a long enough output"), // passes length
		taskOutcome("task-002", "some un-regraded output"),      // won't be regraded, wasn't graded before
	))
	outputFile := filepath.Join(dir, "graded.json")

	_, err := executeGrade(t, specPath, "--task", "task-001", "--results", resultsPath, "--output", outputFile)
	require.NoError(t, err)

	data, err := os.ReadFile(outputFile)
	require.NoError(t, err)

	var outcome models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(data, &outcome))

	// Should have both tasks in the outcome
	require.Len(t, outcome.TestOutcomes, 2)

	// One should be regraded and passed
	// The other should be preserved as-is
	var found1, found2 bool
	for _, to := range outcome.TestOutcomes {
		switch to.TestID {
		case "task-001":
			found1 = true
			require.Equal(t, models.StatusPassed, to.Status)
			require.NotEmpty(t, to.Runs[0].Validations)
		case "task-002":
			found2 = true
			require.Empty(t, to.Runs[0].Validations, "should not have regraded task-002")
		}
	}
	require.True(t, found1, "missing task-001")
	require.True(t, found2, "missing task-002")
}

func TestGradeCommand_WorkspaceNotExist(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)
	resultsPath := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "hello world")))

	_, err := executeGrade(t, specPath, "--results", resultsPath, "--workspace", "/nonexistent/path")
	require.ErrorContains(t, err, "--workspace path")
}

func TestGradeCommand_WorkspaceIsFile(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)
	resultsPath := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-001", "hello world")))

	filePath := filepath.Join(dir, "afile.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("x"), 0o644))

	_, err := executeGrade(t, specPath, "--results", resultsPath, "--workspace", filePath)
	require.ErrorContains(t, err, "not a directory")
}

func TestGradeCommand_NoTasksGraded(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)
	resultsPath := gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("unrelated-task", "output")))

	_, err := executeGrade(t, specPath, "--results", resultsPath)
	require.ErrorContains(t, err, "no tasks were graded")
}

func TestGradeCommand_SkillInvocationGrader(t *testing.T) {
	const taskWithSkillInvocation = `id: task-skill
name: Skill Task
inputs:
  prompt: "Do something"
graders:
  - name: skill_check
    type: skill_invocation
    config:
      required_skills:
        - my-skill
      mode: any_order
`
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithSkillInvocation)

	outcome := outcomeWithTasks(models.TestOutcome{
		TestID: "task-skill",
		Runs: []models.RunResult{{
			FinalOutput:   "output",
			DurationMs:    1000,
			SessionDigest: models.SessionDigest{SessionID: "s-1"},
			SkillInvocations: []models.SkillInvocation{
				{Name: "my-skill", Path: "/skills/my-skill/SKILL.md"},
			},
		}},
	})
	resultsPath := gradeResultsFile(t, dir, outcome)

	out, err := executeGrade(t, specPath, "--results", resultsPath)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	passed, ok := result["passed"].(bool)
	require.True(t, ok)
	require.True(t, passed)
}
