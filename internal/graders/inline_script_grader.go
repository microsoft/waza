package graders

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	_ "embed"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/models"
)

const allAssertionsPassedMsg = "All assertions passed"

//go:embed data/eval_wrapper.py
var evalWrapperPy string

//go:embed data/eval_wrapper.js
var evalWrapperJS string

// InlineScriptGrader validates using assertion expressions evaluated by
// an external script runner (Python or JavaScript).
type InlineScriptGrader struct {
	name       string
	assertions []string

	scriptExt      string
	scriptBin      string
	scriptContents string
}

type InlineScriptResult struct {
	TotalAssertions  int
	PassedAssertions int
	Failures         []string
}

func NewInlineScriptGrader(name string, args models.InlineScriptGraderParameters) (*InlineScriptGrader, error) {
	var g = &InlineScriptGrader{
		name:       name,
		assertions: args.Assertions,
	}

	if args.Language == "" {
		args.Language = models.LanguagePython
	}

	switch args.Language {
	case models.LanguagePython:
		g.scriptExt = "py"
		g.scriptBin = resolvePythonBin()
		g.scriptContents = evalWrapperPy
	case models.LanguageJavascript:
		g.scriptExt = "js"
		g.scriptBin = "node"
		g.scriptContents = evalWrapperJS
	default:
		return nil, fmt.Errorf("language '%s' is not yet supported with inline scripts", args.Language)
	}

	return g, nil
}

func resolvePythonBin() string {
	// Prefer python3, but verify it actually works — on Windows the
	// Microsoft Store registers a python3.exe stub that just prints
	// "Python was not found" and exits 9009.
	if path, err := exec.LookPath("python3"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "--version")
		if cmd.Run() == nil {
			return path
		}
	}
	return "python"
}

func (isg *InlineScriptGrader) Name() string            { return isg.name }
func (isg *InlineScriptGrader) Kind() models.GraderKind { return models.GraderKindInlineScript }

func (isg *InlineScriptGrader) Grade(ctx context.Context, gradingContext *Context) (*models.GraderResults, error) {
	return measureTime(func() (*models.GraderResults, error) {
		if len(isg.assertions) == 0 {
			return &models.GraderResults{
				Name:     isg.name,
				Type:     models.GraderKindInlineScript,
				Score:    1.0,
				Passed:   true,
				Feedback: "No assertions configured",
			}, nil
		}

		failures, passed, evaluationErrors, err := isg.runScript(ctx, gradingContext)

		if err != nil {
			return nil, err
		}

		score := float64(passed) / float64(len(isg.assertions))
		allPassed := len(failures) == 0

		feedback := allAssertionsPassedMsg
		if !allPassed {
			feedback = strings.Join(failures, "; ")
		}

		details := map[string]any{
			"total_assertions":  len(isg.assertions),
			"passed_assertions": passed,
			"failures":          failures,
		}
		if len(evaluationErrors) > 0 {
			details["evaluation_errors"] = evaluationErrors
		}
		return &models.GraderResults{
			Name:     isg.name,
			Type:     models.GraderKindInlineScript,
			Score:    score,
			Passed:   allPassed,
			Feedback: feedback,
			// Details intentionally uses the GraderResults map wire shape so its
			// key presence and value types remain compatible with stored results.
			Details: details,
		}, nil
	})
}

// writeInlineScript writes via the exclusively created handle, never by
// reopening the path, so a replaced path cannot redirect the write. It is also
// a seam for injecting write failures in tests.
var writeInlineScript = func(f *os.File, data []byte) error {
	_, err := f.Write(data)
	return err
}

var removeInlineScript = os.Remove

func (isg *InlineScriptGrader) runScript(ctx context.Context, gradingContext *Context) (failures []string, passed int, evaluationErrors []string, err error) {
	stdinText, err := getStdinTextForScript(gradingContext, isg.assertions)

	if err != nil {
		// let's not quit the entire thing, but we can mark this failure.
		return nil, 0, nil, fmt.Errorf("failed: script conversion failed for assertions: %w", err)
	}

	tempScriptFile, err := os.CreateTemp("", "waza-inline-script-*."+isg.scriptExt)

	if err != nil {
		return nil, 0, nil, err
	}

	tempScriptPath := tempScriptFile.Name()
	defer func() {
		if err := removeInlineScript(tempScriptPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("failed to remove inline script temporary file", "path", tempScriptPath, "error", err)
		}
	}()

	// Write through the handle CreateTemp returned and close it before exec or
	// removal; Windows cannot remove open files.
	if err := writeInlineScript(tempScriptFile, []byte(isg.scriptContents)); err != nil {
		return nil, 0, nil, errors.Join(fmt.Errorf("failed to write inline script: %w", err), tempScriptFile.Close())
	}

	if err := tempScriptFile.Close(); err != nil {
		return nil, 0, nil, err
	}

	cmd := exec.CommandContext(ctx, isg.scriptBin, tempScriptPath)

	cmd.Stdin = bytes.NewReader(stdinText)
	cmd.Stderr = os.Stderr

	outputBytes, err := cmd.Output()

	if err != nil {
		return nil, 0, nil, fmt.Errorf("failed to execute inline script for assertions (%s): %w", string(outputBytes), err)
	}

	var snippetOutput *struct {
		Results          []string
		EvaluationErrors map[int]string `json:"evaluation_errors"`
	}

	if err := json.Unmarshal(outputBytes, &snippetOutput); err != nil {
		return nil, 0, nil, fmt.Errorf("failed to deserialize output (%s) from assertions: %w", string(outputBytes), err)
	}

	// The wrapper currently returns one string per assertion, with evaluation
	// errors in a separate map. Richer per-assertion diagnostics are tracked in #1205.
	// The current wire semantics are:
	//   ""     => assertion passed
	//   "fail" => assertion failed with no additional message
	//   other  => assertion failed and the value is an error message.
	for i, errMsg := range snippetOutput.Results {
		if evaluationErr, ok := snippetOutput.EvaluationErrors[i]; ok {
			failures = append(failures, fmt.Sprintf("Failed: %s: %s", isg.assertions[i], evaluationErr))
			evaluationErrors = append(evaluationErrors, evaluationErr)
		} else if errMsg == "fail" {
			failures = append(failures, fmt.Sprintf("Failed: %s", isg.assertions[i]))
		} else if errMsg != "" {
			failures = append(failures, fmt.Sprintf("Failed: %s: %s", isg.assertions[i], errMsg))
			evaluationErrors = append(evaluationErrors, errMsg)
		} else {
			passed++
		}
	}
	return failures, passed, evaluationErrors, nil
}

// gradingContextToolCall is the JSON representation of a tool call exposed to
// code and program graders. Unlike models.ToolCall (whose typed Arguments
// struct omits Extra and serializes unset built-in fields as empty strings),
// Arguments here carries the call's structured object arguments directly.
type gradingContextToolCall struct {
	ID                 string                               `json:"id,omitempty"`
	Name               string                               `json:"name"`
	Arguments          map[string]any                       `json:"arguments"`
	ArgumentProjection json.RawMessage                      `json:"argument_projection,omitempty"`
	Result             *copilot.ToolExecutionCompleteResult `json:"result,omitempty"`
	Success            bool                                 `json:"success"`
}

// gradingContextPayload is the run evidence shared by inline script graders
// (on stdin) and program graders (via WAZA_GRADING_CONTEXT). Nil tool_events
// and command_invocations serialize as null: no evidence was recorded.
type gradingContextPayload struct {
	Output             string                     `json:"output"`
	Outcome            map[string]any             `json:"outcome"`
	Transcript         []models.TranscriptEvent   `json:"transcript"`
	ToolCalls          []gradingContextToolCall   `json:"tool_calls"`
	ToolEvents         []models.ToolEvent         `json:"tool_events"`
	HostLifecycle      *models.HostLifecycle      `json:"host_lifecycle"`
	CommandInvocations []models.CommandInvocation `json:"command_invocations"`
	UserInputRequests  []models.UserInputRecord   `json:"user_input_requests"`
	DurationMS         int64                      `json:"duration_ms"`
}

func gradingContextToolCallArgs(call models.ToolCall, index int, events []models.ToolEvent) map[string]any {
	if event := findToolEventForCall(call, index, events); event != nil {
		if event.Args == nil {
			return map[string]any{}
		}
		if args, err := normalizeToolEventArgs(*event); err == nil {
			if args == nil {
				return map[string]any{}
			}
			return args
		}
		// Non-object (e.g. freeform string) arguments stay in tool_events[].args
		// and transcript; do not fabricate structured fields for them.
		return map[string]any{}
	}

	args, err := normalizeToolCallArgs(call)
	if err != nil || args == nil {
		args = map[string]any{}
	}
	if len(call.Arguments.Extra) == 0 && len(call.ArgumentProjection) > 0 {
		var projected map[string]any
		if err := json.Unmarshal(call.ArgumentProjection, &projected); err == nil {
			for k, v := range projected {
				if _, exists := args[k]; !exists {
					args[k] = v
				}
			}
		}
	}
	return args
}

func buildGradingContextToolCalls(calls []models.ToolCall, events []models.ToolEvent) []gradingContextToolCall {
	out := make([]gradingContextToolCall, len(calls))
	for i, call := range calls {
		out[i] = gradingContextToolCall{
			ID:                 call.ID,
			Name:               call.Name,
			Arguments:          gradingContextToolCallArgs(call, i, events),
			ArgumentProjection: call.ArgumentProjection,
			Result:             call.Result,
			Success:            call.Success,
		}
	}
	return out
}

func newGradingContextPayload(gradingContext *Context) gradingContextPayload {
	var sessionEvents []copilot.SessionEvent

	for _, te := range gradingContext.Transcript {
		sessionEvents = append(sessionEvents, te.SessionEvent)
	}

	outcome := gradingContext.Outcome

	if outcome == nil {
		outcome = map[string]any{}
	}

	transcriptEvents := gradingContext.Transcript

	if transcriptEvents == nil {
		transcriptEvents = []models.TranscriptEvent{}
	}

	toolCalls := buildGradingContextToolCalls(models.FilterToolCalls(sessionEvents), gradingContext.ToolEvents)

	return gradingContextPayload{
		Output:             gradingContext.Output,
		Outcome:            outcome,
		Transcript:         transcriptEvents,
		ToolCalls:          toolCalls,
		ToolEvents:         gradingContext.ToolEvents,
		HostLifecycle:      gradingContext.HostLifecycle,
		CommandInvocations: gradingContext.CommandInvocations,
		UserInputRequests:  gradingContext.UserInputRequests,
		DurationMS:         gradingContext.DurationMS,
	}
}

func getStdinTextForScript(gradingContext *Context, assertions []string) ([]byte, error) {
	scriptStdin := struct {
		gradingContextPayload
		Assertions []string `json:"assertions"`

		// Debug causes the underlying scripts to print, to stderr, their stdin contents.
		Debug bool `json:"debug"`
	}{
		gradingContextPayload: newGradingContextPayload(gradingContext),
		Assertions:            assertions,
		Debug:                 slog.Default().Enabled(context.Background(), slog.LevelDebug),
	}

	scriptJSON, err := json.MarshalIndent(scriptStdin, "  ", "  ")

	if err != nil {
		return nil, err
	}

	return scriptJSON, nil
}
