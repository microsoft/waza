package harborimport

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/graders/argmatcher"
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
	root, err := os.OpenRoot(fixtureJob)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	ev, err := loadTrajectory(root, filepath.Base(explainTrial))
	require.NoError(t, err)

	require.Equal(t, []string{"Skill", "Bash", "Read", "Bash"}, ev.ToolsUsed)
	require.Equal(t, "Use code-explainer to explain example.py.", ev.Prompt)
	require.Equal(t, "I will invoke code-explainer.Inspect the example and check the environment.The example prints hello.", ev.FinalOutput)
	require.Equal(t, []models.SkillInvocation{{Name: "code-explainer"}}, ev.SkillInvocations)
	require.Zero(t, ev.AgentTurns, "the fixture omits llm_call_count, so turns are unavailable")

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

func TestConvertTrajectoryKeepsExactNumericToolArguments(t *testing.T) {
	const exact = "9007199254740993"
	for _, token := range []string{exact, "9007199254740992"} {
		t.Run(token, func(t *testing.T) {
			traj, err := parseTrajectory([]byte(`{"schema_version":"ATIF-v1.6","steps":[
				{"step_id":1,"source":"agent","message":"done","tool_calls":[
					{"tool_call_id":"x","function_name":"search","arguments":{"query":` + token + `,"command":7}}
				]}]}`))
			require.NoError(t, err)
			ev, err := convertTrajectory(traj)
			require.NoError(t, err)
			require.Len(t, ev.ToolEvents, 1)
			require.Len(t, ev.ToolCalls, 1)
			args, ok := ev.ToolEvents[0].Args.(map[string]any)
			require.True(t, ok)
			require.Equal(t, json.Number(token), args["query"])
			require.JSONEq(t, `{"query":`+token+`}`, string(ev.ToolCalls[0].ArgumentProjection))
			require.Empty(t, ev.ToolCalls[0].Arguments.Command, "numbers must not become typed strings")

			grader, err := graders.NewToolConstraintGrader("query", models.ToolConstraintGraderParameters{
				ExpectTools: []models.ToolSpecParameters{{Tool: "^search$", Args: map[string]argmatcher.Matcher{
					"query": {Kind: argmatcher.KindRegex, Regex: "^" + exact + "$"},
				}}},
			})
			require.NoError(t, err)
			result, err := grader.Grade(t.Context(), &graders.Context{
				Session: &models.SessionDigest{ToolCalls: ev.ToolCalls}, ToolEvents: ev.ToolEvents,
			})
			require.NoError(t, err)
			require.Equal(t, token == exact, result.Passed)
		})
	}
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

func TestRedactProgramResultHidesHostPaths(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(filepath.Dir(base), "waza-harbor-import-1")
	outside := filepath.Join(filepath.Dir(base), "elsewhere", "check.py")
	missing := filepath.Join(base, "bin", "missing.sh")
	quoted := strconv.Quote(missing)
	r := models.GraderResults{
		Feedback: "Program exited with error: exec: " + quoted + ": file does not exist",
		Details: map[string]any{
			"workspace_dir": workspace,
			"command":       filepath.Join(base, "scripts", "grade.py"),
			"args":          []string{outside, "--strict", filepath.Join(base, "..data")},
			"exit_error":    "exec: " + quoted + ": file does not exist",
			"stderr":        "wrote " + filepath.Join(workspace, "out.txt"),
		},
	}
	redactProgramResult(&r, base, workspace)
	require.NotContains(t, r.Details, "workspace_dir")
	require.Equal(t, "scripts/grade.py", r.Details["command"])
	require.Equal(t, []string{"check.py", "--strict", "..data"}, r.Details["args"])
	exitErr, ok := r.Details["exit_error"].(string)
	require.True(t, ok)
	stderr, ok := r.Details["stderr"].(string)
	require.True(t, ok)
	for _, s := range []string{r.Feedback, exitErr, stderr} {
		require.NotContains(t, s, base)
		require.NotContains(t, s, strings.ReplaceAll(base, `\`, `\\`))
		require.NotContains(t, s, workspace)
	}
	require.Contains(t, r.Feedback, "missing.sh")
	require.Contains(t, r.Details["stderr"], "<workspace>/out.txt")
}

func TestRedactProgramResultHidesOutsideCommandAndArgs(t *testing.T) {
	base := t.TempDir()
	hostDir := filepath.Join(filepath.Dir(base), "host-only", "bin")
	tool := filepath.Join(hostDir, "tool")
	data := filepath.Join(hostDir, "data.txt")
	quotedTool := strconv.Quote(tool)
	r := models.GraderResults{
		Feedback: "Program exited with error: fork/exec " + tool + ": no such file",
		Details: map[string]any{
			"command":    tool,
			"args":       []string{data},
			"exit_error": "fork/exec " + quotedTool + ": no such file",
			"stdout":     "reading " + data,
			"stderr":     "cannot open " + data,
		},
	}
	redactProgramResult(&r, base, "")
	require.Equal(t, "tool", r.Details["command"])
	require.Equal(t, []string{"data.txt"}, r.Details["args"])
	texts := []string{r.Feedback}
	for _, key := range []string{"exit_error", "stdout", "stderr"} {
		s, ok := r.Details[key].(string)
		require.True(t, ok)
		texts = append(texts, s)
	}
	for _, s := range texts {
		require.NotContains(t, s, hostDir)
		require.NotContains(t, s, strings.ReplaceAll(hostDir, `\`, `\\`))
		require.NotContains(t, s, "host-only")
	}
	require.Contains(t, r.Feedback, "fork/exec tool")
	require.Contains(t, texts[3], "cannot open data.txt")
}

func TestDatasetSourceRejectsUnsafeTaskNames(t *testing.T) {
	src := datasetSource(t.TempDir())
	for _, task := range []string{"..", "../other-task", `..\sibling-task`, "a/b", ".", "C:x"} {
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
	require.Equal(t, rewardKind, hello.Runs[0].Validations["hello_file"].Type)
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
	trial := trialEvidence{traj: &trajectoryEvidence{ToolsUsed: []string{"Read"}, OutputPresent: true}}
	behavior := models.GraderConfig{Kind: models.GraderKindBehavior, Identifier: "b", Parameters: models.BehaviorGraderParameters{MaxTokens: 10}}
	require.Contains(t, hostSupport(behavior, trial, gradeOptions{}), "token usage")

	skill := models.GraderConfig{Kind: models.GraderKindSkillInvocation, Identifier: "s", Parameters: models.SkillInvocationGraderParameters{RequiredSkills: []string{"x"}, Mode: models.SkillMatchingModeInOrder}}
	require.NotEmpty(t, hostSupport(skill, trial, gradeOptions{}))

	trial.traj.SkillInvocations = []models.SkillInvocation{{Name: "x"}}
	require.Empty(t, hostSupport(skill, trial, gradeOptions{}))

	cont := models.GraderConfig{Kind: models.GraderKindPrompt, Identifier: "p", Parameters: models.PromptGraderParameters{Prompt: "x", ContinueSession: true}}
	require.Contains(t, hostSupport(cont, trial, gradeOptions{executor: &fakeJudge{}}), "continue_session")
}

func TestSkillGraderNeedsCompleteCoverageForAbsenceChecks(t *testing.T) {
	trial := trialEvidence{traj: &trajectoryEvidence{SkillInvocations: []models.SkillInvocation{{Name: "x"}}}}
	no := false
	cases := map[string]models.SkillInvocationGraderParameters{
		"forbidden":         {ForbiddenSkills: []string{"y"}},
		"required+forbid":   {RequiredSkills: []string{"x"}, ForbiddenSkills: []string{"y"}, Mode: models.SkillMatchingModeAnyOrder},
		"exact":             {RequiredSkills: []string{"x"}, Mode: models.SkillMatchingModeExact},
		"allow_extra false": {RequiredSkills: []string{"x"}, Mode: models.SkillMatchingModeAnyOrder, AllowExtra: &no},
	}
	for name, p := range cases {
		cfg := models.GraderConfig{Kind: models.GraderKindSkillInvocation, Identifier: "s", Parameters: p}
		require.NotEmpty(t, hostSupport(cfg, trial, gradeOptions{}), name)
	}
	ok := models.GraderConfig{Kind: models.GraderKindSkillInvocation, Identifier: "s", Parameters: models.SkillInvocationGraderParameters{RequiredSkills: []string{"x"}, Mode: models.SkillMatchingModeAnyOrder}}
	require.Empty(t, hostSupport(ok, trial, gradeOptions{}), "positive observed checks run on partial evidence")
}

func TestSkillGraderPartialEvidenceNeverFails(t *testing.T) {
	trial := trialEvidence{traj: &trajectoryEvidence{SkillInvocations: []models.SkillInvocation{{Name: "y"}, {Name: "x"}}}}
	unproven := map[string]models.SkillInvocationGraderParameters{
		"missing any_order": {RequiredSkills: []string{"x", "z"}, Mode: models.SkillMatchingModeAnyOrder},
		"count any_order":   {RequiredSkills: []string{"x", "x"}, Mode: models.SkillMatchingModeAnyOrder},
		"order in_order":    {RequiredSkills: []string{"x", "y"}, Mode: models.SkillMatchingModeInOrder},
	}
	for name, p := range unproven {
		cfg := models.GraderConfig{Kind: models.GraderKindSkillInvocation, Identifier: "s", Parameters: p}
		require.Contains(t, hostSupport(cfg, trial, gradeOptions{}), "cannot fail on partial evidence", name)
	}
	proven := models.GraderConfig{Kind: models.GraderKindSkillInvocation, Identifier: "s", Parameters: models.SkillInvocationGraderParameters{RequiredSkills: []string{"y", "x"}, Mode: models.SkillMatchingModeInOrder}}
	require.Empty(t, hostSupport(proven, trial, gradeOptions{}))
}

func TestExpectationsNeedUsableOutput(t *testing.T) {
	tg := &taskGraders{Expectation: models.TaskExpectation{MustExclude: []string{"secret"}}}
	for name, ev := range map[string]trialEvidence{
		"no output":  {traj: &trajectoryEvidence{}},
		"no traj":    {},
		"multi-step": {traj: &trajectoryEvidence{OutputPresent: true}, multiStep: true},
	} {
		out, err := gradeTrial(context.Background(), tg, "t", nil, ev, gradeOptions{})
		require.NoError(t, err, name)
		require.Empty(t, out.results, name)
		require.Len(t, out.unsupported, 1, name)
		require.Equal(t, "_expectations", out.unsupported[0].Name, name)
	}
}

func TestBehaviorExpectationsUseTheirOwnEvidence(t *testing.T) {
	for _, tt := range []struct {
		name, unsupported, reason string
		rules                     models.BehaviorRules
		ev                        trialEvidence
		withText, wantText        bool
	}{
		{name: "behavior without text", rules: models.BehaviorRules{MaxResponseTimeMs: 2}, ev: trialEvidence{traj: &trajectoryEvidence{}, hasDur: true}},
		{name: "text unavailable but behavior grades", rules: models.BehaviorRules{MaxToolInvocations: 2}, ev: trialEvidence{traj: &trajectoryEvidence{}}, withText: true, unsupported: "_expectations", reason: "no usable agent text output"},
		{name: "timing unavailable but text grades", rules: models.BehaviorRules{MaxResponseTimeMs: 2}, ev: trialEvidence{traj: &trajectoryEvidence{OutputPresent: true, FinalOutput: "ready"}}, withText: true, wantText: true, unsupported: "_behavior", reason: "max_response_time_ms"},
		{name: "tokens unavailable", rules: models.BehaviorRules{MaxTokens: 2}, ev: trialEvidence{traj: &trajectoryEvidence{}}, unsupported: "_behavior", reason: "max_tokens"},
		{name: "iterations unavailable", rules: models.BehaviorRules{MaxRounds: 2}, ev: trialEvidence{traj: &trajectoryEvidence{}}, unsupported: "_behavior", reason: "max_iterations"},
		{name: "no trajectory", rules: models.BehaviorRules{MaxToolInvocations: 2}, unsupported: "_behavior", reason: "no ATIF trajectory"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tg := &taskGraders{Expectation: models.TaskExpectation{BehaviorRules: tt.rules}}
			if tt.withText {
				tg.Expectation.MustInclude = []string{"ready"}
			}
			out, err := gradeTrial(t.Context(), tg, "task", nil, tt.ev, gradeOptions{})
			require.NoError(t, err)
			if tt.unsupported == "" {
				require.Empty(t, out.unsupported)
			} else {
				require.Len(t, out.unsupported, 1)
				require.Equal(t, tt.unsupported, out.unsupported[0].Name)
				require.Contains(t, out.unsupported[0].Reason, tt.reason)
			}
			require.Equal(t, tt.unsupported != "_behavior", out.results["_behavior"].Passed)
			require.Equal(t, tt.wantText, out.results["_output_contains"].Passed)
			require.NotContains(t, out.results, tt.unsupported)
		})
	}
}

func TestTrajectoryWithoutTextOutputGatesOutputGraders(t *testing.T) {
	doc := `{"schema_version":"ATIF-v1.8","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":[{"type":"image","source":{"media_type":"image/png","path":"a.png"}}]}]}`
	traj, err := parseTrajectory([]byte(doc))
	require.NoError(t, err)
	ev, err := convertTrajectory(traj)
	require.NoError(t, err)
	require.False(t, ev.OutputPresent)
	require.Len(t, ev.Warnings, 1)
	require.Contains(t, ev.Warnings[0], "non-text message part(s) dropped")

	trial := trialEvidence{traj: ev}
	text := models.GraderConfig{Kind: models.GraderKindText, Identifier: "t", Parameters: models.TextGraderParameters{Contains: []string{"x"}}}
	require.Contains(t, hostSupport(text, trial, gradeOptions{}), "no usable agent text output")
	prompt := models.GraderConfig{Kind: models.GraderKindPrompt, Identifier: "p", Parameters: models.PromptGraderParameters{Prompt: "x"}}
	require.Contains(t, hostSupport(prompt, trial, gradeOptions{executor: &fakeJudge{}}), "no usable agent text output")

	doc = `{"schema_version":"ATIF-v1.8","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"done"}]}`
	traj, err = parseTrajectory([]byte(doc))
	require.NoError(t, err)
	ev, err = convertTrajectory(traj)
	require.NoError(t, err)
	require.True(t, ev.OutputPresent)
	require.Empty(t, hostSupport(text, trialEvidence{traj: ev}, gradeOptions{}))
}

func TestAgentTurnsUseLLMCallCount(t *testing.T) {
	convert := func(doc string) *trajectoryEvidence {
		t.Helper()
		traj, err := parseTrajectory([]byte(doc))
		require.NoError(t, err)
		ev, err := convertTrajectory(traj)
		require.NoError(t, err)
		return ev
	}
	all := convert(`{"schema_version":"ATIF-v1.8","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"a","llm_call_count":3},
		{"step_id":3,"source":"agent","message":"b","llm_call_count":0}]}`)
	require.Equal(t, 3, all.AgentTurns, "summed llm_call_count, including zero-call steps")

	partial := convert(`{"schema_version":"ATIF-v1.8","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"a","llm_call_count":2},
		{"step_id":3,"source":"agent","message":"b"}]}`)
	require.Zero(t, partial.AgentTurns, "turns are unavailable unless every agent step reports llm_call_count")
}

func TestMultiStepTrialAggregatesStepResults(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	span := func(ms int) *timing {
		return &timing{StartedAt: harborTime{Time: at}, FinishedAt: harborTime{Time: at.Add(time.Duration(ms) * time.Millisecond)}}
	}
	ip := func(v int) *int { return &v }
	fp := func(v float64) *float64 { return &v }
	r := &trialResult{StepResults: []stepResult{
		{StepName: "plan", AgentResult: &agentResult{NInputTokens: ip(10), NOutputTokens: ip(2), NCacheTokens: ip(1), CostUSD: fp(0.25)}, AgentExecution: span(1000),
			VerifierResult: &verifierResult{Rewards: map[string]float64{"reward": 0.5}}},
		{StepName: "build", AgentResult: &agentResult{NInputTokens: ip(5), NOutputTokens: ip(3), CostUSD: fp(0.5)}, AgentExecution: span(500),
			ExceptionInfo: &exceptionInfo{ExceptionType: "AgentTimeoutError"}},
	}}
	require.True(t, r.multiStep())

	usage, source := trialUsage(r, nil)
	require.Equal(t, "harbor_step_results", source)
	require.Equal(t, 15, usage.InputTokens)
	require.Equal(t, 5, usage.OutputTokens)
	require.Zero(t, usage.CacheReadTokens, "cache tokens are omitted unless every step reports them")
	require.InDelta(t, 0.75, *trialCost(r, nil), 1e-9)

	ms, ok := r.agentDurationMs()
	require.True(t, ok)
	require.Equal(t, int64(1500), ms)
	require.Len(t, r.exceptions(), 1)

	r.StepResults[1].AgentExecution = nil
	r.StepResults[1].AgentResult.CostUSD = nil
	r.StepResults[1].AgentResult.NInputTokens = nil
	_, ok = r.agentDurationMs()
	require.False(t, ok, "an untimed step makes total duration unavailable, never a partial sum")
	require.Nil(t, trialCost(r, nil), "a step without cost makes total cost unavailable")
	usage, _ = trialUsage(r, nil)
	require.Nil(t, usage, "incomplete step usage is unavailable, not zero")
}

func TestImportRejectsSymlinkedTrialDirEscape(t *testing.T) {
	job := t.TempDir()
	copyDir(t, fixtureJob, job)
	outside := t.TempDir()
	trialDir := filepath.Join(job, filepath.Base(explainTrial))
	require.NoError(t, os.Rename(filepath.Join(trialDir, "agent"), filepath.Join(outside, "agent")))
	if err := os.Symlink(filepath.Join(outside, "agent"), filepath.Join(trialDir, "agent")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err := Import(context.Background(), Options{JobDir: job})
	require.Error(t, err, "a symlinked agent dir must not redirect reads outside the job")
	require.NotContains(t, err.Error(), outside, "errors must not leak host paths")
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	require.NoError(t, os.CopyFS(dst, os.DirFS(src)))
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
	require.Equal(t, rewardKind, first.Validations["explanation_file"].Type)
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

func convertDoc(t *testing.T, doc string) *trajectoryEvidence {
	t.Helper()
	traj, err := parseTrajectory([]byte(doc))
	require.NoError(t, err)
	ev, err := convertTrajectory(traj)
	require.NoError(t, err)
	return ev
}

func TestImportProgramLaunchFailureIsGradingError(t *testing.T) {
	programsDir := t.TempDir()
	dataset := programDataset(t, "bin/missing.sh")
	res := importFixture(t, Options{DatasetDir: dataset, ProgramsDir: programsDir})
	run := findTask(t, res.Outcome, "explain").Runs[0]
	require.Equal(t, models.StatusError, run.Status, "an operational error is not a verdict")
	require.Contains(t, run.ErrorMsg, "operational_error")
	require.Empty(t, run.Validations)
	host, ok := run.PartialValidations["checks_output"]
	require.True(t, ok)
	data, err := json.Marshal(run)
	require.NoError(t, err)
	for _, needle := range []string{programsDir, strings.ReplaceAll(programsDir, `\`, `\\`), filepath.ToSlash(programsDir)} {
		require.NotContains(t, string(data), needle, "host paths must not leak into results")
	}
	require.Contains(t, host.Feedback, "missing.sh")
}

func TestOperationalErrorsIgnoreEmptyDetails(t *testing.T) {
	require.NoError(t, operationalErrors(map[string]models.GraderResults{
		"ok":    {Details: map[string]any{"evaluation_errors": []string{}}},
		"empty": {Details: map[string]any{"operational_error": ""}},
	}))
	err := operationalErrors(map[string]models.GraderResults{"text": {Details: map[string]any{"evaluation_errors": []string{"bad regex"}}}})
	require.ErrorContains(t, err, `grader "text": evaluation_errors`)
}

func TestEmptyTrajectoryIsNotEvidence(t *testing.T) {
	for _, doc := range []string{`{"schema_version":"ATIF-v1.8"}`, `{"schema_version":"ATIF-v1.8","steps":null}`, `{"schema_version":"ATIF-v1.8","steps":[]}`} {
		_, err := parseTrajectory([]byte(doc))
		require.ErrorIs(t, err, errEmptyTrajectory, doc)
	}

	job := t.TempDir()
	copyDir(t, fixtureJob, job)
	path := filepath.Join(job, filepath.Base(explainTrial), filepath.FromSlash(trajectoryRelPath))
	require.NoError(t, os.WriteFile(path, []byte(`{"schema_version":"ATIF-v1.8","steps":[]}`), 0o600))
	res := importFixture(t, Options{JobDir: job, DatasetDir: fixtureDataset})
	run := findTask(t, res.Outcome, "explain").Runs[0]
	require.Equal(t, models.StatusError, run.Status)
	require.NotContains(t, run.Validations, "uses_skill_then_reads", "transcript graders must not grade an empty trajectory")
	require.Contains(t, strings.Join(res.Warnings, "\n"), "no steps")
}

func TestFailedSkillCallIsNotAnInvocation(t *testing.T) {
	ev := convertDoc(t, `{"schema_version":"ATIF-v1.7","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"x","tool_calls":[
		  {"tool_call_id":"a","function_name":"Skill","arguments":{"skill":"broken"}},
		  {"tool_call_id":"b","function_name":"Skill","arguments":{"skill":"works"}},
		  {"tool_call_id":"c","function_name":"Skill","arguments":{"skill":"unknown"}}],
		 "observation":{"results":[
		  {"source_call_id":"a","content":"no such skill","extra":{"tool_result_is_error":true}},
		  {"source_call_id":"b","content":"loaded","extra":{"tool_result_is_error":false}}]}}]}`)
	require.Equal(t, []models.SkillInvocation{{Name: "works"}, {Name: "unknown"}}, ev.SkillInvocations)
}

func TestUnknownSuccessToolOutputStaysInTranscript(t *testing.T) {
	ev := convertDoc(t, `{"schema_version":"ATIF-v1.6","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"x","tool_calls":[{"tool_call_id":"a","function_name":"view","arguments":{}}],
		 "observation":{"results":[{"source_call_id":"a","content":"file body"}]}}]}`)
	var output *copilot.ToolShellOutputData
	for _, e := range ev.Transcript {
		if p, ok := e.Data.(*copilot.ToolShellOutputData); ok {
			output = p
		}
		_, complete := e.Data.(*copilot.ToolExecutionCompleteData)
		require.False(t, complete, "no success verdict may be invented")
	}
	require.NotNil(t, output)
	require.Equal(t, "file body", output.Text)

	// The output must survive the results JSON round trip.
	raw, err := json.Marshal(ev.Transcript)
	require.NoError(t, err)
	var reloaded []models.TranscriptEvent
	require.NoError(t, json.Unmarshal(raw, &reloaded))
	var restored *copilot.ToolShellOutputData
	for _, e := range reloaded {
		if p, ok := e.Data.(*copilot.ToolShellOutputData); ok {
			restored = p
		}
	}
	require.NotNil(t, restored)
	require.Equal(t, "file body", restored.Text)
	require.Equal(t, "a", restored.ToolCallID)
}

func TestStepUsageCompleteness(t *testing.T) {
	zeroCall := convertDoc(t, `{"schema_version":"ATIF-v1.8","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"a","llm_call_count":1,"metrics":{"prompt_tokens":10,"completion_tokens":2,"cached_tokens":4}},
		{"step_id":3,"source":"agent","message":"b","llm_call_count":0}]}`)
	require.NotNil(t, zeroCall.StepUsage, "a zero-call step without metrics keeps usage complete")
	require.Equal(t, 10, zeroCall.StepUsage.InputTokens)
	require.Equal(t, 4, zeroCall.StepUsage.CacheReadTokens)

	partialCache := convertDoc(t, `{"schema_version":"ATIF-v1.8","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"a","metrics":{"prompt_tokens":10,"completion_tokens":2,"cached_tokens":4}},
		{"step_id":3,"source":"agent","message":"b","metrics":{"prompt_tokens":5,"completion_tokens":1}}]}`)
	require.NotNil(t, partialCache.StepUsage)
	require.Equal(t, 15, partialCache.StepUsage.InputTokens)
	require.Zero(t, partialCache.StepUsage.CacheReadTokens, "a partial cached-token sum is unavailable, not a total")
	require.Contains(t, strings.Join(partialCache.Warnings, "\n"), "cached token")
}

func TestConverterSyntheticStepsAreNotAgentOutput(t *testing.T) {
	ev := convertDoc(t, `{"schema_version":"ATIF-v1.6","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"real answer","llm_call_count":1,"metrics":{"prompt_tokens":3,"completion_tokens":1}},
		{"step_id":3,"source":"agent","message":"Tool result","extra":{"source_call_id":"orphan"}},
		{"step_id":4,"source":"agent","message":"[unparsed Copilot event]","extra":{"copilot_parse_error":"bad","raw_event":{}}},
		{"step_id":5,"source":"user","message":"[unparsed Copilot event]","extra":{"copilot_parse_error":"bad","raw_event":{}}}]}`)
	require.Equal(t, "real answer", ev.FinalOutput)
	require.Equal(t, "go", ev.Prompt)
	require.Equal(t, 1, ev.AgentTurns)
	require.NotNil(t, ev.StepUsage, "synthetic steps without metrics do not make usage incomplete")
	require.Contains(t, strings.Join(ev.Warnings, "\n"), "3 converter-synthesized step(s)")
	assistant := 0
	for _, e := range ev.Transcript {
		if _, ok := e.Data.(*copilot.AssistantMessageData); ok {
			assistant++
		}
	}
	require.Equal(t, 1, assistant)
}

func TestWhitespaceOutputIsNotUsable(t *testing.T) {
	ev := convertDoc(t, `{"schema_version":"ATIF-v1.8","steps":[
		{"step_id":1,"source":"user","message":"go"},
		{"step_id":2,"source":"agent","message":"  \n\t"}]}`)
	require.False(t, ev.OutputPresent)
}

func TestImportRejectsCopiedTrialStandingInForMissingAttempt(t *testing.T) {
	job := t.TempDir()
	copyDir(t, fixtureJob, job)
	// One explain attempt is missing and the other is copied in its place.
	require.NoError(t, os.RemoveAll(filepath.Join(job, "explain__E4f5G6h")))
	require.NoError(t, os.CopyFS(filepath.Join(job, "explain__copy"), os.DirFS(explainTrial)))
	_, err := Import(context.Background(), Options{JobDir: job})
	require.ErrorContains(t, err, "does not match its result trial_name")
}

func TestImportWithholdsExceptionMessages(t *testing.T) {
	const secret = "ghp_secretTokenValue123"
	job := t.TempDir()
	copyDir(t, fixtureJob, job)
	path := filepath.Join(job, "hello__I7j8K9l", "result.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, json.Unmarshal(data, &result))
	result["exception_info"] = map[string]any{
		"exception_type":    "AgentError",
		"exception_message": "401 from provider; Authorization: Bearer " + secret,
	}
	result["step_results"] = []any{map[string]any{"step_name": "s1", "exception_info": map[string]any{
		"exception_type": "Leak " + secret, "exception_message": secret,
	}}}
	data, err = json.Marshal(result)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))

	res := importFixture(t, Options{JobDir: job})
	run := findTask(t, res.Outcome, "hello").Runs[0]
	require.Equal(t, models.StatusError, run.Status)
	require.Contains(t, run.ErrorMsg, "AgentError")
	require.Contains(t, run.ErrorMsg, "HarborException")
	saved, err := json.Marshal(res.Outcome)
	require.NoError(t, err)
	require.NotContains(t, string(saved), secret)
	require.NotContains(t, strings.Join(res.Warnings, "\n"), secret)
}

func TestImportFlagsIncompleteJob(t *testing.T) {
	res := importFixture(t, Options{})
	require.False(t, harborMeta(t, res.Outcome).Incomplete, "the fixture has all 3 planned trials")

	job := t.TempDir()
	copyDir(t, fixtureJob, job)
	require.NoError(t, os.RemoveAll(filepath.Join(job, "hello__I7j8K9l")))
	res = importFixture(t, Options{JobDir: job})
	meta := harborMeta(t, res.Outcome)
	require.True(t, meta.Incomplete)
	require.NotNil(t, meta.ExpectedTrials)
	require.Equal(t, 3, *meta.ExpectedTrials)
	require.Contains(t, strings.Join(res.Warnings, "\n"), "planned 3 trial(s) but 2")
}

func TestDatasetImportKeepsGolden(t *testing.T) {
	meta := exportMetadata{SchemaVersion: 1, TaskID: "t", TaskYAML: "id: t\ngolden: true\ninputs:\n  prompt: x\n"}
	tg, err := meta.taskGraders()
	require.NoError(t, err)
	require.True(t, tg.Golden)
}

func TestDecodeGraderDoesNotResolveExternalRefs(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"type":"object"}`))
	}))
	defer srv.Close()
	spec := decodeGrader(map[string]any{"name": "shape", "type": "json_schema",
		"config": map[string]any{"schema": map[string]any{"$ref": srv.URL + "/schema.json"}}}, false)
	require.Zero(t, hits, "decoding export metadata must never fetch external $ref schemas")
	_ = spec
}

func TestJSONSchemaFileSupport(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.json"), []byte(`{"type":"object"}`), 0o600))
	cfg := func(file string) models.GraderConfig {
		return models.GraderConfig{Kind: models.GraderKindJSONSchema, Identifier: "j", Parameters: models.JSONSchemaGraderParameters{SchemaFile: file}}
	}
	trial := trialEvidence{traj: &trajectoryEvidence{OutputPresent: true}}
	require.Contains(t, hostSupport(cfg("schema.json"), trial, gradeOptions{}), "--programs-dir")
	require.Contains(t, hostSupport(cfg("../schema.json"), trial, gradeOptions{programsDir: dir}), "inside")
	require.Contains(t, hostSupport(cfg("missing.json"), trial, gradeOptions{programsDir: dir}), "not found")
	require.Empty(t, hostSupport(cfg("schema.json"), trial, gradeOptions{programsDir: dir}))

	outsideDir := t.TempDir()
	outsideSchema := filepath.Join(outsideDir, "host.json")
	require.NoError(t, os.WriteFile(outsideSchema, []byte(`{"type":"object"}`), 0o600))
	require.Contains(t, hostSupport(cfg(outsideSchema), trial, gradeOptions{programsDir: dir}), "inside",
		"absolute schema files must not bypass confinement")
	require.Contains(t, hostSupport(cfg(filepath.Join(dir, "schema.json")), trial, gradeOptions{programsDir: dir}), "inside")
	if err := os.Symlink(outsideSchema, filepath.Join(dir, "link.json")); err == nil {
		require.NotEmpty(t, hostSupport(cfg("link.json"), trial, gradeOptions{programsDir: dir}),
			"a symlink escaping the base must not be followed")
		_, err := resolveHostPaths(cfg("link.json"), dir)
		require.Error(t, err)
	} else {
		t.Logf("symlink case skipped: %v", err)
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "dir.json"), 0o755))
	require.NotEmpty(t, hostSupport(cfg("dir.json"), trial, gradeOptions{programsDir: dir}))

	// A schema that disappears after admission is an error, never a
	// relative path left for the grader to open against the working dir.
	_, err := resolveHostPaths(cfg("vanished.json"), dir)
	require.Error(t, err)
	require.NotContains(t, err.Error(), dir)

	resolved, err := resolveHostPaths(cfg("schema.json"), dir)
	require.NoError(t, err)
	params, ok := resolved.Parameters.(models.JSONSchemaGraderParameters)
	require.True(t, ok)
	require.Equal(t, map[string]any{"type": "object"}, params.Schema, "the confined schema is inlined")
	require.Empty(t, params.SchemaFile, "the grader must not reopen a host path")
}

type usageJudge struct{ fakeJudge }

func (u *usageJudge) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	resp, err := u.fakeJudge.Execute(ctx, req)
	if resp != nil {
		resp.SessionID = "judge-1"
		resp.Usage = &models.UsageStats{InputTokens: 42, OutputTokens: 7}
	}
	return resp, err
}

func TestImportRecordsJudgeUsage(t *testing.T) {
	judge := &usageJudge{}
	res := importFixture(t, Options{DatasetDir: fixtureDataset, JudgeModel: "judge", JudgeExecutor: judge, SkipUnsupported: true})
	first := findTask(t, res.Outcome, "explain").Runs[0]
	require.Len(t, first.GraderSessions, 1)
	require.Equal(t, "judge-1", first.GraderSessions[0].SessionID)
	require.Equal(t, 42, first.GraderSessions[0].Usage.InputTokens)
}

func TestReadRegularFileRejectsNonRegular(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "result.json"), 0o755))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	_, err = readRegularFile(root, "result.json")
	require.Error(t, err, "a directory where a file is expected must be rejected")
}

func TestImportRecordsPromptOnlyFromUserSteps(t *testing.T) {
	for name, tc := range map[string]struct {
		steps string
		want  *string
	}{
		"no user step":      {steps: `{"step_id":1,"source":"agent","message":"done"}`},
		"empty user prompt": {steps: `{"step_id":1,"source":"user","message":""},{"step_id":2,"source":"agent","message":"done"}`, want: new(string)},
	} {
		t.Run(name, func(t *testing.T) {
			job := filepath.Join(t.TempDir(), "job")
			copyDir(t, fixtureJob, job)
			paths, err := filepath.Glob(filepath.Join(job, "*", filepath.FromSlash(trajectoryRelPath)))
			require.NoError(t, err)
			require.NotEmpty(t, paths)
			for _, path := range paths {
				require.NoError(t, os.WriteFile(path, []byte(`{"schema_version":"ATIF-v1.8","steps":[`+tc.steps+`]}`), 0o600))
			}
			res := importFixture(t, Options{JobDir: job})
			// Only the first trial of the fixture ships a trajectory.
			require.Equal(t, tc.want, findTask(t, res.Outcome, "explain").Runs[0].Prompt)
		})
	}
}
