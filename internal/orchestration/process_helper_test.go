package orchestration

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync/atomic"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"

	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
)

type spyHelperEngine struct {
	calls atomic.Int32
	fn    func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error)
}

func (s *spyHelperEngine) Initialize(context.Context) error       { return nil }
func (s *spyHelperEngine) Shutdown(context.Context) error         { return nil }
func (s *spyHelperEngine) SessionUsage(string) *models.UsageStats { return nil }
func (s *spyHelperEngine) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	s.calls.Add(1)
	if s.fn != nil {
		return s.fn(req)
	}
	return &execution.ExecutionResponse{Success: true, FinalOutput: "ok"}, nil
}

func TestHelperEngine_DeterministicRunSkipsHelper(t *testing.T) {
	actor := execution.NewMockEngine("actor-model")
	require.NoError(t, actor.Initialize(t.Context()))
	t.Cleanup(func() { _ = actor.Shutdown(t.Context()) })
	helper := &spyHelperEngine{}
	spec := &models.EvalSpec{
		Name:      "deterministic",
		SkillName: "demo",
		Config:    models.Config{EngineType: "process", ModelID: "actor-model", TrialsPerTask: 1, TimeoutSec: 30},
		Graders: []models.GraderConfig{{
			Identifier: "contains",
			Kind:       models.GraderKindText,
			Parameters: models.TextGraderParameters{Contains: []string{"hello"}},
		}},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec), actor, WithHelperEngine(helper), WithCache(cache.New(t.TempDir())))
	tc := &models.TestCase{
		TestID:   "t1",
		Stimulus: models.TaskStimulus{Message: "say hello"},
	}
	require.False(t, runner.taskCacheEligible(spec, tc), "process executor must bypass task result caching")
	run := runner.executeRun(t.Context(), tc, 1)
	require.Equal(t, models.StatusPassed, run.Status, "error: %s", run.ErrorMsg)
	require.Zero(t, helper.calls.Load(), "deterministic-only run must never call helper engine")
}

func TestHelperEngine_RoutesResponderAndIndependentPromptGrader(t *testing.T) {
	var actorCalls atomic.Int32
	actor := &sessionAccountingEngine{
		execute: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
			n := actorCalls.Add(1)
			if n == 1 {
				return &execution.ExecutionResponse{
					SessionID:   "proc-1",
					Success:     true,
					FinalOutput: "Could you confirm the target region?",
				}, nil
			}
			return &execution.ExecutionResponse{
				SessionID:   req.SessionID,
				Success:     true,
				FinalOutput: "Deployed to " + req.Message,
			}, nil
		},
	}

	var responderModels []string
	helper := &spyHelperEngine{
		fn: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
			for _, tool := range req.Tools {
				switch tool.Name {
				case "responder_reply":
					responderModels = append(responderModels, req.ModelID)
					_, _ = tool.Handler(copilot.ToolInvocation{ToolName: "responder_reply", Arguments: map[string]any{"answer": "us-east"}})
					return &execution.ExecutionResponse{SessionID: "helper-resp", Success: true, FinalOutput: "replied"}, nil
				case "set_waza_grade_pass":
					_, _ = tool.Handler(copilot.ToolInvocation{ToolName: "set_waza_grade_pass", Arguments: map[string]any{"description": "deploy", "reason": "deployed cleanly"}})
					return &execution.ExecutionResponse{SessionID: "helper-judge", Success: true, FinalOutput: "graded"}, nil
				}
			}
			return &execution.ExecutionResponse{SessionID: "helper-other", Success: true, FinalOutput: "ok"}, nil
		},
	}

	spec := &models.EvalSpec{
		Name:      "helper-split",
		SkillName: "demo",
		Config:    models.Config{EngineType: "process", ModelID: "external-alias-model", JudgeModel: "copilot-judge-model", TrialsPerTask: 1, TimeoutSec: 30},
		Graders: []models.GraderConfig{{
			Identifier: "quality",
			Kind:       models.GraderKindPrompt,
			Parameters: models.PromptGraderParameters{Prompt: "Verify deployment succeeded."},
		}},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec), actor, WithHelperEngine(helper))
	tc := &models.TestCase{
		TestID: "t1",
		Stimulus: models.TaskStimulus{
			Message: "Deploy the app",
			Responder: &models.ResponderConfig{
				Instructions: "Answer with us-east when asked for region.",
				MaxFollowups: 1,
			},
		},
	}
	run := runner.executeRun(t.Context(), tc, 1)
	require.Equal(t, models.StatusPassed, run.Status, "error: %s", run.ErrorMsg)
	require.Equal(t, int32(2), actorCalls.Load(), "actor handles initial + follow-up turn")
	require.GreaterOrEqual(t, helper.calls.Load(), int32(2), "helper handles responder and prompt grader")
	require.Equal(t, []string{"copilot-judge-model"}, responderModels, "omitted responder.model must fall back to judge_model instead of external actor model alias")
	require.True(t, run.Validations["quality"].Passed)
}

func TestProcessEvidenceContextHelperProcess(t *testing.T) {
	if os.Getenv("WAZA_TEST_ORCH_PROCESS_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			os.Exit(2)
		}
		switch req.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": "0.1", "name": "orch-helper"}})
		case "execute":
			var p struct {
				Message   string `json:"message"`
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Message == "output-only" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"finalOutput": "done"},
				})
				continue
			}
			if p.Message == "explicit-empty-tools" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"finalOutput": "done", "toolCalls": []map[string]any{}},
				})
				continue
			}
			if p.Message == "explicit-empty-skills" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"finalOutput": "done", "skillInvocations": []map[string]any{}},
				})
				continue
			}
			if p.Message == "explicit-empty-events" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"finalOutput": "done",
						"events":      []map[string]any{},
						"usage":       map[string]any{"inputTokens": 10, "outputTokens": 5, "turns": 1},
					},
				})
				continue
			}
			if p.Message == "crash-eof" {
				os.Exit(1)
			}
			if p.Message == "explicit-zero-usage" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"sessionId":   "proc-zero-1",
						"finalOutput": "zero",
						"events":      []map[string]any{},
						"usage":       map[string]any{"inputTokens": 0, "outputTokens": 0, "turns": 0},
					},
				})
				continue
			}
			if p.Message == "partial-workspace-error" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"sessionId":      "proc-partial-err",
						"finalOutput":    "attempted bad write",
						"workspaceFiles": map[string]string{"../escape.txt": "nope"},
						"usage":          map[string]any{"inputTokens": 17, "outputTokens": 6, "turns": 1},
					},
				})
				continue
			}
			if p.SessionID == "" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"sessionId":   "proc-ev-1",
						"finalOutput": "Which region should I deploy to?",
						"success":     true,
						"events": []map[string]any{
							{"kind": "user_message", "content": p.Message},
							{"kind": "tool_execution_start", "toolCallId": "tc-1", "toolName": "inspect_env", "arguments": map[string]any{"target": "staging"}},
							{"kind": "tool_execution_complete", "toolCallId": "tc-1", "success": true, "result": "ready"},
							{"kind": "assistant_message", "content": "Which region should I deploy to?"},
						},
					},
				})
			} else {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"sessionId":   p.SessionID,
						"finalOutput": "Deployed to " + p.Message,
						"success":     true,
						"events": []map[string]any{
							{"kind": "user_message", "content": p.Message},
							{"kind": "assistant_message", "content": "Deployed to " + p.Message},
						},
					},
				})
			}
		case "shutdown":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestHelperEngine_MultiTurnEvidenceContextPromptGrading(t *testing.T) {
	actor := execution.NewProcessEngine("external-alias", &models.ProcessConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestProcessEvidenceContextHelperProcess$"},
		Env:     map[string]string{"WAZA_TEST_ORCH_PROCESS_HELPER": "1"},
	})
	require.NoError(t, actor.Initialize(t.Context()))
	t.Cleanup(func() { _ = actor.Shutdown(t.Context()) })

	helper := &spyHelperEngine{
		fn: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
			for _, tool := range req.Tools {
				if tool.Name == "responder_reply" {
					_, _ = tool.Handler(copilot.ToolInvocation{ToolName: "responder_reply", Arguments: map[string]any{"answer": "eu-west"}})
					return &execution.ExecutionResponse{SessionID: "helper-resp", Success: true, FinalOutput: "replied"}, nil
				}
			}
			return &execution.ExecutionResponse{SessionID: "helper-other", Success: true, FinalOutput: "ok"}, nil
		},
	}

	var judgePrompt string
	spec := &models.EvalSpec{
		Name:      "process-evidence-context",
		SkillName: "demo",
		Config:    models.Config{EngineType: "process", ModelID: "external-alias", JudgeModel: "copilot-judge-model", TrialsPerTask: 1, TimeoutSec: 30},
		Graders: []models.GraderConfig{{
			Identifier: "full_transcript_check",
			Kind:       models.GraderKindPrompt,
			Parameters: models.PromptGraderParameters{
				Prompt:          "Verify the agent inspected staging, asked for region, and deployed to eu-west.",
				EvidenceContext: &models.PromptEvidenceContext{},
			},
		}},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir())), actor, WithHelperEngine(helper))
	runner.evalRunID = "eval-proc-ev"
	runner.evidenceExecutor = scriptedEvidenceJudge(func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		judgePrompt = req.Message
		require.Equal(t, "copilot-judge-model", req.ModelID)
		for _, tool := range req.Tools {
			if tool.Name == "set_waza_grade_pass" {
				_, _ = tool.Handler(copilot.ToolInvocation{ToolName: "set_waza_grade_pass", Arguments: map[string]any{"description": "multi-turn", "reason": "verified all turns and tool events"}})
			}
		}
		return &execution.ExecutionResponse{SessionID: "ev-judge-1", Success: true, FinalOutput: "graded"}, nil
	})

	tc := &models.TestCase{
		TestID: "t-ev",
		Stimulus: models.TaskStimulus{
			Message: "Deploy the service",
			Responder: &models.ResponderConfig{
				Instructions: "Reply with eu-west when asked.",
				MaxFollowups: 1,
			},
		},
	}
	run := runner.executeRun(t.Context(), tc, 1)
	require.Equal(t, models.StatusPassed, run.Status, "error: %s", run.ErrorMsg)
	require.True(t, run.Validations["full_transcript_check"].Passed)
	require.Contains(t, judgePrompt, "inspect_env", "evidence_context judge must see turn-1 tool events")
	require.Contains(t, judgePrompt, "Which region should I deploy to?", "evidence_context judge must see turn-1 output")
	require.Contains(t, judgePrompt, "Deployed to eu-west", "evidence_context judge must see final turn output")
}

func TestProcessEngine_ToolEvidenceAvailabilityVsEmptyTrace(t *testing.T) {
	actor := execution.NewProcessEngine("external-alias", &models.ProcessConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestProcessEvidenceContextHelperProcess$"},
		Env:     map[string]string{"WAZA_TEST_ORCH_PROCESS_HELPER": "1"},
	})
	require.NoError(t, actor.Initialize(t.Context()))
	t.Cleanup(func() { _ = actor.Shutdown(t.Context()) })

	zero := 0
	emptyAllow := []models.ToolSpecParameters{}
	spec := &models.EvalSpec{
		Name:      "process-tool-evidence",
		SkillName: "demo",
		Config:    models.Config{EngineType: "process", ModelID: "external-alias", TrialsPerTask: 1, TimeoutSec: 30},
		Graders: []models.GraderConfig{
			{Identifier: "output_text", Kind: models.GraderKindText, Parameters: models.TextGraderParameters{Contains: []string{"done"}}},
			{Identifier: "no_forbidden_tools", Kind: models.GraderKindToolCalls, Parameters: models.ToolCallsGraderParameters{ForbiddenTools: []string{"bash"}, MaxCalls: &zero}},
			{Identifier: "allow_none", Kind: models.GraderKindToolConstraint, Parameters: models.ToolConstraintGraderParameters{AllowOnly: &emptyAllow}},
			{Identifier: "behavior_tools", Kind: models.GraderKindBehavior, Parameters: models.BehaviorGraderParameters{ForbiddenTools: []string{"bash"}}},
			{Identifier: "behavior_tokens", Kind: models.GraderKindBehavior, Parameters: models.BehaviorGraderParameters{MaxTokens: 100}},
			{Identifier: "no_forbidden_skills", Kind: models.GraderKindSkillInvocation, Parameters: models.SkillInvocationGraderParameters{ForbiddenSkills: []string{"danger-skill"}}},
		},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir())), actor)

	// 1) Output-only response omits events, toolCalls, skillInvocations, and usage: output grader passes, tool/skill/token graders fail closed.
	outOnlyRun := runner.executeRun(t.Context(), &models.TestCase{
		TestID:   "t-output-only",
		Stimulus: models.TaskStimulus{Message: "output-only"},
	}, 1)
	require.Equal(t, models.StatusFailed, outOnlyRun.Status)
	require.True(t, outOnlyRun.ToolEvidenceUnavailable)
	require.True(t, outOnlyRun.SkillEvidenceUnavailable)
	require.True(t, outOnlyRun.UsageEvidenceUnavailable)
	require.True(t, outOnlyRun.Validations["output_text"].Passed, "output-only graders must still pass")
	for _, name := range []string{"no_forbidden_tools", "allow_none", "behavior_tools"} {
		require.False(t, outOnlyRun.Validations[name].Passed, "grader %s must fail closed when tool evidence is unavailable", name)
		require.Contains(t, outOnlyRun.Validations[name].Feedback, "tool evidence unavailable")
	}
	require.False(t, outOnlyRun.Validations["behavior_tokens"].Passed)
	require.Contains(t, outOnlyRun.Validations["behavior_tokens"].Feedback, "Token usage unavailable")
	require.False(t, outOnlyRun.Validations["no_forbidden_skills"].Passed)
	require.Contains(t, outOnlyRun.Validations["no_forbidden_skills"].Feedback, "skill evidence unavailable")

	// 2) Explicitly empty toolCalls: [] satisfies tool graders while still failing skill_invocation closed.
	emptyToolsRun := runner.executeRun(t.Context(), &models.TestCase{
		TestID:   "t-explicit-empty-tools",
		Stimulus: models.TaskStimulus{Message: "explicit-empty-tools"},
	}, 1)
	require.False(t, emptyToolsRun.ToolEvidenceUnavailable)
	require.True(t, emptyToolsRun.SkillEvidenceUnavailable)
	for _, name := range []string{"output_text", "no_forbidden_tools", "allow_none", "behavior_tools"} {
		require.True(t, emptyToolsRun.Validations[name].Passed, "grader=%s feedback=%s", name, emptyToolsRun.Validations[name].Feedback)
	}
	require.False(t, emptyToolsRun.Validations["no_forbidden_skills"].Passed)

	// 3) Explicitly empty skillInvocations: [] satisfies skill_invocation while still failing tool graders closed.
	emptySkillsRun := runner.executeRun(t.Context(), &models.TestCase{
		TestID:   "t-explicit-empty-skills",
		Stimulus: models.TaskStimulus{Message: "explicit-empty-skills"},
	}, 1)
	require.True(t, emptySkillsRun.ToolEvidenceUnavailable)
	require.False(t, emptySkillsRun.SkillEvidenceUnavailable)
	require.True(t, emptySkillsRun.Validations["no_forbidden_skills"].Passed)
	require.False(t, emptySkillsRun.Validations["no_forbidden_tools"].Passed)

	// 4) Explicitly empty events: [] with reported usage proves observed zero tools/skills and measured tokens: all graders pass.
	emptyEvRun := runner.executeRun(t.Context(), &models.TestCase{
		TestID:   "t-explicit-empty-events",
		Stimulus: models.TaskStimulus{Message: "explicit-empty-events"},
	}, 1)
	require.Equal(t, models.StatusPassed, emptyEvRun.Status, "err=%s", emptyEvRun.ErrorMsg)
	require.False(t, emptyEvRun.ToolEvidenceUnavailable)
	require.False(t, emptyEvRun.SkillEvidenceUnavailable)
	require.False(t, emptyEvRun.UsageEvidenceUnavailable)
	for _, name := range []string{"output_text", "no_forbidden_tools", "allow_none", "behavior_tools", "behavior_tokens", "no_forbidden_skills"} {
		require.True(t, emptyEvRun.Validations[name].Passed, "grader=%s feedback=%s", name, emptyEvRun.Validations[name].Feedback)
	}
}

func TestProcessEngine_FailedPartialResponseRetainsSessionDigestAndUsage(t *testing.T) {
	actor := execution.NewProcessEngine("external-alias", &models.ProcessConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestProcessEvidenceContextHelperProcess$"},
		Env:     map[string]string{"WAZA_TEST_ORCH_PROCESS_HELPER": "1"},
	})
	require.NoError(t, actor.Initialize(t.Context()))
	t.Cleanup(func() { _ = actor.Shutdown(t.Context()) })

	spec := &models.EvalSpec{
		Name:      "process-partial-error",
		SkillName: "demo",
		Config:    models.Config{EngineType: "process", ModelID: "external-alias", TrialsPerTask: 1, TimeoutSec: 30},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir())), actor)

	run := runner.executeRun(t.Context(), &models.TestCase{
		TestID:   "t-partial-err",
		Stimulus: models.TaskStimulus{Message: "partial-workspace-error"},
	}, 1)
	require.Equal(t, models.StatusError, run.Status)
	require.Contains(t, run.ErrorMsg, "invalid workspace file path")
	require.Equal(t, "proc-1:proc-partial-err", run.SessionDigest.SessionID)
	require.NotNil(t, run.SessionDigest.Usage)
	require.Equal(t, 17, run.SessionDigest.Usage.InputTokens)
	require.NotNil(t, run.Usage)
	require.Equal(t, 17, run.Usage.InputTokens)

	// UpdateOutcomeUsage must preserve/restore the observed session usage on failed attempts.
	outcome := &models.EvaluationOutcome{
		TestOutcomes: []models.TestOutcome{{
			TestID: "t-partial-err",
			Status: models.StatusError,
			Runs:   []models.RunResult{run},
		}},
	}
	outcome.TestOutcomes[0].Runs[0].Usage = nil
	outcome.TestOutcomes[0].Runs[0].SessionDigest.Usage = nil
	execution.UpdateOutcomeUsage(outcome, actor)
	restored := outcome.TestOutcomes[0].Runs[0]
	require.NotNil(t, restored.SessionDigest.Usage)
	require.Equal(t, 17, restored.SessionDigest.Usage.InputTokens)
	require.NotNil(t, restored.Usage)
	require.Equal(t, 17, restored.Usage.InputTokens)
}

func TestProcessEngine_TrustedExecutionCounterBounds(t *testing.T) {
	actor := execution.NewProcessEngine("external-alias", &models.ProcessConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestProcessEvidenceContextHelperProcess$"},
		Env:     map[string]string{"WAZA_TEST_ORCH_PROCESS_HELPER": "1"},
	})
	require.NoError(t, actor.Initialize(t.Context()))
	t.Cleanup(func() { _ = actor.Shutdown(t.Context()) })

	spec := &models.EvalSpec{
		Name:      "process-usage-count",
		SkillName: "demo",
		Config:    models.Config{EngineType: "process", ModelID: "external-alias", TrialsPerTask: 1, TimeoutSec: 30},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir())), actor)

	// 1) Successful dispatch records exact lower=1, upper=1 (trusted concrete engine).
	counterOK := &taskExecutionCounter{}
	markerOK := &taskExecutionMarker{counter: counterOK}
	ctxOK := context.WithValue(t.Context(), taskExecutionMarkerKey{}, markerOK)
	resp, err := runner.executeActorRecorded(ctxOK, &execution.ExecutionRequest{Message: "output-only"})
	require.NoError(t, err)
	require.True(t, resp.Success)
	markerOK.finish()
	lo, hi := counterOK.bounds()
	require.Equal(t, 1, lo)
	require.Equal(t, 1, hi)

	// 2) Pre-dispatch failure (invalid WorkDir and JSON-encode failure) records exact lower=0, upper=0.
	counterPre := &taskExecutionCounter{}
	markerPre := &taskExecutionMarker{counter: counterPre}
	ctxPre := context.WithValue(t.Context(), taskExecutionMarkerKey{}, markerPre)
	_, err = runner.executeActorRecorded(ctxPre, &execution.ExecutionRequest{Message: "output-only", WorkDir: "../escape"})
	require.Error(t, err)
	markerPre.finish()
	lo, hi = counterPre.bounds()
	require.Equal(t, 0, lo)
	require.Equal(t, 0, hi)

	counterEnc := &taskExecutionCounter{}
	markerEnc := &taskExecutionMarker{counter: counterEnc}
	ctxEnc := context.WithValue(t.Context(), taskExecutionMarkerKey{}, markerEnc)
	_, err = runner.executeActorRecorded(ctxEnc, &execution.ExecutionRequest{
		Message: "output-only",
		Context: map[string]any{"bad": func() {}},
	})
	require.ErrorContains(t, err, "encode execute request")
	markerEnc.finish()
	lo, hi = counterEnc.bounds()
	require.Equal(t, 0, lo)
	require.Equal(t, 0, hi)

	// 3) Transport EOF after dispatch without adapter response keeps uncertainty (lower=0, upper=1).
	counterEOF := &taskExecutionCounter{}
	markerEOF := &taskExecutionMarker{counter: counterEOF}
	ctxEOF := context.WithValue(t.Context(), taskExecutionMarkerKey{}, markerEOF)
	_, err = runner.executeActorRecorded(ctxEOF, &execution.ExecutionRequest{Message: "crash-eof"})
	require.Error(t, err)
	markerEOF.finish()
	lo, hi = counterEOF.bounds()
	require.Equal(t, 0, lo)
	require.Equal(t, 1, hi)

	// 4) Full process run with explicit zero counters preserves measured zero through Evaluate/AggregateUsageStats.
	zeroRun := runner.executeRun(t.Context(), &models.TestCase{
		TestID:   "t-zero-usage",
		Stimulus: models.TaskStimulus{Message: "explicit-zero-usage"},
	}, 1)
	require.Equal(t, models.StatusPassed, zeroRun.Status)
	require.False(t, zeroRun.UsageEvidenceUnavailable)
	require.False(t, zeroRun.TurnEvidenceUnavailable)
	require.NotNil(t, zeroRun.Usage)
	require.Equal(t, models.UsageProviderCustom, zeroRun.Usage.Provider)
	aggZero := models.AggregateUsageStats([]*models.UsageStats{zeroRun.Usage})
	require.NotNil(t, aggZero)
	require.False(t, aggZero.TokensUnavailable)
}

func TestMergeLaterTurnResponse_PropagatesUnavailableFromFailedFollowUp(t *testing.T) {
	base := &execution.ExecutionResponse{
		Success:     true,
		FinalOutput: "turn 1",
	}
	failedFollow := &execution.ExecutionResponse{
		Success:                  false,
		ErrorMsg:                 "follow-up failed",
		ToolEvidenceUnavailable:  true,
		SkillEvidenceUnavailable: true,
		UsageEvidenceUnavailable: true,
		TurnEvidenceUnavailable:  true,
	}
	merged := mergeLaterTurnResponse(base, failedFollow, errors.New("rpc timeout"))
	require.False(t, merged)
	require.True(t, base.ToolEvidenceUnavailable)
	require.True(t, base.SkillEvidenceUnavailable)
	require.True(t, base.UsageEvidenceUnavailable)
	require.True(t, base.TurnEvidenceUnavailable)
}
