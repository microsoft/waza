package execution

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
)

// IsDynamicCopilotModel reports SDK routing aliases and implicit selection.
func IsDynamicCopilotModel(model string) bool {
	switch model {
	case "", "auto", "fusion", "hydrafusion", "hydrafusion-max", "balance":
		return true
	default:
		return false
	}
}

func modelUnavailableMessage(message, requested, sessionModel string, customProvider bool) bool {
	const prefix = "Execution failed: Model "
	const suffix = " is not available."
	quoted, ok := strings.CutPrefix(message, prefix)
	if !ok {
		return false
	}
	quoted, ok = strings.CutSuffix(quoted, suffix)
	if !ok {
		return false
	}
	if !strings.HasPrefix(quoted, `"`) || !strings.HasSuffix(quoted, `"`) {
		return false
	}
	model, err := strconv.Unquote(quoted)
	if err != nil || model == "" {
		return false
	}
	return model == requested || model == sessionModel || (!customProvider && IsDynamicCopilotModel(requested))
}

func isModelUnavailable(err error, eventMessage, requested, sessionModel string, customProvider bool) bool {
	if err == nil {
		return false
	}
	var rpcErr *copilot.RPCError
	if errors.As(err, &rpcErr) && rpcErr != nil && rpcErr.Code == -32603 &&
		modelUnavailableMessage(rpcErr.Message, requested, sessionModel, customProvider) {
		return true
	}
	return eventMessage != "" && err.Error() == "session error: "+eventMessage &&
		modelUnavailableMessage(eventMessage, requested, sessionModel, customProvider)
}

func modelUnavailableHint(customProvider bool) string {
	selection := "pass --model <id> where supported, or update defaults.model/config.model; " +
		"a prompt grader's explicit config.model takes precedence over --judge-model <id> (waza run/grade) and config.judge_model, so update that grader's model if set; " +
		"a task's inputs.responder.model takes precedence over the actor model, so update it if set"
	if customProvider {
		return "check the custom provider's model IDs; " + selection
	}
	return "run waza models to list available Copilot models; " + selection
}

func addModelUnavailableHint(err error, eventMessage, requested, sessionModel string, customProvider bool) error {
	if !isModelUnavailable(err, eventMessage, requested, sessionModel, customProvider) {
		return err
	}
	return fmt.Errorf("%w; %s", err, modelUnavailableHint(customProvider))
}

func (e *CopilotEngine) annotateModelSendFailure(ctx context.Context, err error, eventMessage, diagnosticMessage, requested, sessionModel string) error {
	if e.diagnostics != nil {
		eventMessage = diagnosticMessage
	}
	if op := operationFrom(ctx); op != nil {
		op.recordModelFailure(err, eventMessage, requested, sessionModel, e.provider.enabled())
		return err
	}
	if errors.Is(context.Cause(ctx), errEngineShuttingDown) {
		return fmt.Errorf("trial canceled by engine shutdown: %w", err)
	}
	return addModelUnavailableHint(err, eventMessage, requested, sessionModel, e.provider.enabled())
}

// sendFailure annotates a send failure and returns the CodeSend marker that
// applies once the response's causes are final. A model the account or
// provider lacks gets no marker, since only its text identifies it.
func (e *CopilotEngine) sendFailure(ctx, sendCtx context.Context, err error, eventMessage, diagnosticMessage, requested, sessionModel string) (func(error) error, error) {
	modelUnavailable := isModelUnavailable(err, eventMessage, requested, sessionModel, e.provider.enabled())
	err = e.annotateModelSendFailure(ctx, err, eventMessage, diagnosticMessage, requested, sessionModel)
	if _, marked := copilotSingleFailure(sendCtx, CodeSend, err).(*CopilotFailure); modelUnavailable || !marked { //nolint:errorlint // copilotSingleFailure returns the marker itself.
		return nil, err
	}
	return func(cause error) error { return &CopilotFailure{Code: CodeSend, Err: cause} }, err
}

// resumeFailure wraps a session resume failure and marks it CodeResume, with
// the same model-unavailable exception as sendFailure.
func (e *CopilotEngine) resumeFailure(ctx context.Context, sessionID string, err error, requested, sessionModel string) error {
	wrapped := fmt.Errorf("failed to resume session (%s): %w", sessionID,
		addModelUnavailableHint(err, "", requested, sessionModel, e.provider.enabled()))
	if isModelUnavailable(err, "", requested, sessionModel, e.provider.enabled()) {
		return wrapped
	}
	return copilotSingleFailure(ctx, CodeResume, wrapped)
}

func (e *CopilotEngine) exposedExecutionCause(err error) error {
	if e.diagnostics == nil {
		return err
	}
	return nil
}
