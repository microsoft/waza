package orchestration

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/telemetry"
)

type traceUsageKey struct{}
type traceTrialKey struct{}

type traceUsageSnapshot struct {
	usage      *models.UsageStats
	revision   uint64
	cumulative bool
}

type traceUsageState map[string]traceUsageSnapshot

type traceUsageObserver interface {
	SessionUsageObservation(string) execution.SessionUsageObservation
}

func (r *EvalRunner) startTracedGrading(ctx context.Context, grading *graders.Context, name string, attrs ...attribute.KeyValue) (context.Context, func(error)) {
	if trial, ok := ctx.Value(traceTrialKey{}).(int); ok {
		attrs = append(attrs, telemetry.AttrWazaTurnTrial.Int(trial))
	}
	ctx, span := r.telemetry.Tracer().Start(ctx, name, trace.WithAttributes(attrs...))
	state, _ := ctx.Value(traceUsageKey{}).(traceUsageState)
	if r.telemetry.Enabled() && state != nil {
		grading.ObserveResponseUsage = func(source graders.Executor, sessionID string, response *execution.ExecutionResponse) {
			request := &execution.ExecutionRequest{SessionID: sessionID}
			r.emitTraceUsage(span, state, request, response, source, time.Now())
		}
	}
	return ctx, func(err error) {
		if err != nil {
			span.SetStatus(codes.Error, "grading failed")
		}
		span.End()
	}
}

// executeTracedActor bounds the turn to Execute, before response merging,
// checkpoints, follow-ups or grading can mutate its evidence.
func (r *EvalRunner) executeTracedActor(ctx context.Context, req *execution.ExecutionRequest, info telemetry.TurnInfo) (*execution.ExecutionResponse, error) {
	if !r.telemetry.Enabled() {
		return r.executeActorRecorded(ctx, req)
	}
	info.Engine = r.cfg.Spec().Config.EngineType
	if info.Trial == 0 {
		info.Trial, _ = ctx.Value(traceTrialKey{}).(int)
	}
	state, _ := ctx.Value(traceUsageKey{}).(traceUsageState)
	if state == nil {
		state = make(traceUsageState)
	}
	if req.SessionID != "" {
		if _, exists := state[req.SessionID]; !exists {
			baseline := traceUsageSnapshot{cumulative: true}
			if observer, ok := r.engine.(traceUsageObserver); ok && observer.SessionUsageObservation(req.SessionID).Complete {
				baseline.usage = copyTraceUsage(r.engine.SessionUsage(req.SessionID))
			}
			if source, ok := r.engine.(interface{ SessionUsageRevision(string) uint64 }); ok {
				baseline.revision = source.SessionUsageRevision(req.SessionID)
			}
			state[req.SessionID] = baseline
		}
	}
	turnCtx, span := telemetry.StartTurnSpan(ctx, r.telemetry, info)
	resp, err := r.executeActorRecorded(turnCtx, req)
	ended := time.Now()
	if err != nil || ctx.Err() != nil || resp == nil || !resp.Success {
		// Error text can contain prompts or provider payloads.
		span.SetStatus(codes.Error, "execution failed")
	}
	if resp != nil {
		telemetry.RecordCompletion(span, r.telemetry, resp.FinalOutput)
		if resp.SessionID != "" {
			span.SetAttributes(telemetry.AttrWazaSessionID.String(resp.SessionID))
		}
		emitOperationObservations(turnCtx, r.telemetry, resp, ended)
		// Keep terminal usage newer than diagnostic events in OTel's bounded queue.
	}
	r.emitTraceUsage(span, state, req, resp, r.engine, ended)
	span.End(trace.WithTimestamp(ended))
	return resp, err
}

func copyTraceUsage(usage *models.UsageStats) *models.UsageStats {
	if usage == nil {
		return nil
	}
	copy := *usage
	copy.ModelMetrics = maps.Clone(usage.ModelMetrics)
	return &copy
}

func (r *EvalRunner) emitTraceUsage(span trace.Span, state traceUsageState, req *execution.ExecutionRequest, resp *execution.ExecutionResponse, source graders.Executor, at time.Time) {
	if resp == nil {
		attrs := []attribute.KeyValue{
			telemetry.AttrWazaUsageState.String("missing"),
			telemetry.AttrWazaUsageScope.String("unavailable"),
			telemetry.AttrWazaTiming.String("aggregate"),
		}
		if req.SessionID != "" {
			prior := state[req.SessionID]
			prior.usage = nil
			state[req.SessionID] = prior
			attrs = append(attrs, telemetry.AttrWazaSessionID.String(req.SessionID))
		}
		span.AddEvent("waza.usage", trace.WithTimestamp(at), trace.WithAttributes(attrs...))
		return
	}
	current := copyTraceUsage(resp.Usage)
	prior, exists := state[resp.SessionID]
	status := "available"
	scope := "execution_delta"
	if resp.UsageIsCumulative {
		scope = "session_delta"
	}
	observation := resp.UsageObservation
	if observation == nil {
		if observer, ok := source.(traceUsageObserver); ok {
			observed := observer.SessionUsageObservation(resp.SessionID)
			observation = &observed
		}
	}
	switch {
	case resp.UsageIsCumulative && exists && prior.revision != 0 && resp.UsageRevision <= prior.revision:
		status = "out_of_order"
	case current == nil:
		status = "missing"
	case !validTraceUsage(current):
		status = "invalid"
	case observation == nil:
		status = "presence_unavailable"
	case !observation.Complete:
		status = "incomplete"
	case resp.UsageIsCumulative && resp.SessionID == "":
		status = "session_unavailable"
	case resp.UsageIsCumulative && exists && (!prior.cumulative || prior.usage == nil):
		status = "baseline_unavailable"
	case resp.UsageIsCumulative && !exists && req.SessionID != "":
		status = "baseline_unavailable"
	}
	if status != "out_of_order" && resp.SessionID != "" {
		next := traceUsageSnapshot{revision: resp.UsageRevision, cumulative: resp.UsageIsCumulative}
		if (status == "available" || status == "baseline_unavailable") && validTraceUsage(current) {
			next.usage = copyTraceUsage(current)
		}
		state[resp.SessionID] = next
	}
	if status == "available" && resp.UsageIsCumulative && exists {
		if !subtractTraceUsage(current, prior.usage) {
			status = "reset_or_incompatible"
		}
	}
	attrs := []attribute.KeyValue{
		telemetry.AttrWazaUsageState.String(status),
		telemetry.AttrWazaUsageScope.String(scope),
		telemetry.AttrWazaTiming.String("aggregate"),
	}
	if resp.SessionID != "" {
		attrs = append(attrs, telemetry.AttrWazaSessionID.String(resp.SessionID))
	}
	if status != "available" {
		span.AddEvent("waza.usage", trace.WithTimestamp(at), trace.WithAttributes(attrs...))
		return
	}
	provider := current.Provider
	if provider == "" {
		// An empty legacy Provider field alone is not evidence of Copilot.
		switch source.(type) {
		case *execution.CopilotEngine, *execution.EvidenceJudgeExecutor:
			provider = telemetry.GenAISystemCopilot
		default:
			provider = "unknown"
		}
	}
	attrs = append(attrs, telemetry.AttrWazaProvider.String(provider))
	if len(current.ModelMetrics) == 0 {
		attrs = append(attrs, traceTokenAttrs(current.InputTokens, current.OutputTokens, current.CacheReadTokens)...)
		if provider == telemetry.GenAISystemCopilot {
			attrs = append(attrs, telemetry.AttrWazaRequestCost.Float64(current.PremiumRequests))
		}
		span.AddEvent("waza.usage", trace.WithTimestamp(at), trace.WithAttributes(attrs...))
		return
	}
	names := slices.Sorted(maps.Keys(current.ModelMetrics))
	for _, name := range names {
		m := current.ModelMetrics[name]
		modelAttrs := append(slices.Clone(attrs), telemetry.AttrGenAIResponseModel.String(name))
		modelAttrs = append(modelAttrs, traceTokenAttrs(m.InputTokens, m.OutputTokens, m.CacheReadTokens)...)
		modelAttrs = append(modelAttrs, telemetry.AttrWazaRequests.Float64(m.RequestCount))
		if provider == telemetry.GenAISystemCopilot {
			modelAttrs = append(modelAttrs, telemetry.AttrWazaRequestCost.Float64(m.RequestCost))
		}
		span.AddEvent("waza.usage", trace.WithTimestamp(at), trace.WithAttributes(modelAttrs...))
	}
}

func traceTokenAttrs(input, output, cache int) []attribute.KeyValue {
	return []attribute.KeyValue{
		telemetry.AttrGenAIUsageInputTokens.Int(input),
		telemetry.AttrGenAIUsageOutputTokens.Int(output),
		telemetry.AttrGenAIUsageCacheReadTokens.Int(cache),
	}
}

// Reject the whole observation on a reset or attribution change; never emit
// a mixture of additive counters and repeated cumulative totals.
func subtractTraceUsage(current, prior *models.UsageStats) bool {
	if current.Provider != prior.Provider || current.ProviderHost != prior.ProviderHost ||
		(len(current.ModelMetrics) == 0) != (len(prior.ModelMetrics) == 0) {
		return false
	}
	current.InputTokens -= prior.InputTokens
	current.OutputTokens -= prior.OutputTokens
	current.CacheReadTokens -= prior.CacheReadTokens
	current.CacheWriteTokens -= prior.CacheWriteTokens
	current.PremiumRequests -= prior.PremiumRequests
	for name := range prior.ModelMetrics {
		if _, ok := current.ModelMetrics[name]; !ok {
			return false
		}
	}
	for name, m := range current.ModelMetrics {
		p := prior.ModelMetrics[name]
		m.InputTokens -= p.InputTokens
		m.OutputTokens -= p.OutputTokens
		m.CacheReadTokens -= p.CacheReadTokens
		m.CacheWriteTokens -= p.CacheWriteTokens
		m.RequestCount -= p.RequestCount
		m.RequestCost -= p.RequestCost
		current.ModelMetrics[name] = m
	}
	return validTraceUsage(current)
}

func validTraceUsage(usage *models.UsageStats) bool {
	validNumber := func(n float64) bool { return n >= 0 && !math.IsNaN(n) && !math.IsInf(n, 0) }
	if usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.CacheReadTokens < 0 ||
		usage.CacheWriteTokens < 0 || !validNumber(usage.PremiumRequests) {
		return false
	}
	for _, m := range usage.ModelMetrics {
		if m.InputTokens < 0 || m.OutputTokens < 0 || m.CacheReadTokens < 0 ||
			m.CacheWriteTokens < 0 || !validNumber(m.RequestCount) || !validNumber(m.RequestCost) {
			return false
		}
	}
	return true
}

func emitOperationObservations(ctx context.Context, p *telemetry.Provider, resp *execution.ExecutionResponse, at time.Time) {
	type boundary struct {
		start, end                 time.Time
		starts, ends               int
		name, startAgent, endAgent string
		arguments, result          string
	}
	boundaries := make(map[string]boundary)
	for _, event := range resp.Events {
		sdk, ok := copilotevents.AsSDKEvent(event)
		if !ok {
			continue
		}
		if start, ok := copilotevents.ToolStart(sdk); ok {
			b := boundaries[start.ToolCallID]
			b.start, b.starts = sdk.Timestamp, b.starts+1
			b.name = start.ToolName
			b.arguments = marshalResult(start.Arguments)
			if sdk.AgentID != nil {
				b.startAgent = *sdk.AgentID
			}
			boundaries[start.ToolCallID] = b
		}
		if end, ok := copilotevents.ToolComplete(sdk); ok {
			b := boundaries[end.ToolCallID]
			b.end, b.ends = sdk.Timestamp, b.ends+1
			b.result = marshalResult(end.Result)
			if sdk.AgentID != nil {
				b.endAgent = *sdk.AgentID
			}
			boundaries[end.ToolCallID] = b
		}
		if usage, ok := copilotevents.AssistantUsage(sdk); ok {
			attrs := []attribute.KeyValue{telemetry.AttrWazaTiming.String("unavailable")}
			if usage.Model != "" {
				attrs = append(attrs, telemetry.AttrGenAIResponseModel.String(usage.Model))
			}
			if usage.APICallID != nil && *usage.APICallID != "" {
				attrs = append(attrs, telemetry.AttrWazaCallID.String(*usage.APICallID))
			}
			if usage.Duration != nil && *usage.Duration >= 0 {
				attrs = append(attrs, attribute.Int64("waza.model.reported_duration_ms", *usage.Duration))
			}
			options := []trace.EventOption{trace.WithAttributes(attrs...), trace.WithTimestamp(at)}
			// A usage event's creation timestamp is not an API-call end boundary.
			trace.SpanFromContext(ctx).AddEvent("waza.model_observation", options...)
		}
	}
	for _, tc := range resp.ToolCalls {
		b := boundaries[tc.ID]
		matched := b.starts == 1 && b.ends == 1 && b.name == tc.Name && b.startAgent == b.endAgent
		args, result := "", ""
		if b.starts == 0 {
			args, result = marshalArgs(tc.Arguments), marshalResult(tc.Result)
		} else if b.starts == 1 && b.name == tc.Name {
			args = b.arguments
			if matched {
				result = b.result
			}
		}
		if !matched {
			b.start, b.end = time.Time{}, time.Time{}
		}
		telemetry.RecordToolCall(ctx, p, telemetry.ToolCallInfo{
			Name: tc.Name, CallID: tc.ID, Arguments: args,
			Result: result, Success: tc.Success, OutcomeKnown: matched, Start: b.start, End: b.end,
			ObservedAt: at,
		})
	}
}

func marshalArgs(args models.ToolCallArgs) string {
	b, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(b)
}

func marshalResult(result any) string {
	if result == nil {
		return ""
	}
	b, err := json.Marshal(result)
	if err != nil {
		return ""
	}
	return string(b)
}
