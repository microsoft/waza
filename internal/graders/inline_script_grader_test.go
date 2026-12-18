package graders

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func skipIfNoPython(t *testing.T) {
	pythonCheck := exec.Command(resolvePythonBin(), "--version")

	if err := pythonCheck.Run(); err != nil {
		t.Skip("Skipping InlineScriptGrader that needs Python")
	}
}

func skipIfNoJavascript(t *testing.T) {
	nodeCheck := exec.Command("node", "--version")

	if err := nodeCheck.Run(); err != nil {
		t.Skip("Skipping InlineScriptGrader that needs Javascript")
	}
}

func TestInlineScriptRecoveryEvidence(t *testing.T) {
	for _, language := range []models.Language{models.LanguagePython, models.LanguageJavascript} {
		t.Run(string(language), func(t *testing.T) {
			if language == models.LanguagePython {
				skipIfNoPython(t)
			} else {
				skipIfNoJavascript(t)
			}
			for _, present := range []bool{false, true} {
				t.Run(fmt.Sprint(present), func(t *testing.T) {
					ctx := &Context{}
					assertions := []string{"len(tool_events) == 0", "len(command_invocations) == 0"}
					if language == models.LanguageJavascript {
						assertions = []string{"tool_events.length == 0", "command_invocations.length == 0"}
					}
					if present {
						ctx.ToolEvents = []models.ToolEvent{{
							ToolName: "dependency-request", Args: map[string]any{"operation": "transient"},
							Success: false, Error: "temporary failure",
						}}
						ctx.CommandInvocations = []models.CommandInvocation{
							{Command: "az", ExitCode: new(0)},
							{Command: "az"},
						}
						assertions = []string{
							"tool_events[0]['args']['operation'] == 'transient'",
							"tool_events[0]['error'] == 'temporary failure'",
							"len(command_invocations) == 2",
							"command_invocations[0]['exit_code'] == 0",
						}
						if language == models.LanguagePython {
							assertions = append(assertions, "'exit_code' not in command_invocations[1]")
						} else {
							assertions[2] = "command_invocations.length == 2"
							assertions = append(assertions, "!('exit_code' in command_invocations[1])")
						}
					}
					grader, err := Create("evidence", models.InlineScriptGraderParameters{Language: language, Assertions: assertions})
					require.NoError(t, err)
					result, err := grader.Grade(t.Context(), ctx)
					require.NoError(t, err)
					require.True(t, result.Passed, "%+v", result)
				})
			}
		})
	}
}

func TestInlineScriptHostLifecyclePresence(t *testing.T) {
	for _, language := range []models.Language{models.LanguagePython, models.LanguageJavascript} {
		t.Run(string(language), func(t *testing.T) {
			if language == models.LanguagePython {
				skipIfNoPython(t)
			} else {
				skipIfNoJavascript(t)
			}
			for _, present := range []bool{false, true} {
				t.Run(fmt.Sprint(present), func(t *testing.T) {
					ctx := &Context{}
					assertions := []string{"host_lifecycle is None"}
					if language == models.LanguageJavascript {
						assertions = []string{"host_lifecycle === null"}
					}
					if present {
						ctx.HostLifecycle = &models.HostLifecycle{ModelTurns: []models.ModelTurn{}, Shells: []models.ShellLifecycle{{
							ShellID: "build", Calls: []models.ShellToolCall{},
							Exits: []models.ShellExitEvent{{Source: models.ShellExitSourceNotification, Kind: "shell_completed", Index: 2}},
						}}}
						assertions = []string{
							"host_lifecycle['shells'][0]['exits'][0]['index'] == 2",
							"len(host_lifecycle['model_turns']) == 0",
							"'exit_code' not in host_lifecycle['shells'][0]['exits'][0]",
						}
						if language == models.LanguageJavascript {
							assertions[1] = "host_lifecycle.model_turns.length == 0"
							assertions[2] = "!('exit_code' in host_lifecycle.shells[0].exits[0])"
						}
					}
					grader, err := Create("lifecycle", models.InlineScriptGraderParameters{Language: language, Assertions: assertions})
					require.NoError(t, err)
					result, err := grader.Grade(t.Context(), ctx)
					require.NoError(t, err)
					require.True(t, result.Passed, "%+v", result)
				})
			}
		})
	}
}

func TestInlineScriptHostLifecycleNestedPython(t *testing.T) {
	require.NoError(t, exec.Command(resolvePythonBin(), "--version").Run(), "this regression requires a working Python runtime")
	const ordering = "host_lifecycle is not None and any(e.get('exit_code') == 3 and any(turn['start_index'] > e['index'] for turn in host_lifecycle['model_turns']) for s in host_lifecycle['shells'] for e in s['exits'])"
	const comprehension = "host_lifecycle is not None and True in [turn['start_index'] > e['index'] for s in host_lifecycle['shells'] for e in s['exits'] for turn in host_lifecycle['model_turns']]"
	const helpers = "host_lifecycle is not None and any(all([bool(int(float(str(e['exit_code'])))), len(list(dict(e))) > 0, re.fullmatch('build', str(s['shell_id'])) is not None]) for s in host_lifecycle['shells'] for e in s['exits'])"
	for _, tc := range []struct {
		name      string
		lifecycle *models.HostLifecycle
		orderOK   bool
		helpersOK bool
	}{
		{name: "absent"},
		{name: "observed empty", lifecycle: &models.HostLifecycle{ModelTurns: []models.ModelTurn{}, Shells: []models.ShellLifecycle{}}},
		{name: "exit before turn", lifecycle: &models.HostLifecycle{
			ModelTurns: []models.ModelTurn{{TurnID: "next", StartIndex: 5}},
			Shells: []models.ShellLifecycle{{ShellID: "build", Calls: []models.ShellToolCall{},
				Exits: []models.ShellExitEvent{{Index: 4, ExitCode: new(int64(3))}}}},
		}, orderOK: true, helpersOK: true},
		{name: "exit after turn", lifecycle: &models.HostLifecycle{
			ModelTurns: []models.ModelTurn{{TurnID: "previous", StartIndex: 3}},
			Shells: []models.ShellLifecycle{{ShellID: "build", Calls: []models.ShellToolCall{},
				Exits: []models.ShellExitEvent{{Index: 4, ExitCode: new(int64(3))}}}},
		}, helpersOK: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, assertion := range []struct {
				name string
				code string
				pass bool
			}{
				{"cross-list ordering", ordering, tc.orderOK},
				{"cross-list comprehension", comprehension, tc.orderOK},
				{"allowed helpers in nested scopes", helpers, tc.helpersOK},
			} {
				t.Run(assertion.name, func(t *testing.T) {
					grader, err := Create("nested", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{assertion.code}})
					require.NoError(t, err)
					result, err := grader.Grade(t.Context(), &Context{HostLifecycle: tc.lifecycle})
					require.NoError(t, err)
					require.Equal(t, assertion.pass, result.Passed, "%+v", result)
					if assertion.pass {
						require.Equal(t, 1.0, result.Score)
						require.Equal(t, "All assertions passed", result.Feedback)
					} else {
						require.Zero(t, result.Score)
						require.Equal(t, "Failed: "+assertion.code, result.Feedback, "a false predicate must not be a name-resolution error")
					}
				})
			}
		})
	}
	t.Run("restricted builtins remain unavailable", func(t *testing.T) {
		grader, err := Create("restricted", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{
			"any(open for _ in [1])",
			"any(__import__ for _ in [1])",
		}})
		require.NoError(t, err)
		result, err := grader.Grade(t.Context(), &Context{})
		require.NoError(t, err)
		require.False(t, result.Passed)
		require.Zero(t, result.Score)
		require.Contains(t, result.Feedback, "name 'open' is not defined")
		require.Contains(t, result.Feedback, "name '__import__' is not defined")
	})
}

func TestInlineScriptGrader(t *testing.T) {
	skipIfNoPython(t)

	t.Run("basic_success", func(t *testing.T) {
		grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{
			"1 == 1",
		}})
		require.NoError(t, err)

		results, err := grader.Grade(context.Background(), &Context{})
		require.NoError(t, err)

		// the duration is variable, so we'll test it here to make the assert
		// below a bit easier.
		require.Greater(t, results.DurationMs, int64(0))
		results.DurationMs = 0

		require.Equal(t, &models.GraderResults{
			Name:     "test",
			Type:     models.GraderKindInlineScript,
			Score:    1.0,
			Passed:   true,
			Feedback: "All assertions passed",
			Details: map[string]any{
				"total_assertions":  1,
				"passed_assertions": 1,
				"failures":          []string(nil),
			},
			DurationMs: 0,
		}, results)
	})

	t.Run("basic_failure", func(t *testing.T) {
		grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{
			"1 == 0",
		}})
		require.NoError(t, err)
		require.Equal(t, "test", grader.Name())
		require.Equal(t, models.GraderKindInlineScript, grader.Kind())

		results, err := grader.Grade(context.Background(), &Context{})
		require.NoError(t, err)

		// the duration is variable, so we'll test it here to make the assert
		// below a bit easier.
		require.Greater(t, results.DurationMs, int64(0))
		results.DurationMs = 0

		require.Equal(t, &models.GraderResults{
			Name:     "test",
			Type:     models.GraderKindInlineScript,
			Score:    0.0,
			Passed:   false,
			Feedback: "Failed: 1 == 0",
			Details: map[string]any{
				"total_assertions":  1,
				"passed_assertions": 0,
				"failures":          []string{"Failed: 1 == 0"},
			},
			DurationMs: 0,
		}, results)
	})

	t.Run("partial_pass_fail", func(t *testing.T) {
		grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{
			"1 == 1",
			"2 == 3",
			"3 == 3",
			"4 == 5",
		}})
		require.NoError(t, err)

		results, err := grader.Grade(context.Background(), &Context{})
		require.NoError(t, err)

		require.Greater(t, results.DurationMs, int64(0))
		results.DurationMs = 0

		require.Equal(t, &models.GraderResults{
			Name:     "test",
			Type:     models.GraderKindInlineScript,
			Score:    0.5, // 2 of 4 passed
			Passed:   false,
			Feedback: "Failed: 2 == 3; Failed: 4 == 5",
			Details: map[string]any{
				"total_assertions":  4,
				"passed_assertions": 2,
				"failures":          []string{"Failed: 2 == 3", "Failed: 4 == 5"},
			},
			DurationMs: 0,
		}, results)
	})

	t.Run("with_context_output", func(t *testing.T) {
		grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{
			`"hello" in output`,
			`len(output) > 0`,
		}})
		require.NoError(t, err)

		results, err := grader.Grade(context.Background(), &Context{
			Output: "hello world",
		})
		require.NoError(t, err)

		require.Greater(t, results.DurationMs, int64(0))
		results.DurationMs = 0

		require.Equal(t, &models.GraderResults{
			Name:     "test",
			Type:     models.GraderKindInlineScript,
			Score:    1.0,
			Passed:   true,
			Feedback: "All assertions passed",
			Details: map[string]any{
				"total_assertions":  2,
				"passed_assertions": 2,
				"failures":          []string(nil),
			},
			DurationMs: 0,
		}, results)
	})
}

func TestInlineScriptTempFileCleanup(t *testing.T) {
	for _, tc := range []struct {
		name      string
		language  models.Language
		assertion string
		passed    bool
	}{
		{name: "python passing", language: models.LanguagePython, assertion: "True", passed: true},
		{name: "python failing", language: models.LanguagePython, assertion: "False"},
		{name: "javascript passing", language: models.LanguageJavascript, assertion: "true", passed: true},
		{name: "javascript failing", language: models.LanguageJavascript, assertion: "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.language == models.LanguagePython {
				skipIfNoPython(t)
			} else {
				skipIfNoJavascript(t)
			}

			tempDir := t.TempDir()
			t.Setenv("TMPDIR", tempDir)
			t.Setenv("TMP", tempDir)
			t.Setenv("TEMP", tempDir)

			grader, err := NewInlineScriptGrader("cleanup", models.InlineScriptGraderParameters{
				Language: tc.language, Assertions: []string{tc.assertion},
			})
			require.NoError(t, err)
			result, err := grader.Grade(t.Context(), &Context{})
			require.NoError(t, err)
			require.Equal(t, tc.passed, result.Passed)

			matches, err := filepath.Glob(filepath.Join(tempDir, "waza-inline-script-*"))
			require.NoError(t, err)
			require.Empty(t, matches, "temporary inline script files remained: %v", matches)
		})
	}
}

func TestInlineScriptWriteFailureRemovesTempFile(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)
	t.Setenv("TMP", tempDir)
	t.Setenv("TEMP", tempDir)

	original := writeInlineScript
	t.Cleanup(func() { writeInlineScript = original })
	writeErr := errors.New("disk full")
	var attempted string
	writeInlineScript = func(f *os.File, data []byte) error {
		attempted = f.Name()
		// Leave partial content behind, as a real failed write can.
		_, err := f.Write(data[:1])
		require.NoError(t, err)
		return writeErr
	}

	grader, err := NewInlineScriptGrader("write-failure", models.InlineScriptGraderParameters{
		Language: models.LanguagePython, Assertions: []string{"True"},
	})
	require.NoError(t, err)
	_, err = grader.Grade(t.Context(), &Context{})
	require.ErrorIs(t, err, writeErr)
	require.NotEmpty(t, attempted)

	matches, err := filepath.Glob(filepath.Join(tempDir, "waza-inline-script-*"))
	require.NoError(t, err)
	require.Empty(t, matches, "temporary inline script files remained: %v", matches)
}

func TestEmptyAssertions(t *testing.T) {
	grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{}})
	require.NoError(t, err)

	results, err := grader.Grade(context.Background(), &Context{})
	require.NoError(t, err)

	require.GreaterOrEqual(t, results.DurationMs, int64(0))
	results.DurationMs = 0

	require.Equal(t, &models.GraderResults{
		Name:     "test",
		Type:     models.GraderKindInlineScript,
		Score:    1.0,
		Passed:   true,
		Feedback: "No assertions configured",
	}, results)
}

func TestInlineScriptEvaluationErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		language   models.Language
		assertions []string
		errors     bool
	}{
		{"python-false", models.LanguagePython, []string{"False"}, false},
		{"python-exception", models.LanguagePython, []string{"1 / 0"}, true},
		{"python-mixed", models.LanguagePython, []string{"True", "False", "missing_field"}, true},
		{"javascript-false", models.LanguageJavascript, []string{"false"}, false},
		{"javascript-exception", models.LanguageJavascript, []string{"missing_field"}, true},
		{"javascript-empty-exception", models.LanguageJavascript, []string{`(() => { throw ""; })()`}, true},
		{"javascript-fail-exception", models.LanguageJavascript, []string{`(() => { throw "fail"; })()`}, true},
		{"javascript-stateful-exception", models.LanguageJavascript, []string{
			`(() => { throw { count: 0, toString() { if (this.count++) throw "converted twice"; return "first"; } }; })()`,
		}, true},
		{"javascript-stateful-changing", models.LanguageJavascript, []string{
			`(() => { throw { count: 0, toString() { return this.count++ ? "second" : "first"; } }; })()`,
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.language == models.LanguagePython {
				skipIfNoPython(t)
			} else {
				skipIfNoJavascript(t)
			}
			g, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{
				Language: tc.language, Assertions: tc.assertions,
			})
			require.NoError(t, err)
			result, err := g.Grade(t.Context(), &Context{})
			require.NoError(t, err)
			require.False(t, result.Passed)
			_, hasErrors := result.Details["evaluation_errors"]
			require.Equal(t, tc.errors, hasErrors)
			if tc.errors {
				require.Len(t, result.Details["evaluation_errors"], 1)
			}
			if strings.HasPrefix(tc.name, "javascript-stateful-") {
				require.Equal(t, []string{"first"}, result.Details["evaluation_errors"])
				require.Equal(t, []string{"Failed: " + tc.assertions[0] + ": first"}, result.Details["failures"])
				require.Zero(t, result.Score)
			}
			require.Equal(t, len(tc.assertions), result.Details["total_assertions"])
		})
	}
}

func TestInlineScriptPythonExceptionStringifiesOnce(t *testing.T) {
	skipIfNoPython(t)
	for _, tc := range []struct {
		name, secondConversion string
	}{
		{"changing-message", `"second"`},
		{"throwing-conversion", "1 / 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Construct the exception using only the public assertion context.
			assertion := fmt.Sprintf(`(_ for _ in []).throw(int.__class__("StatefulError", (re.error,), {"__str__": lambda self: (self.__dict__.update(calls=self.__dict__.get("calls", 0) + 1), "first" if self.calls == 1 else %s)[1]})("unused"))`, tc.secondConversion)
			g, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{
				Language: models.LanguagePython, Assertions: []string{assertion, "True", "False"},
			})
			require.NoError(t, err)
			result, err := g.Grade(t.Context(), &Context{})
			require.NoError(t, err)
			require.False(t, result.Passed)
			require.Equal(t, float64(1)/3, result.Score)
			require.Equal(t, 3, result.Details["total_assertions"])
			require.Equal(t, 1, result.Details["passed_assertions"])
			require.Equal(t, []string{"first"}, result.Details["evaluation_errors"])
			failures := []string{"Failed: " + assertion + ": first", "Failed: False"}
			require.Equal(t, failures, result.Details["failures"])
			require.Equal(t, strings.Join(failures, "; "), result.Feedback)
		})
	}
}

func TestInlineScriptEvaluationErrorsInterpreterIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX PATH isolation uses executable symlinks; language subtests still run natively")
	}
	executable, err := os.Executable()
	require.NoError(t, err)
	for _, tc := range []struct {
		name, interpreter, passed, skipped string
	}{
		{"python-only", "python3", "python-exception", "javascript-exception"},
		{"node-only", "node", "javascript-exception", "python-exception"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, err := exec.LookPath(tc.interpreter)
			if err != nil {
				t.Skipf("%s unavailable: %v", tc.interpreter, err)
			}
			dir := t.TempDir()
			name := tc.interpreter
			if filepath.Ext(path) == ".exe" {
				name += ".exe"
			}
			if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestInlineScriptEvaluationErrors$", "-test.v")
			cmd.Env = append(os.Environ(), "PATH="+dir)
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
			require.Contains(t, string(output), "--- PASS: TestInlineScriptEvaluationErrors/"+tc.passed)
			require.Contains(t, string(output), "--- SKIP: TestInlineScriptEvaluationErrors/"+tc.skipped)
		})
	}
}

func TestWithRealContextPython(t *testing.T) {
	skipIfNoPython(t)

	sessionEvents := loadSampleEvents(t)
	transcript := convertToTranscriptEvents(sessionEvents)

	grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{
		fmt.Sprintf("len(transcript) == %d", len(sessionEvents)),
		"len(errors) == 0",
		"len(tool_calls) == 1",
		"outcome['hello'] == 'world'",
		"output == 'hello world'",
		"duration_ms < 102 and duration_ms > 100",
		"len(tool_calls[0]['result']['content']) > 0",
	}})
	require.NoError(t, err)

	results, err := grader.Grade(context.Background(), &Context{
		Outcome: map[string]any{
			"hello": "world",
		},
		Output:     "hello world",
		Transcript: transcript,
		DurationMS: 101,
	})
	require.NoError(t, err)
	require.Equal(t, allAssertionsPassedMsg, results.Feedback)
	require.True(t, results.Passed)
}

func TestWithRealContextJavascript(t *testing.T) {
	skipIfNoJavascript(t)

	sessionEvents := loadSampleEvents(t)
	transcript := convertToTranscriptEvents(sessionEvents)

	grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguageJavascript, Assertions: []string{
		fmt.Sprintf("transcript.length === %d", len(sessionEvents)),
		"errors.length === 0",
		"tool_calls.length === 1",
		"outcome['hello'] === 'world'",
		"output === 'hello world'",
		"duration_ms < 102 && duration_ms > 100",
		"tool_calls[0].result.content.length > 0",
	}})
	require.NoError(t, err)

	results, err := grader.Grade(context.Background(), &Context{
		Outcome: map[string]any{
			"hello": "world",
		},
		Output:     "hello world",
		Transcript: transcript,
		DurationMS: 101,
	})
	require.NoError(t, err)
	require.Equal(t, allAssertionsPassedMsg, results.Feedback)
	require.True(t, results.Passed)
}

// TestInlineScriptJavascriptPausedLargeStdin delivers a context larger than the
// pipe buffer and pauses before writing its end. On Linux and macOS, reading
// through process.stdin made the pipe non-blocking, so the wrapper failed with
// EAGAIN as soon as the pipe was momentarily empty. Windows pipes do not
// reproduce that failure; there this checks that the paused context is still
// read completely.
func TestInlineScriptJavascriptPausedLargeStdin(t *testing.T) {
	skipIfNoJavascript(t)

	const tailSize = 1024
	output := strings.Repeat("a", 256<<10)
	g, err := NewInlineScriptGrader("paused-stdin", models.InlineScriptGraderParameters{
		Language:   models.LanguageJavascript,
		Assertions: []string{fmt.Sprintf("output.length === %d", len(output)), "transcript.length === 0"},
	})
	require.NoError(t, err)
	stdinText, err := getStdinTextForScript(&Context{Output: output}, g.assertions)
	require.NoError(t, err)
	head, tail := stdinText[:len(stdinText)-tailSize], stdinText[len(stdinText)-tailSize:]
	require.Greater(t, len(head), 64<<10, "the first write must exceed the pipe buffer")

	script := filepath.Join(t.TempDir(), "eval_wrapper."+g.scriptExt)
	require.NoError(t, os.WriteFile(script, []byte(g.scriptContents), 0o600))
	stdinReader, stdinWriter, err := os.Pipe()
	require.NoError(t, err)
	defer stdinReader.Close() //nolint:errcheck // failure-path cleanup; the success path closes and checks it after cmd.Start, so this returns os.ErrClosed
	defer stdinWriter.Close() //nolint:errcheck // failure-path cleanup; the success path closes and checks it after writing the tail, so this returns os.ErrClosed

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, g.scriptBin, script)
	cmd.Stdin = stdinReader
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	require.NoError(t, stdinReader.Close())
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	// The write returns only after the wrapper has consumed part of the head,
	// so the pipe drains while the end of the context is withheld.
	if _, err := stdinWriter.Write(head); err != nil {
		waitErr := <-exited
		t.Fatalf("writing the context head failed (%v); wrapper exit: %v; stderr: %s", err, waitErr, stderr.String())
	}
	select {
	case err := <-exited:
		t.Fatalf("wrapper exited before the context was complete (%v); stderr: %s", err, stderr.String())
	case <-time.After(time.Second):
	}
	_, err = stdinWriter.Write(tail)
	require.NoError(t, err)
	require.NoError(t, stdinWriter.Close())
	err = <-exited
	require.NoError(t, err, "stderr: %s", stderr.String())

	var result struct {
		Results          []string          `json:"results"`
		EvaluationErrors map[string]string `json:"evaluation_errors"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result), "stdout: %s", stdout.String())
	require.Equal(t, []string{"", ""}, result.Results)
	require.Empty(t, result.EvaluationErrors)
}

func TestWithError(t *testing.T) {
	skipIfNoPython(t)

	collector := execution.NewSessionEventsCollector()

	collector.On(copilot.SessionEvent{
		Data: &copilot.AssistantMessageData{Content: "oh no there was a fake error"},
		ID:   "2450ebe2-8dea-4cf8-9c3b-191027e4002e",
	})

	transcript := convertToTranscriptEvents(collector.SessionEvents())

	grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{
		"len(transcript) == 1",
		"len(errors) == 1", // ie, we expect some errors.
		"len(tool_calls) == 0",
	}})
	require.NoError(t, err)

	results, err := grader.Grade(context.Background(), &Context{
		Transcript: transcript,
	})
	require.NoError(t, err)
	require.True(t, results.Passed)
}

func TestWithSyntaxError(t *testing.T) {
	t.Run("python", func(t *testing.T) {
		skipIfNoPython(t)

		grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguagePython, Assertions: []string{
			"what language is this, anyways?",
		}})
		require.NoError(t, err)

		results, err := grader.Grade(context.Background(), &Context{})
		require.NoError(t, err)
		require.Contains(t, results.Feedback, "invalid syntax")
		require.False(t, results.Passed)
	})

	t.Run("javascript", func(t *testing.T) {
		skipIfNoJavascript(t)

		grader, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.LanguageJavascript, Assertions: []string{
			"what language is this, anyways?",
		}})
		require.NoError(t, err)

		results, err := grader.Grade(context.Background(), &Context{})
		require.NoError(t, err)
		require.Contains(t, results.Feedback, "Unexpected identifier")
		require.False(t, results.Passed)
	})
}

func TestUnsupportedLanguage(t *testing.T) {
	_, err := NewInlineScriptGrader("test", models.InlineScriptGraderParameters{Language: models.Language("ruby"), Assertions: []string{"true"}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "language 'ruby' is not yet supported")
}

func TestInlineScriptGrader_ToolEvidenceUnavailableFailsEmptyToolAssertions(t *testing.T) {
	t.Run("python", func(t *testing.T) {
		skipIfNoPython(t)

		// Unavailable tool evidence: len(tool_calls) == 0 and len(tool_events) == 0 must NOT pass.
		toolGrader, err := NewInlineScriptGrader("tools", models.InlineScriptGraderParameters{
			Language:   models.LanguagePython,
			Assertions: []string{"len(tool_calls) == 0", "len(tool_events) == 0"},
		})
		require.NoError(t, err)
		res, err := toolGrader.Grade(context.Background(), &Context{Output: "done", ToolEvidenceUnavailable: true})
		require.NoError(t, err)
		require.False(t, res.Passed)
		require.Equal(t, 0.0, res.Score)

		// Output-only and explicit availability check still work.
		outGrader, err := NewInlineScriptGrader("output", models.InlineScriptGraderParameters{
			Language:   models.LanguagePython,
			Assertions: []string{"output == 'done'", "tool_evidence_unavailable == True", "tool_calls is None", "tool_events is None"},
		})
		require.NoError(t, err)
		outRes, err := outGrader.Grade(context.Background(), &Context{Output: "done", ToolEvidenceUnavailable: true})
		require.NoError(t, err)
		require.True(t, outRes.Passed, outRes.Feedback)

		// Observed empty trace still passes len(tool_calls) == 0.
		okRes, err := toolGrader.Grade(context.Background(), &Context{Output: "done", ToolEvidenceUnavailable: false})
		require.NoError(t, err)
		require.True(t, okRes.Passed, okRes.Feedback)
	})

	t.Run("javascript", func(t *testing.T) {
		skipIfNoJavascript(t)

		toolGrader, err := NewInlineScriptGrader("tools", models.InlineScriptGraderParameters{
			Language:   models.LanguageJavascript,
			Assertions: []string{"tool_calls.length === 0", "tool_events.length === 0"},
		})
		require.NoError(t, err)
		res, err := toolGrader.Grade(context.Background(), &Context{Output: "done", ToolEvidenceUnavailable: true})
		require.NoError(t, err)
		require.False(t, res.Passed)
		require.Equal(t, 0.0, res.Score)

		outGrader, err := NewInlineScriptGrader("output", models.InlineScriptGraderParameters{
			Language:   models.LanguageJavascript,
			Assertions: []string{"output === 'done'", "tool_evidence_unavailable === true", "tool_calls === null", "tool_events === null"},
		})
		require.NoError(t, err)
		outRes, err := outGrader.Grade(context.Background(), &Context{Output: "done", ToolEvidenceUnavailable: true})
		require.NoError(t, err)
		require.True(t, outRes.Passed, outRes.Feedback)

		okRes, err := toolGrader.Grade(context.Background(), &Context{Output: "done", ToolEvidenceUnavailable: false})
		require.NoError(t, err)
		require.True(t, okRes.Passed, okRes.Feedback)
	})
}

func loadSampleEvents(t *testing.T) []copilot.SessionEvent {
	reader, err := os.Open(filepath.Join("..", "testdata", "copilot_events_using_skill.json"))
	require.NoError(t, err)

	defer func() {
		if err := reader.Close(); err != nil {
			t.Errorf("closing sample events: %v", err)
		}
	}()

	decoder := json.NewDecoder(reader)

	sessionEventCollector := execution.NewSessionEventsCollector()

	i := -1
	for {
		i++
		var sessionEvent *copilot.SessionEvent
		err := decoder.Decode(&sessionEvent)

		if errors.Is(err, io.EOF) {
			break
		}

		require.NoErrorf(t, err, "error on iteration %d", i)
		sessionEventCollector.On(*sessionEvent)
	}

	return sessionEventCollector.SessionEvents()
}

func convertToTranscriptEvents(sessionEvents []copilot.SessionEvent) []models.TranscriptEvent {
	var transcript []models.TranscriptEvent

	for _, evt := range sessionEvents {
		transcript = append(transcript, models.TranscriptEvent{SessionEvent: evt})
	}

	return transcript
}

func TestInlineScriptNativeUserInputEvidence(t *testing.T) {
	for _, language := range []models.Language{models.LanguagePython, models.LanguageJavascript} {
		t.Run(string(language), func(t *testing.T) {
			if language == models.LanguagePython {
				skipIfNoPython(t)
			} else {
				skipIfNoJavascript(t)
			}
			answer := "staging"
			ctx := &Context{UserInputRequests: []models.UserInputRecord{{
				Sequence: 1, SessionID: "s-1", Question: "Deploy where?", Choices: []string{"staging", "prod"},
				Source: models.UserInputSourceScript, Answer: &answer, WasFreeform: new(false),
			}}}
			unavailable := []string{"user_input_requests is None"}
			empty := []string{"len(user_input_requests) == 0"}
			present := []string{
				"len(user_input_requests) == 1",
				"user_input_requests[0]['answer'] == 'staging'",
				"user_input_requests[0]['was_freeform'] == False",
				"user_input_requests[0]['choices'] == ['staging', 'prod']",
			}
			if language == models.LanguageJavascript {
				unavailable = []string{"user_input_requests === null"}
				empty = []string{"user_input_requests.length == 0"}
				present = []string{
					"user_input_requests.length == 1",
					"user_input_requests[0].answer == 'staging'",
					"user_input_requests[0].was_freeform === false",
					"user_input_requests[0].choices.join(',') == 'staging,prod'",
				}
			}
			// Without the flag the evidence is unavailable (null); with it and no
			// questions it is an empty list. Graders must be able to tell them apart.
			none := &Context{UserInputRequests: []models.UserInputRecord{}}
			for _, tc := range []struct {
				ctx        *Context
				assertions []string
				pass       bool
			}{
				{&Context{}, unavailable, true},
				{none, empty, true},
				{none, unavailable, false},
				{ctx, present, true},
				{none, present[:1], false},
			} {
				grader, err := Create("questions", models.InlineScriptGraderParameters{Language: language, Assertions: tc.assertions})
				require.NoError(t, err)
				result, err := grader.Grade(t.Context(), tc.ctx)
				require.NoError(t, err)
				require.Equal(t, tc.pass, result.Passed, "%+v", result)
			}
		})
	}
}

func TestInlineScriptRemovalFailureWarning(t *testing.T) {
	skipIfNoPython(t)

	tests := []struct {
		name     string
		injected error
		wantWarn bool
	}{
		{name: "removal failure is logged", injected: errors.New("injected removal failure"), wantWarn: true},
		{name: "not-exist removal is silent", injected: fmt.Errorf("already gone: %w", os.ErrNotExist), wantWarn: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var removedPath string
			prevRemove := removeInlineScript
			removeInlineScript = func(path string) error {
				removedPath = path
				if err := os.Remove(path); err != nil {
					return err
				}
				return tc.injected
			}
			t.Cleanup(func() { removeInlineScript = prevRemove })

			var logs bytes.Buffer
			prevLogger := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prevLogger) })

			grader, err := Create("remove", models.InlineScriptGraderParameters{
				Language:   models.LanguagePython,
				Assertions: []string{"1 == 1"},
			})
			require.NoError(t, err)

			result, err := grader.Grade(t.Context(), &Context{})
			require.NoError(t, err)
			require.True(t, result.Passed, "%+v", result)
			require.Contains(t, removedPath, "waza-inline-script-")
			require.NoFileExists(t, removedPath)

			out := logs.String()
			if !tc.wantWarn {
				require.NotContains(t, out, "failed to remove inline script temporary file")
				return
			}
			require.Contains(t, out, "failed to remove inline script temporary file")
			require.Contains(t, out, "waza-inline-script-")
			require.Contains(t, out, "injected removal failure")
		})
	}
}
