// Package responder implements an LLM-backed surrogate user that answers an
// interactive skill's follow-up questions during a multi-turn evaluation run.
package responder

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/go-viper/mapstructure/v2"
	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

// DecisionKind enumerates the responder's possible classifications of an agent
// message.
type DecisionKind int

const (
	// DecisionReply means the responder answered the agent's question.
	DecisionReply DecisionKind = iota
	// DecisionStop means the agent is done and no further input is needed.
	DecisionStop
	// DecisionAbstain means the responder could not answer from its brief.
	DecisionAbstain
)

// Decision is the outcome of classifying a single agent message.
type Decision struct {
	Kind   DecisionKind
	Answer string // set when Kind == DecisionReply
	Reason string // set when Kind == DecisionAbstain
}

const (
	toolRespond = "responder_reply"
	toolStop    = "responder_stop"
	toolAbstain = "responder_abstain"
)

// Executor is the narrow execution surface the responder needs. The concrete
// AgentEngine satisfies it, and tests supply a fake.
type Executor interface {
	Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error)
}

// sessionDeleter is an optional capability for explicitly tearing down a
// persistent session. *execution.CopilotEngine implements it; engines that do
// not (e.g. the mock) leave Close as a no-op.
type sessionDeleter interface {
	DeleteSession(ctx context.Context, sessionID string) error
}

// decisionRecorder captures the single decision tool the responder LLM calls.
// err holds the first handler-level failure (malformed or empty arguments, or
// a duplicate decision) and must be surfaced rather than silently swallowed.
// calls records every invocation's metadata for failure telemetry. mu guards
// all fields because the Copilot SDK dispatches each tool call on its own
// goroutine, so parallel tool calls in one turn would otherwise race.
type decisionRecorder struct {
	mu       sync.Mutex
	decision Decision
	set      bool
	err      error
	calls    []decisionCall
}

func (d *decisionRecorder) tools() []copilot.Tool {
	return []copilot.Tool{
		{
			Name:        toolRespond,
			Description: "Answer the agent's question as the user. Call this exactly once with your answer.",
			IsTerminal:  true,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"answer": map[string]any{
						"type":        "string",
						"description": "Your reply to the agent's question, consistent with your configuration.",
					},
				},
				"required": []string{"answer"},
			},
			Handler: func(inv copilot.ToolInvocation) (copilot.ToolResult, error) {
				var args struct {
					Answer string `mapstructure:"answer"`
				}
				if err := mapstructure.Decode(inv.Arguments, &args); err != nil {
					return copilot.ToolResult{}, d.fail(inv, toolRespond, outcomeRejectedMalformed, 0, fmt.Errorf("decode %s arguments: %w", toolRespond, err))
				}
				if strings.TrimSpace(args.Answer) == "" {
					return copilot.ToolResult{}, d.fail(inv, toolRespond, outcomeRejectedEmpty, len(args.Answer), fmt.Errorf("%s called with empty answer", toolRespond))
				}
				return copilot.ToolResult{}, d.record(inv, toolRespond, len(args.Answer), Decision{Kind: DecisionReply, Answer: args.Answer})
			},
		},
		{
			Name:        toolStop,
			Description: "Signal that the agent has finished and needs no further input. Call this when there is no question to answer.",
			IsTerminal:  true,
			Parameters: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
			Handler: func(inv copilot.ToolInvocation) (copilot.ToolResult, error) {
				args, ok := inv.Arguments.(map[string]any)
				if !ok || args == nil || len(args) != 0 {
					return copilot.ToolResult{}, d.fail(inv, toolStop, outcomeRejectedMalformed, 0, fmt.Errorf("%s requires an empty argument object", toolStop))
				}
				return copilot.ToolResult{}, d.record(inv, toolStop, 0, Decision{Kind: DecisionStop})
			},
		},
		{
			Name:        toolAbstain,
			Description: "Signal that you cannot answer the agent's question from your configuration. Call this only when the information is genuinely missing.",
			IsTerminal:  true,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"reason": map[string]any{
						"type":        "string",
						"description": "Why you cannot answer.",
					},
				},
				"required": []string{"reason"},
			},
			Handler: func(inv copilot.ToolInvocation) (copilot.ToolResult, error) {
				var args struct {
					Reason string `mapstructure:"reason"`
				}
				if err := mapstructure.Decode(inv.Arguments, &args); err != nil {
					return copilot.ToolResult{}, d.fail(inv, toolAbstain, outcomeRejectedMalformed, 0, fmt.Errorf("decode %s arguments: %w", toolAbstain, err))
				}
				if strings.TrimSpace(args.Reason) == "" {
					return copilot.ToolResult{}, d.fail(inv, toolAbstain, outcomeRejectedEmpty, 0, fmt.Errorf("%s called with empty reason", toolAbstain))
				}
				return copilot.ToolResult{}, d.record(inv, toolAbstain, 0, Decision{Kind: DecisionAbstain, Reason: args.Reason})
			},
		},
	}
}

// record atomically stores the single decision, enforcing the "call exactly one
// decision tool, exactly once" contract advertised in each tool description. If
// a decision was already recorded it refuses rather than letting invocation
// order silently pick the winner. The lock makes the check-and-set safe when the
// SDK dispatches parallel tool calls on separate goroutines.
func (d *decisionRecorder) record(inv copilot.ToolInvocation, name string, answerLength int, dec Decision) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.set {
		d.calls = append(d.calls, newDecisionCall(inv, name, outcomeDuplicateDecision, answerLength))
		err := fmt.Errorf("responder called %s after a decision was already recorded", name)
		if d.err == nil {
			d.err = err
		}
		return err
	}
	d.calls = append(d.calls, newDecisionCall(inv, name, outcomeAccepted, answerLength))
	d.decision = dec
	d.set = true
	return nil
}

// fail captures a rejected decision call (e.g. malformed arguments) so Classify
// can surface it instead of fabricating a blank decision.
func (d *decisionRecorder) fail(inv copilot.ToolInvocation, tool, outcome string, answerLength int, err error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, newDecisionCall(inv, tool, outcome, answerLength))
	if d.err == nil {
		d.err = err
	}
	return err
}

func newDecisionCall(inv copilot.ToolInvocation, tool, outcome string, answerLength int) decisionCall {
	return decisionCall{id: inv.ToolCallID, Tool: tool, Outcome: outcome, AnswerLength: answerLength, ResponseIndex: -1}
}

// responderToolNames is the complete tool allowlist for responder sessions:
// the responder only classifies and must not read files, run commands, or call
// any other built-in, MCP, or skill tool.
func responderToolNames() []string {
	return []string{"custom:" + toolRespond, "custom:" + toolStop, "custom:" + toolAbstain}
}

// Classifier maintains a persistent surrogate-user session and classifies each
// agent message into a Decision.
type Classifier struct {
	exec            Executor
	model           string
	reasoningEffort string
	instructions    string
	sessionID       string // empty until the first Classify creates the session
}

// New constructs a Classifier. defaultModel is used when cfg.Model is empty.
func New(exec Executor, cfg models.ResponderConfig, defaultModel string) *Classifier {
	return NewWithReasoningEffort(exec, cfg, defaultModel, "")
}

// NewWithReasoningEffort constructs a classifier with an eval-level reasoning effort.
func NewWithReasoningEffort(exec Executor, cfg models.ResponderConfig, defaultModel, reasoningEffort string) *Classifier {
	model := cfg.Model
	if model == "" {
		model = defaultModel
	}
	return &Classifier{
		exec:            exec,
		model:           model,
		reasoningEffort: reasoningEffort,
		instructions:    cfg.Instructions,
	}
}

// Classify sends the agent's latest message to the responder LLM and returns
// its decision. The first call seeds the session with the responder
// instructions; subsequent calls resume the same session.
func (c *Classifier) Classify(ctx context.Context, agentMessage string) (Decision, error) {
	rec := &decisionRecorder{}

	req := &execution.ExecutionRequest{
		ModelID:         c.model,
		ReasoningEffort: c.reasoningEffort,
		Message:         c.buildMessage(agentMessage),
		Tools:           rec.tools(),
		MessageMode:     execution.MessageModeEnqueue,
		Streaming:       true,
		SessionID:       c.sessionID,
		NoSkills:        true,
		// The responder session must persist across turns so it can be resumed
		// (and so its instructions need only be sent once). It is torn down
		// explicitly via Close. EphemeralSession would delete it after the
		// first turn, breaking resume.
		EphemeralSession:     false,
		SkipWorkspaceCapture: true,
	}
	allowed := responderToolNames()
	req.ToolPolicy = execution.NewToolPolicy(&allowed)

	resp, err := execution.ExecuteRecorded(usagetelemetry.WithModelRole(ctx, usagetelemetry.ModelRoleResponder), c.exec, req)
	if resp != nil && resp.SessionID != "" {
		c.sessionID = resp.SessionID
	}
	// A handler-level failure (malformed tool arguments, or the model calling
	// more than one decision tool) takes precedence: surfacing it as an error
	// is more useful than silently returning a possibly-bogus decision. This
	// holds even when the model later stops or replies validly in the same
	// turn: a rejected call is never superseded.
	if rec.err != nil {
		emitRejectedDecisionTelemetry(ctx, rec, resp)
		if resp == nil || len(resp.ToolPolicyDenials) == 0 {
			return Decision{}, fmt.Errorf("responder tool call invalid: %w", rec.err)
		}
	}
	if resp != nil && len(resp.ToolPolicyDenials) > 0 {
		violation := fmt.Errorf("responder execution failed: tool policy violation: %d tool call(s) denied", len(resp.ToolPolicyDenials))
		if !resp.Success && resp.ErrorMsg != "" {
			detail := resp.ErrorMsg
			policyMessage := execution.ToolPolicyViolationMessage(len(resp.ToolPolicyDenials))
			switch {
			case detail == policyMessage:
				detail = ""
			case strings.HasPrefix(detail, policyMessage+"\n"):
				detail = strings.TrimPrefix(detail, policyMessage+"\n")
			}
			if detail != "" && (err == nil || detail != err.Error()) {
				violation = fmt.Errorf("%w: %s", violation, detail)
			}
		}
		if err != nil {
			violation = fmt.Errorf("%w: %w", violation, err)
		}
		if rec.err != nil {
			return Decision{}, fmt.Errorf("responder tool call invalid: %w: %w", rec.err, violation)
		}
		return Decision{}, violation
	}
	if err != nil {
		if rec.set {
			return rec.decision, nil
		}
		return Decision{}, fmt.Errorf("responder execution failed: %w", err)
	}
	if !rec.set {
		if resp != nil && !resp.Success && resp.ErrorMsg != "" {
			return Decision{}, fmt.Errorf("responder execution failed: %w", resp.Failure())
		}
		return Decision{}, errors.New("responder did not call a decision tool")
	}
	return rec.decision, nil
}

// emitRejectedDecisionTelemetry records the metadata of every decision call in
// a rejected responder turn. Each call is placed in its model response using
// the session events when they correlate reliably; otherwise every response
// index is reported as -1. Correlation never affects the classification.
func emitRejectedDecisionTelemetry(ctx context.Context, rec *decisionRecorder, resp *execution.ExecutionResponse) {
	rec.mu.Lock()
	calls := append([]decisionCall(nil), rec.calls...)
	rec.mu.Unlock()

	if resp != nil {
		if indices, err := correlateResponses(calls, copilotevents.ToSDK(resp.Events)); err == nil {
			for i := range calls {
				calls[i].ResponseIndex = indices[i]
			}
		}
	}
	emitDecisionTelemetry(ctx, calls)
}

// Close tears down the persistent responder session if one was created. It is
// safe to call multiple times and is a no-op when the underlying executor does
// not support explicit session deletion.
func (c *Classifier) Close(ctx context.Context) error {
	if c.sessionID == "" {
		return nil
	}
	sessionID := c.sessionID
	c.sessionID = ""
	if d, ok := c.exec.(sessionDeleter); ok {
		return d.DeleteSession(ctx, sessionID)
	}
	return nil
}

func (c *Classifier) buildMessage(agentMessage string) string {
	if c.sessionID == "" {
		return fmt.Sprintf(
			"%s\n\nYou are role-playing as the user. The agent just said:\n\n%s\n\n"+
				"Respond by calling exactly one tool: %s to answer, %s if the agent is finished and needs nothing, or %s if you genuinely cannot answer from your configuration.",
			c.instructions, agentMessage, toolRespond, toolStop, toolAbstain,
		)
	}
	return fmt.Sprintf(
		"The agent just said:\n\n%s\n\nRespond by calling exactly one tool (%s, %s, or %s).",
		agentMessage, toolRespond, toolStop, toolAbstain,
	)
}
