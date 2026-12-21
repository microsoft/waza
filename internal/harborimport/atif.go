package harborimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/models"
)

// atifVersionPattern accepts the ATIF schema versions Harbor 0.27 can emit.
var atifVersionPattern = regexp.MustCompile(`^ATIF-v1\.([0-8])$`)

// reportIntentTool is filtered to match the native Copilot collector, which
// never records it as a tool call.
const reportIntentTool = "report_intent"

// errEmptyTrajectory marks a trajectory with no steps; it is not evidence of
// agent behavior, so the trial is treated as having no trajectory.
var errEmptyTrajectory = errors.New("ATIF trajectory has no steps")

type atifTrajectory struct {
	SchemaVersion string `json:"schema_version"`
	SessionID     string `json:"session_id"`
	Agent         struct {
		Name      string `json:"name"`
		Version   string `json:"version"`
		ModelName string `json:"model_name"`
	} `json:"agent"`
	Steps                  []atifStep        `json:"steps"`
	FinalMetrics           *atifFinalMetrics `json:"final_metrics"`
	ContinuedTrajectoryRef json.RawMessage   `json:"continued_trajectory_ref"`
	SubagentTrajectories   json.RawMessage   `json:"subagent_trajectories"`
}

type atifStep struct {
	StepID          int              `json:"step_id"`
	Source          string           `json:"source"`
	Message         json.RawMessage  `json:"message"`
	ToolCalls       []atifToolCall   `json:"tool_calls"`
	Observation     *atifObservation `json:"observation"`
	Metrics         *atifMetrics     `json:"metrics"`
	LLMCallCount    *int             `json:"llm_call_count"`
	IsCopiedContext bool             `json:"is_copied_context"`
	Extra           map[string]any   `json:"extra"`
}

// syntheticStep reports whether an agent step was synthesized by Harbor's
// converter (a standalone tool result or a salvaged unparsable event) rather
// than produced by a model call.
func (s atifStep) syntheticStep() bool {
	for _, key := range []string{"source_call_id", "copilot_parse_error", "raw_event"} {
		if _, ok := s.Extra[key]; ok {
			return true
		}
	}
	return false
}

type atifToolCall struct {
	ToolCallID   string            `json:"tool_call_id"`
	FunctionName string            `json:"function_name"`
	Arguments    atifToolArguments `json:"arguments"`
	Extra        map[string]any    `json:"extra"`
}

type atifToolArguments map[string]any

func (args *atifToolArguments) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode((*map[string]any)(args))
}

type atifObservation struct {
	Results []atifResult `json:"results"`
}

type atifResult struct {
	SourceCallID          *string         `json:"source_call_id"`
	Content               json.RawMessage `json:"content"`
	SubagentTrajectoryRef json.RawMessage `json:"subagent_trajectory_ref"`
	Extra                 map[string]any  `json:"extra"`
}

type atifMetrics struct {
	PromptTokens     *int     `json:"prompt_tokens"`
	CompletionTokens *int     `json:"completion_tokens"`
	CachedTokens     *int     `json:"cached_tokens"`
	CostUSD          *float64 `json:"cost_usd"`
}

type atifFinalMetrics struct {
	TotalPromptTokens     *int     `json:"total_prompt_tokens"`
	TotalCompletionTokens *int     `json:"total_completion_tokens"`
	TotalCachedTokens     *int     `json:"total_cached_tokens"`
	TotalCostUSD          *float64 `json:"total_cost_usd"`
}

// trajectoryEvidence is the waza view of one ATIF trajectory.
type trajectoryEvidence struct {
	SessionID string
	Model     string
	Prompt    string
	// RecordedPrompt is nil when the trajectory has no user message.
	RecordedPrompt *string
	Transcript     []models.TranscriptEvent
	ToolCalls      []models.ToolCall
	ToolsUsed      []string
	ToolEvents     []models.ToolEvent
	// SuccessKnown is index-aligned with ToolCalls and ToolEvents; false
	// means the producer reported no success state for that call.
	SuccessKnown []bool
	FinalOutput  string
	// OutputPresent is true only when an agent step produced usable text;
	// output-dependent graders are unsupported without it.
	OutputPresent    bool
	SkillInvocations []models.SkillInvocation
	// AgentTurns is the summed ATIF llm_call_count, or 0 (unavailable)
	// unless every agent step reports it.
	AgentTurns int
	FinalUsage *models.UsageStats
	StepUsage  *models.UsageStats
	CostUSD    *float64
	Warnings   []string
}

func present(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

// contentText flattens an ATIF message or observation content (a string or a
// list of content parts) to text and reports how many non-text parts (for
// example images) it dropped so callers can surface the loss.
func contentText(raw json.RawMessage) (string, int, error) {
	if !present(raw) {
		return "", 0, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, 0, nil
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", 0, fmt.Errorf("unsupported content shape: %w", err)
	}
	var b strings.Builder
	dropped := 0
	for _, part := range parts {
		if part.Type == "text" {
			b.WriteString(part.Text)
		} else {
			dropped++
		}
	}
	return b.String(), dropped, nil
}

// toolSuccess reads producer-reported success. ATIF itself has no success
// field, so only explicit extras are trusted; ok=false means unknown.
func toolSuccess(extras ...map[string]any) (success bool, ok bool) {
	for _, extra := range extras {
		if v, found := extra["success"].(bool); found {
			return v, true
		}
		for _, key := range []string{"is_error", "tool_result_is_error"} {
			if v, found := extra[key].(bool); found {
				return !v, true
			}
		}
	}
	return false, false
}

// project decodes raw arguments into the typed fields graders read while
// keeping unknown keys in Extra. Claude-style file_path maps to Path so
// path-based tool constraints see the same field as Copilot's view/edit.
func (call atifToolCall) project(args map[string]any) (models.ToolCall, error) {
	typed, err := models.ProjectCanonicalToolArguments(args)
	if err != nil {
		return models.ToolCall{}, fmt.Errorf("projecting arguments: %w", err)
	}
	if typed.Path == "" {
		if p, ok := args["file_path"].(string); ok {
			typed.Path = p
		}
	}
	result := models.ToolCall{ID: call.ToolCallID, Name: call.FunctionName, Arguments: typed}
	if err := result.CaptureArgumentProjection(); err != nil {
		return models.ToolCall{}, fmt.Errorf("capturing argument projection: %w", err)
	}
	return result, nil
}

func isSkillTool(name string) bool {
	return strings.EqualFold(name, "skill")
}

// parseTrajectory validates and decodes an ATIF trajectory.
func parseTrajectory(data []byte) (*atifTrajectory, error) {
	var traj atifTrajectory
	if err := json.Unmarshal(data, &traj); err != nil {
		return nil, fmt.Errorf("decoding ATIF trajectory: %w", err)
	}
	if !atifVersionPattern.MatchString(traj.SchemaVersion) {
		return nil, fmt.Errorf("unsupported ATIF schema_version %q (supported: ATIF-v1.0 through ATIF-v1.8)", traj.SchemaVersion)
	}
	if present(traj.ContinuedTrajectoryRef) {
		return nil, errors.New("continued ATIF trajectories are not supported")
	}
	if present(traj.SubagentTrajectories) && strings.TrimSpace(string(traj.SubagentTrajectories)) != "[]" {
		return nil, errors.New("ATIF subagent trajectories are not supported")
	}
	if len(traj.Steps) == 0 {
		return nil, errEmptyTrajectory
	}
	return &traj, nil
}

// recordPrompt keeps the first non-empty user message as the prompt.
// RecordedPrompt stays nil only when the trajectory has no user message.
func (ev *trajectoryEvidence) recordPrompt(text string) {
	if ev.Prompt == "" {
		ev.Prompt = text
		ev.RecordedPrompt = &ev.Prompt
	}
}

// convertTrajectory maps ATIF steps onto waza transcript and tool evidence.
// Tool calls keep step order then array order (duplicates included); results
// join by source_call_id within the owning step, never by position.
func convertTrajectory(traj *atifTrajectory) (*trajectoryEvidence, error) {
	ev := &trajectoryEvidence{SessionID: traj.SessionID, Model: traj.Agent.ModelName}
	var final strings.Builder
	stepUsage := &models.UsageStats{}
	stepUsageComplete, cachedComplete := true, true
	llmCalls, llmCallsComplete := 0, true
	agentSteps, synthetic := 0, 0
	sequence := 0
	for _, step := range traj.Steps {
		if step.IsCopiedContext {
			return nil, fmt.Errorf("step %d: copied-context ATIF steps are not supported", step.StepID)
		}
		text, dropped, err := contentText(step.Message)
		if err != nil {
			return nil, fmt.Errorf("step %d message: %w", step.StepID, err)
		}
		if dropped > 0 {
			ev.Warnings = append(ev.Warnings, fmt.Sprintf("step %d: %d non-text message part(s) dropped", step.StepID, dropped))
		}
		switch step.Source {
		case "user":
			if step.syntheticStep() {
				synthetic++
				ev.Transcript = append(ev.Transcript, transcriptEvent(&copilot.SystemMessageData{Content: text, Role: copilot.SystemMessageRoleSystem}))
				continue
			}
			ev.recordPrompt(text)
			ev.Transcript = append(ev.Transcript, transcriptEvent(&copilot.UserMessageData{Content: text}))
			continue
		case "system":
			ev.Transcript = append(ev.Transcript, transcriptEvent(&copilot.SystemMessageData{Content: text, Role: copilot.SystemMessageRoleSystem}))
			continue
		case "agent":
		default:
			return nil, fmt.Errorf("step %d: unknown ATIF source %q", step.StepID, step.Source)
		}

		if step.syntheticStep() {
			// Converter-synthesized steps carry no model call; keep their text
			// as transcript context only, not as agent output or usage.
			synthetic++
			if text != "" {
				ev.Transcript = append(ev.Transcript, transcriptEvent(&copilot.SystemMessageData{Content: text, Role: copilot.SystemMessageRoleSystem}))
			}
			if err := ev.addToolCalls(step, max(agentSteps, 1), &sequence); err != nil {
				return nil, err
			}
			continue
		}

		agentSteps++
		if step.LLMCallCount != nil {
			llmCalls += *step.LLMCallCount
		} else {
			llmCallsComplete = false
		}
		noCall := step.LLMCallCount != nil && *step.LLMCallCount == 0
		switch {
		case step.Metrics != nil && step.Metrics.PromptTokens != nil && step.Metrics.CompletionTokens != nil:
			stepUsage.InputTokens += *step.Metrics.PromptTokens
			stepUsage.OutputTokens += *step.Metrics.CompletionTokens
			if step.Metrics.CachedTokens != nil {
				stepUsage.CacheReadTokens += *step.Metrics.CachedTokens
			} else {
				cachedComplete = false
			}
		case noCall && step.Metrics == nil:
			// An explicit zero-call step legitimately has no usage.
		default:
			stepUsageComplete = false
		}
		if text != "" {
			final.WriteString(text)
			ev.Transcript = append(ev.Transcript, transcriptEvent(&copilot.AssistantMessageData{
				Content:   text,
				MessageID: "atif-step-" + strconv.Itoa(step.StepID),
			}))
		}
		if err := ev.addToolCalls(step, agentSteps, &sequence); err != nil {
			return nil, err
		}
	}
	ev.FinalOutput = final.String()
	ev.OutputPresent = strings.TrimSpace(ev.FinalOutput) != ""
	if synthetic > 0 {
		ev.Warnings = append(ev.Warnings, fmt.Sprintf("%d converter-synthesized step(s) excluded from prompt, agent output, turns and usage", synthetic))
	}
	if llmCallsComplete && agentSteps > 0 {
		ev.AgentTurns = llmCalls
	}
	if stepUsageComplete && agentSteps > 0 {
		stepUsage.Turns = ev.AgentTurns
		if !cachedComplete && stepUsage.CacheReadTokens > 0 {
			stepUsage.CacheReadTokens = 0
			ev.Warnings = append(ev.Warnings, "cached token counts are missing on some agent steps; per-step cache_read_tokens is unavailable")
		}
		ev.StepUsage = stepUsage
	}
	if fm := traj.FinalMetrics; fm != nil {
		if fm.TotalPromptTokens != nil && fm.TotalCompletionTokens != nil {
			ev.FinalUsage = &models.UsageStats{
				Turns:        ev.AgentTurns,
				InputTokens:  *fm.TotalPromptTokens,
				OutputTokens: *fm.TotalCompletionTokens,
			}
			if fm.TotalCachedTokens != nil {
				ev.FinalUsage.CacheReadTokens = *fm.TotalCachedTokens
			}
		}
		ev.CostUSD = fm.TotalCostUSD
	}
	return ev, nil
}

func (ev *trajectoryEvidence) addToolCalls(step atifStep, turn int, sequence *int) error {
	results := map[string]atifResult{}
	if step.Observation != nil {
		for _, result := range step.Observation.Results {
			if present(result.SubagentTrajectoryRef) {
				return fmt.Errorf("step %d: subagent observation results are not supported", step.StepID)
			}
			if result.SourceCallID == nil || *result.SourceCallID == "" {
				ev.Warnings = append(ev.Warnings, fmt.Sprintf("step %d: observation result without source_call_id ignored", step.StepID))
				continue
			}
			if _, dup := results[*result.SourceCallID]; dup {
				return fmt.Errorf("step %d: duplicate observation for tool call %q", step.StepID, *result.SourceCallID)
			}
			results[*result.SourceCallID] = result
		}
	}
	seen := map[string]bool{}
	var completes []models.TranscriptEvent
	for _, call := range step.ToolCalls {
		if call.ToolCallID == "" {
			return fmt.Errorf("step %d: tool call %q has no tool_call_id", step.StepID, call.FunctionName)
		}
		if seen[call.ToolCallID] {
			return fmt.Errorf("step %d: duplicate tool_call_id %q", step.StepID, call.ToolCallID)
		}
		seen[call.ToolCallID] = true
		if call.FunctionName == reportIntentTool {
			delete(results, call.ToolCallID)
			continue
		}
		*sequence++
		args := map[string]any{}
		for k, v := range call.Arguments {
			args[k] = v
		}
		ev.Transcript = append(ev.Transcript, transcriptEvent(&copilot.ToolExecutionStartData{
			ToolCallID: call.ToolCallID,
			ToolName:   call.FunctionName,
			Arguments:  args,
		}))
		toolCall, err := call.project(args)
		if err != nil {
			return fmt.Errorf("step %d tool call %q: %w", step.StepID, call.ToolCallID, err)
		}
		toolEvent := models.ToolEvent{
			Turn:       turn,
			Sequence:   *sequence,
			ToolCallID: call.ToolCallID,
			ToolName:   call.FunctionName,
			Args:       args,
		}
		successKnown := false
		if result, ok := results[call.ToolCallID]; ok {
			delete(results, call.ToolCallID)
			content, dropped, err := contentText(result.Content)
			if err != nil {
				return fmt.Errorf("step %d result %q: %w", step.StepID, call.ToolCallID, err)
			}
			if dropped > 0 {
				ev.Warnings = append(ev.Warnings, fmt.Sprintf("step %d: %d non-text part(s) dropped from tool result %q", step.StepID, dropped, call.ToolCallID))
			}
			toolEvent.Result = content
			if success, known := toolSuccess(result.Extra, call.Extra); known {
				successKnown = true
				toolCall.Success = success
				toolCall.Result = &copilot.ToolExecutionCompleteResult{Content: content}
				toolEvent.Success = success
				complete := &copilot.ToolExecutionCompleteData{
					ToolCallID: call.ToolCallID,
					Success:    success,
					Result:     &copilot.ToolExecutionCompleteResult{Content: content},
				}
				if !success {
					complete.Error = &copilot.ToolExecutionCompleteError{Message: content}
					toolEvent.Error = content
				}
				completes = append(completes, transcriptEvent(complete))
			} else if content != "" {
				// Keep the output in the transcript without inventing a
				// success verdict the producer never reported.
				completes = append(completes, transcriptEvent(&copilot.ToolShellOutputData{ToolCallID: call.ToolCallID, Text: content}))
			}
		}
		ev.ToolCalls = append(ev.ToolCalls, toolCall)
		ev.ToolsUsed = append(ev.ToolsUsed, call.FunctionName)
		ev.ToolEvents = append(ev.ToolEvents, toolEvent)
		ev.SuccessKnown = append(ev.SuccessKnown, successKnown)
		ev.recordSkillInvocation(toolCall, args, successKnown)
	}
	orphans := make([]string, 0, len(results))
	for id := range results {
		orphans = append(orphans, id)
	}
	sort.Strings(orphans)
	for _, id := range orphans {
		ev.Warnings = append(ev.Warnings, fmt.Sprintf("step %d: observation for unknown tool call %q ignored", step.StepID, id))
	}
	ev.Transcript = append(ev.Transcript, completes...)
	return nil
}

func (ev *trajectoryEvidence) recordSkillInvocation(call models.ToolCall, args map[string]any, successKnown bool) {
	if isSkillTool(call.Name) && (!successKnown || call.Success) {
		if name, ok := args["skill"].(string); ok && name != "" {
			ev.SkillInvocations = append(ev.SkillInvocations, models.SkillInvocation{Name: name})
		}
	}
}

func transcriptEvent(data copilot.SessionEventData) models.TranscriptEvent {
	return models.TranscriptEvent{SessionEvent: copilot.SessionEvent{Data: data}}
}
