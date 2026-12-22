package graders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

const (
	programContextHelperEnv = "WAZA_PROGRAM_CONTEXT_HELPER"
	programContextMoveEnv   = "WAZA_PROGRAM_CONTEXT_MOVE"
)

// TestProgramGradingContextHelper is executed as the program grader. It
// reports stdin, the context path and the context file bytes as JSON.
func TestProgramGradingContextHelper(t *testing.T) {
	mode := os.Getenv(programContextHelperEnv)
	if mode == "" {
		return
	}
	stdin, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	path, ok := os.LookupEnv(ProgramGradingContextEnv)
	report := map[string]any{"stdin": string(stdin), "path": path, "path_set": ok}
	if data, err := os.ReadFile(path); err == nil {
		report["context"] = json.RawMessage(data)
	} else {
		report["read_error"] = err.Error()
	}
	switch mode {
	case "litter":
		if err := os.WriteFile(filepath.Join(filepath.Dir(path), "extra.txt"), []byte("program output"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	case "swapdir":
		// Move the context directory away and leave a replacement at its path.
		dir := filepath.Dir(path)
		if err := errors.Join(os.Rename(dir, dir+".moved"), os.Mkdir(dir, 0o700),
			os.WriteFile(filepath.Join(dir, "user.txt"), []byte("user data"), 0o600)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	case "swapfile":
		if err := errors.Join(os.Remove(path), os.WriteFile(path, []byte("user data"), 0o600)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	case "movefile":
		if err := os.Rename(path, os.Getenv(programContextMoveEnv)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	out, err := json.Marshal(report)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if mode == "fail" {
		fmt.Fprint(os.Stderr, string(out))
		os.Exit(3)
	}
	fmt.Print(string(out))
	if mode == "hang" {
		// Outlive the grader timeout so Waza must kill the program.
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

type programContextReport struct {
	Stdin     string          `json:"stdin"`
	Path      string          `json:"path"`
	PathSet   bool            `json:"path_set"`
	Context   json.RawMessage `json:"context"`
	ReadError string          `json:"read_error"`
}

func newProgramContextHelperGrader(t *testing.T, mode string) *programGrader {
	t.Helper()
	t.Setenv(programContextHelperEnv, mode)
	exe, err := os.Executable()
	require.NoError(t, err)
	g, err := NewProgramGrader("context", models.ProgramGraderParameters{
		Command: exe,
		Args:    []string{"-test.run=^TestProgramGradingContextHelper$"},
		Timeout: 60,
	})
	require.NoError(t, err)
	return g
}

func runProgramContextHelper(t *testing.T, mode string, gradingContext *Context) (*models.GraderResults, programContextReport) {
	t.Helper()
	g := newProgramContextHelperGrader(t, mode)
	results, err := g.Grade(t.Context(), gradingContext)
	require.NoError(t, err)

	raw := results.Feedback
	if mode == "fail" {
		stderr, ok := results.Details["stderr"].(string)
		require.True(t, ok)
		raw = stderr
	}
	var report programContextReport
	require.NoError(t, json.Unmarshal([]byte(raw), &report), raw)
	require.True(t, report.PathSet)
	require.Empty(t, report.ReadError)
	require.NotEmpty(t, report.Path)
	return results, report
}

func TestProgramGrader_GradingContextMatchesInlineScriptPayload(t *testing.T) {
	exitCode := 1
	gradingContext := &Context{
		Output:       "final answer",
		DurationMS:   1234,
		WorkspaceDir: t.TempDir(),
		ToolEvents: []models.ToolEvent{{
			ToolName: "dependency-request",
			Args:     map[string]any{"operation": "transient"},
			Success:  true,
		}},
		CommandInvocations: []models.CommandInvocation{{
			Command:  "az",
			Args:     []string{"account", "show"},
			ExitCode: &exitCode,
		}},
		HostLifecycle: &models.HostLifecycle{ModelTurns: []models.ModelTurn{{TurnID: "0", StartIndex: 0}}, Shells: []models.ShellLifecycle{}},
	}

	results, report := runProgramContextHelper(t, "pass", gradingContext)
	require.True(t, results.Passed)
	require.Equal(t, "final answer", report.Stdin, "stdin must remain the final output")
	require.NoFileExists(t, report.Path, "context file must be removed after the program exits")

	var programFields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(report.Context, &programFields))
	require.JSONEq(t, "2", string(programFields["version"]))

	inline, err := getStdinTextForScript(gradingContext, []string{"True"})
	require.NoError(t, err)
	var inlineFields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(inline, &inlineFields))
	for _, key := range []string{"output", "outcome", "transcript", "tool_calls", "tool_events", "host_lifecycle", "command_invocations", "duration_ms"} {
		require.Contains(t, programFields, key)
		require.JSONEq(t, string(inlineFields[key]), string(programFields[key]), key)
	}
	require.NotContains(t, programFields, "assertions")
	require.NotContains(t, programFields, "debug")

	var invocations []models.CommandInvocation
	require.NoError(t, json.Unmarshal(programFields["command_invocations"], &invocations))
	require.Equal(t, gradingContext.CommandInvocations, invocations)
	var lifecycle *models.HostLifecycle
	require.NoError(t, json.Unmarshal(programFields["host_lifecycle"], &lifecycle))
	require.Equal(t, gradingContext.HostLifecycle, lifecycle)
}

func TestProgramGrader_GradingContextDistinguishesMissingAndEmptyEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		events   []models.ToolEvent
		commands []models.CommandInvocation
		want     string
	}{
		{name: "missing", want: "null"},
		{name: "empty", events: []models.ToolEvent{}, commands: []models.CommandInvocation{}, want: "[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, report := runProgramContextHelper(t, "pass", &Context{
				Output:             "out",
				WorkspaceDir:       t.TempDir(),
				ToolEvents:         tc.events,
				CommandInvocations: tc.commands,
			})
			var fields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(report.Context, &fields))
			for _, key := range []string{"tool_events", "command_invocations"} {
				raw, ok := fields[key]
				require.True(t, ok, "%s must be present", key)
				require.Equal(t, tc.want, strings.TrimSpace(string(raw)), key)
			}
			raw, ok := fields["host_lifecycle"]
			require.True(t, ok, "host_lifecycle must be present")
			require.Equal(t, "null", strings.TrimSpace(string(raw)), "unrecorded host lifecycle must stay null")
		})
	}
}

func TestProgramGrader_GradingContextRemovedAfterFailure(t *testing.T) {
	results, report := runProgramContextHelper(t, "fail", &Context{Output: "out", WorkspaceDir: t.TempDir()})
	require.False(t, results.Passed)
	require.Equal(t, 0.0, results.Score)
	require.NotEmpty(t, report.Context)
	require.NoDirExists(t, filepath.Dir(report.Path))
}

func TestProgramGrader_GradingContextRemovedAfterTimeout(t *testing.T) {
	g := newProgramContextHelperGrader(t, "hang")
	g.timeout = 2 * time.Second
	var contextPath string
	g.contextHooks.created = func(p string) { contextPath = p }

	results, err := g.Grade(t.Context(), &Context{Output: "out", WorkspaceDir: t.TempDir()})
	require.NoError(t, err)
	require.False(t, results.Passed)
	require.Equal(t, 0.0, results.Score)
	var report programContextReport
	stdout, ok := results.Details["stdout"].(string)
	require.True(t, ok)
	require.NoError(t, json.Unmarshal([]byte(stdout), &report), stdout)
	require.NotEmpty(t, report.Context, "the program must have read the context before it was killed")
	require.Equal(t, contextPath, report.Path)
	require.NoDirExists(t, filepath.Dir(contextPath))
}

func TestProgramGrader_GradingContextOverridesInheritedValue(t *testing.T) {
	stale := t.TempDir() + string(os.PathSeparator) + "stale.json"
	t.Setenv(ProgramGradingContextEnv, stale)
	_, report := runProgramContextHelper(t, "pass", &Context{Output: "out", WorkspaceDir: t.TempDir()})
	require.NotEqual(t, stale, report.Path)
}

func toolStartEvent(id, name string, args any) models.TranscriptEvent {
	return models.TranscriptEvent{SessionEvent: copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{
		ToolCallID: id, ToolName: name, Arguments: args,
	}}}
}

func gradingContextToolCallArguments(t *testing.T, gradingCtx *Context) []json.RawMessage {
	t.Helper()
	data, err := json.Marshal(newGradingContextPayload(gradingCtx))
	require.NoError(t, err)
	var payload struct {
		ToolCalls []struct {
			Arguments json.RawMessage `json:"arguments"`
		} `json:"tool_calls"`
	}
	require.NoError(t, json.Unmarshal(data, &payload))
	out := make([]json.RawMessage, len(payload.ToolCalls))
	for i, call := range payload.ToolCalls {
		out[i] = call.Arguments
	}
	return out
}

func TestGradingContextToolCalls_DuplicateIDsKeepEachCallsArguments(t *testing.T) {
	gradingCtx := &Context{
		Transcript: []models.TranscriptEvent{
			toolStartEvent("c1", "search", map[string]any{"query": "auth"}),
			toolStartEvent("c1", "search", map[string]any{"query": "docs"}),
		},
		ToolEvents: []models.ToolEvent{
			{Sequence: 1, ToolCallID: "c1", ToolName: "search", Args: map[string]any{"query": "auth"}},
			{Sequence: 2, ToolCallID: "c1", ToolName: "search", Args: map[string]any{"query": "docs"}},
		},
	}
	args := gradingContextToolCallArguments(t, gradingCtx)
	require.Len(t, args, 2)
	require.JSONEq(t, `{"query":"auth"}`, string(args[0]))
	require.JSONEq(t, `{"query":"docs"}`, string(args[1]))
}

func TestGradingContextToolCalls_PreservesRecordedArgumentValues(t *testing.T) {
	const large = "9007199254740993"
	startArgs := map[string]any{"limit": json.Number(large), "path": "a.txt", "file_text": ""}
	for _, tc := range []struct {
		name   string
		events []models.ToolEvent
	}{
		{name: "with tool_events", events: []models.ToolEvent{{Sequence: 1, ToolCallID: "c1", ToolName: "create", Args: startArgs}}},
		{name: "transcript only", events: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := gradingContextToolCallArguments(t, &Context{
				Transcript: []models.TranscriptEvent{toolStartEvent("c1", "create", startArgs)},
				ToolEvents: tc.events,
			})
			require.Len(t, args, 1)
			require.JSONEq(t, `{"limit":`+large+`,"path":"a.txt","file_text":""}`, string(args[0]))
			require.Contains(t, string(args[0]), large, "large integers must not round through float64")
		})
	}
}

// The payload is exact, but each language decodes it natively: Python keeps the
// integer, while JavaScript's Number rounds integers above 2^53-1.
func TestCodeGraderToolCalls_LargeIntegerDecodingByLanguage(t *testing.T) {
	startArgs := map[string]any{"limit": json.Number("9007199254740993")}
	gradingCtx := &Context{
		Transcript: []models.TranscriptEvent{toolStartEvent("c1", "search", startArgs)},
		ToolEvents: []models.ToolEvent{{Sequence: 1, ToolCallID: "c1", ToolName: "search", Args: startArgs}},
	}
	for _, tc := range []struct {
		name       string
		language   models.Language
		skip       func(*testing.T)
		assertions []string
	}{
		{name: "python", language: models.LanguagePython, skip: skipIfNoPython, assertions: []string{
			"str(tool_calls[0]['arguments']['limit']) == '9007199254740993'",
			"str(tool_events[0]['args']['limit']) == '9007199254740993'",
		}},
		{name: "javascript", language: models.LanguageJavascript, skip: skipIfNoJavascript, assertions: []string{
			"!Number.isSafeInteger(tool_calls[0].arguments.limit)",
			"String(tool_calls[0].arguments.limit) === '9007199254740992'",
			"String(tool_events[0].args.limit) === '9007199254740992'",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.skip(t)
			g, err := NewInlineScriptGrader("large-int-"+tc.name, models.InlineScriptGraderParameters{
				Language: tc.language, Assertions: tc.assertions,
			})
			require.NoError(t, err)
			res, err := g.Grade(context.Background(), gradingCtx)
			require.NoError(t, err)
			require.True(t, res.Passed, res.Feedback)
		})
	}
}

func TestProgramAndCodeGrader_MCPToolCallArguments(t *testing.T) {
	transcript := []models.TranscriptEvent{
		{SessionEvent: copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{
			ToolCallID: "call-mcp-1",
			ToolName:   "tracker-file_ticket",
			Arguments:  map[string]any{"title": "Disk full", "priority": "high"},
		}}},
		{SessionEvent: copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{
			ToolCallID: "call-mcp-1",
			Success:    true,
			Result:     &copilot.ToolExecutionCompleteResult{Content: `{"id":7}`},
		}}},
		{SessionEvent: copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{
			ToolCallID: "call-patch-2",
			ToolName:   "apply_patch",
			Arguments:  "*** Begin Patch\n*** End Patch",
		}}},
		{SessionEvent: copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{
			ToolCallID: "call-patch-2",
			Success:    true,
		}}},
	}
	toolEvents := []models.ToolEvent{
		{
			Sequence:   1,
			ToolCallID: "call-mcp-1",
			ToolName:   "tracker-file_ticket",
			Args:       map[string]any{"title": "Disk full", "priority": "high"},
			Success:    true,
		},
		{
			Sequence:   2,
			ToolCallID: "call-patch-2",
			ToolName:   "apply_patch",
			Args:       "*** Begin Patch\n*** End Patch",
			Success:    true,
		},
	}

	for _, tc := range []struct {
		name       string
		toolEvents []models.ToolEvent
	}{
		{name: "with canonical tool_events", toolEvents: toolEvents},
		{name: "transcript only without tool_events", toolEvents: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gradingCtx := &Context{
				Output:       "Filed ticket 7",
				Transcript:   transcript,
				ToolEvents:   tc.toolEvents,
				WorkspaceDir: t.TempDir(),
			}

			results, report := runProgramContextHelper(t, "pass", gradingCtx)
			require.True(t, results.Passed)

			var payload struct {
				ToolCalls []struct {
					Name      string         `json:"name"`
					Arguments map[string]any `json:"arguments"`
				} `json:"tool_calls"`
			}
			require.NoError(t, json.Unmarshal(report.Context, &payload))
			require.Len(t, payload.ToolCalls, 2)
			require.Equal(t, "tracker-file_ticket", payload.ToolCalls[0].Name)
			require.Equal(t, map[string]any{"title": "Disk full", "priority": "high"}, payload.ToolCalls[0].Arguments)
			require.NotContains(t, payload.ToolCalls[0].Arguments, "command")
			require.NotContains(t, payload.ToolCalls[0].Arguments, "path")
			require.Equal(t, "apply_patch", payload.ToolCalls[1].Name)
			require.Empty(t, payload.ToolCalls[1].Arguments)

			t.Run("python code grader", func(t *testing.T) {
				skipIfNoPython(t)
				g, err := NewInlineScriptGrader("mcp-py", models.InlineScriptGraderParameters{
					Language: models.LanguagePython,
					Assertions: []string{
						"tool_calls[0]['arguments'].get('title') == 'Disk full'",
						"tool_calls[0]['arguments'].get('priority') == 'high'",
						"'command' not in tool_calls[0]['arguments']",
						"tool_calls[1]['arguments'] == {}",
					},
				})
				require.NoError(t, err)
				res, err := g.Grade(context.Background(), gradingCtx)
				require.NoError(t, err)
				require.True(t, res.Passed, res.Feedback)
			})

			t.Run("javascript code grader", func(t *testing.T) {
				skipIfNoJavascript(t)
				g, err := NewInlineScriptGrader("mcp-js", models.InlineScriptGraderParameters{
					Language: models.LanguageJavascript,
					Assertions: []string{
						"tool_calls[0].arguments.title === 'Disk full'",
						"tool_calls[0].arguments.priority === 'high'",
						"!('command' in tool_calls[0].arguments)",
						"Object.keys(tool_calls[1].arguments).length === 0",
					},
				})
				require.NoError(t, err)
				res, err := g.Grade(context.Background(), gradingCtx)
				require.NoError(t, err)
				require.True(t, res.Passed, res.Feedback)
			})
		})
	}
}
