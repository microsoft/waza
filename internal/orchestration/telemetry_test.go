package orchestration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/responder"
	"github.com/microsoft/waza/internal/telemetry"
	"github.com/microsoft/waza/internal/utils"
	"github.com/stretchr/testify/require"
)

type traceTestEngine struct {
	sessionAccountingEngine
	complete bool
}

func (e *traceTestEngine) SessionUsageObservation(string) execution.SessionUsageObservation {
	return execution.SessionUsageObservation{Source: "rpc", Complete: e.complete, ModelAttributionComplete: e.complete}
}

// exportedTraceAttribute is one stdouttrace attribute, encoded as a
// single-entry object using the OpenTelemetry non-OTLP representation.
type exportedTraceAttribute map[string]any

type exportedTraceEvent struct {
	Name       string
	Time       time.Time
	Attributes []exportedTraceAttribute
}

type exportedTraceSpan struct {
	Name               string
	StartTime, EndTime time.Time
	SpanContext        struct{ SpanID string }
	Parent             struct{ SpanID string }
	Attributes         []exportedTraceAttribute
	Events             []exportedTraceEvent
	DroppedEvents      int
	Status             struct{ Code string }
}

func traceAttributes(attrs []exportedTraceAttribute) map[string]any {
	result := make(map[string]any)
	for _, attr := range attrs {
		for key, value := range attr {
			result[key] = value
		}
	}
	return result
}

func recordingTraceRunner(t *testing.T, engine *traceTestEngine, includePayloads ...bool) (*EvalRunner, func() []exportedTraceSpan) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	cfg := telemetry.Config{Exporter: telemetry.ExporterFile, FilePath: path}
	if len(includePayloads) > 0 {
		cfg.IncludePayloads = includePayloads[0]
	}
	p, err := telemetry.New(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, p.Shutdown(context.Background())) })
	spec := &models.EvalSpec{Config: models.Config{EngineType: "mock", TrialsPerTask: 1, TimeoutSec: 30}}
	runner := NewEvalRunner(config.NewEvalConfig(spec), engine, WithTelemetry(p))
	return runner, func() []exportedTraceSpan {
		require.NoError(t, p.Shutdown(context.Background()))
		file, err := os.Open(path)
		require.NoError(t, err)
		defer func() { require.NoError(t, file.Close()) }()
		decoder := json.NewDecoder(file)
		var spans []exportedTraceSpan
		for {
			var span exportedTraceSpan
			err := decoder.Decode(&span)
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err)
			spans = append(spans, span)
		}
		require.NotEmpty(t, spans)
		return spans
	}
}

func usageTraceEvents(spans []exportedTraceSpan) []map[string]any {
	var events []map[string]any
	for _, span := range spans {
		for _, event := range span.Events {
			if event.Name == "waza.usage" {
				events = append(events, traceAttributes(event.Attributes))
			}
		}
	}
	return events
}

func TestTraceProductionTurnsExcludeFollowUpsAndGrading(t *testing.T) {
	for _, path := range []string{"follow-ups", "responder"} {
		t.Run(path, func(t *testing.T) {
			engine := &traceTestEngine{complete: true}
			calls := 0
			var followStarted, gradingStarted time.Time
			engine.execute = func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
				if len(req.Tools) > 0 {
					gradingStarted = time.Now()
					_, err := req.Tools[0].Handler(copilot.ToolInvocation{Arguments: map[string]any{"description": "pass"}})
					return &execution.ExecutionResponse{SessionID: "judge", Success: true}, err
				}
				calls++
				input := 100
				if calls == 2 {
					followStarted = time.Now()
					input = 180
				}
				return &execution.ExecutionResponse{
					SessionID: "session", Success: true, FinalOutput: "private answer",
					UsageIsCumulative: true, UsageRevision: uint64(calls),
					Usage: &models.UsageStats{InputTokens: input},
				}, nil
			}
			runner, read := recordingTraceRunner(t, engine)
			runner.cfg.Spec().Config.TrialsPerTask = 3
			tc := &models.TestCase{
				TestID: "task", Stimulus: models.TaskStimulus{Message: "private prompt"},
				Validators: []models.ValidatorInline{{Identifier: "judge", Kind: models.GraderKindPrompt,
					Parameters: models.PromptGraderParameters{Prompt: "grade"}}},
			}
			if path == "follow-ups" {
				tc.Stimulus.FollowUps = []string{"private follow-up"}
			} else {
				tc.Stimulus.Responder = &models.ResponderConfig{Instructions: "reply", MaxFollowups: 1}
				runner.newClassifier = func(models.ResponderConfig, string) responderClassifier {
					return &scriptedClassifier{decisions: []responder.Decision{{Kind: responder.DecisionReply, Answer: "private follow-up"}}}
				}
			}
			ctx, task := telemetry.StartTaskSpan(t.Context(), runner.telemetry, telemetry.TaskInfo{TestID: "task"})
			run := runner.executeRun(ctx, tc, 3)
			task.End()
			require.Equal(t, models.StatusPassed, run.Status)
			require.Equal(t, 2, calls)
			require.False(t, gradingStarted.IsZero(), "must exercise the production grading path")
			spans := read()
			var turns []exportedTraceSpan
			for _, span := range spans {
				require.NotEqual(t, "waza.model_call", span.Name, "aggregate usage is not a call")
				if span.Name == "waza.turn" {
					turns = append(turns, span)
					require.Equal(t, task.SpanContext().SpanID().String(), span.Parent.SpanID)
					attrs := traceAttributes(span.Attributes)
					require.Equal(t, float64(3), attrs["waza.turn.trial"])
					require.Equal(t, "mock", attrs["waza.eval.engine"])
					require.NotContains(t, attrs, "gen_ai.system")
					require.NotContains(t, attrs, "gen_ai.prompt")
					require.NotContains(t, attrs, "gen_ai.completion")
					require.NotContains(t, attrs, "waza.prompt")
					require.NotContains(t, attrs, "waza.completion")
					require.NotEmpty(t, attrs["waza.prompt.sha256"])
					require.NotEmpty(t, attrs["waza.completion.sha256"])
					require.False(t, span.EndTime.After(gradingStarted))
				}
			}
			require.Len(t, turns, 2)
			require.False(t, turns[0].EndTime.After(followStarted))
			events := usageTraceEvents(spans)
			require.Len(t, events, 3)
			require.Equal(t, float64(100), events[0]["gen_ai.usage.input_tokens"])
			require.Equal(t, float64(80), events[1]["gen_ai.usage.input_tokens"])
			require.Equal(t, "session_delta", events[1]["waza.usage.scope"])
			require.Equal(t, "missing", events[2]["waza.usage.state"])
		})
	}
}

func TestTraceResponderFailurePreservesActorUsageAndPrivacy(t *testing.T) {
	const (
		prompt       = "PRIVATE_ACTOR_PROMPT"
		output       = "PRIVATE_ACTOR_OUTPUT"
		argument     = "PRIVATE_RESPONDER_ARGUMENT"
		callID       = "PRIVATE_RESPONDER_CALL_ID"
		turnID       = "PRIVATE_RESPONDER_TURN_ID"
		decisionTool = "responder_stop"
	)
	for _, failure := range []string{"malformed", "policy_denial"} {
		for _, includePayloads := range []bool{false, true} {
			name := failure + map[bool]string{false: "/redacted", true: "/payloads"}[includePayloads]
			t.Run(name, func(t *testing.T) {
				var logs bytes.Buffer
				oldLogger := slog.Default()
				slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
				t.Cleanup(func() { slog.SetDefault(oldLogger) })

				engine := &traceTestEngine{complete: true}
				actorCalls := 0
				engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
					actorCalls++
					return &execution.ExecutionResponse{
						SessionID: "actor-session", Success: true, FinalOutput: output,
						Usage: &models.UsageStats{Provider: models.UsageProviderCustom, InputTokens: 17, PremiumRequests: 2},
					}, nil
				}
				runner, read := recordingTraceRunner(t, engine, includePayloads)
				classifierCalls := 0
				exec := responderExecutorFunc(func(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
					classifierCalls++
					require.NotNil(t, req.ToolPolicy)
					require.Len(t, req.Tools, 3)
					require.True(t, req.ToolPolicy.IsAllowed("custom:"+decisionTool))
					require.False(t, req.ToolPolicy.IsAllowed("builtin:bash"))
					var handler copilot.ToolHandler
					for _, tool := range req.Tools {
						if tool.Name == decisionTool {
							handler = tool.Handler
						}
					}
					require.NotNil(t, handler)
					args := map[string]any{}
					if failure == "malformed" {
						args["unexpected"] = argument
					}
					_, err := handler(copilot.ToolInvocation{ToolCallID: callID, Arguments: args})
					if failure == "malformed" {
						require.Error(t, err)
					} else {
						require.NoError(t, err)
					}
					turn := turnID
					resp := &execution.ExecutionResponse{
						SessionID: "classifier-session", Success: true,
						Usage: &models.UsageStats{InputTokens: 999},
						Events: copilotevents.FromSDK([]copilot.SessionEvent{
							{Data: &copilot.AssistantMessageData{TurnID: &turn, ToolRequests: []copilot.AssistantMessageToolRequest{{ToolCallID: callID, Name: decisionTool}}}},
							{Data: &copilot.ToolExecutionCompleteData{ToolCallID: callID, TurnID: &turn, Success: err == nil}},
						}),
					}
					if failure == "policy_denial" {
						resp.ToolPolicyDenials = []execution.ToolPolicyDenial{{Tool: "bash", Kind: "shell", Reason: "not allowed"}}
					}
					return resp, nil
				})
				runner.newClassifier = func(cfg models.ResponderConfig, model string) responderClassifier {
					return responder.New(exec, cfg, model)
				}
				outcome, cached := runner.runTest(t.Context(), &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{
					Message: prompt, Responder: &models.ResponderConfig{Instructions: "answer", MaxFollowups: 1},
				}}, 1, 1)
				require.False(t, cached)
				require.Equal(t, models.StatusError, outcome.Status)
				require.Len(t, outcome.Runs, 1)
				run := outcome.Runs[0]
				require.Equal(t, 1, actorCalls)
				require.Equal(t, 1, classifierCalls)
				require.Equal(t, models.StatusError, run.Status)
				require.NotNil(t, run.Responder)
				require.Equal(t, models.ResponderOutcomeError, run.Responder.Outcome)
				require.Zero(t, run.Responder.FollowupsSent)
				if failure == "malformed" {
					require.Contains(t, run.ErrorMsg, "responder_stop requires an empty argument object")
					require.Contains(t, logs.String(), "responder decision call rejected")
				} else {
					require.Contains(t, run.ErrorMsg, "tool policy violation: 1 tool call(s) denied")
				}

				spans := read()
				var taskSpan, turnSpan *exportedTraceSpan
				for i := range spans {
					switch spans[i].Name {
					case "waza.task":
						taskSpan = &spans[i]
					case "waza.turn":
						require.Nil(t, turnSpan, "classification must not create an actor turn")
						turnSpan = &spans[i]
					}
				}
				require.NotNil(t, taskSpan)
				require.NotNil(t, turnSpan)
				require.Equal(t, taskSpan.SpanContext.SpanID, turnSpan.Parent.SpanID)
				usage := usageTraceEvents(spans)
				require.Len(t, usage, 1, "classifier usage must not be attributed to an actor turn")
				require.Len(t, usageTraceEvents([]exportedTraceSpan{*turnSpan}), 1)
				require.Equal(t, "available", usage[0]["waza.usage.state"])
				require.Equal(t, "execution_delta", usage[0]["waza.usage.scope"])
				require.Equal(t, models.UsageProviderCustom, usage[0]["waza.usage.provider"])
				require.Equal(t, float64(17), usage[0]["gen_ai.usage.input_tokens"])
				require.NotContains(t, usage[0], "waza.usage.premium_request_cost")
				if failure == "malformed" {
					require.Len(t, taskSpan.Events, 1)
					event := taskSpan.Events[0]
					require.Equal(t, "waza.responder.decision_calls", event.Name)
					require.False(t, event.Time.Before(turnSpan.EndTime))
					require.False(t, event.Time.After(taskSpan.EndTime))
					attrs := traceAttributes(event.Attributes)
					require.Equal(t, float64(1), attrs["waza.responder.decision.call_count"])
					require.Equal(t, []any{float64(0)}, attrs["waza.responder.decision.call.response_index"])
					require.Equal(t, []any{decisionTool}, attrs["waza.responder.decision.call.tool"])
					require.Equal(t, []any{"rejected_malformed"}, attrs["waza.responder.decision.call.outcome"])
					require.Equal(t, []any{float64(0)}, attrs["waza.responder.decision.call.answer_length"])
				} else {
					require.Empty(t, taskSpan.Events)
				}
				attrs := traceAttributes(turnSpan.Attributes)
				require.NotNil(t, run.Prompt)
				require.Contains(t, *run.Prompt, prompt)
				if includePayloads {
					require.Equal(t, *run.Prompt, attrs["waza.prompt"])
					require.Equal(t, output, attrs["waza.completion"])
				} else {
					require.NotContains(t, attrs, "waza.prompt")
					require.NotContains(t, attrs, "waza.completion")
					require.NotEmpty(t, attrs["waza.prompt.sha256"])
					require.NotEmpty(t, attrs["waza.completion.sha256"])
				}
				traceJSON, err := json.Marshal(spans)
				require.NoError(t, err)
				for _, secret := range []string{argument, callID, turnID} {
					require.NotContains(t, string(traceJSON), secret)
					require.NotContains(t, logs.String(), secret)
				}
				if !includePayloads {
					require.NotContains(t, string(traceJSON), prompt)
					require.NotContains(t, string(traceJSON), output)
				}
			})
		}
	}
}

func TestTraceNilCheckpointResponseInvalidatesSessionBaseline(t *testing.T) {
	for _, failure := range []error{errors.New("grader failed"), context.Canceled} {
		t.Run(failure.Error(), func(t *testing.T) {
			engine := &traceTestEngine{complete: true}
			engine.usage = make(map[string]*models.UsageStats)
			actors, judges := 0, 0
			engine.execute = func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
				if len(req.Tools) > 0 {
					judges++
					require.Equal(t, "s", req.SessionID)
					engine.usage["s"] = &models.UsageStats{InputTokens: 150}
					return nil, failure
				}
				actors++
				tokens := []int{100, 180, 200}[actors-1]
				engine.usage["s"] = &models.UsageStats{InputTokens: tokens}
				revision := actors
				if actors > 1 {
					revision++
				}
				return &execution.ExecutionResponse{SessionID: "s", Success: true, FinalOutput: "answer",
					UsageIsCumulative: true, UsageRevision: uint64(revision), Usage: engine.usage["s"]}, nil
			}
			runner, read := recordingTraceRunner(t, engine)
			run := runner.executeRun(t.Context(), &models.TestCase{
				TestID: "task", Stimulus: models.TaskStimulus{Message: "answer", FollowUps: []string{"next", "last"}},
				Checkpoints: []models.Checkpoint{{AfterTurn: 1, OnFailure: models.CheckpointContinue,
					Graders: []models.ValidatorInline{{Identifier: "judge", Kind: models.GraderKindPrompt,
						Parameters: models.PromptGraderParameters{Prompt: "grade", ContinueSession: true}}}}},
			}, 1)
			require.Equal(t, 3, actors, "the failed checkpoint must not stop later actor turns")
			require.Equal(t, 1, judges)
			require.Len(t, run.Checkpoints, 1)
			require.NotEqual(t, models.StatusPassed, run.Checkpoints[0].Status)
			events := usageTraceEvents(read())
			require.Len(t, events, 4)
			for i, state := range []string{"available", "missing", "baseline_unavailable", "available"} {
				require.Equal(t, state, events[i]["waza.usage.state"])
				require.Equal(t, "s", events[i]["waza.session.id"])
				if i == 1 {
					require.Equal(t, "unavailable", events[i]["waza.usage.scope"])
				} else {
					require.Equal(t, "session_delta", events[i]["waza.usage.scope"])
				}
			}
			require.Equal(t, float64(100), events[0]["gen_ai.usage.input_tokens"])
			require.NotContains(t, events[1], "gen_ai.usage.input_tokens")
			require.NotContains(t, events[2], "gen_ai.usage.input_tokens")
			require.Equal(t, float64(20), events[3]["gen_ai.usage.input_tokens"])
		})
	}
}

func TestTraceNilEvidenceJudgeResponseDoesNotInventSession(t *testing.T) {
	runner, _ := evidenceRunner(t)
	recording, read := recordingTraceRunner(t, &traceTestEngine{})
	runner.telemetry = recording.telemetry
	runner.cfg.Spec().Graders = []models.GraderConfig{evidenceConfig("judge")}
	calls := 0
	runner.evidenceExecutor = scriptedEvidenceJudge(func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		calls++
		require.Empty(t, req.SessionID, "isolated judge must not continue the actor session")
		return nil, errors.New("judge failed")
	})
	run := runner.executeAttempt(t.Context(), &models.TestCase{
		TestID: "task", Stimulus: models.TaskStimulus{Message: "Produce a report"},
	}, 1, 1)
	require.Equal(t, 1, calls)
	require.NotEqual(t, models.StatusPassed, run.Status)
	var events []map[string]any
	for _, span := range read() {
		if span.Name == "waza.grading" {
			events = append(events, usageTraceEvents([]exportedTraceSpan{span})...)
		}
	}
	require.Len(t, events, 1)
	require.Equal(t, "missing", events[0]["waza.usage.state"])
	require.Equal(t, "unavailable", events[0]["waza.usage.scope"])
	require.NotContains(t, events[0], "waza.session.id")
	require.NotContains(t, events[0], "gen_ai.usage.input_tokens")
}

func TestTraceUsageAvailabilityAndOrdering(t *testing.T) {
	snapshot := func(tokens int, revision uint64) *execution.ExecutionResponse {
		return &execution.ExecutionResponse{SessionID: "s", Success: true, UsageIsCumulative: true,
			UsageRevision: revision, Usage: &models.UsageStats{InputTokens: tokens}}
	}
	for _, test := range []struct {
		name      string
		resumed   bool
		responses []*execution.ExecutionResponse
		states    []string
		values    []any
	}{
		{"cumulative", false, []*execution.ExecutionResponse{snapshot(100, 1), snapshot(180, 2)}, []string{"available", "available"}, []any{float64(100), float64(80)}},
		{"resumed unknown", true, []*execution.ExecutionResponse{snapshot(100, 1), snapshot(180, 2)}, []string{"baseline_unavailable", "available"}, []any{nil, float64(80)}},
		{"missing then complete", false, []*execution.ExecutionResponse{{SessionID: "s", Success: true, UsageIsCumulative: true}, snapshot(180, 2), snapshot(200, 3)}, []string{"missing", "baseline_unavailable", "available"}, []any{nil, nil, float64(20)}},
		{"reset", false, []*execution.ExecutionResponse{snapshot(100, 1), snapshot(80, 2), snapshot(90, 3)}, []string{"available", "reset_or_incompatible", "available"}, []any{float64(100), nil, float64(10)}},
		{"stale and duplicate", false, []*execution.ExecutionResponse{snapshot(100, 2), snapshot(50, 1), snapshot(100, 2), snapshot(180, 3)}, []string{"available", "out_of_order", "out_of_order", "available"}, []any{float64(100), nil, nil, float64(80)}},
		{"recorded zero", false, []*execution.ExecutionResponse{snapshot(0, 1)}, []string{"available"}, []any{float64(0)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine := &traceTestEngine{complete: true}
			runner, read := recordingTraceRunner(t, engine)
			ctx := context.WithValue(t.Context(), traceUsageKey{}, make(traceUsageState))
			for i, response := range test.responses {
				engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) { return response, nil }
				req := &execution.ExecutionRequest{}
				if i > 0 || test.resumed {
					req.SessionID = "s"
				}
				_, err := runner.executeTracedActor(ctx, req, telemetry.TurnInfo{Number: i + 1})
				require.NoError(t, err)
			}
			events := usageTraceEvents(read())
			require.Len(t, events, len(test.states))
			for i, event := range events {
				require.Equal(t, test.states[i], event["waza.usage.state"])
				require.Equal(t, test.values[i], event["gen_ai.usage.input_tokens"])
			}
		})
	}
}

func TestTraceUnavailableStaleUsageCannotReplaceAcceptedBaseline(t *testing.T) {
	engine := &traceTestEngine{complete: true}
	runner, read := recordingTraceRunner(t, engine)
	ctx := context.WithValue(t.Context(), traceUsageKey{}, make(traceUsageState))
	for i, observation := range []struct {
		tokens   *int
		revision uint64
		complete bool
	}{
		{utils.Ptr(100), 3, true},
		{nil, 1, true},
		{utils.Ptr(-1), 2, true},
		{utils.Ptr(80), 0, false},
		{utils.Ptr(80), 2, true},
		{utils.Ptr(100), 3, true},
		{utils.Ptr(180), 4, true},
	} {
		engine.complete = observation.complete
		response := &execution.ExecutionResponse{SessionID: "s", Success: true, UsageIsCumulative: true, UsageRevision: observation.revision}
		if observation.tokens != nil {
			response.Usage = &models.UsageStats{InputTokens: *observation.tokens}
		}
		engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) { return response, nil }
		req := &execution.ExecutionRequest{}
		if i > 0 {
			req.SessionID = "s"
		}
		_, err := runner.executeTracedActor(ctx, req, telemetry.TurnInfo{Number: i + 1})
		require.NoError(t, err)
	}
	events := usageTraceEvents(read())
	require.Len(t, events, 7)
	require.Equal(t, float64(100), events[0]["gen_ai.usage.input_tokens"])
	for _, event := range events[1:6] {
		require.Equal(t, "out_of_order", event["waza.usage.state"])
		require.NotContains(t, event, "gen_ai.usage.input_tokens")
	}
	require.Equal(t, "available", events[6]["waza.usage.state"])
	require.Equal(t, float64(80), events[6]["gen_ai.usage.input_tokens"])
}

func TestTraceUsageSurvivesOperationObservationEviction(t *testing.T) {
	for _, perModel := range []bool{false, true} {
		t.Run(strconv.FormatBool(perModel), func(t *testing.T) {
			engine := &traceTestEngine{complete: true}
			runner, read := recordingTraceRunner(t, engine)
			ctx := context.WithValue(t.Context(), traceUsageKey{}, make(traceUsageState))
			for i := range 2 {
				response := &execution.ExecutionResponse{
					SessionID: "s", Success: true, UsageIsCumulative: true, UsageRevision: uint64(i + 1),
					Usage: &models.UsageStats{InputTokens: 100 + i*80},
				}
				if perModel {
					response.Usage.ModelMetrics = map[string]models.ModelUsage{
						"a": {InputTokens: 60 + i*50},
						"b": {InputTokens: 40 + i*30},
					}
				}
				for n := range 256 {
					response.Events = append(response.Events, copilotevents.FromSDK([]copilot.SessionEvent{
						{Data: &copilot.AssistantUsageData{Model: "a"}},
					})...)
					response.ToolCalls = append(response.ToolCalls, models.ToolCall{ID: strconv.Itoa(n), Name: "view"})
				}
				engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) { return response, nil }
				request := &execution.ExecutionRequest{}
				if i > 0 {
					request.SessionID = "s"
				}
				_, err := runner.executeTracedActor(ctx, request, telemetry.TurnInfo{Number: i + 1})
				require.NoError(t, err)
			}
			spans := read()
			require.Len(t, spans, 2)
			for _, span := range spans {
				require.Positive(t, span.DroppedEvents, "fixture must exceed the exporter event capacity")
			}
			events := usageTraceEvents(spans)
			expected := 2
			if perModel {
				expected = 4
			}
			require.Len(t, events, expected)
			var total float64
			for _, event := range events {
				require.Equal(t, "available", event["waza.usage.state"])
				require.Equal(t, "s", event["waza.session.id"])
				tokens, ok := event["gen_ai.usage.input_tokens"].(float64)
				require.True(t, ok, "available usage must contain numeric input tokens")
				total += tokens
			}
			require.Equal(t, float64(180), total)
		})
	}
}

func TestTraceOperationsUseOnlyObservedBoundariesAndIdentity(t *testing.T) {
	engine := &traceTestEngine{complete: true}
	start := time.Unix(100, 0).UTC()
	end := start.Add(3 * time.Second)
	engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		return &execution.ExecutionResponse{Success: true, Events: copilotevents.FromSDK([]copilot.SessionEvent{
			{Timestamp: start, Data: &copilot.ToolExecutionStartData{ToolCallID: "tool-1", ToolName: "view", Arguments: map[string]any{"path": "private"}}},
			{Timestamp: end, Data: &copilot.ToolExecutionCompleteData{ToolCallID: "tool-1", Success: false,
				Result: &copilot.ToolExecutionCompleteResult{Content: "not found"}}},
			{Timestamp: end, Data: &copilot.AssistantUsageData{Model: "same-model", APICallID: utils.Ptr("call-1"), Duration: utils.Ptr(int64(20))}},
			{Timestamp: end, Data: &copilot.AssistantUsageData{Model: "same-model", APICallID: utils.Ptr("call-2")}},
		}), ToolCalls: []models.ToolCall{
			{ID: "tool-1", Name: "view"},
			{ID: "tool-2", Name: "unknown", Success: false},
		}}, nil
	}
	runner, read := recordingTraceRunner(t, engine, true)
	_, err := runner.executeTracedActor(t.Context(), &execution.ExecutionRequest{}, telemetry.TurnInfo{Number: 1})
	require.NoError(t, err)
	spans := read()
	require.Len(t, spans, 2)
	require.Equal(t, "waza.tool_call", spans[0].Name)
	require.Equal(t, start, spans[0].StartTime)
	require.Equal(t, end, spans[0].EndTime)
	require.Equal(t, spans[1].SpanContext.SpanID, spans[0].Parent.SpanID)
	tool := traceAttributes(spans[0].Attributes)
	require.Equal(t, false, tool["waza.tool.success"])
	require.Equal(t, `{"path":"private"}`, tool["waza.tool.arguments"])
	result, ok := tool["waza.tool.result"].(string)
	require.True(t, ok)
	var resultFields map[string]any
	require.NoError(t, json.Unmarshal([]byte(result), &resultFields))
	require.Equal(t, "not found", resultFields["content"])
	require.NotContains(t, tool, "gen_ai.tool.arguments")
	require.NotContains(t, tool, "gen_ai.tool.result")
	var callIDs []any
	for _, event := range spans[1].Events {
		attrs := traceAttributes(event.Attributes)
		switch event.Name {
		case "waza.model_observation":
			require.Equal(t, "unavailable", attrs["waza.observation.timing"])
			require.NotContains(t, attrs, "gen_ai.usage.input_tokens", "usage is counted only in aggregate delta events")
			callIDs = append(callIDs, attrs["waza.model.call.id"])
		case "waza.tool_observation":
			require.Equal(t, "tool-2", attrs["gen_ai.tool.call.id"])
			require.Equal(t, "unavailable", attrs["waza.observation.timing"])
		}
	}
	require.Equal(t, []any{"call-1", "call-2"}, callIDs)
}

func TestTraceTurnEndsOnExecutionFailure(t *testing.T) {
	for _, cause := range []error{errors.New("private engine error"), context.Canceled, context.DeadlineExceeded} {
		t.Run(cause.Error(), func(t *testing.T) {
			engine := &traceTestEngine{}
			engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) { return nil, cause }
			runner, read := recordingTraceRunner(t, engine)
			run := runner.executeRun(t.Context(), &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "private"}}, 1)
			require.Equal(t, models.StatusError, run.Status)
			spans := read()
			require.Len(t, spans, 1)
			require.Equal(t, "Error", spans[0].Status.Code)
			require.False(t, spans[0].EndTime.Before(spans[0].StartTime))
			require.Equal(t, "missing", usageTraceEvents(spans)[0]["waza.usage.state"])
		})
	}
}

func TestTraceEqualToolBoundariesDoNotInventDuration(t *testing.T) {
	engine := &traceTestEngine{complete: true}
	engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		at := time.Unix(100, 0)
		return &execution.ExecutionResponse{Success: true, Events: copilotevents.FromSDK([]copilot.SessionEvent{
			{Timestamp: at, Data: &copilot.ToolExecutionStartData{ToolCallID: "tool", ToolName: "view"}},
			{Timestamp: at, Data: &copilot.ToolExecutionCompleteData{ToolCallID: "tool", Success: true}},
		}), ToolCalls: []models.ToolCall{{ID: "tool", Name: "view", Success: true}}}, nil
	}
	runner, read := recordingTraceRunner(t, engine)
	_, err := runner.executeTracedActor(t.Context(), &execution.ExecutionRequest{}, telemetry.TurnInfo{Number: 1})
	require.NoError(t, err)
	spans := read()
	require.Len(t, spans, 1)
	var observations int
	for _, event := range spans[0].Events {
		if event.Name == "waza.tool_observation" {
			observations++
			require.Equal(t, "unavailable", traceAttributes(event.Attributes)["waza.observation.timing"])
		}
	}
	require.Equal(t, 1, observations)
}

func TestTraceProductionGraderUsageReconcilesWithSavedSession(t *testing.T) {
	for _, checkpoint := range []bool{false, true} {
		for _, followUp := range []bool{false, true} {
			t.Run("checkpoint="+strconv.FormatBool(checkpoint)+"/followUp="+strconv.FormatBool(followUp), func(t *testing.T) {
				engine := &traceTestEngine{complete: true}
				calls := 0
				engine.execute = func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
					calls++
					if len(req.Tools) > 0 {
						require.Equal(t, "s", req.SessionID)
						_, err := req.Tools[0].Handler(copilot.ToolInvocation{Arguments: map[string]any{"description": "pass"}})
						require.NoError(t, err)
					}
					return &execution.ExecutionResponse{
						SessionID: "s", Success: true, FinalOutput: "answer",
						UsageIsCumulative: true, UsageRevision: uint64(calls),
						Usage: &models.UsageStats{InputTokens: 100 + (calls-1)*80},
					}, nil
				}
				runner, read := recordingTraceRunner(t, engine)
				judge := models.ValidatorInline{Identifier: "judge", Kind: models.GraderKindPrompt,
					Parameters: models.PromptGraderParameters{Prompt: "grade", ContinueSession: true}}
				tc := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "answer"},
					Validators: []models.ValidatorInline{judge}}
				if checkpoint {
					tc.Checkpoints = []models.Checkpoint{{AfterTurn: 1, Graders: []models.ValidatorInline{judge}}}
				}
				if followUp {
					tc.Stimulus.FollowUps = []string{"follow-up"}
				}
				ctx, task := telemetry.StartTaskSpan(t.Context(), runner.telemetry, telemetry.TaskInfo{TestID: "task"})
				run := runner.executeRun(ctx, tc, 1)
				task.End()
				require.Equal(t, models.StatusPassed, run.Status)
				expectedCalls := 2
				if checkpoint {
					expectedCalls++
					require.Len(t, run.Checkpoints, 1)
				}
				if followUp {
					expectedCalls++
				}
				require.Equal(t, expectedCalls, calls)
				spans := read()
				var checkpoints int
				for _, span := range spans {
					if span.Name == "waza.checkpoint" {
						checkpoints++
						require.Equal(t, float64(1), traceAttributes(span.Attributes)["waza.turn.number"])
						require.Equal(t, float64(1), traceAttributes(span.Attributes)["waza.turn.trial"])
					}
				}
				if checkpoint {
					require.Equal(t, 1, checkpoints)
				}
				events := usageTraceEvents(spans)
				require.Len(t, events, calls)
				var total float64
				for _, event := range events {
					require.Equal(t, "available", event["waza.usage.state"])
					require.Equal(t, "s", event["waza.session.id"])
					tokens, ok := event["gen_ai.usage.input_tokens"].(float64)
					require.True(t, ok, "available usage must contain numeric input tokens")
					total += tokens
				}
				require.Equal(t, float64(100+(calls-1)*80), total)
				require.Equal(t, float64(run.SessionDigest.Usage.InputTokens), total)
			})
		}
	}
}

type traceEvidenceExecutor struct {
	scriptedEvidenceJudge
	complete bool
}

func (e traceEvidenceExecutor) SessionUsageObservation(string) execution.SessionUsageObservation {
	return execution.SessionUsageObservation{Source: "rpc", Complete: e.complete}
}

func TestTraceEvidenceJudgesUseTheirOwnUsageSourceAndIdentity(t *testing.T) {
	for _, complete := range []bool{false, true} {
		for _, retained := range []bool{false, true} {
			t.Run("complete="+strconv.FormatBool(complete)+"/retained="+strconv.FormatBool(retained), func(t *testing.T) {
				runner, _ := evidenceRunner(t)
				recording, read := recordingTraceRunner(t, &traceTestEngine{})
				runner.telemetry = recording.telemetry
				runner.cfg.Spec().Graders = []models.GraderConfig{evidenceConfig("first"), evidenceConfig("second")}
				calls := 0
				executor := traceEvidenceExecutor{
					complete: complete,
					scriptedEvidenceJudge: func(request *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
						calls++
						_, err := request.Tools[0].Handler(copilot.ToolInvocation{ToolName: request.Tools[0].Name})
						response := &execution.ExecutionResponse{Success: true, SessionID: "judge-" + strconv.Itoa(calls),
							Usage: &models.UsageStats{InputTokens: calls * 10}}
						if retained {
							response.UsageObservation = &execution.SessionUsageObservation{Source: "rpc", Complete: complete}
						}
						return response, err
					},
				}
				runner.evidenceExecutor = executor
				if retained {
					runner.evidenceExecutor = executor.scriptedEvidenceJudge
				}
				run := runner.executeAttempt(t.Context(), &models.TestCase{
					TestID: "task", Stimulus: models.TaskStimulus{Message: "Produce a report"},
				}, 1, 1)
				require.Equal(t, models.StatusPassed, run.Status, run.ErrorMsg)
				require.Equal(t, 2, calls)
				var observed []map[string]any
				for _, span := range read() {
					if span.Name == "waza.grading" {
						observed = append(observed, usageTraceEvents([]exportedTraceSpan{span})...)
					}
				}
				require.Len(t, observed, 2)
				for i, event := range observed {
					if complete {
						require.Equal(t, "available", event["waza.usage.state"])
						require.Equal(t, float64((i+1)*10), event["gen_ai.usage.input_tokens"])
					} else {
						require.Equal(t, "incomplete", event["waza.usage.state"])
						require.NotContains(t, event, "gen_ai.usage.input_tokens")
					}
					require.Equal(t, "judge-"+strconv.Itoa(i+1), event["waza.session.id"])
				}
			})
		}
	}
}

type traceClockAdvancingPayload struct{}

func (traceClockAdvancingPayload) MarshalJSON() ([]byte, error) {
	at := time.Now()
	for !time.Now().After(at) {
		time.Sleep(time.Millisecond)
	}
	return []byte(`"payload"`), nil
}

func TestTraceProjectedEventTimestampsAreWithinActorExecution(t *testing.T) {
	engine := &traceTestEngine{complete: true}
	engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		return &execution.ExecutionResponse{Success: true, Usage: &models.UsageStats{InputTokens: 10},
			Events: copilotevents.FromSDK([]copilot.SessionEvent{
				{Data: &copilot.AssistantUsageData{Model: "model"}},
				{Data: &copilot.ToolExecutionStartData{ToolCallID: "tool", ToolName: "view", Arguments: traceClockAdvancingPayload{}}},
			}),
			ToolCalls: []models.ToolCall{{ID: "tool", Name: "view"}}}, nil
	}
	runner, read := recordingTraceRunner(t, engine)
	_, err := runner.executeTracedActor(t.Context(), &execution.ExecutionRequest{}, telemetry.TurnInfo{Number: 1})
	require.NoError(t, err)
	spans := read()
	require.Len(t, spans, 1)
	require.Len(t, spans[0].Events, 3)
	for _, event := range spans[0].Events {
		require.False(t, event.Time.Before(spans[0].StartTime), event.Name)
		require.False(t, event.Time.After(spans[0].EndTime), event.Name)
	}
}

func TestTraceUsageUnitsAndProviderScope(t *testing.T) {
	for _, provider := range []string{telemetry.GenAISystemCopilot, models.UsageProviderCustom, models.UsageProviderMixed, ""} {
		t.Run(provider, func(t *testing.T) {
			engine := &traceTestEngine{complete: true}
			runner, read := recordingTraceRunner(t, engine)
			ctx := context.WithValue(t.Context(), traceUsageKey{}, make(traceUsageState))
			for i := range 2 {
				usage := &models.UsageStats{Provider: provider, InputTokens: 100 + i*80, PremiumRequests: 1.25 + float64(i)*0.5,
					ModelMetrics: map[string]models.ModelUsage{
						"a": {InputTokens: 60 + i*50, RequestCount: 2 + float64(i)*3, RequestCost: 0.75 + float64(i)*0.25},
						"b": {InputTokens: 40 + i*30, RequestCount: 1 + float64(i), RequestCost: 0.5 + float64(i)*0.25},
					}}
				engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
					return &execution.ExecutionResponse{SessionID: "s", Success: true, UsageIsCumulative: true, UsageRevision: uint64(i + 1), Usage: usage}, nil
				}
				req := &execution.ExecutionRequest{}
				if i > 0 {
					req.SessionID = "s"
				}
				_, err := runner.executeTracedActor(ctx, req, telemetry.TurnInfo{Number: i + 1})
				require.NoError(t, err)
				require.Equal(t, 100+i*80, usage.InputTokens, "projection must not mutate saved results")
				require.Equal(t, float64(2+i*3), usage.ModelMetrics["a"].RequestCount)
			}
			events := usageTraceEvents(read())
			require.Len(t, events, 4)
			require.Equal(t, float64(2), events[0]["waza.usage.request_count"])
			require.Equal(t, float64(3), events[2]["waza.usage.request_count"])
			require.Equal(t, float64(50), events[2]["gen_ai.usage.input_tokens"])
			for _, event := range events {
				require.NotContains(t, event, "waza.usage.premium_requests", "legacy overloaded unit must disappear")
				require.NotContains(t, event, "waza.usage.ai_credits")
			}
			if provider == telemetry.GenAISystemCopilot {
				require.Equal(t, 0.75, events[0]["waza.usage.premium_request_cost"])
				require.Equal(t, 0.25, events[2]["waza.usage.premium_request_cost"])
			} else {
				for _, event := range events {
					require.NotContains(t, event, "waza.usage.premium_request_cost")
				}
			}
		})
	}
}

func TestTraceUsageIndependentScopesAndMissingPresence(t *testing.T) {
	engine := &traceTestEngine{complete: true}
	runner, read := recordingTraceRunner(t, engine)
	ctx := context.WithValue(t.Context(), traceUsageKey{}, make(traceUsageState))
	for i, response := range []*execution.ExecutionResponse{
		{SessionID: "one", Success: true, UsageIsCumulative: true, Usage: &models.UsageStats{InputTokens: 100, CacheReadTokens: 12}},
		{SessionID: "two", Success: true, UsageIsCumulative: true, Usage: &models.UsageStats{InputTokens: 80}},
		{SessionID: "two", Success: true, Usage: &models.UsageStats{InputTokens: 20}},
		{SessionID: "two", Success: true, Usage: &models.UsageStats{InputTokens: 30}},
		{SessionID: "two", Success: true, Usage: &models.UsageStats{}},
		{SessionID: "two", Success: true, Usage: &models.UsageStats{}},
	} {
		engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) { return response, nil }
		if i == 4 {
			engine.complete = false
		}
		if i == 5 {
			runner.engine = &engine.sessionAccountingEngine
		}
		_, err := runner.executeTracedActor(ctx, &execution.ExecutionRequest{}, telemetry.TurnInfo{Number: i + 1})
		require.NoError(t, err)
	}
	events := usageTraceEvents(read())
	require.Len(t, events, 6)
	for i, want := range []float64{100, 80, 20, 30} {
		require.Equal(t, want, events[i]["gen_ai.usage.input_tokens"])
	}
	require.Equal(t, float64(12), events[0]["gen_ai.usage.cache_read.input_tokens"])
	require.Equal(t, float64(0), events[1]["gen_ai.usage.cache_read.input_tokens"])
	for _, event := range events {
		require.NotContains(t, event, "gen_ai.usage.cache_read_tokens")
	}
	for _, event := range events[4:] {
		require.NotContains(t, event, "gen_ai.usage.cache_read.input_tokens")
	}
	require.Equal(t, "execution_delta", events[2]["waza.usage.scope"])
	require.Equal(t, "incomplete", events[4]["waza.usage.state"])
	require.Equal(t, "presence_unavailable", events[5]["waza.usage.state"])
	require.NotContains(t, events[4], "gen_ai.usage.input_tokens")
	require.NotContains(t, events[5], "gen_ai.usage.input_tokens")
}

func TestTraceResumedKnownBaselineAndAggregateCost(t *testing.T) {
	engine := &traceTestEngine{complete: true}
	engine.usage = map[string]*models.UsageStats{"resumed": {InputTokens: 100, PremiumRequests: 0.5, Provider: telemetry.GenAISystemCopilot}}
	engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		return &execution.ExecutionResponse{SessionID: "resumed", Success: true, UsageIsCumulative: true,
			Usage: &models.UsageStats{InputTokens: 180, PremiumRequests: 1.25, Provider: telemetry.GenAISystemCopilot}}, nil
	}
	runner, read := recordingTraceRunner(t, engine)
	_, err := runner.executeTracedActor(t.Context(), &execution.ExecutionRequest{SessionID: "resumed"}, telemetry.TurnInfo{Number: 1})
	require.NoError(t, err)
	events := usageTraceEvents(read())
	require.Len(t, events, 1)
	require.Equal(t, float64(80), events[0]["gen_ai.usage.input_tokens"])
	require.Equal(t, 0.75, events[0]["waza.usage.premium_request_cost"])
	require.NotContains(t, events[0], "waza.usage.request_count", "aggregate cost is not request count")
}

func TestTraceCanonicalToolArgumentsRespectPayloadPolicy(t *testing.T) {
	for _, include := range []bool{false, true} {
		t.Run(map[bool]string{false: "redacted", true: "included"}[include], func(t *testing.T) {
			raw := "*** Begin Patch\nPRIVATE_PATCH_CANARY\n*** End Patch"
			engine := &traceTestEngine{}
			engine.execute = func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
				return &execution.ExecutionResponse{Success: true, Events: copilotevents.FromSDK([]copilot.SessionEvent{
					{Data: &copilot.ToolExecutionStartData{ToolCallID: "patch", ToolName: "apply_patch", Arguments: raw}},
					{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "patch", Success: true}},
				}), ToolCalls: []models.ToolCall{{ID: "patch", Name: "apply_patch", Success: true}}}, nil
			}
			runner, read := recordingTraceRunner(t, engine, include)
			_, err := runner.executeTracedActor(t.Context(), &execution.ExecutionRequest{}, telemetry.TurnInfo{Number: 1})
			require.NoError(t, err)
			spans := read()
			require.Len(t, spans, 1)
			var attrs map[string]any
			for _, event := range spans[0].Events {
				if event.Name == "waza.tool_observation" {
					attrs = traceAttributes(event.Attributes)
				}
			}
			require.NotNil(t, attrs)
			require.NotContains(t, attrs, "gen_ai.tool.arguments")
			require.NotContains(t, attrs, "gen_ai.tool.result")
			encoded, err := json.Marshal(raw)
			require.NoError(t, err)
			if include {
				require.Equal(t, string(encoded), attrs["waza.tool.arguments"])
				require.Equal(t, "null", attrs["waza.tool.result"])
				require.NotContains(t, attrs, "waza.tool.arguments.sha256")
			} else {
				sum := sha256.Sum256(encoded)
				require.Equal(t, hex.EncodeToString(sum[:]), attrs["waza.tool.arguments.sha256"])
				require.Equal(t, float64(len(encoded)), attrs["waza.tool.arguments.length"])
				require.NotContains(t, attrs, "waza.tool.arguments")
				require.NotContains(t, attrs, "waza.tool.result")
				serialized, err := json.Marshal(spans)
				require.NoError(t, err)
				require.NotContains(t, string(serialized), "PRIVATE_PATCH_CANARY")
			}
		})
	}
}
