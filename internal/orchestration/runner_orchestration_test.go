package orchestration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeTaskFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestRunBenchmark_SequentialOrchestrationAndStats(t *testing.T) {
	tmpDir := t.TempDir()
	tasksDir := filepath.Join(tmpDir, "tasks")
	fixtureDir := filepath.Join(tmpDir, "fixtures")
	require.NoError(t, os.MkdirAll(tasksDir, 0o755))
	require.NoError(t, os.MkdirAll(fixtureDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "resource-a.txt"), []byte("A"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "resource-b.txt"), []byte("B"), 0o644))

	writeTaskFile(t, filepath.Join(tasksDir, "task-a.yaml"), `id: task-a
name: Task A
inputs:
  prompt: "Inspect task a"
  files:
    - path: "resource-a.txt"
    - path: "inline-a.txt"
      content: "inline-a"
graders:
  - name: task-a-regex
    type: text
    config:
      regex_match:
        - "Mock response"
`)
	writeTaskFile(t, filepath.Join(tasksDir, "task-b.yaml"), `id: task-b
name: Task B
inputs:
  prompt: "Inspect task b"
  files:
    - path: "resource-b.txt"
graders:
  - name: task-b-regex
    type: text
    weight: 0.25
    config:
      regex_match:
        - "Mock response"
`)

	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "orchestration-sequential"},
		SkillName:    "test-skill",
		Config: models.Config{
			TrialsPerTask: 2,
			TimeoutSec:    30,
			EngineType:    "mock",
			ModelID:       "mock-model",
			GroupBy:       "model",
		},
		Graders: []models.GraderConfig{
			{
				Kind:       models.GraderKindText,
				Identifier: "global-regex",
				Weight:     2.5,
				Parameters: models.TextGraderParameters{RegexMatch: []string{"Mock response"}},
			},
		},
		Tasks: []string{"tasks/*.yaml"},
	}

	cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir), config.WithFixtureDir(fixtureDir))
	runner := NewEvalRunner(cfg, execution.NewMockEngine("mock-model"))

	var events []ProgressEvent
	runner.OnProgress(func(event ProgressEvent) {
		events = append(events, event)
	})

	outcome, err := runner.RunBenchmark(context.Background())
	require.NoError(t, err)
	require.NotNil(t, outcome)
	require.Len(t, outcome.TestOutcomes, 2)
	require.NotNil(t, outcome.Digest.Statistics)
	assert.Equal(t, 2, outcome.Digest.TotalTests)
	assert.Equal(t, 2, outcome.Digest.Succeeded)
	assert.Equal(t, 0, outcome.Digest.Failed)
	assert.Equal(t, 0, outcome.Digest.Errors)

	for _, testOutcome := range outcome.TestOutcomes {
		assert.Equal(t, models.StatusPassed, testOutcome.Status)
		assert.Equal(t, "mock-model", testOutcome.Group)
		require.NotNil(t, testOutcome.Stats)
		require.NotNil(t, testOutcome.Stats.BootstrapCI)
		require.NotNil(t, testOutcome.Stats.PassRateCI)
		require.Len(t, testOutcome.Runs, 2)

		for _, run := range testOutcome.Runs {
			assert.Equal(t, models.StatusPassed, run.Status)
			assert.Contains(t, run.Validations, "global-regex")
			assert.Equal(t, 2.5, run.Validations["global-regex"].Weight)
			assert.Nil(t, run.SessionDigest.Usage)
			assert.Equal(t, 0, run.SessionDigest.ToolCallCount)
			assert.Empty(t, run.SessionDigest.ToolsUsed)
			assert.Empty(t, run.SessionDigest.Errors)
			assert.Empty(t, run.Transcript)
		}

		switch testOutcome.TestID {
		case "task-a":
			assert.Equal(t, 1.0, testOutcome.Runs[0].Validations["task-a-regex"].Weight)
		case "task-b":
			assert.Equal(t, 0.25, testOutcome.Runs[0].Validations["task-b-regex"].Weight)
		default:
			t.Fatalf("unexpected test id: %s", testOutcome.TestID)
		}
	}

	eventTypes := make(map[EventType]int)
	for _, event := range events {
		eventTypes[event.EventType]++
	}
	assert.GreaterOrEqual(t, eventTypes[EventBenchmarkStart], 1)
	assert.GreaterOrEqual(t, eventTypes[EventBenchmarkComplete], 1)
	assert.GreaterOrEqual(t, eventTypes[EventTestStart], 2)
	assert.GreaterOrEqual(t, eventTypes[EventRunStart], 4)
	assert.GreaterOrEqual(t, eventTypes[EventRunComplete], 4)
	assert.GreaterOrEqual(t, eventTypes[EventTestComplete], 2)
}

func TestRunBenchmark_ConcurrentResultCollectionOrder(t *testing.T) {
	tmpDir := t.TempDir()
	tasksDir := filepath.Join(tmpDir, "tasks")
	require.NoError(t, os.MkdirAll(tasksDir, 0o755))

	writeTaskFile(t, filepath.Join(tasksDir, "a-first.yaml"), `id: a-first
name: A First
inputs:
  prompt: "first"
`)
	writeTaskFile(t, filepath.Join(tasksDir, "b-second.yaml"), `id: b-second
name: B Second
inputs:
  prompt: "second"
`)

	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "orchestration-concurrent"},
		SkillName:    "test-skill",
		Config: models.Config{
			TrialsPerTask: 1,
			TimeoutSec:    30,
			EngineType:    "mock",
			ModelID:       "mock-model",
			Concurrent:    true,
			Workers:       2,
		},
		Graders: []models.GraderConfig{
			{
				Kind:       models.GraderKindText,
				Identifier: "global-regex",
				Parameters: models.TextGraderParameters{RegexMatch: []string{"Mock response"}},
			},
		},
		Tasks: []string{"tasks/*.yaml"},
	}

	cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir))
	runner := NewEvalRunner(cfg, execution.NewMockEngine("mock-model"))

	outcome, err := runner.RunBenchmark(context.Background())
	require.NoError(t, err)
	require.Len(t, outcome.TestOutcomes, 2)
	assert.Equal(t, "a-first", outcome.TestOutcomes[0].TestID)
	assert.Equal(t, "b-second", outcome.TestOutcomes[1].TestID)
}

func TestRunBenchmark_SkipGradersMarksTasksSkipped(t *testing.T) {
	tmpDir := t.TempDir()
	tasksDir := filepath.Join(tmpDir, "tasks")
	require.NoError(t, os.MkdirAll(tasksDir, 0o755))

	writeTaskFile(t, filepath.Join(tasksDir, "task.yaml"), `id: skip-graders-task
name: Skip Graders Task
inputs:
  prompt: "run without grading"
`)

	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "skip-graders"},
		SkillName:    "test-skill",
		Config: models.Config{
			TrialsPerTask: 2,
			TimeoutSec:    30,
			EngineType:    "mock",
			ModelID:       "mock-model",
		},
		Tasks: []string{"tasks/*.yaml"},
	}

	cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir))
	runner := NewEvalRunner(cfg, execution.NewMockEngine("mock-model"), WithSkipGraders())

	outcome, err := runner.RunBenchmark(context.Background())
	require.NoError(t, err)
	require.Len(t, outcome.TestOutcomes, 1)

	task := outcome.TestOutcomes[0]
	assert.Equal(t, models.StatusSkipped, task.Status)
	require.Len(t, task.Runs, 2)
	assert.Equal(t, models.StatusSkipped, task.Runs[0].Status)
	assert.Equal(t, models.StatusSkipped, task.Runs[1].Status)
	assert.Empty(t, task.Runs[0].Validations)
	require.NotNil(t, task.Stats)
	assert.Equal(t, 0.0, task.Stats.PassRate)

	assert.Equal(t, 0, outcome.Digest.Succeeded)
	assert.Equal(t, 0, outcome.Digest.Failed)
	assert.Equal(t, 0, outcome.Digest.Errors)
	assert.Equal(t, 1, outcome.Digest.Skipped)
}

func TestOverallStatus(t *testing.T) {
	tests := []struct {
		name     string
		statuses []models.Status
		want     models.Status
	}{
		{"all passed", []models.Status{models.StatusPassed, models.StatusPassed}, models.StatusPassed},
		{"all failed", []models.Status{models.StatusFailed, models.StatusFailed}, models.StatusFailed},
		{"all skipped", []models.Status{models.StatusSkipped, models.StatusSkipped}, models.StatusSkipped},
		{"mixed passed and failed", []models.Status{models.StatusPassed, models.StatusFailed}, models.StatusFailed},
		{"mixed passed and skipped", []models.Status{models.StatusPassed, models.StatusSkipped}, models.StatusPassed},
		{"mixed skipped and passed", []models.Status{models.StatusSkipped, models.StatusPassed}, models.StatusPassed},
		{"mixed failed and skipped", []models.Status{models.StatusFailed, models.StatusSkipped}, models.StatusFailed},
		{"all errors", []models.Status{models.StatusError, models.StatusError}, models.StatusError},
		{"error among passed", []models.Status{models.StatusPassed, models.StatusError}, models.StatusError},
		{"error before passed", []models.Status{models.StatusError, models.StatusPassed}, models.StatusError},
		{"error among failed", []models.Status{models.StatusFailed, models.StatusError}, models.StatusError},
		{"error before failed", []models.Status{models.StatusError, models.StatusFailed}, models.StatusError},
		{"error and skipped", []models.Status{models.StatusError, models.StatusSkipped}, models.StatusError},
		{"all statuses", []models.Status{models.StatusPassed, models.StatusError, models.StatusFailed, models.StatusSkipped}, models.StatusError},
		{"no runs", nil, models.StatusSkipped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs := make([]models.RunResult, len(tt.statuses))
			for i, s := range tt.statuses {
				runs[i] = models.RunResult{RunNumber: i + 1, Status: s}
			}
			assert.Equal(t, tt.want, OverallStatus(runs))
		})
	}
}

func TestRunGraders_WeightsAndErrors(t *testing.T) {
	spec := &models.EvalSpec{
		Config: models.Config{ModelID: "mock-model"},
		Graders: []models.GraderConfig{
			{
				Kind:       models.GraderKindText,
				Identifier: "global",
				Weight:     3.0,
				Parameters: models.TextGraderParameters{RegexMatch: []string{"Mock"}},
			},
		},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec), nil)
	graderCtx := &graders.Context{Output: "Mock response"}

	testCase := &models.TestCase{
		Validators: []models.ValidatorInline{
			{
				Identifier: "task-default-weight",
				Kind:       models.GraderKindText,
				Parameters: models.TextGraderParameters{RegexMatch: []string{"response"}},
			},
			{
				Identifier: "task-explicit-weight",
				Kind:       models.GraderKindText,
				Weight:     0.5,
				Parameters: models.TextGraderParameters{RegexMatch: []string{"Mock"}},
			},
		},
	}

	results, err := runner.runGraders(context.Background(), testCase, graderCtx)
	require.NoError(t, err)
	assert.Equal(t, 3.0, results["global"].Weight)
	assert.Equal(t, 1.0, results["task-default-weight"].Weight)
	assert.Equal(t, 0.5, results["task-explicit-weight"].Weight)

	_, err = runner.runGraders(context.Background(), &models.TestCase{
		Validators: []models.ValidatorInline{{Identifier: "missing-kind"}},
	}, graderCtx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no kind associated with grader missing-kind")
}

func TestRunGraders_DiffSnapshotUpdateOption(t *testing.T) {
	workspaceDir := t.TempDir()
	contextDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workspaceDir, "output.txt"), []byte("new snapshot"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(contextDir, "expected.txt"), []byte("old snapshot"), 0o644))

	spec := &models.EvalSpec{
		Config: models.Config{ModelID: "mock-model"},
		Graders: []models.GraderConfig{
			{
				Kind:       models.GraderKindDiff,
				Identifier: "diff",
				Parameters: models.DiffGraderParameters{
					ExpectedFiles: []models.DiffExpectedFileParameters{
						{
							Path:     "output.txt",
							Snapshot: "expected.txt",
						},
					},
					ContextDir: contextDir,
				},
			},
		},
	}

	runner := NewEvalRunner(config.NewEvalConfig(spec), nil, WithUpdateSnapshots(true))
	graderCtx := &graders.Context{WorkspaceDir: workspaceDir}

	results, err := runner.runGraders(context.Background(), &models.TestCase{}, graderCtx)
	require.NoError(t, err)
	assert.True(t, results["diff"].Passed)

	updated, err := os.ReadFile(filepath.Join(contextDir, "expected.txt"))
	require.NoError(t, err)
	assert.Equal(t, "new snapshot", string(updated))
}

func TestLoadResources_PathValidation(t *testing.T) {
	fixtureDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "ok.txt"), []byte("ok"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "record..json"), []byte("{}"), 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(fixtureDir, "records..archive"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "records..archive", "record.json"), []byte("{}"), 0o644))

	spec := &models.EvalSpec{}
	cfg := config.NewEvalConfig(spec, config.WithFixtureDir(fixtureDir))
	runner := NewEvalRunner(cfg, nil)

	testCase := &models.TestCase{
		Stimulus: models.TaskStimulus{
			Resources: []models.ResourceRef{
				{Location: "inline.txt", Body: "inline"},
				{Location: "ok.txt"},
				{Location: filepath.Join(fixtureDir, "absolute.txt")},
				{Location: "../escape.txt"},
				{Location: "missing.txt"},
				{Location: "record..json"},
				{Location: "records..archive/record.json"},
				{Location: "record..json", Body: "{}"},
			},
		},
	}

	resources := runner.loadResources(testCase)
	require.Len(t, resources, 3)
	assert.Equal(t, "inline.txt", resources[0].Path)
	assert.Equal(t, []byte("inline"), resources[0].Content)
	assert.Equal(t, "ok.txt", resources[1].Path)
	assert.Equal(t, []byte("ok"), resources[1].Content)
	assert.Equal(t, "record..json", resources[2].Path)
	assert.Equal(t, []byte("{}"), resources[2].Content)
}

func TestWorkspaceCapturePathsIncludesAllDiffGraderScopes(t *testing.T) {
	diff := func(path string) models.DiffGraderParameters {
		return models.DiffGraderParameters{ExpectedFiles: []models.DiffExpectedFileParameters{{Path: path, Contains: []string{"ready"}}}}
	}
	specGraders := []models.GraderConfig{
		{Kind: models.GraderKindDiff, Parameters: diff("node_modules/global.txt")},
		{Kind: models.GraderKindText, Parameters: models.TextGraderParameters{Contains: []string{"ignored"}}},
	}
	tc := &models.TestCase{
		Validators: []models.ValidatorInline{{Kind: models.GraderKindDiff, Parameters: diff(".git/task.txt")}},
		Checkpoints: []models.Checkpoint{{Graders: []models.ValidatorInline{
			{Kind: models.GraderKindDiff, Parameters: diff("node_modules/checkpoint.txt")},
			{Kind: models.GraderKindDiff, Parameters: diff("node_modules/global.txt")},
		}}},
	}

	require.Equal(t, []string{
		".git/task.txt",
		"node_modules/checkpoint.txt",
		"node_modules/global.txt",
	}, workspaceCapturePaths(specGraders, tc))
}

func TestBuildGraderContextAndScoreHelpers(t *testing.T) {
	spec := &models.EvalSpec{Config: models.Config{TrialsPerTask: 2}}
	runner := NewEvalRunner(config.NewEvalConfig(spec), nil)

	content := "hi"
	resp := &execution.ExecutionResponse{
		FinalOutput:  "final output",
		DurationMs:   42,
		WorkspaceDir: "/tmp/workspace",
		SessionID:    "session-1",
		SkillInvocations: []execution.SkillInvocation{
			{Name: "azure-prepare", Path: "/skills/azure-prepare/SKILL.md"},
		},
		ToolCalls: []models.ToolCall{{Name: "bash"}, {Name: "view"}},
		Usage:     &models.UsageStats{Turns: 1},
		Events: copilotevents.FromSDK([]copilot.SessionEvent{
			{Data: &copilot.UserMessageData{Content: content}},
		}),
	}

	graderCtx := runner.buildGraderContext(&models.TestCase{TestID: "tc"}, resp, copilotevents.ToSDK(resp.Events))
	require.Len(t, graderCtx.Transcript, 1)
	assert.Equal(t, "final output", graderCtx.Output)
	assert.Equal(t, int64(42), graderCtx.DurationMS)
	assert.Equal(t, "/tmp/workspace", graderCtx.WorkspaceDir)
	assert.Equal(t, "session-1", graderCtx.SessionID)
	require.Len(t, graderCtx.SkillInvocations, 1)
	assert.Equal(t, "azure-prepare", graderCtx.SkillInvocations[0].Name)

	digest := runner.buildSessionDigest(resp)
	require.NotNil(t, digest.Usage)
	assert.Equal(t, 1, digest.Usage.Turns)
	assert.Equal(t, 2, digest.ToolCallCount)
	assert.Equal(t, []string{"bash", "view"}, digest.ToolsUsed)

	transcript := runner.buildTranscript(resp)
	require.Len(t, transcript, 1)
	assert.Equal(t, copilot.SessionEventTypeUserMessage, transcript[0].Type())
}

type promptExecutionFunc func(context.Context, *execution.ExecutionRequest) (*execution.ExecutionResponse, error)

func (f promptExecutionFunc) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	return f(ctx, req)
}

func TestBuildGraderContextProvidesTaskAndOutputToInlinePrompt(t *testing.T) {
	const taskInput = "Explain the generated change."
	const candidateOutput = "The generated change adds input validation."

	runner := NewEvalRunner(config.NewEvalConfig(&models.EvalSpec{}), nil)
	testCase := &models.TestCase{}
	testCase.Stimulus.Message = taskInput
	resp := &execution.ExecutionResponse{Success: true, FinalOutput: candidateOutput}
	graderCtx := runner.buildGraderContext(testCase, resp, nil)
	require.True(t, graderCtx.OutputPresent)

	var renderedPrompt string
	graderCtx.Executor = promptExecutionFunc(func(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		renderedPrompt = req.Message
		_, err := req.Tools[0].Handler(copilot.ToolInvocation{
			Arguments: map[string]any{"description": "criteria", "reason": "met"},
		})
		if err != nil {
			return nil, err
		}
		return &execution.ExecutionResponse{Success: true, FinalOutput: "grade submitted"}, nil
	})
	promptGrader, err := graders.NewPromptGrader("inline", models.PromptGraderParameters{Prompt: "Check the response."})
	require.NoError(t, err)
	result, err := promptGrader.Grade(t.Context(), graderCtx)
	require.NoError(t, err)
	require.True(t, result.Passed)
	require.Contains(t, renderedPrompt, "## Task input\n"+taskInput)
	require.Contains(t, renderedPrompt, "## Candidate output\n"+candidateOutput)
	require.Equal(t, renderedPrompt, result.Details["prompt"])
}

func TestBuildGraderContextMarksOutputPresentOnlyOnSuccessfulResponses(t *testing.T) {
	runner := NewEvalRunner(config.NewEvalConfig(&models.EvalSpec{}), nil)
	for _, tc := range []struct {
		name     string
		response execution.ExecutionResponse
		want     bool
	}{
		{name: "successful", response: execution.ExecutionResponse{Success: true}, want: true},
		{name: "unsuccessful", response: execution.ExecutionResponse{Success: false}, want: false},
		{name: "error message", response: execution.ExecutionResponse{Success: true, ErrorMsg: "execution failed"}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graderCtx := runner.buildGraderContext(&models.TestCase{}, &tc.response, nil)
			assert.Equal(t, tc.want, graderCtx.OutputPresent)
		})
	}
}

func TestBuildGraderContextDoesNotInjectRubricOutputAfterExecutionFailure(t *testing.T) {
	const candidateOutput = "candidate-output-from-failed-run"
	runner := NewEvalRunner(config.NewEvalConfig(&models.EvalSpec{}), nil)
	for _, tc := range []struct {
		name     string
		response execution.ExecutionResponse
	}{
		{
			name:     "unsuccessful",
			response: execution.ExecutionResponse{Success: false, FinalOutput: candidateOutput},
		},
		{
			name:     "error response",
			response: execution.ExecutionResponse{Success: true, ErrorMsg: "execution failed", FinalOutput: candidateOutput},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graderCtx := runner.buildGraderContext(&models.TestCase{}, &tc.response, nil)
			require.False(t, graderCtx.OutputPresent)

			var renderedPrompt string
			graderCtx.Executor = promptExecutionFunc(func(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
				renderedPrompt = req.Message
				_, err := req.Tools[0].Handler(copilot.ToolInvocation{
					Arguments: map[string]any{"description": "criteria", "reason": "met"},
				})
				if err != nil {
					return nil, err
				}
				return &execution.ExecutionResponse{Success: true, FinalOutput: "grade submitted"}, nil
			})
			promptGrader, err := graders.NewPromptGrader("rubric", models.PromptGraderParameters{Rubric: "groundedness"})
			require.NoError(t, err)
			result, err := promptGrader.Grade(t.Context(), graderCtx)
			require.NoError(t, err)
			require.True(t, result.Passed)
			require.NotContains(t, renderedPrompt, candidateOutput)
			require.NotContains(t, renderedPrompt, "## Candidate output")
		})
	}
}

func TestCandidateOutputPresentRequiresNoOriginError(t *testing.T) {
	resp := &execution.ExecutionResponse{Success: true}

	assert.True(t, candidateOutputPresent(resp, nil))
	assert.False(t, candidateOutputPresent(resp, fmt.Errorf("origin unavailable")))
}

func TestRunTestBypassesStaleCacheForTaskLevelPromptGrader(t *testing.T) {
	dir := t.TempDir()
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "task-prompt-cache"},
		Config: models.Config{
			EngineType: "mock", ModelID: "mock-model", TimeoutSec: 30, TrialsPerTask: 1,
		},
	}
	task := &models.TestCase{
		TestID:      "task-prompt",
		DisplayName: "Task prompt",
		Stimulus:    models.TaskStimulus{Message: "Produce a response."},
		Validators: []models.ValidatorInline{{
			Identifier: "inline", Kind: models.GraderKindPrompt,
			Parameters: models.PromptGraderParameters{Prompt: "Judge the response."},
		}},
	}
	cfg := config.NewEvalConfig(spec, config.WithSpecDir(dir), config.WithFixtureDir(dir))
	resultCache := cache.New(t.TempDir())
	key, err := cache.CacheKeyWithSpecDir(spec, task, dir, dir)
	require.NoError(t, err)
	require.NoError(t, resultCache.Put(key, &models.TestOutcome{
		TestID: "stale-pre-fix",
		Status: models.StatusFailed,
		Runs: []models.RunResult{{
			RunNumber: 1,
			Status:    models.StatusFailed,
			Validations: map[string]models.GraderResults{
				"inline": {Passed: false, Score: 0, Feedback: "All prompts passed"},
			},
		}},
	}))

	engine := execution.NewMockEngine("mock-model")
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })
	runner := NewEvalRunner(cfg, engine, WithCache(resultCache))
	outcome, wasCached := runner.runTest(t.Context(), task, 1, 1)

	require.False(t, wasCached)
	require.Equal(t, task.TestID, outcome.TestID)
	require.NotEqual(t, "stale-pre-fix", outcome.TestID)
	require.Len(t, outcome.Runs, 1)
	require.Contains(t, outcome.Runs[0].FinalOutput, "Mock response for:")
	require.Equal(t, "Judge returned no verdict", outcome.Runs[0].Validations["inline"].Feedback)
	cachedOutcome, found := resultCache.Get(key)
	require.True(t, found)
	require.Equal(t, "stale-pre-fix", cachedOutcome.TestID)
}

func TestComputeTestStats_FlakinessPercent(t *testing.T) {
	runs := []models.RunResult{
		{
			Status:     models.StatusPassed,
			DurationMs: 10,
			Validations: map[string]models.GraderResults{
				"check": {Passed: true, Score: 1},
			},
		},
		{
			Status:     models.StatusPassed,
			DurationMs: 20,
			Validations: map[string]models.GraderResults{
				"check": {Passed: true, Score: 1},
			},
		},
		{
			Status:     models.StatusFailed,
			DurationMs: 30,
			Validations: map[string]models.GraderResults{
				"check": {Passed: false, Score: 0},
			},
		},
		{
			Status:     models.StatusError,
			DurationMs: 5,
			// Error runs might have nil validations
			Validations: nil,
		},
	}

	stats := ComputeTestStats(runs)
	require.NotNil(t, stats)
	assert.Equal(t, 4, stats.TotalRuns)
	assert.Equal(t, 2, stats.PassedRuns)
	assert.Equal(t, 1, stats.FailedRuns)
	assert.Equal(t, 1, stats.ErrorRuns)
	assert.InDelta(t, 50.0, stats.PassRate*100, 0.1)
	assert.True(t, stats.Flaky)
	assert.InDelta(t, 50.0, stats.FlakinessPercent, 0.1)
}

func TestRunTest_CacheHitAndTranscriptWrite(t *testing.T) {
	spec := &models.EvalSpec{
		SkillName: "cache-skill",
		Config: models.Config{
			TrialsPerTask: 1,
			TimeoutSec:    30,
			EngineType:    "mock",
			ModelID:       "mock-model",
		},
		Graders: []models.GraderConfig{
			{
				Kind:       models.GraderKindText,
				Identifier: "global-regex",
				Parameters: models.TextGraderParameters{RegexMatch: []string{"Mock response"}},
			},
		},
	}

	transcriptDir := t.TempDir()
	cacheDir := t.TempDir()
	cfg := config.NewEvalConfig(
		spec,
		config.WithTranscriptDir(transcriptDir),
	)
	runner := NewEvalRunner(cfg, execution.NewMockEngine("mock-model"), WithCache(cache.New(cacheDir)))

	testCase := &models.TestCase{
		TestID:      "cache-task",
		DisplayName: "Cache Task",
		Stimulus: models.TaskStimulus{
			Message: "cache me",
		},
	}

	err := runner.engine.Initialize(context.Background())
	require.NoError(t, err)

	outcome, wasCached := runner.runTest(context.Background(), testCase, 1, 1)
	assert.False(t, wasCached)
	runner.writeTaskTranscript(testCase, outcome, time.Now())

	entries, err := os.ReadDir(transcriptDir)
	require.NoError(t, err)
	require.NotEmpty(t, entries)

	cachedOutcome, wasCached := runner.runTest(context.Background(), testCase, 1, 1)
	assert.True(t, wasCached)
	assert.Equal(t, outcome.TestID, cachedOutcome.TestID)
	assert.Equal(t, outcome.Status, cachedOutcome.Status)
}

func TestRunTest_CacheHitRecomputesStatsFromRuns(t *testing.T) {
	spec := &models.EvalSpec{
		SkillName: "cache-skill",
		Config: models.Config{
			TrialsPerTask: 3,
			TimeoutSec:    30,
			EngineType:    "mock",
			ModelID:       "mock-model",
			GroupBy:       "tags",
		},
	}
	resultCache := cache.New(t.TempDir())
	runner := NewEvalRunner(config.NewEvalConfig(spec), execution.NewMockEngine("mock-model"), WithCache(resultCache))
	testCase := &models.TestCase{
		TestID:      "legacy-task",
		DisplayName: "Legacy Task",
		Tags:        []string{"smoke"},
		Stimulus:    models.TaskStimulus{Message: "cached"},
	}

	// A cache entry written by an older waza: stats carry is_significant, no
	// pass_rate_ci and no avg_weighted_score, while the group reflects an
	// earlier model grouping. Plain cache decoding cannot mark the weighted
	// score absent, so only the recompute keeps it from reading as zero.
	var legacy models.TestOutcome
	require.NoError(t, json.Unmarshal([]byte(`{
		"test_id": "legacy-task", "display_name": "Legacy Task", "group": "mock-model", "status": "failed",
		"runs": [{"status": "passed", "validations": {"keep": {"score": 1, "weight": 3}, "miss": {"score": 0, "weight": 1}}},
			{"status": "passed"}, {"status": "failed"}],
		"stats": {"total_runs": 3, "passed_runs": 2, "avg_score": 0.5, "is_significant": true}
	}`), &legacy))
	key, err := cache.CacheKey(spec, testCase, runner.cfg.FixtureDir())
	require.NoError(t, err)
	require.NoError(t, resultCache.Put(key, &legacy))

	outcome, wasCached := runner.runTest(context.Background(), testCase, 1, 1)
	require.True(t, wasCached)
	require.NotNil(t, outcome.Stats)
	require.NotNil(t, outcome.Stats.PassRateCI, "cache hits must carry current stats")
	assert.InDelta(t, 2.0/3.0, outcome.Stats.PassRateCI.Mean, 1e-9)
	assert.Equal(t, "smoke", outcome.Group, "cache hits must carry the current group")
	assert.InDelta(t, 0.25, outcome.Stats.EffectiveScore(), 1e-9, "weighted score derives from cached runs")
	assert.InDelta(t, 1.0/6.0, outcome.Stats.AvgScore, 1e-9)
	data, err := json.Marshal(outcome.Stats)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "is_significant")
}

// Keys written before MCP mocks were hashed ignored eval mocks, so a mocked
// outcome can share the key a task without mocks now computes.
func TestRunTest_HistoricalMockedCacheEntryIsNotReusedAfterMocksRemoved(t *testing.T) {
	spec := &models.EvalSpec{
		SkillName: "cache-skill",
		Config:    models.Config{TrialsPerTask: 1, TimeoutSec: 30, EngineType: "mock", ModelID: "mock-model"},
	}
	resultCache := cache.New(t.TempDir())
	runner := NewEvalRunner(config.NewEvalConfig(spec), execution.NewMockEngine("mock-model"), WithCache(resultCache))
	require.NoError(t, runner.engine.Initialize(context.Background()))
	testCase := &models.TestCase{TestID: "upgraded", DisplayName: "Upgraded", Stimulus: models.TaskStimulus{Message: "go"}}
	key, err := cache.CacheKey(spec, testCase, runner.cfg.FixtureDir())
	require.NoError(t, err)

	mocked := &models.TestOutcome{TestID: "upgraded", DisplayName: "Upgraded", Status: models.StatusPassed,
		Runs: []models.RunResult{{Status: models.StatusPassed, DependencyModes: []models.DependencyMode{{Kind: "mcp", Name: "host", Mode: "mocked"}}}}}
	require.NoError(t, resultCache.Put(key, mocked))
	_, wasCached := runner.runTest(context.Background(), testCase, 1, 1)
	require.False(t, wasCached, "an outcome recorded with a removed MCP mock must be re-run")

	_, wasCached = runner.runTest(context.Background(), testCase, 1, 1)
	require.True(t, wasCached, "the re-run outcome replaces the stale entry")
}

// --- Follow-up prompt test helpers ---

type trackingCall struct {
	Message      string
	SessionID    string
	WorkspaceDir string
}

type trackingEngine struct {
	mu    sync.Mutex
	calls []trackingCall
}

func (e *trackingEngine) Initialize(_ context.Context) error { return nil }
func (e *trackingEngine) Shutdown(_ context.Context) error   { return nil }
func (e *trackingEngine) SessionUsage(_ string) *models.UsageStats {
	return nil
}

func (e *trackingEngine) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, trackingCall{
		Message:      req.Message,
		SessionID:    req.SessionID,
		WorkspaceDir: req.WorkspaceDir,
	})
	return &execution.ExecutionResponse{
		FinalOutput:  fmt.Sprintf("response to: %s", req.Message),
		SessionID:    "session-abc",
		WorkspaceDir: "/workspace/abc",
		DurationMs:   10,
		Success:      true,
	}, nil
}

type errorOnCallEngine struct {
	mu        sync.Mutex
	callCount int
	errOnCall int // 1-based: fail on Nth call
}

func (e *errorOnCallEngine) Initialize(_ context.Context) error { return nil }
func (e *errorOnCallEngine) Shutdown(_ context.Context) error   { return nil }
func (e *errorOnCallEngine) SessionUsage(_ string) *models.UsageStats {
	return nil
}

func (e *errorOnCallEngine) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	e.mu.Lock()
	e.callCount++
	n := e.callCount
	e.mu.Unlock()

	if n == e.errOnCall {
		return nil, fmt.Errorf("engine error on call %d", n)
	}
	return &execution.ExecutionResponse{
		FinalOutput:  fmt.Sprintf("response %d", n),
		SessionID:    "session-abc",
		WorkspaceDir: "/workspace/abc",
		DurationMs:   5,
		Success:      true,
	}, nil
}

// --- Follow-up prompt tests ---

func TestExecuteRun_NoFollowUps(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "no-followup-test"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, eng, WithSkipGraders())

	tc := &models.TestCase{
		TestID:      "t1",
		DisplayName: "no followup",
		Stimulus:    models.TaskStimulus{Message: "initial prompt"},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	assert.Equal(t, models.StatusSkipped, result.Status)
	assert.Equal(t, 1, len(eng.calls))
	assert.Equal(t, "initial prompt", eng.calls[0].Message)
}

func TestExecuteRun_SingleFollowUp(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "single-followup-test"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, eng, WithSkipGraders())

	tc := &models.TestCase{
		TestID:      "t2",
		DisplayName: "single followup",
		Stimulus: models.TaskStimulus{
			Message:   "initial prompt",
			FollowUps: []string{"follow-up one"},
		},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	assert.Equal(t, models.StatusSkipped, result.Status)
	require.Equal(t, 2, len(eng.calls))
	assert.Equal(t, "initial prompt", eng.calls[0].Message)
	assert.Equal(t, "", eng.calls[0].SessionID)
	assert.Equal(t, "follow-up one", eng.calls[1].Message)
	assert.Equal(t, "session-abc", eng.calls[1].SessionID)
	assert.Equal(t, "/workspace/abc", eng.calls[1].WorkspaceDir)
	assert.Contains(t, result.FinalOutput, "response to: follow-up one")
}

func TestExecuteRun_MultipleFollowUps(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "multi-followup-test"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, eng, WithSkipGraders())

	tc := &models.TestCase{
		TestID:      "t3",
		DisplayName: "multi followup",
		Stimulus: models.TaskStimulus{
			Message:   "initial",
			FollowUps: []string{"follow-up 1", "follow-up 2", "follow-up 3"},
		},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	assert.Equal(t, models.StatusSkipped, result.Status)
	require.Equal(t, 4, len(eng.calls))
	assert.Equal(t, "initial", eng.calls[0].Message)
	for i, msg := range []string{"follow-up 1", "follow-up 2", "follow-up 3"} {
		assert.Equal(t, msg, eng.calls[i+1].Message)
		assert.Equal(t, "session-abc", eng.calls[i+1].SessionID)
		assert.Equal(t, "/workspace/abc", eng.calls[i+1].WorkspaceDir)
	}
	// DurationMs should be sum of all calls (10ms each * 4 = 40ms)
	assert.Equal(t, int64(40), result.DurationMs)
}

func TestExecuteRun_FollowUpErrorMidSequence(t *testing.T) {
	eng := &errorOnCallEngine{errOnCall: 2} // fail on first follow-up
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "error-followup-test"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, eng, WithSkipGraders())

	tc := &models.TestCase{
		TestID:      "t4",
		DisplayName: "error followup",
		Stimulus: models.TaskStimulus{
			Message:   "initial",
			FollowUps: []string{"fail-here", "never-reached"},
		},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	assert.Equal(t, models.StatusError, result.Status)
	assert.Contains(t, result.ErrorMsg, "follow-up 1/2 failed")
}

func TestRunBenchmark_WithFollowUps(t *testing.T) {
	eng := &trackingEngine{}

	tmpDir := t.TempDir()
	tasksDir := filepath.Join(tmpDir, "tasks")
	require.NoError(t, os.MkdirAll(tasksDir, 0o755))

	taskYAML := `id: bench-followup
name: Benchmark Follow-up
inputs:
  prompt: "initial"
  follow_up_prompts:
    - "follow-up 1"
    - "follow-up 2"
expected:
  output_contains:
    - "response"
`
	require.NoError(t, os.WriteFile(filepath.Join(tasksDir, "t1.yaml"), []byte(taskYAML), 0o644))

	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "bench-with-followups"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
		Tasks:        []string{"tasks/*.yaml"},
	}
	cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir))
	runner := NewEvalRunner(cfg, eng, WithSkipGraders())

	outcome, err := runner.RunBenchmark(context.Background())
	require.NoError(t, err)
	require.Len(t, outcome.TestOutcomes, 1)

	res := outcome.TestOutcomes[0]
	assert.Equal(t, "bench-followup", res.TestID)
	require.Len(t, res.Runs, 1)
	assert.Equal(t, models.StatusSkipped, res.Runs[0].Status)

	// Should have 3 calls: initial + 2 follow-ups
	require.Equal(t, 3, len(eng.calls))
	assert.Equal(t, "initial", eng.calls[0].Message)
	assert.Equal(t, "follow-up 1", eng.calls[1].Message)
	assert.Equal(t, "follow-up 2", eng.calls[2].Message)
}

// --- Per-turn checkpoint tests (#358) ---

func TestExecuteRun_Checkpoints_PassAfterEachTurn(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "cp-pass"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, eng)

	tc := &models.TestCase{
		TestID:      "cp-pass",
		DisplayName: "checkpoint pass",
		Stimulus: models.TaskStimulus{
			Message:   "alpha",
			FollowUps: []string{"beta"},
		},
		Checkpoints: []models.Checkpoint{
			{
				AfterTurn: 1,
				Graders: []models.ValidatorInline{{
					Identifier: "after-1",
					Kind:       models.GraderKindText,
					Parameters: models.TextGraderParameters{Contains: []string{"alpha"}},
				}},
			},
			{
				AfterTurn: 2,
				Graders: []models.ValidatorInline{{
					Identifier: "after-2",
					Kind:       models.GraderKindText,
					Parameters: models.TextGraderParameters{Contains: []string{"beta"}},
				}},
			},
		},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	assert.Equal(t, models.StatusPassed, result.Status)
	require.Len(t, result.Checkpoints, 2)
	assert.Equal(t, 1, result.Checkpoints[0].AfterTurn)
	assert.Equal(t, models.StatusPassed, result.Checkpoints[0].Status)
	assert.False(t, result.Checkpoints[0].Stopped)
	assert.Equal(t, 2, result.Checkpoints[1].AfterTurn)
	assert.Equal(t, models.StatusPassed, result.Checkpoints[1].Status)
	// Both turns ran.
	assert.Equal(t, 2, len(eng.calls))
}

func TestExecuteRun_Checkpoints_FailContinue(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "cp-cont"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, eng)

	tc := &models.TestCase{
		TestID:      "cp-cont",
		DisplayName: "checkpoint failed but continue",
		Stimulus: models.TaskStimulus{
			Message:   "alpha",
			FollowUps: []string{"beta", "gamma"},
		},
		Checkpoints: []models.Checkpoint{
			{
				AfterTurn: 2,
				// trackingEngine returns "response to: beta" after turn 2;
				// asking for an impossible substring forces a fail.
				Graders: []models.ValidatorInline{{
					Identifier: "must-fail",
					Kind:       models.GraderKindText,
					Parameters: models.TextGraderParameters{Contains: []string{"NEVER_PRESENT"}},
				}},
			},
		},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	// All 3 turns should still have run.
	assert.Equal(t, 3, len(eng.calls), "loop must continue past failed checkpoint")
	// Run status is failed because a checkpoint failed.
	assert.Equal(t, models.StatusFailed, result.Status)
	require.Len(t, result.Checkpoints, 1)
	assert.Equal(t, models.StatusFailed, result.Checkpoints[0].Status)
	assert.False(t, result.Checkpoints[0].Stopped)
	assert.Empty(t, result.ErrorMsg)
}

// TestExecuteRun_Checkpoints_GraderErrorKeepsPartialEvidence covers #1114 for
// checkpoints: completed checkpoint graders are retained as unscored partial
// evidence while Validations carries only the synthetic error entry.
func TestExecuteRun_Checkpoints_GraderErrorKeepsPartialEvidence(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "cp-partial"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec), eng)
	tc := &models.TestCase{
		TestID:   "cp-partial",
		Stimulus: models.TaskStimulus{Message: "alpha", FollowUps: []string{"beta"}},
		Checkpoints: []models.Checkpoint{{
			AfterTurn: 1,
			Graders: []models.ValidatorInline{
				{Identifier: "completed", Kind: models.GraderKindText,
					Parameters: models.TextGraderParameters{Contains: []string{"alpha"}}},
				{Identifier: "broken", Kind: models.GraderKindFile,
					Parameters: models.FileGraderParameters{MustExist: []string{"../outside-workspace"}}},
			},
		}},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	require.Len(t, result.Checkpoints, 1)
	checkpoint := result.Checkpoints[0]
	assert.Equal(t, models.StatusError, checkpoint.Status)
	require.Len(t, checkpoint.Validations, 1)
	assert.False(t, checkpoint.Validations["_checkpoint_error"].Passed)
	assert.Contains(t, checkpoint.Validations["_checkpoint_error"].Feedback, "broken")
	require.Len(t, checkpoint.PartialValidations, 1)
	assert.True(t, checkpoint.PartialValidations["completed"].Passed)
	assert.Equal(t, 1.0, checkpoint.PartialValidations["completed"].Score)
}

func TestExecuteRun_CheckpointContinueOperationalErrorPreservesActorOutput(t *testing.T) {
	var actorCalls, graderCalls int
	eng := &sessionAccountingEngine{}
	eng.execute = func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		if len(req.Tools) > 0 {
			graderCalls++
			require.Contains(t, req.Message, "## Candidate output\nresponse to: beta")
			_, err := req.Tools[0].Handler(copilot.ToolInvocation{
				Arguments: map[string]any{"description": "actor output observed", "reason": "met"},
			})
			return &execution.ExecutionResponse{SessionID: "judge", Success: true}, err
		}
		actorCalls++
		return &execution.ExecutionResponse{
			FinalOutput:  fmt.Sprintf("response to: %s", req.Message),
			SessionID:    "actor",
			WorkspaceDir: "/workspace/actor",
			Success:      true,
		}, nil
	}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "cp-continue-output"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30, ModelID: "actor-model"},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec), eng)
	tc := &models.TestCase{
		TestID:   "cp-continue-output",
		Stimulus: models.TaskStimulus{Message: "alpha", FollowUps: []string{"beta"}},
		Checkpoints: []models.Checkpoint{{
			AfterTurn: 1,
			OnFailure: models.CheckpointContinue,
			Graders: []models.ValidatorInline{{
				Identifier: "broken",
				Kind:       models.GraderKindFile,
				Parameters: models.FileGraderParameters{MustExist: []string{"../outside-workspace"}},
			}},
		}},
		Validators: []models.ValidatorInline{{
			Identifier: "final",
			Kind:       models.GraderKindPrompt,
			Parameters: models.PromptGraderParameters{Prompt: "Grade the completed actor output."},
		}},
	}

	result := runner.executeRun(t.Context(), tc, 1)

	require.Equal(t, 2, actorCalls)
	require.Equal(t, 1, graderCalls)
	require.Equal(t, models.StatusError, result.Status)
	require.Contains(t, result.ErrorMsg, "checkpoint after_turn=1 grader error")
	require.True(t, result.Validations["final"].Passed)
	require.Len(t, result.Checkpoints, 1)
	require.Equal(t, models.StatusError, result.Checkpoints[0].Status)
}

// TestExecuteRun_FinalGraderErrorKeepsCheckpointEvidence covers #1114: a final
// grader error after a checkpoint grader error must not drop checkpoint
// outcomes, and still leaves the run unscored with error status.
func TestExecuteRun_FinalGraderErrorKeepsCheckpointEvidence(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "cp-final-error"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec), eng)
	tc := &models.TestCase{
		TestID:   "cp-final-error",
		Stimulus: models.TaskStimulus{Message: "alpha", FollowUps: []string{"beta"}},
		Checkpoints: []models.Checkpoint{{
			AfterTurn: 1,
			Graders: []models.ValidatorInline{
				{Identifier: "completed", Kind: models.GraderKindText,
					Parameters: models.TextGraderParameters{Contains: []string{"alpha"}}},
				{Identifier: "broken", Kind: models.GraderKindFile,
					Parameters: models.FileGraderParameters{MustExist: []string{"../outside-workspace"}}},
			},
		}},
		Validators: []models.ValidatorInline{
			{Identifier: "final-completed", Kind: models.GraderKindText,
				Parameters: models.TextGraderParameters{Contains: []string{"beta"}}},
			{Identifier: "final-broken", Kind: models.GraderKindFile,
				Parameters: models.FileGraderParameters{MustExist: []string{"../outside-workspace"}}},
		},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	assert.Equal(t, models.StatusError, result.Status)
	assert.Contains(t, result.ErrorMsg, "running graders:")
	assert.Empty(t, result.Validations, "incomplete final grading is never scored")
	require.Len(t, result.PartialValidations, 1)
	assert.True(t, result.PartialValidations["final-completed"].Passed)
	require.Len(t, result.Checkpoints, 1, "final grader errors must keep checkpoint outcomes")
	checkpoint := result.Checkpoints[0]
	assert.Equal(t, models.StatusError, checkpoint.Status)
	require.Len(t, checkpoint.Validations, 1)
	assert.False(t, checkpoint.Validations["_checkpoint_error"].Passed)
	require.Len(t, checkpoint.PartialValidations, 1)
	assert.True(t, checkpoint.PartialValidations["completed"].Passed)
}

func TestExecuteRun_Checkpoints_FailStop(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "cp-stop"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, eng)

	tc := &models.TestCase{
		TestID:      "cp-stop",
		DisplayName: "checkpoint stop short-circuits",
		Stimulus: models.TaskStimulus{
			Message:   "alpha",
			FollowUps: []string{"beta", "gamma"},
		},
		Checkpoints: []models.Checkpoint{
			{
				AfterTurn: 2,
				OnFailure: models.CheckpointStop,
				Graders: []models.ValidatorInline{{
					Identifier: "must-fail",
					Kind:       models.GraderKindText,
					Parameters: models.TextGraderParameters{Contains: []string{"NEVER_PRESENT"}},
				}},
			},
		},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	// Only 2 turns ran (initial + first follow-up); the loop must stop.
	assert.Equal(t, 2, len(eng.calls), "loop must stop after failed on_failure=stop checkpoint")
	assert.Equal(t, models.StatusError, result.Status)
	require.Len(t, result.Checkpoints, 1)
	assert.True(t, result.Checkpoints[0].Stopped)
	assert.Contains(t, result.ErrorMsg, "checkpoint after_turn=2")
}

func TestExecuteRun_Checkpoints_BackwardCompat(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "cp-none"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, eng, WithSkipGraders())

	tc := &models.TestCase{
		TestID:      "cp-none",
		DisplayName: "no checkpoints",
		Stimulus:    models.TaskStimulus{Message: "alpha", FollowUps: []string{"beta"}},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	assert.Equal(t, models.StatusSkipped, result.Status)
	assert.Nil(t, result.Checkpoints, "no checkpoints means nil slice")
	assert.Equal(t, 2, len(eng.calls))
}

func TestExecuteRun_Checkpoints_SkipGradersHonored(t *testing.T) {
	eng := &trackingEngine{}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "cp-skip"},
		Config:       models.Config{TrialsPerTask: 1, TimeoutSec: 30},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, eng, WithSkipGraders())

	tc := &models.TestCase{
		TestID:      "cp-skip",
		DisplayName: "skip graders also skips checkpoints",
		Stimulus:    models.TaskStimulus{Message: "alpha", FollowUps: []string{"beta"}},
		Checkpoints: []models.Checkpoint{
			{
				AfterTurn: 1,
				OnFailure: models.CheckpointStop,
				Graders: []models.ValidatorInline{{
					Identifier: "would-fail",
					Kind:       models.GraderKindText,
					Parameters: models.TextGraderParameters{Contains: []string{"NEVER_PRESENT"}},
				}},
			},
		},
	}

	result := runner.executeRun(context.Background(), tc, 1)
	// All turns ran because checkpoints are skipped along with graders.
	assert.Equal(t, 2, len(eng.calls))
	assert.Equal(t, models.StatusSkipped, result.Status)
	assert.Empty(t, result.Checkpoints)
}
