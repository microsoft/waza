package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/responder"
	"github.com/microsoft/waza/internal/testutil"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/microsoft/waza/internal/validation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type workspaceCaptureRecordingEngine struct {
	*execution.MockEngine
	requests  []*execution.ExecutionRequest
	responses []*execution.ExecutionResponse
}

func (e *workspaceCaptureRecordingEngine) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	e.requests = append(e.requests, req)
	resp, err := e.MockEngine.Execute(ctx, req)
	if resp != nil {
		e.responses = append(e.responses, resp)
	}
	return resp, err
}

func TestWorkspaceCapturePrecheckExamplesLoad(t *testing.T) {
	for _, tc := range []struct {
		path    string
		enabled bool
	}{
		{"examples/workspace-capture-precheck/eval.yaml", true},
		{"examples/scenarios/repository/eval.yaml", false},
		{"examples/repo-resources/eval.yaml", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			evalPath := testutil.RepoFile(t, tc.path)
			evalErrors, taskErrors, err := validation.ValidateEvalFile(evalPath)
			require.NoError(t, err)
			require.Empty(t, evalErrors)
			require.Empty(t, taskErrors)
			spec, err := models.LoadEvalSpec(evalPath)
			require.NoError(t, err)
			require.Equal(t, tc.enabled, spec.Config.WorkspaceCapturePrecheck)
			runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(filepath.Dir(evalPath))), nil)
			tasks, err := runner.loadTestCases()
			require.NoError(t, err)
			require.NotEmpty(t, tasks)
		})
	}
}

func TestWorkspaceCapturePrecheckBenchmarkSavedResult(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		output, err := cmd.CombinedOutput()
		require.NoErrorf(t, err, "git %v: %s", args, output)
		return strings.TrimSpace(string(output))
	}
	git("init", "--initial-branch=main")
	git("config", "core.longpaths", "true")
	git("config", "user.email", "waza-test@example.com")
	git("config", "user.name", "Waza Test")
	largePath := filepath.Join(repo, "large.bin")
	file, err := os.Create(largePath)
	require.NoError(t, err)
	require.NoError(t, file.Truncate(16*1024*1024+1))
	require.NoError(t, file.Close())
	git("add", "large.bin")
	git("commit", "-m", "large fixture")
	revision := git("rev-parse", "HEAD")
	require.NoError(t, os.Truncate(largePath, 1))

	dir := t.TempDir()
	evalPath := filepath.Join(dir, "eval.yaml")
	eval := `schemaVersion: "1.4"
name: capture-precheck
skill: example
config:
  executor: copilot-sdk
  model: actor-model
  trials_per_task: 1
  timeout_seconds: 30
  disabled_skills: ["*"]
  workspace_capture_precheck: true
tasks: [task.yaml]
`
	task := fmt.Sprintf("id: repo\nname: staged repository\ninputs:\n  prompt: inspect\n  repos:\n    - type: worktree\n      source: %q\n      commit: %q\n      dest: checkout\n", repo, revision)
	require.NoError(t, os.WriteFile(evalPath, []byte(eval), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o600))
	spec, err := models.LoadEvalSpec(evalPath)
	require.NoError(t, err)

	client := &copilotfake.Client{Send: func(*copilot.CreateSessionOptions, copilot.MessageOptions) ([]copilot.SessionEvent, error) {
		return nil, errors.New("actor must not be invoked")
	}}
	engine := client.Engine()
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), engine)
	outcome, err := runner.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.Zero(t, client.Creates.Load())
	data, err := json.MarshalIndent(outcome, "", "  ")
	require.NoError(t, err)
	resultPath := filepath.Join(dir, "result.json")
	require.NoError(t, os.WriteFile(resultPath, data, 0o600))
	saved, err := models.LoadEvaluationOutcome(resultPath)
	require.NoError(t, err)
	require.NotNil(t, saved.EvaluationUsage)
	require.Empty(t, saved.EvaluationUsage.Sessions)
	require.Len(t, saved.TestOutcomes, 1)
	require.Len(t, saved.TestOutcomes[0].Runs, 1)
	run := saved.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusError, run.Status)
	require.Contains(t, run.ErrorMsg, `"checkout/large.bin"`)
	require.Equal(t, &models.InfrastructureDiagnostic{Code: models.CaptureFileBytes, Limit: 16 * 1024 * 1024}, run.InfrastructureDiagnostic)
	require.Empty(t, run.Validations)
	require.Empty(t, run.SessionDigest.SessionID)
	require.Nil(t, run.Usage)
	require.NotEmpty(t, run.WorkspaceDir)
	require.NoDirExists(t, run.WorkspaceDir)
	require.NotContains(t, git("worktree", "list", "--porcelain"), run.WorkspaceDir)
	info, err := os.Stat(largePath)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.Size(), "dirty source must remain unchanged")
}

func TestWorkspaceCapturePrecheckUsesEffectiveGraderPaths(t *testing.T) {
	for _, skipGraders := range []bool{false, true} {
		t.Run(map[bool]string{false: "graded", true: "execution only"}[skipGraders], func(t *testing.T) {
			path := "node_modules/result.txt"
			spec := &models.EvalSpec{Config: models.Config{
				EngineType: "copilot-sdk", ModelID: "actor-model", TimeoutSec: 30, WorkspaceCapturePrecheck: true,
			}, Graders: []models.GraderConfig{{
				Kind: models.GraderKindDiff, Identifier: "diff",
				Parameters: models.DiffGraderParameters{ExpectedFiles: []models.DiffExpectedFileParameters{{Path: path}}},
			}}}
			task := &models.TestCase{TestID: "task", DisplayName: "task", Stimulus: models.TaskStimulus{
				Message: "inspect", Resources: []models.ResourceRef{{Location: path, Body: strings.Repeat("x", 16*1024*1024+1)}},
			}}
			client := &copilotfake.Client{Send: func(*copilot.CreateSessionOptions, copilot.MessageOptions) ([]copilot.SessionEvent, error) {
				return []copilot.SessionEvent{{Data: &copilot.AssistantMessageData{Content: "done"}}}, nil
			}}
			engine := client.Engine()
			require.NoError(t, engine.Initialize(t.Context()))
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
			runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir())), engine)
			if skipGraders {
				WithSkipGraders()(runner)
			}
			run := runner.executeRun(t.Context(), task, 1)
			if skipGraders {
				require.Equal(t, models.StatusSkipped, run.Status, run.ErrorMsg)
				require.EqualValues(t, 1, client.Creates.Load())
				require.Nil(t, run.InfrastructureDiagnostic)
			} else {
				require.Equal(t, models.StatusError, run.Status)
				require.Zero(t, client.Creates.Load())
				require.Contains(t, run.ErrorMsg, `"node_modules/result.txt"`)
				require.NotNil(t, run.InfrastructureDiagnostic, "%+v", run)
				require.Equal(t, models.CaptureFileBytes, run.InfrastructureDiagnostic.Code)
				require.EqualValues(t, 16*1024*1024, run.InfrastructureDiagnostic.Limit)
				require.False(t, run.InfrastructureDiagnostic.AdditionalFailure)
			}
		})
	}
}

func TestWorkspaceCapturePrecheckDoesNotRerunOnFollowUp(t *testing.T) {
	var sends, disconnects atomic.Int32
	client := &copilotfake.Client{
		Send: func(cfg *copilot.CreateSessionOptions, _ copilot.MessageOptions) ([]copilot.SessionEvent, error) {
			if sends.Add(1) == 2 {
				if err := os.Remove(filepath.Join(cfg.WorkingDirectory, "artifact")); err != nil {
					return nil, err
				}
			}
			return []copilot.SessionEvent{{Data: &copilot.AssistantMessageData{Content: "done"}}}, nil
		},
		Disconnect: func(cfg *copilot.CreateSessionOptions) error {
			if disconnects.Add(1) == 1 {
				return os.Truncate(filepath.Join(cfg.WorkingDirectory, "artifact"), 16*1024*1024+1)
			}
			return nil
		},
	}
	engine := client.Engine()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "copilot-sdk", ModelID: "actor-model", TimeoutSec: 30, WorkspaceCapturePrecheck: true,
	}}
	task := &models.TestCase{TestID: "task", DisplayName: "task", Stimulus: models.TaskStimulus{
		Message: "inspect", FollowUps: []string{"remove artifact"},
		Resources: []models.ResourceRef{{Location: "artifact", Body: "small"}},
	}}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir())), engine)
	run := runner.executeRun(t.Context(), task, 1)
	require.Equal(t, models.StatusPassed, run.Status, run.ErrorMsg)
	require.EqualValues(t, 1, client.Creates.Load())
	require.EqualValues(t, 1, client.Resumes.Load())
	require.EqualValues(t, 2, sends.Load())
	require.EqualValues(t, 2, disconnects.Load())
}

func TestSkipGradersOmitsOnlyGraderWorkspaceCapturePaths(t *testing.T) {
	paths := []string{".git/task.txt", "node_modules/checkpoint.txt", "node_modules/global.txt"}
	oversized := strings.Repeat("x", 16*1024*1024+1)
	for _, mode := range []string{"regular", "missing", "directory", "oversized_grader_only", "oversized_workspace"} {
		for _, skip := range []bool{false, true} {
			t.Run(mode+map[bool]string{false: "/graded", true: "/execution_only"}[skip], func(t *testing.T) {
				diff := func(path string) models.DiffGraderParameters {
					return models.DiffGraderParameters{
						ExpectedFiles: []models.DiffExpectedFileParameters{{Path: path, Contains: []string{"ready"}}},
					}
				}
				spec := &models.EvalSpec{
					Config:  models.Config{TimeoutSec: 30, ModelID: "mock-model"},
					Graders: []models.GraderConfig{{Kind: models.GraderKindDiff, Identifier: "global", Parameters: diff(paths[2])}},
				}
				tc := &models.TestCase{
					Stimulus: models.TaskStimulus{
						Message: "execute", FollowUps: []string{"continue"},
						Resources: []models.ResourceRef{{Location: "result.txt", Body: "independent output"}},
					},
					Validators: []models.ValidatorInline{{Kind: models.GraderKindDiff, Identifier: "task", Parameters: diff(paths[0])}},
					Checkpoints: []models.Checkpoint{{AfterTurn: 1, Graders: []models.ValidatorInline{
						{Kind: models.GraderKindDiff, Identifier: "checkpoint", Parameters: diff(paths[1])},
					}}},
				}
				if mode != "missing" {
					for i, path := range paths {
						content := "ready"
						if mode == "directory" {
							path += "/nested.txt"
						}
						if mode == "oversized_grader_only" && i == 0 {
							content = oversized
						}
						tc.Stimulus.Resources = append(tc.Stimulus.Resources, models.ResourceRef{Location: path, Body: content})
					}
				}
				if mode == "oversized_workspace" {
					tc.Stimulus.Resources = append(tc.Stimulus.Resources, models.ResourceRef{Location: "large.txt", Body: oversized})
				}
				engine := &workspaceCaptureRecordingEngine{MockEngine: execution.NewMockEngine("mock-model")}
				require.NoError(t, engine.Initialize(t.Context()))
				t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
				runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir())), engine)
				if skip {
					WithSkipGraders()(runner)
				}
				run := runner.executeRun(t.Context(), tc, 1)
				captureFailure := mode == "oversized_workspace" || (!skip && (mode == "directory" || mode == "oversized_grader_only"))
				wantStatus := models.StatusPassed
				switch {
				case captureFailure:
					wantStatus = models.StatusError
				case skip:
					wantStatus = models.StatusSkipped
				case mode == "missing":
					wantStatus = models.StatusFailed
				}
				require.Equal(t, wantStatus, run.Status, run.ErrorMsg)
				wantTurns := 2
				if captureFailure {
					wantTurns = 1
					require.Contains(t, run.ErrorMsg, "workspace capture incomplete")
					require.NotNil(t, run.InfrastructureDiagnostic)
					if mode != "directory" {
						require.Equal(t, models.CaptureFileBytes, run.InfrastructureDiagnostic.Code)
						require.EqualValues(t, 16*1024*1024, run.InfrastructureDiagnostic.Limit)
					}
				} else {
					require.Nil(t, run.InfrastructureDiagnostic)
				}
				require.Len(t, engine.requests, wantTurns)
				require.Len(t, engine.responses, wantTurns)
				for i, req := range engine.requests {
					require.False(t, req.SkipWorkspaceCapture, "execution-only must retain ordinary workspace capture")
					if skip {
						require.Nil(t, req.WorkspaceCapturePaths)
					} else {
						require.Equal(t, paths, req.WorkspaceCapturePaths)
					}
					resp := engine.responses[i]
					require.True(t, resp.ExecutionSucceeded)
					if captureFailure {
						require.NotEmpty(t, resp.WorkspaceCaptureError)
						require.Nil(t, resp.WorkspaceFiles)
					} else {
						require.Empty(t, resp.WorkspaceCaptureError)
						require.Equal(t, []byte("independent output"), resp.WorkspaceFiles["result.txt"])
						for _, path := range paths {
							if !skip && mode == "regular" {
								require.Equal(t, []byte("ready"), resp.WorkspaceFiles[path])
							} else {
								require.NotContains(t, resp.WorkspaceFiles, path)
							}
						}
					}
				}
				if skip {
					require.Empty(t, run.Validations)
					require.Empty(t, run.Checkpoints)
				}
				info, err := os.Stat(filepath.Join(engine.responses[0].WorkspaceDir, filepath.FromSlash(paths[0])))
				switch mode {
				case "directory":
					require.NoError(t, err)
					require.True(t, info.IsDir(), "fixture must be a non-readable-as-file grader target")
				case "oversized_grader_only":
					require.NoError(t, err)
					require.EqualValues(t, len(oversized), info.Size())
				case "missing":
					require.True(t, os.IsNotExist(err))
				default:
					require.NoError(t, err)
				}
			})
		}
	}
}

func TestLaterTurnCaptureFailurePreservesCompletedObservations(t *testing.T) {
	for _, mode := range []struct {
		name           string
		responder      bool
		hasMessage     bool
		goError        bool
		noCaptureError bool
	}{
		{name: "follow_up", hasMessage: true},
		{name: "responder", responder: true, hasMessage: true},
		{name: "follow_up_without_message"},
		{name: "responder_without_message", responder: true},
		{name: "follow_up_go_error", hasMessage: true, goError: true},
		{name: "responder_go_error", responder: true, hasMessage: true, goError: true},
		{name: "follow_up_go_error_without_capture", hasMessage: true, goError: true, noCaptureError: true},
		{name: "responder_go_error_without_capture", responder: true, hasMessage: true, goError: true, noCaptureError: true},
	} {
		for _, cumulative := range []bool{false, true} {
			t.Run(mode.name+map[bool]string{false: "/per_turn", true: "/cumulative"}[cumulative], func(t *testing.T) {
				workspace := t.TempDir()
				contextDir := t.TempDir()
				snapshot := filepath.Join(contextDir, "expected.txt")
				require.NoError(t, os.WriteFile(snapshot, []byte("first output"), 0o600))
				finalSnapshot := filepath.Join(contextDir, "final-expected.txt")
				require.NoError(t, os.WriteFile(finalSnapshot, []byte("untouched final expectation"), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(workspace, "output.txt"), []byte("restored output"), 0o600))
				captureErr := "workspace capture incomplete: file exceeds per-file limit"
				firstUsage := &models.UsageStats{Turns: 1, InputTokens: 10, OutputTokens: 2}
				lastUsage := &models.UsageStats{Turns: 1, InputTokens: 20, OutputTokens: 3}
				if cumulative {
					lastUsage = &models.UsageStats{Turns: 2, InputTokens: 30, OutputTokens: 5}
				}
				first := &execution.ExecutionResponse{
					Success: true, SessionID: "session", WorkspaceDir: workspace,
					WorkspaceFiles: map[string][]byte{"output.txt": []byte("first output")},
					JudgeFiles:     &models.JudgeFileCapture{},
					FinalOutput:    "first output", DurationMs: 100, Usage: firstUsage, UsageIsCumulative: cumulative,
					Events: copilotevents.FromSDK([]copilot.SessionEvent{{
						Data: &copilot.AssistantMessageData{Content: "first output"},
					}}),
					ToolCalls:          []models.ToolCall{{ID: "first", Name: "view", Success: true}},
					SkillInvocations:   []execution.SkillInvocation{{Name: "first-skill", Path: "/skills/first"}},
					CommandInvocations: []models.CommandInvocation{{Command: "first-command"}},
				}
				last := &execution.ExecutionResponse{
					Success: false, SessionID: "session", WorkspaceDir: workspace,
					ExecutionSucceeded: true,
					ErrorMsg:           captureErr, WorkspaceCaptureError: captureErr,
					FinalOutput: "completed second output", DurationMs: 200, Usage: lastUsage, UsageIsCumulative: cumulative,
					Events: copilotevents.FromSDK([]copilot.SessionEvent{
						{Data: &copilot.ToolExecutionStartData{ToolCallID: "last", ToolName: "edit", Arguments: map[string]any{"path": "output.txt"}}},
						{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "last", Success: true}},
						{Data: &copilot.AssistantMessageData{Content: "completed second output"}},
					}),
					ToolCalls:          []models.ToolCall{{ID: "last", Name: "edit", Success: true}},
					SkillInvocations:   []execution.SkillInvocation{{Name: "last-skill", Path: "/skills/last"}},
					CommandInvocations: []models.CommandInvocation{{Command: "last-command"}},
				}
				if !mode.hasMessage {
					last.ErrorMsg = ""
				}
				engine := &workspaceCaptureSequenceEngine{responses: []*execution.ExecutionResponse{first, last}}
				if mode.goError {
					last.ExecutionSucceeded = false
					engine.lastErr = &execution.DiagnosticError{Diagnostic: execution.ExecutionDiagnostic{
						Stage: execution.StageExecute, Code: execution.CodeSend,
					}}
				}
				if mode.noCaptureError {
					last.WorkspaceCaptureError = ""
					last.ErrorMsg = engine.lastErr.Error()
				}
				diff := models.DiffGraderParameters{
					ExpectedFiles: []models.DiffExpectedFileParameters{{Path: "output.txt", Snapshot: "expected.txt"}},
					ContextDir:    contextDir,
				}
				finalDiff := diff
				finalDiff.ExpectedFiles = []models.DiffExpectedFileParameters{{Path: "output.txt", Snapshot: "final-expected.txt"}}
				spec := &models.EvalSpec{
					Config:  models.Config{TimeoutSec: 30},
					Graders: []models.GraderConfig{{Kind: models.GraderKindDiff, Identifier: "final", Parameters: finalDiff}},
				}
				runner := NewEvalRunner(config.NewEvalConfig(spec), engine, WithUpdateSnapshots(true))
				stimulus := models.TaskStimulus{Message: "write output", FollowUps: []string{"continue", "must not run"}}
				if mode.responder {
					stimulus.FollowUps = nil
					stimulus.Responder = &models.ResponderConfig{Instructions: "provide defaults", MaxFollowups: 2}
					runner.newClassifier = func(models.ResponderConfig, string) responderClassifier {
						return &scriptedClassifier{decisions: []responder.Decision{{Kind: responder.DecisionReply, Answer: "continue"}}}
					}
				}
				run := runner.executeRun(t.Context(), &models.TestCase{
					Stimulus: stimulus,
					Checkpoints: []models.Checkpoint{
						{AfterTurn: 1, Graders: []models.ValidatorInline{{Kind: models.GraderKindDiff, Identifier: "checkpoint", Parameters: diff}}},
						{AfterTurn: 2, Graders: []models.ValidatorInline{{Kind: models.GraderKindDiff, Identifier: "must-not-run", Parameters: diff}}},
					},
				}, 1)
				raw, err := json.Marshal(run)
				require.NoError(t, err)
				var saved models.RunResult
				require.NoError(t, json.Unmarshal(raw, &saved))
				require.Equal(t, models.StatusError, saved.Status)
				if mode.noCaptureError {
					require.Nil(t, saved.InfrastructureDiagnostic)
				} else {
					require.Equal(t, models.CaptureFailed, saved.InfrastructureDiagnostic.Code)
					require.Equal(t, mode.goError, saved.InfrastructureDiagnostic.AdditionalFailure)
				}
				if mode.goError {
					require.Contains(t, saved.ErrorMsg, engine.lastErr.Error())
					prefix := "follow-up 1/2 failed: "
					if mode.responder {
						prefix = "responder reply 1 failed: "
					}
					require.Equal(t, prefix+engine.lastErr.Error(), saved.ErrorMsg)
				} else {
					require.Contains(t, saved.ErrorMsg, captureErr)
				}
				if mode.responder {
					require.NotNil(t, saved.Responder)
					wantCount := 1
					if mode.goError {
						wantCount = 0
					}
					require.Equal(t, wantCount, saved.Responder.FollowupsSent)
					require.Equal(t, models.ResponderOutcomeError, saved.Responder.Outcome)
				}
				require.Len(t, saved.Checkpoints, 1)
				require.Equal(t, models.StatusPassed, saved.Checkpoints[0].Status)
				require.Empty(t, engine.responses)
				finalContent, err := os.ReadFile(finalSnapshot)
				require.NoError(t, err)
				if mode.noCaptureError {
					require.Len(t, saved.Validations, 1, "preserve non-capture Go-error grading behavior")
					require.Equal(t, "first output", string(finalContent))
					require.Equal(t, "first output", saved.FinalOutput)
					require.EqualValues(t, 100, saved.DurationMs)
					require.Equal(t, firstUsage, saved.SessionDigest.Usage)
					require.Len(t, saved.Transcript, 1)
					require.Len(t, saved.SessionDigest.ToolCalls, 1)
					require.Len(t, saved.SkillInvocations, 1)
					require.Equal(t, first.CommandInvocations, saved.CommandInvocations)
					require.NotNil(t, first.WorkspaceFiles)
					require.NotNil(t, first.JudgeFiles)
					return
				}
				assert.Empty(t, saved.Validations)
				assert.Equal(t, "untouched final expectation", string(finalContent))
				assert.Nil(t, first.WorkspaceFiles, "the previous turn's snapshot must not survive a failed capture")
				assert.Nil(t, first.JudgeFiles, "judge evidence must not retain an earlier turn's files")
				require.Equal(t, last.CommandInvocations, saved.CommandInvocations)
				require.Equal(t, "completed second output", saved.FinalOutput)
				require.EqualValues(t, 300, saved.DurationMs)
				require.Equal(t, &models.UsageStats{Turns: 2, InputTokens: 30, OutputTokens: 5}, saved.SessionDigest.Usage)
				require.Equal(t, []models.ToolCall{
					{ID: "first", Name: "view", Success: true}, {ID: "last", Name: "edit", Success: true},
				}, saved.SessionDigest.ToolCalls)
				require.Len(t, saved.Transcript, 4)
				content, ok := copilotevents.Content(saved.Transcript[3].SessionEvent)
				require.True(t, ok)
				require.Equal(t, "completed second output", content)
				require.Len(t, saved.ToolEvents, 1)
				require.Equal(t, "last", saved.ToolEvents[0].ToolCallID)
				require.Equal(t, []models.SkillInvocation{
					{Name: "first-skill", Path: "/skills/first"}, {Name: "last-skill", Path: "/skills/last"},
				}, saved.SkillInvocations)
				snapshotContent, err := os.ReadFile(snapshot)
				require.NoError(t, err)
				require.Equal(t, "first output", string(snapshotContent))
			})
		}
	}
}

type workspaceCaptureFailureEngine struct {
	workspace      string
	withoutMessage bool
	calls          int
	finalizations  int
	finalizeErr    error
	precheck       bool
	cleanupFailure bool
}

func (e *workspaceCaptureFailureEngine) Initialize(context.Context) error { return nil }
func (e *workspaceCaptureFailureEngine) Shutdown(context.Context) error   { return nil }
func (e *workspaceCaptureFailureEngine) SessionUsage(string) *models.UsageStats {
	return nil
}
func (e *workspaceCaptureFailureEngine) Execute(context.Context, *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	e.calls++
	message := "workspace capture incomplete: file exceeds per-file limit"
	errorMsg := message
	if e.withoutMessage {
		errorMsg = ""
	}
	return &execution.ExecutionResponse{
		Success: false, ErrorMsg: errorMsg, WorkspaceCaptureError: message,
		WorkspaceDir: e.workspace, FinalOutput: "done",
		WorkspaceCapturePrecheckFailed:  e.precheck,
		AdditionalInfrastructureFailure: e.cleanupFailure,
	}, nil
}

func (e *workspaceCaptureFailureEngine) FinalizeCommandMocks(string) ([]models.CommandInvocation, error) {
	e.finalizations++
	return nil, e.finalizeErr
}

func TestWorkspaceCapturePrecheckUnusedUserInputDiagnostics(t *testing.T) {
	answer := "unused"
	for _, tc := range []struct {
		name          string
		cleanupFailed bool
	}{
		{name: "clean cleanup"},
		{name: "cleanup failure", cleanupFailed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := &workspaceCaptureFailureEngine{
				workspace: t.TempDir(), precheck: true, cleanupFailure: tc.cleanupFailed,
			}
			spec := &models.EvalSpec{Config: models.Config{
				EngineType: "copilot-sdk", TimeoutSec: 30, NativeUserInput: true,
				WorkspaceCapturePrecheck: true,
			}}
			task := &models.TestCase{
				Stimulus: models.TaskStimulus{Message: "capture precheck"},
				UserInputResponses: &[]models.UserInputResponseConfig{{
					Question: "Which environment?", Answer: &answer,
				}},
			}
			runner := NewEvalRunner(config.NewEvalConfig(spec), engine, WithSkipGraders())
			run := runner.executeRun(t.Context(), task, 1)
			require.NotNil(t, run.InfrastructureDiagnostic)
			require.Equal(t, tc.cleanupFailed, run.InfrastructureDiagnostic.AdditionalFailure)
			require.NotContains(t, run.ErrorMsg, "scripted answer(s) were not used")

			data, err := json.Marshal(run)
			require.NoError(t, err)
			var saved models.RunResult
			require.NoError(t, json.Unmarshal(data, &saved))
			require.NotNil(t, saved.InfrastructureDiagnostic)
			require.Equal(t, tc.cleanupFailed, saved.InfrastructureDiagnostic.AdditionalFailure)
		})
	}
}

func TestWorkspaceCaptureFailureSkipsCheckpointsAndSnapshotUpdates(t *testing.T) {
	for _, mode := range []struct {
		name           string
		withoutMessage bool
		skipGraders    bool
		finalizerError bool
	}{
		{name: "with_message"},
		{name: "without_message", withoutMessage: true},
		{name: "skip_graders", skipGraders: true},
		{name: "skip_graders_without_message", skipGraders: true, withoutMessage: true},
		{name: "finalizer_error", finalizerError: true},
		{name: "finalizer_error_without_message", finalizerError: true, withoutMessage: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			workspace := t.TempDir()
			contextDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(workspace, "output.txt"), []byte("restored content"), 0o644))
			snapshotPath := filepath.Join(contextDir, "expected.txt")
			require.NoError(t, os.WriteFile(snapshotPath, []byte("original snapshot"), 0o644))

			diff := models.DiffGraderParameters{
				ExpectedFiles: []models.DiffExpectedFileParameters{{Path: "output.txt", Snapshot: "expected.txt"}},
				ContextDir:    contextDir,
			}
			spec := &models.EvalSpec{
				Config:  models.Config{TimeoutSec: 30},
				Graders: []models.GraderConfig{{Kind: models.GraderKindDiff, Identifier: "final", Parameters: diff}},
			}
			engine := &workspaceCaptureFailureEngine{
				workspace: workspace, withoutMessage: mode.withoutMessage,
			}
			if mode.finalizerError {
				engine.finalizeErr = errors.New("command mock finalizer failed")
			}
			runner := NewEvalRunner(config.NewEvalConfig(spec), engine, WithUpdateSnapshots(true))
			if mode.skipGraders {
				WithSkipGraders()(runner)
			}
			run := runner.executeRun(t.Context(), &models.TestCase{
				Stimulus: models.TaskStimulus{Message: "write output", FollowUps: []string{"must not run"}},
				Checkpoints: []models.Checkpoint{{
					AfterTurn: 1,
					Graders:   []models.ValidatorInline{{Kind: models.GraderKindDiff, Identifier: "checkpoint", Parameters: diff}},
				}},
			}, 1)

			require.Equal(t, models.StatusError, run.Status)
			require.Contains(t, run.ErrorMsg, "workspace capture incomplete")
			if mode.finalizerError {
				require.Contains(t, run.ErrorMsg, engine.finalizeErr.Error())
			}
			require.Equal(t, "done", run.FinalOutput)
			require.Equal(t, 1, engine.calls)
			require.Equal(t, 1, engine.finalizations)
			require.Empty(t, run.Validations)
			require.Empty(t, run.Checkpoints)
			content, err := os.ReadFile(snapshotPath)
			require.NoError(t, err)
			require.Equal(t, "original snapshot", string(content))
		})
	}
}

type workspaceCaptureSequenceEngine struct {
	responses []*execution.ExecutionResponse
	lastErr   error
}

func (e *workspaceCaptureSequenceEngine) Initialize(context.Context) error { return nil }
func (e *workspaceCaptureSequenceEngine) Shutdown(context.Context) error   { return nil }
func (e *workspaceCaptureSequenceEngine) SessionUsage(string) *models.UsageStats {
	return nil
}
func (e *workspaceCaptureSequenceEngine) Execute(context.Context, *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	response := e.responses[0]
	e.responses = e.responses[1:]
	if len(e.responses) == 0 {
		return response, e.lastErr
	}
	return response, nil
}

func TestResponderCaptureFailurePreservesCompletedResults(t *testing.T) {
	workspace := t.TempDir()
	contextDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(contextDir, "expected.txt"), []byte("captured content"), 0o644))

	captureErr := "workspace capture incomplete: file exceeds per-file limit"
	engine := &workspaceCaptureSequenceEngine{
		responses: []*execution.ExecutionResponse{
			{
				Success:        true,
				SessionID:      "session",
				WorkspaceDir:   workspace,
				WorkspaceFiles: map[string][]byte{"output.txt": []byte("captured content")},
				FinalOutput:    "Which configuration should I use?",
			},
			{
				Success:               false,
				ExecutionSucceeded:    true,
				ErrorMsg:              captureErr,
				WorkspaceCaptureError: captureErr,
				WorkspaceDir:          workspace,
			},
		},
	}
	diff := models.DiffGraderParameters{
		ExpectedFiles: []models.DiffExpectedFileParameters{{Path: "output.txt", Snapshot: "expected.txt"}},
		ContextDir:    contextDir,
	}
	spec := &models.EvalSpec{Config: models.Config{TimeoutSec: 30}}
	runner := NewEvalRunner(config.NewEvalConfig(spec), engine)
	runner.newClassifier = func(models.ResponderConfig, string) responderClassifier {
		return &scriptedClassifier{decisions: []responder.Decision{{Kind: responder.DecisionReply, Answer: "use defaults"}}}
	}

	run := runner.executeRun(t.Context(), &models.TestCase{
		Stimulus: models.TaskStimulus{
			Message:   "write output",
			Responder: &models.ResponderConfig{Instructions: "provide defaults", MaxFollowups: 1},
		},
		Checkpoints: []models.Checkpoint{{
			AfterTurn: 1,
			Graders:   []models.ValidatorInline{{Kind: models.GraderKindDiff, Identifier: "checkpoint", Parameters: diff}},
		}},
	}, 1)

	require.Equal(t, models.StatusError, run.Status)
	require.Contains(t, run.ErrorMsg, captureErr)
	require.Len(t, run.Checkpoints, 1)
	require.Equal(t, models.StatusPassed, run.Checkpoints[0].Status)
	require.NotNil(t, run.Responder)
	require.Equal(t, models.ResponderOutcomeError, run.Responder.Outcome)
	require.Contains(t, run.Responder.Reason, captureErr)
}
