package harborimport

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

const (
	fixtureJob     = "testdata/job"
	fixtureDataset = "testdata/dataset"
	explainTrial   = "testdata/job/explain__A1b2C3d"
)

func importFixture(t *testing.T, opts Options) *Result {
	t.Helper()
	if opts.JobDir == "" {
		opts.JobDir = fixtureJob
	}
	res, err := Import(context.Background(), opts)
	require.NoError(t, err)
	return res
}

func findTask(t *testing.T, o *models.EvaluationOutcome, id string) models.TestOutcome {
	t.Helper()
	for _, task := range o.TestOutcomes {
		if task.TestID == id {
			return task
		}
	}
	t.Fatalf("task %q not found", id)
	return models.TestOutcome{}
}

func harborMeta(t *testing.T, o *models.EvaluationOutcome) harborMetadata {
	t.Helper()
	meta, ok := o.Metadata["harbor"].(harborMetadata)
	require.True(t, ok, "metadata.harbor has type %T", o.Metadata["harbor"])
	return meta
}

func TestConvertTrajectoryClaudeFixture(t *testing.T) {
	ev, err := loadTrajectory(explainTrial)
	require.NoError(t, err)

	require.Equal(t, []string{"Skill", "Bash", "Read", "Bash"}, ev.ToolsUsed)
	require.Equal(t, "Use code-explainer to explain example.py.", ev.Prompt)
	require.Equal(t, "I will invoke code-explainer.Inspect the example and check the environment.The example prints hello.", ev.FinalOutput)
	require.Equal(t, []models.SkillInvocation{{Name: "code-explainer"}}, ev.SkillInvocations)
	require.Equal(t, 3, ev.AgentTurns)

	require.Len(t, ev.ToolEvents, 4)
	for i, te := range ev.ToolEvents {
		require.Equal(t, i+1, te.Sequence)
	}
	// Results arrive reordered in the fixture; they must join by source_call_id.
	failed := ev.ToolEvents[3]
	require.Equal(t, "Bash", failed.ToolName)
	require.False(t, failed.Success)
	require.NotEmpty(t, failed.Error)
	require.True(t, ev.ToolEvents[2].Success)
	args, ok := ev.ToolEvents[2].Args.(map[string]any)
	require.True(t, ok)
	require.Contains(t, args, "file_path", "raw ATIF arguments must be preserved")

	require.NotNil(t, ev.FinalUsage)
	require.Equal(t, 380, ev.FinalUsage.InputTokens)
	require.Equal(t, 60, ev.FinalUsage.OutputTokens)
	require.Equal(t, 70, ev.FinalUsage.CacheReadTokens)
}

func TestParseTrajectoryRejectsUnsupportedShapes(t *testing.T) {
	cases := map[string]string{
		"version":   `{"schema_version":"ATIF-v2.0","steps":[]}`,
		"continued": `{"schema_version":"ATIF-v1.8","continued_trajectory_ref":{"path":"x"},"steps":[]}`,
		"subagents": `{"schema_version":"ATIF-v1.8","subagent_trajectories":[{}],"steps":[]}`,
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseTrajectory([]byte(doc))
			require.Error(t, err)
		})
	}

	traj, err := parseTrajectory([]byte(`{"schema_version":"ATIF-v1.6","steps":[{"step_id":1,"source":"user","message":"hi","is_copied_context":true}]}`))
	require.NoError(t, err)
	_, err = convertTrajectory(traj)
	require.ErrorContains(t, err, "copied-context")
}

func TestConvertTrajectoryFiltersReportIntent(t *testing.T) {
	doc := `{"schema_version":"ATIF-v1.6","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"",
		 "tool_calls":[
		   {"tool_call_id":"a","function_name":"report_intent","arguments":{"intent":"x"}},
		   {"tool_call_id":"b","function_name":"skill","arguments":{"skill":"code-explainer"}},
		   {"tool_call_id":"c","function_name":"view","arguments":{"path":"/app/example.py"}}],
		 "observation":{"results":[
		   {"source_call_id":"c","content":"file","extra":{"success":true}},
		   {"source_call_id":"a","content":"ok","extra":{"success":true}},
		   {"source_call_id":"b","content":"loaded","extra":{"success":true}}]}}]}`
	traj, err := parseTrajectory([]byte(doc))
	require.NoError(t, err)
	ev, err := convertTrajectory(traj)
	require.NoError(t, err)
	require.Equal(t, []string{"skill", "view"}, ev.ToolsUsed)
	require.Equal(t, []models.SkillInvocation{{Name: "code-explainer"}}, ev.SkillInvocations)
	require.Equal(t, "/app/example.py", ev.ToolCalls[1].Arguments.Path)
	require.Empty(t, ev.Warnings)
	require.Nil(t, ev.StepUsage, "steps without metrics must not produce a partial usage sum")
}

func TestUnknownToolSuccessIsNotPersistedAsFailure(t *testing.T) {
	doc := `{"schema_version":"ATIF-v1.6","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"",
		 "tool_calls":[
		   {"tool_call_id":"a","function_name":"view","arguments":{"path":"x"}},
		   {"tool_call_id":"b","function_name":"bash","arguments":{"command":"ls"}}],
		 "observation":{"results":[
		   {"source_call_id":"a","content":"file","extra":{"success":true}},
		   {"source_call_id":"b","content":"listing"}]}}]}`
	traj, err := parseTrajectory([]byte(doc))
	require.NoError(t, err)
	ev, err := convertTrajectory(traj)
	require.NoError(t, err)
	require.Equal(t, []bool{true, false}, ev.SuccessKnown)
	require.Len(t, ev.ToolCalls, 2, "unknown-success calls remain available to graders")

	events, calls := knownSuccessTools(ev)
	require.Len(t, events, 1)
	require.Len(t, calls, 1)
	require.Equal(t, "view", events[0].ToolName)
	require.True(t, events[0].Success)
}

func TestTimingRejectsZeroDuration(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	same := &timing{StartedAt: harborTime{Time: at}, FinishedAt: harborTime{Time: at}}
	_, ok := same.durationMs()
	require.False(t, ok, "identical timestamps are placeholder timing")

	later := &timing{StartedAt: harborTime{Time: at}, FinishedAt: harborTime{Time: at.Add(1500 * time.Millisecond)}}
	ms, ok := later.durationMs()
	require.True(t, ok)
	require.Equal(t, int64(1500), ms)
}

func TestRedactProgramDetailsHidesHostPaths(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(filepath.Dir(base), "elsewhere", "check.py")
	details := map[string]any{
		"workspace_dir": filepath.Join(base, "ws"),
		"command":       filepath.Join(base, "scripts", "grade.py"),
		"args":          []string{outside, "--strict", filepath.Join(base, "..data")},
	}
	redactProgramDetails(details, base)
	require.NotContains(t, details, "workspace_dir")
	require.Equal(t, "scripts/grade.py", details["command"])
	require.Equal(t, []string{"check.py", "--strict", "..data"}, details["args"])
}

func TestDatasetSourceRejectsUnsafeTaskNames(t *testing.T) {
	src := datasetSource(t.TempDir())
	for _, task := range []string{"..", "../other-task", `..\other-task`, "a/b", ".", "C:x"} {
		_, err := src.lookup(task)
		require.ErrorContains(t, err, "single path component", task)
	}
	tg, err := src.lookup("missing-task")
	require.NoError(t, err)
	require.Nil(t, tg)
}

func TestTrialUsagePrecedenceNeverSums(t *testing.T) {
	in, out, cached := 10, 2, 1
	traj := &trajectoryEvidence{
		AgentTurns: 1,
		FinalUsage: &models.UsageStats{Turns: 1, InputTokens: 100, OutputTokens: 20},
		StepUsage:  &models.UsageStats{Turns: 1, InputTokens: 50, OutputTokens: 5},
	}

	r := &trialResult{AgentResult: &agentResult{NInputTokens: &in, NOutputTokens: &out, NCacheTokens: &cached}}
	usage, source := trialUsage(r, traj)
	require.Equal(t, "harbor_agent_result", source)
	require.Equal(t, 10, usage.InputTokens)
	require.Equal(t, 1, usage.CacheReadTokens)

	usage, source = trialUsage(&trialResult{AgentResult: &agentResult{}}, traj)
	require.Equal(t, "atif_final_metrics", source)
	require.Equal(t, 100, usage.InputTokens)

	traj.FinalUsage = nil
	usage, source = trialUsage(&trialResult{}, traj)
	require.Equal(t, "atif_step_metrics", source)
	require.Equal(t, 50, usage.InputTokens)

	usage, source = trialUsage(&trialResult{}, nil)
	require.Nil(t, usage)
	require.Empty(t, source)
}

func TestTrialModelFallsBackToTrajectoryModel(t *testing.T) {
	traj, err := parseTrajectory([]byte(`{"schema_version":"ATIF-v1.6","agent":{"name":"copilot-cli","model_name":"gpt-6.1-terra"},"steps":[{"step_id":1,"source":"user","message":"hi"}]}`))
	require.NoError(t, err)
	ev, err := convertTrajectory(traj)
	require.NoError(t, err)

	r := &trialResult{trajectoryModel: ev.Model}
	require.Equal(t, "gpt-6.1-terra", r.model(), "Harbor leaves model_name null for the agent default model")

	r.Config.Agent.ModelName = "openai/gpt-4o"
	require.Equal(t, "openai/gpt-4o", r.model(), "an explicit Harbor model wins over the trajectory")
}

func TestImportDatasetGradesAndReportsUnsupported(t *testing.T) {
	res := importFixture(t, Options{DatasetDir: fixtureDataset})
	o := res.Outcome

	require.Equal(t, EngineType, o.Setup.EngineType)
	require.Equal(t, "anthropic/claude-sonnet-4-5", o.Setup.ModelID)
	require.Equal(t, "code-explainer", o.SkillTested)
	require.Equal(t, "harbor-0b5f6a3e-0000-4000-8000-000000001166", o.RunID)
	require.Equal(t, time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC).Format(time.RFC3339), o.Timestamp.UTC().Format(time.RFC3339))
	require.Equal(t, []string{"task hello: no grader configuration found; importing verifier rewards only"}, res.Warnings)

	explain := findTask(t, o, "explain")
	require.Len(t, explain.Runs, 2)
	first := explain.Runs[0]
	require.Equal(t, models.StatusError, first.Status)
	require.Contains(t, first.ErrorMsg, "judge_quality (prompt)")
	require.Contains(t, first.ErrorMsg, "routes_here (trigger)")
	for _, name := range []string{"explanation_file", "uses_skill_then_reads", "token_budget", "reads_example", "invokes_skill", "mentions_hello"} {
		v, ok := first.PartialValidations[name]
		require.True(t, ok, "missing grader %s", name)
		require.True(t, v.Passed, "grader %s: %s", name, v.Feedback)
	}
	require.Equal(t, "harbor_verifier", first.PartialValidations["explanation_file"].Details["source"])
	require.Equal(t, models.GraderKindFile, first.PartialValidations["explanation_file"].Type)
	require.Equal(t, []string{"Skill", "Bash", "Read", "Bash"}, first.SessionDigest.ToolsUsed)
	require.Equal(t, 380, first.Usage.InputTokens)

	timedOut := explain.Runs[1]
	require.Equal(t, models.StatusError, timedOut.Status)
	require.Contains(t, timedOut.ErrorMsg, "AgentTimeoutError")
	require.Contains(t, timedOut.ErrorMsg, "explanation_file (file): Harbor verifier reported no reward")

	hello := findTask(t, o, "hello")
	require.Equal(t, models.StatusFailed, hello.Runs[0].Status)
	require.Equal(t, models.GraderKind(rewardKind), hello.Runs[0].Validations["hello_file"].Type)
	require.False(t, hello.Runs[0].Validations["hello_file"].Passed)

	meta := harborMeta(t, o)
	require.Equal(t, "claude-code", meta.Agent)
	require.Equal(t, "docker", meta.Sandbox)
	require.Equal(t, "export_metadata", meta.GraderSource)
	require.Equal(t, "0.27.0", meta.HarborVersion)
	require.Len(t, meta.Skills, 1)
	require.Equal(t, "sha256:"+strings.Repeat("2", 64), meta.Skills[0].Digest)
	require.Len(t, meta.Trials, 3)
	require.Equal(t, "harbor_agent_result", meta.Trials[0].UsageFrom)
	require.Equal(t, "AgentTimeoutError", meta.Trials[1].Exception)
}

func TestImportSkipUnsupportedRecordsSkippedGraders(t *testing.T) {
	res := importFixture(t, Options{DatasetDir: fixtureDataset, SkipUnsupported: true})
	first := findTask(t, res.Outcome, "explain").Runs[0]
	require.Equal(t, models.StatusPassed, first.Status, first.ErrorMsg)

	meta := harborMeta(t, res.Outcome)
	var names []string
	for _, s := range meta.SkippedGraders {
		names = append(names, s.Name)
	}
	require.Contains(t, names, "judge_quality")
	require.Contains(t, names, "routes_here")
}

type fakeJudge struct{ calls int }

func (f *fakeJudge) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	f.calls++
	if !strings.Contains(req.Message, "The example prints hello.") {
		return &execution.ExecutionResponse{FinalOutput: "missing output", Success: true}, nil
	}
	if _, err := req.Tools[0].Handler(copilot.ToolInvocation{Arguments: map[string]any{"description": "explains", "reason": "ok"}}); err != nil {
		return nil, err
	}
	return &execution.ExecutionResponse{FinalOutput: "graded", Success: true}, nil
}

func TestImportPromptGraderUsesImportedOutput(t *testing.T) {
	judge := &fakeJudge{}
	res := importFixture(t, Options{DatasetDir: fixtureDataset, JudgeModel: "judge", JudgeExecutor: judge, SkipUnsupported: true})
	first := findTask(t, res.Outcome, "explain").Runs[0]
	require.Equal(t, 1, judge.calls)
	v, ok := first.Validations["judge_quality"]
	require.True(t, ok)
	require.True(t, v.Passed, v.Feedback)
}

func TestImportEvidenceGates(t *testing.T) {
	trial := trialEvidence{traj: &trajectoryEvidence{ToolsUsed: []string{"Read"}}}
	behavior := models.GraderConfig{Kind: models.GraderKindBehavior, Identifier: "b", Parameters: models.BehaviorGraderParameters{MaxTokens: 10}}
	require.Contains(t, hostSupport(behavior, trial, gradeOptions{}), "token usage")

	skill := models.GraderConfig{Kind: models.GraderKindSkillInvocation, Identifier: "s", Parameters: models.SkillInvocationGraderParameters{RequiredSkills: []string{"x"}}}
	require.NotEmpty(t, hostSupport(skill, trial, gradeOptions{}))

	trial.traj.SkillInvocations = []models.SkillInvocation{{Name: "x"}}
	require.Empty(t, hostSupport(skill, trial, gradeOptions{}))

	cont := models.GraderConfig{Kind: models.GraderKindPrompt, Identifier: "p", Parameters: models.PromptGraderParameters{Prompt: "x", ContinueSession: true}}
	require.Contains(t, hostSupport(cont, trial, gradeOptions{executor: &fakeJudge{}}), "continue_session")
}

func TestImportVerifierOnly(t *testing.T) {
	res := importFixture(t, Options{})
	require.Equal(t, "verifier_only", harborMeta(t, res.Outcome).GraderSource)
	first := findTask(t, res.Outcome, "explain").Runs[0]
	require.Equal(t, models.StatusPassed, first.Status, first.ErrorMsg)
	require.Contains(t, first.Validations, "explanation_file")
	require.NotEmpty(t, res.Warnings)
}

func TestImportEvalSource(t *testing.T) {
	dir := t.TempDir()
	eval := `name: harbor-import-eval
skill: code-explainer
config:
  trials_per_task: 1
  executor: mock
  timeout_seconds: 60
  model: test
graders:
  - type: action_sequence
    name: uses_skill_then_reads
    config:
      matching_mode: in_order_match
      expected_actions: [Skill, Read]
tasks:
  - "tasks/*.yaml"
`
	task := `id: explain
name: Explain
inputs:
  prompt: Use code-explainer to explain example.py.
`
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "tasks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "explain.yaml"), []byte(task), 0o600))

	res := importFixture(t, Options{EvalPath: filepath.Join(dir, "eval.yaml")})
	o := res.Outcome
	require.Equal(t, "harbor-import-eval", o.BenchName)
	require.Equal(t, "eval", harborMeta(t, o).GraderSource)
	first := findTask(t, o, "explain").Runs[0]
	require.True(t, first.Validations["uses_skill_then_reads"].Passed)
	// explanation_file is a verifier-only reward with no eval grader of that name.
	require.Equal(t, models.GraderKind(rewardKind), first.Validations["explanation_file"].Type)
	// The hello task is absent from this eval, so it imports verifier rewards only.
	require.Contains(t, strings.Join(res.Warnings, "\n"), "task hello")
}

const programHelperEnv = "WAZA_HARBOR_IMPORT_PROGRAM_HELPER"

// TestMain lets the test binary act as a program grader: it passes only when
// the imported output arrives on stdin, the grading context file exists, and
// the workspace is an empty directory.
func TestMain(m *testing.M) {
	if os.Getenv(programHelperEnv) != "1" {
		os.Exit(m.Run())
	}
	in, _ := io.ReadAll(os.Stdin)
	entries, err := os.ReadDir(os.Getenv("WAZA_WORKSPACE_DIR"))
	_, ctxErr := os.Stat(os.Getenv("WAZA_GRADING_CONTEXT"))
	switch {
	case !strings.Contains(string(in), "prints hello"):
		fmt.Fprintf(os.Stderr, "unexpected output %q", in)
		os.Exit(1)
	case err != nil || len(entries) != 0:
		fmt.Fprintln(os.Stderr, "workspace is not an empty directory")
		os.Exit(1)
	case ctxErr != nil:
		fmt.Fprintln(os.Stderr, "missing grading context")
		os.Exit(1)
	}
	fmt.Print("output checked")
	os.Exit(0)
}

// programDataset writes a one-task dataset whose metadata scores
// explanation_file as a verifier program grader and defers a host program.
func programDataset(t *testing.T, command string) string {
	t.Helper()
	dir := t.TempDir()
	meta := map[string]any{
		"schema_version":      1,
		"skill":               "code-explainer",
		"task_id":             "explain",
		"filesystem_programs": true,
		"graders": []any{map[string]any{"name": "explanation_file", "type": "program",
			"config": map[string]any{"command": "/tests/assets/check.sh"}}},
		"deferred_graders": []any{map[string]any{"reason": "program graders may require actor output",
			"grader": map[string]any{"name": "checks_output", "type": "program", "config": map[string]any{"command": command}}}},
	}
	data, err := json.Marshal(meta)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "explain"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "explain", exportMetadataFile), data, 0o600))
	return dir
}

func TestImportProgramGraders(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Setenv(programHelperEnv, "1")
	programsDir := filepath.Dir(exe)
	dataset := programDataset(t, "./"+filepath.Base(exe))

	t.Run("deferred programs need an explicit programs directory", func(t *testing.T) {
		res := importFixture(t, Options{DatasetDir: dataset, SkipUnsupported: true})
		run := findTask(t, res.Outcome, "explain").Runs[0]
		require.NotContains(t, run.Validations, "checks_output")
		require.Contains(t, strings.Join(res.Warnings, "\n"), "--programs-dir")
	})

	t.Run("runs deferred programs host-side and keeps verifier-scored programs", func(t *testing.T) {
		res := importFixture(t, Options{DatasetDir: dataset, ProgramsDir: programsDir})
		task := findTask(t, res.Outcome, "explain")
		run := task.Runs[0]
		host := run.Validations["checks_output"]
		require.True(t, host.Passed, host.Feedback)
		require.Equal(t, "output checked", host.Feedback)
		require.NotContains(t, host.Details, "workspace_dir")
		require.Equal(t, filepath.Base(exe), host.Details["command"], "resolved commands are reported relative to the programs directory")
		verifier := run.Validations["explanation_file"]
		require.Equal(t, models.GraderKindProgram, verifier.Type)
		require.Equal(t, "harbor_verifier", verifier.Details["source"])
	})
}

func TestImportOutputRoundTripsWithoutLocalPaths(t *testing.T) {
	res := importFixture(t, Options{DatasetDir: fixtureDataset})
	data, err := json.Marshal(res.Outcome)
	require.NoError(t, err)

	abs, err := filepath.Abs(fixtureJob)
	require.NoError(t, err)
	for _, needle := range []string{abs, filepath.ToSlash(abs), "trial_uri", "file://"} {
		require.NotContains(t, string(data), needle)
	}

	parsed, err := models.ParseEvaluationOutcome(data, "harbor.json")
	require.NoError(t, err)
	require.Equal(t, res.Outcome.RunID, parsed.RunID)
	require.Len(t, parsed.TestOutcomes, 2)
	harbor, ok := parsed.Metadata["harbor"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "claude-code", harbor["agent"])
}

func TestImportRejectsMissingJob(t *testing.T) {
	_, err := Import(context.Background(), Options{JobDir: t.TempDir()})
	require.Error(t, err)
}
