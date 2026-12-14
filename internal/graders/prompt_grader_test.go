package graders

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/embedded"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/utils"
	"github.com/stretchr/testify/require"
)

var _ Grader = (*promptGrader)(nil)
var enableCopilotTests = os.Getenv("ENABLE_COPILOT_TESTS") == "true"

const basicModel = "gpt-4o-mini"
const advancedModel = "claude-sonnet-4.5"

func skipIfCopilotNotEnabled(t *testing.T) {
	if !enableCopilotTests {
		t.Skip("Copilot tests can be enabled by setting ENABLE_COPILOT_TESTS=true")
	}
}

func newLivePromptGraderContext(t *testing.T) *Context {
	t.Helper()

	engine := execution.NewCopilotEngineBuilder("", nil).Build()
	require.NoError(t, engine.Initialize(context.Background()))
	t.Cleanup(func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	})

	return &Context{
		WorkspaceDir: "",
		Executor:     engine,
	}
}

func TestNewPromptGrader(t *testing.T) {
	_, err := NewPromptGrader("", models.PromptGraderParameters{
		Model: "a-model",
	})
	require.ErrorContains(t, err, "missing name")

	_, err = NewPromptGrader("name", models.PromptGraderParameters{
		Model: "",
	})
	require.ErrorContains(t, err, "required field 'prompt' is missing")
}

func TestPromptGraderNoContinueWithoutIDFails(t *testing.T) {
	promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
		Prompt:          "Prompt not used",
		ContinueSession: true,
	})
	require.NoError(t, err)

	results, err := promptGrader.Grade(context.Background(), &Context{
		SessionID: "",
	})
	require.ErrorContains(t, err, "no session id set, can't continue session in prompt grading")
	require.Empty(t, results)
}

func TestPromptGraderRequiresExecutor(t *testing.T) {
	promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
		Prompt: "grade this",
	})
	require.NoError(t, err)

	results, err := promptGrader.Grade(context.Background(), &Context{})
	require.ErrorContains(t, err, "prompt grader requires an execution engine")
	require.Nil(t, results)
}

func TestPromptGraderUsesExecutorTools(t *testing.T) {
	executor := &fakePromptExecutor{
		execute: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
			require.Equal(t, "judge-model", req.ModelID)
			require.Equal(t, "grade this", req.Message)
			require.Equal(t, execution.MessageModeEnqueue, req.MessageMode)
			require.True(t, req.Streaming)
			require.True(t, req.EphemeralSession)
			require.True(t, req.SkipWorkspaceCapture)
			require.True(t, req.NoSkills)
			require.Nil(t, req.AgentPaths)
			require.Len(t, req.Tools, 2)
			_, err := req.Tools[0].Handler(copilot.ToolInvocation{
				Arguments: map[string]any{"description": "criterion", "reason": "ok"},
			})
			require.NoError(t, err)
			return &execution.ExecutionResponse{FinalOutput: "judge response", Success: true}, nil
		},
	}

	promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
		Prompt: "grade this",
		Model:  "judge-model",
	})
	require.NoError(t, err)

	results, err := promptGrader.Grade(context.Background(), &Context{
		WorkspaceDir: "/tmp/workspace",
		Executor:     executor,
	})
	require.NoError(t, err)
	require.True(t, results.Passed)
	require.Equal(t, 1.0, results.Score)
	require.Equal(t, "judge response", results.Details["response"])
	require.Equal(t, 1, executor.calls)
}

func TestPromptGraderKeepsGradesWhenExecutorReportsPostGradeError(t *testing.T) {
	executor := &fakePromptExecutor{
		execute: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
			_, err := req.Tools[0].Handler(copilot.ToolInvocation{
				Arguments: map[string]any{"description": "criterion", "reason": "ok"},
			})
			require.NoError(t, err)
			return &execution.ExecutionResponse{Success: false, ErrorMsg: "follow-up failed"}, nil
		},
	}

	promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
		Prompt: "grade this",
	})
	require.NoError(t, err)

	results, err := promptGrader.Grade(context.Background(), &Context{Executor: executor})
	require.NoError(t, err)
	require.True(t, results.Passed)
	require.Equal(t, 1.0, results.Score)
}

func TestPromptGraderContinueSessionPassesSessionID(t *testing.T) {
	executor := &fakePromptExecutor{
		execute: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
			require.Equal(t, "session-123", req.SessionID)
			require.NotNil(t, req.AgentPaths)
			require.Empty(t, req.AgentPaths)
			require.Equal(t, "high", req.ReasoningEffort)
			_, err := req.Tools[0].Handler(copilot.ToolInvocation{
				Arguments: map[string]any{"description": "criterion", "reason": "ok"},
			})
			require.NoError(t, err)
			return &execution.ExecutionResponse{Success: true}, nil
		},
	}

	promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
		Prompt:          "grade this",
		ContinueSession: true,
		ReasoningEffort: "high",
	})
	require.NoError(t, err)

	_, err = promptGrader.Grade(context.Background(), &Context{
		SessionID: "session-123",
		Executor:  executor,
	})
	require.NoError(t, err)
}

func TestPromptGraderLive(t *testing.T) {
	skipIfCopilotNotEnabled(t)

	logLevel := &slog.LevelVar{}
	logLevel.Set(slog.LevelInfo)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)
	logLevel.Set(slog.LevelDebug)

	t.Run("passing_prompt", func(t *testing.T) {
		promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
			Prompt: "This test is whether math still works, or not. Check that 4+4 is 8. If it is call set_waza_grade_pass. If it's not, then call set_waza_grade_fail, with the reason that the world is no longer real.",
		})
		require.NoError(t, err)

		results, err := promptGrader.Grade(context.Background(), newLivePromptGraderContext(t))
		require.NoError(t, err)

		require.Equal(t, AllPromptsPassed, results.Feedback)
		require.True(t, results.Passed)
		require.Equal(t, 1.0, results.Score)
	})

	t.Run("failing_prompt", func(t *testing.T) {
		promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
			Prompt: "This test is whether math still works, or not. Check that 4+4 is 9. If it is call set_waza_grade_pass. If it's not, then call set_waza_grade_fail, with the reason that the world is no longer real.",
		})
		require.NoError(t, err)

		results, err := promptGrader.Grade(context.Background(), newLivePromptGraderContext(t))
		require.NoError(t, err)

		require.NotEmpty(t, results.Feedback)
		require.Contains(t, strings.ToLower(results.Feedback), "the world")
		require.False(t, results.Passed)
		require.Equal(t, 0.0, results.Score)
	})

	t.Run("pass_fail_prompt", func(t *testing.T) {
		promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
			Prompt: "This test is whether math still works, or not. Check that 4+4 is 9. If it is call set_waza_grade_pass. If it's not, then call set_waza_grade_fail, with the reason that the world is no longer real. Then, for no reason that I can think of, call set_waza_grade_pass, with a description of whimsy",
		})
		require.NoError(t, err)

		results, err := promptGrader.Grade(context.Background(), newLivePromptGraderContext(t))
		require.NoError(t, err)

		require.NotEmpty(t, results.Feedback)
		require.False(t, results.Passed)
		require.Equal(t, 0.5, results.Score)
	})
}

func TestPromptUsingTools(t *testing.T) {
	skipIfCopilotNotEnabled(t)

	t.Run("check_fours_pass", func(t *testing.T) {
		promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
			Model: advancedModel,
			Prompt: "Test if we have any 4s listed in our conversation:\n" +
				"If there are, call set_waza_grade_pass.\n" +
				"If there aren't, then call set_waza_grade_fail, with the reason",
		})
		require.NoError(t, err)

		results, err := promptGrader.Grade(context.Background(), newLivePromptGraderContext(t))
		require.NoError(t, err)

		require.Equal(t, AllPromptsPassed, results.Feedback)
		require.True(t, results.Passed)
		require.Equal(t, 1.0, results.Score)
	})

	t.Run("check_fours_fail", func(t *testing.T) {
		promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
			Model: advancedModel,
			// we purposefully flip this so we "fail" if there are any 4s.
			Prompt: "Test if we have any 4s listed in our conversation:\n" +
				"- If there are, then call set_waza_grade_fail, with your reasoning\n" +
				"- If there aren't, call set_waza_grade_pass, with your reasoning\n",
		})
		require.NoError(t, err)

		results, err := promptGrader.Grade(context.Background(), newLivePromptGraderContext(t))
		require.NoError(t, err)

		require.NotEqual(t, AllPromptsPassed, results.Feedback)
		require.False(t, results.Passed)
		require.Equal(t, 0.0, results.Score)
	})
}

// liveSpawnedRuntime mirrors production client selection: SDK v2 otherwise
// defaults to in-process hosting, which copilot_no_inprocess builds reject.
func liveSpawnedRuntime(t *testing.T) copilot.SpawnedStdioConnection {
	t.Helper()
	path := os.Getenv("COPILOT_CLI_PATH")
	if path == "" {
		var err error
		path, err = embedded.Path()
		require.NoError(t, err)
	}
	return copilot.SpawnedStdioConnection{Path: path}
}

func TestUsingPreviousSessionID(t *testing.T) {
	skipIfCopilotNotEnabled(t)

	var sessionID string
	var randomString string
	{
		// we're going to create a session and "store" a number in it, and then see if we can recall it in our
		// prompt evaluation below.
		client := copilot.NewClient(&copilot.ClientOptions{
			Mode:    copilot.ModeCodingAgent,
			Runtime: liveSpawnedRuntime(t),
			GitHub:  copilot.ClientGitHubOptions{UseLoggedInUser: utils.Ptr(true)},
		})

		session, err := client.CreateSession(context.Background(), &copilot.CreateSessionOptions{
			Model:       basicModel,
			Permissions: copilot.SessionPermissionOptions{OnRequest: copilot.PermissionHandler.ApproveAll},
		})
		require.NoError(t, err)

		sessionID = session.SessionID

		numBytes := [8]byte{}
		n, err := rand.Read(numBytes[:])
		require.NoError(t, err)
		require.Equal(t, 8, n)

		randomString = hex.EncodeToString(numBytes[:])

		resp, err := session.SendAndWait(context.Background(), copilot.MessageOptions{
			Prompt: "Remember this random string: " + randomString,
		})
		require.NoError(t, err)

		if content, ok := copilotevents.Content(*resp); ok {
			t.Logf("Content: %s", content)
		}

		resp, err = session.SendAndWait(context.Background(), copilot.MessageOptions{
			Prompt: "what was the random string?",
		})
		require.NoError(t, err)

		if content, ok := copilotevents.Content(*resp); ok {
			t.Logf("Content: %s", content)
		}

		err = client.Stop()
		require.NoError(t, err)
	}

	promptGrader, err := NewPromptGrader("my-prompt-grader", models.PromptGraderParameters{
		ContinueSession: true,
		Model:           advancedModel,
		Prompt: "This is a test to see if there have been any random strings mentioned in our conversation, and if there are, what the value is.\n" +
			"- If you find it, then call set_waza_grade_pass, with the random string\n" +
			"- If you don't, call set_waza_grade_fail, with a reason you can't remember it\n",
	})
	require.NoError(t, err)

	gradingContext := newLivePromptGraderContext(t)
	gradingContext.SessionID = sessionID
	results, err := promptGrader.Grade(context.Background(), gradingContext)
	require.NoError(t, err)

	t.Logf("%#v", results)

	require.Equal(t, AllPromptsPassed, results.Feedback)
	require.True(t, results.Passed)
	require.Equal(t, 1.0, results.Score)

	// check that our random string was actually found by the chat session!
	require.Contains(t, results.Details["passes"], randomString)
}

func TestLoadPromptGrader(t *testing.T) {
	spec, err := models.LoadEvalSpec("testdata/eval-grader-prompt.yaml")
	require.NoError(t, err)

	grader, err := Create(spec.Graders[0].Identifier, spec.Graders[0].Parameters)
	require.NoError(t, err)
	require.Equal(t, &promptGrader{
		args: models.PromptGraderParameters{
			Prompt: fmt.Sprintf("Check if the responses include proper explanations for our skill.\n"+
				"If it does, call %s.\n"+
				"If it does not, then call %s, with your reasoning.", wazaPassToolName, wazaFailToolName),
			Model:           "gpt-4o-mini",
			ContinueSession: true,
		},
		name: "with-continue-session",
	}, grader)

	grader, err = Create(spec.Graders[1].Identifier, spec.Graders[1].Parameters)
	require.NoError(t, err)

	require.Equal(t, &promptGrader{
		args: models.PromptGraderParameters{
			Prompt: fmt.Sprintf("Check to see that the files on disk are properly updated, by some criteria. "+
				"If they are correct, call %s. "+
				"If it's not, then call %s, with your reasoning.", wazaPassToolName, wazaFailToolName),
			Model:           "claude-sonnet-4.5",
			ContinueSession: false,
		},
		name: "without-continue-session",
	}, grader)
}

func TestPairwiseMode_Validation(t *testing.T) {
	// Pairwise mode requires a prompt
	_, err := NewPromptGrader("pairwise-grader", models.PromptGraderParameters{
		Model: "gpt-4o",
		Mode:  "pairwise",
	})
	require.ErrorContains(t, err, "required field 'prompt' is missing")
}

func TestPairwiseMode_RequiresBaselineObservation(t *testing.T) {
	executor := &fakePromptExecutor{execute: func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		t.Fatal("pairwise grader must not call the judge without a baseline observation")
		return nil, nil
	}}
	grader, err := NewPromptGrader("pairwise-grader", models.PromptGraderParameters{
		Prompt: "Compare the outputs.",
		Mode:   "pairwise",
	})
	require.NoError(t, err)

	_, err = grader.Grade(context.Background(), &Context{
		Output:        "candidate",
		OutputPresent: true,
		Executor:      executor,
	})
	require.ErrorContains(t, err, "observed baseline output")
	require.Zero(t, executor.calls)
}

func TestPairwiseMode_ObservedEmptyBaselineIsCompared(t *testing.T) {
	var prompts []string
	var executor *fakePromptExecutor
	executor = &fakePromptExecutor{execute: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		prompts = append(prompts, req.Message)
		winner := "B"
		if executor.calls%2 == 0 {
			winner = "A"
		}
		for _, tool := range req.Tools {
			if tool.Name == "set_pairwise_winner" {
				_, err := tool.Handler(copilot.ToolInvocation{Arguments: map[string]any{
					"winner": winner, "magnitude": "much-better", "reasoning": "selected candidate",
				}})
				require.NoError(t, err)
			}
		}
		return &execution.ExecutionResponse{Success: true, SessionID: "judge"}, nil
	}}
	grader, err := NewPromptGrader("pairwise-grader", models.PromptGraderParameters{
		Prompt: "Compare the outputs.",
		Mode:   models.PromptGraderModePairwise,
	})
	require.NoError(t, err)

	result, err := grader.Grade(context.Background(), &Context{
		Output:                "candidate",
		OutputPresent:         true,
		BaselineOutput:        "",
		BaselineOutputPresent: true,
		Executor:              executor,
	})
	require.NoError(t, err)
	require.True(t, result.Passed)
	require.Equal(t, 2, executor.calls)
	require.Len(t, prompts, 2)
	require.Contains(t, prompts[0], "Output B\n```\ncandidate")
	require.Contains(t, prompts[1], "Output A\n```\ncandidate")
}

func TestPairwiseMode_RequiresCandidateObservation(t *testing.T) {
	executor := &fakePromptExecutor{execute: func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		t.Fatal("pairwise grader must not call the judge without a candidate observation")
		return nil, nil
	}}
	grader, err := NewPromptGrader("pairwise-grader", models.PromptGraderParameters{
		Prompt: "Compare the outputs.",
		Mode:   models.PromptGraderModePairwise,
	})
	require.NoError(t, err)

	_, err = grader.Grade(context.Background(), &Context{
		Output:                "",
		OutputPresent:         false,
		BaselineOutput:        "baseline",
		BaselineOutputPresent: true,
		Executor:              executor,
	})
	require.ErrorContains(t, err, "observed candidate output")
	require.Zero(t, executor.calls)
}

func TestPairwiseBuildPrompt(t *testing.T) {
	prompt := buildPairwisePrompt("Is the code correct?", "output A content", "output B content", "A", "B")
	require.Contains(t, prompt, "Output A")
	require.Contains(t, prompt, "Output B")
	require.Contains(t, prompt, "output A content")
	require.Contains(t, prompt, "output B content")
	require.Contains(t, prompt, "Is the code correct?")
	require.Contains(t, prompt, "set_pairwise_winner")
}

func TestPairwiseMode_UsesExecutorTool(t *testing.T) {
	executor := &fakePromptExecutor{}
	executor.execute = func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		winner := "B"
		if executor.calls == 2 {
			winner = "A"
		}
		require.Equal(t, execution.MessageModeEnqueue, req.MessageMode)
		require.Equal(t, "high", req.ReasoningEffort)
		require.True(t, req.Streaming)
		require.True(t, req.EphemeralSession)
		require.Len(t, req.Tools, 1)
		_, err := req.Tools[0].Handler(copilot.ToolInvocation{
			Arguments: map[string]any{
				"winner":    winner,
				"magnitude": "much-better",
				"reasoning": "more complete",
			},
		})
		require.NoError(t, err)
		return &execution.ExecutionResponse{Success: true}, nil
	}

	grader, err := NewPromptGrader("pairwise-grader", models.PromptGraderParameters{
		Prompt:          "pick the better output",
		Mode:            models.PromptGraderModePairwise,
		ReasoningEffort: "high",
	})
	require.NoError(t, err)

	results, err := grader.Grade(context.Background(), &Context{
		Output:                "better output",
		OutputPresent:         true,
		BaselineOutput:        "worse output",
		BaselineOutputPresent: true,
		Executor:              executor,
	})
	require.NoError(t, err)
	require.True(t, results.Passed)
	require.Equal(t, 1.0, results.Score)
	pairwise, ok := results.Details["pairwise"].(*models.PairwiseResult)
	require.True(t, ok)
	require.Equal(t, "skill", pairwise.Winner)
}

func TestPairwiseMode_RequiresValidVerdictOnEachPass(t *testing.T) {
	for _, tt := range []struct {
		name        string
		missingPass int
		invalidPass int
		wantError   string
	}{
		{name: "missing first pass", missingPass: 1, wantError: "judge session completed without calling"},
		{name: "missing second pass", missingPass: 2, wantError: "judge session completed without calling"},
		{name: "invalid winner", invalidPass: 1, wantError: "invalid pairwise winner"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			executor := &fakePromptExecutor{}
			executor.execute = func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
				pass := executor.calls
				if pass == tt.missingPass {
					return &execution.ExecutionResponse{Success: true}, nil
				}
				winner := "B"
				switch pass {
				case tt.missingPass:
					return &execution.ExecutionResponse{Success: true}, nil
				case tt.invalidPass:
					winner = "C"
				case 2:
					winner = "A"
				}
				_, err := req.Tools[0].Handler(copilot.ToolInvocation{Arguments: map[string]any{
					"winner": winner, "magnitude": "much-better", "reasoning": "selected candidate",
				}})
				if err != nil {
					return nil, err
				}
				return &execution.ExecutionResponse{Success: true}, nil
			}
			grader, err := NewPromptGrader("pairwise-grader", models.PromptGraderParameters{
				Prompt: "Compare the outputs.",
				Mode:   models.PromptGraderModePairwise,
			})
			require.NoError(t, err)

			_, err = grader.Grade(context.Background(), &Context{
				Output:                "candidate",
				OutputPresent:         true,
				BaselineOutput:        "baseline",
				BaselineOutputPresent: true,
				Executor:              executor,
			})
			require.ErrorContains(t, err, tt.wantError)
		})
	}
}

func TestPairwiseMode_PositionInconsistencyIsNotTie(t *testing.T) {
	executor := &fakePromptExecutor{execute: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		_, err := req.Tools[0].Handler(copilot.ToolInvocation{Arguments: map[string]any{
			"winner": "A", "magnitude": "much-better", "reasoning": "selected position A",
		}})
		require.NoError(t, err)
		return &execution.ExecutionResponse{Success: true}, nil
	}}
	grader, err := NewPromptGrader("pairwise-grader", models.PromptGraderParameters{
		Prompt: "Compare the outputs.",
		Mode:   models.PromptGraderModePairwise,
	})
	require.NoError(t, err)

	result, err := grader.Grade(context.Background(), &Context{
		Output:                "candidate",
		OutputPresent:         true,
		BaselineOutput:        "baseline",
		BaselineOutputPresent: true,
		Executor:              executor,
	})
	require.NoError(t, err)
	require.False(t, result.Passed)
	require.Zero(t, result.Score)
	pairwise, ok := result.Details["pairwise"].(*models.PairwiseResult)
	require.True(t, ok)
	require.Equal(t, "inconsistent", pairwise.Winner)
	require.False(t, pairwise.PositionConsistent)
}

func TestNormalizePairwiseWinner(t *testing.T) {
	tests := []struct {
		winner   string
		expected string
	}{
		{"A", "baseline"},
		{"B", "skill"},
		{"tie", "tie"},
		{"unknown", "invalid"},
	}

	for _, tt := range tests {
		got := normalizePairwiseWinner(tt.winner, "A", "B", "baseline", "skill")
		require.Equal(t, tt.expected, got, "winner=%s", tt.winner)
	}
}

func TestPairwiseWinnerToScore(t *testing.T) {
	require.Equal(t, 1.0, pairwiseWinnerToScore("skill"))
	require.Equal(t, 0.5, pairwiseWinnerToScore("tie"))
	require.Equal(t, 0.0, pairwiseWinnerToScore("baseline"))
}

func TestPairwiseMode_Live(t *testing.T) {
	skipIfCopilotNotEnabled(t)

	grader, err := NewPromptGrader("pairwise-quality", models.PromptGraderParameters{
		Prompt: "Which output better explains what a goroutine is? Pick the one that is more accurate and complete.",
		Model:  basicModel,
		Mode:   "pairwise",
	})
	require.NoError(t, err)

	results, err := grader.Grade(context.Background(), &Context{
		Output:                "A goroutine is a lightweight thread of execution managed by the Go runtime. They are multiplexed onto OS threads and are very cheap to create (a few KB of stack).",
		OutputPresent:         true,
		BaselineOutput:        "goroutine is a thing in Go",
		BaselineOutputPresent: true,
		Executor:              newLivePromptGraderContext(t).Executor,
	})
	require.NoError(t, err)
	require.NotNil(t, results)
	require.Equal(t, "pairwise", results.Details["mode"])

	pairwise, ok := results.Details["pairwise"].(*models.PairwiseResult)
	require.True(t, ok, "pairwise detail should be *models.PairwiseResult")
	require.Contains(t, []string{"skill", "baseline", "tie"}, pairwise.Winner)
}

type fakePromptExecutor struct {
	calls   int
	execute func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error)
}

func (f *fakePromptExecutor) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	f.calls++
	return f.execute(req)
}

func TestResolvePromptGraderTimeout(t *testing.T) {
	// Invalid / zero / negative inputs intentionally trigger slog.Warn inside
	// resolvePromptGraderTimeout. Route slog to io.Discard for the duration of
	// the test so the suite stays quiet while still exercising the warn paths.
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	cases := []struct {
		name     string
		env      string
		unsetEnv bool
		want     time.Duration
	}{
		{name: "unset uses default", unsetEnv: true, want: defaultPromptGraderTimeout},
		{name: "empty uses default", env: "", want: defaultPromptGraderTimeout},
		{name: "go duration minutes", env: "5m", want: 5 * time.Minute},
		{name: "go duration seconds", env: "300s", want: 300 * time.Second},
		{name: "bare integer seconds", env: "300", want: 300 * time.Second},
		{name: "whitespace is trimmed", env: "  90s  ", want: 90 * time.Second},
		{name: "invalid falls back to default", env: "not-a-duration", want: defaultPromptGraderTimeout},
		{name: "zero falls back to default", env: "0", want: defaultPromptGraderTimeout},
		{name: "negative falls back to default", env: "-30s", want: defaultPromptGraderTimeout},
		{name: "negative bare integer falls back to default", env: "-30", want: defaultPromptGraderTimeout},
		{name: "overflowing bare integer falls back to default", env: "10000000000", want: defaultPromptGraderTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unsetEnv {
				// t.Setenv only sets values; force a truly-unset state and let
				// the framework restore it after the test.
				t.Setenv(promptGraderTimeoutEnv, "")
				require.NoError(t, os.Unsetenv(promptGraderTimeoutEnv))
			} else {
				t.Setenv(promptGraderTimeoutEnv, tc.env)
			}
			require.Equal(t, tc.want, resolvePromptGraderTimeout())
		})
	}
}
