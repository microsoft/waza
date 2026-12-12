package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/microsoft/waza/internal/validation"
	"github.com/stretchr/testify/require"
)

func precheckCLIGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %v: %s", args, output)
	return strings.TrimSpace(string(output))
}

func resizePrecheckCLIFile(t *testing.T, path string, size int64) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	require.NoError(t, file.Truncate(size))
	require.NoError(t, file.Close())
}

type precheckProcessClient struct {
	*copilotfake.Client
	marker string
}

func (c *precheckProcessClient) CreateSession(context.Context, *copilot.CreateSessionOptions) (execution.CopilotSession, error) {
	if err := os.WriteFile(c.marker, nil, 0o600); err != nil {
		return nil, fmt.Errorf("recording unexpected actor session: %w", err)
	}
	return nil, errors.New("unexpected actor session")
}

func TestRunWorkspaceCapturePrecheckSavedResultAndExit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	repo := t.TempDir()
	precheckCLIGit(t, repo, "init", "--initial-branch=main")
	precheckCLIGit(t, repo, "config", "core.longpaths", "true")
	precheckCLIGit(t, repo, "config", "user.email", "waza-test@example.com")
	precheckCLIGit(t, repo, "config", "user.name", "Waza Test")
	largePath := filepath.Join(repo, "large.bin")
	resizePrecheckCLIFile(t, largePath, 1)
	precheckCLIGit(t, repo, "add", "large.bin")
	precheckCLIGit(t, repo, "commit", "-m", "small fixture")
	smallRevision := precheckCLIGit(t, repo, "rev-parse", "HEAD")
	resizePrecheckCLIFile(t, largePath, 16*1024*1024+1)
	precheckCLIGit(t, repo, "add", "large.bin")
	precheckCLIGit(t, repo, "commit", "-m", "large fixture")
	largeRevision := precheckCLIGit(t, repo, "rev-parse", "HEAD")
	resizePrecheckCLIFile(t, largePath, 1)

	for _, tc := range []struct {
		name, revision, actor string
		precheck, keep, fail  bool
	}{
		{"precheck rejects staged revision", largeRevision, "", true, false, true},
		{"precheck keeps workspace parent", largeRevision, "", true, true, true},
		{"default actor removes initially oversized file", largeRevision, "remove", false, false, false},
		{"actor enlarges file after precheck", smallRevision, "grow", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetRunGlobals()
			previous := newRunEngine
			t.Cleanup(func() { newRunEngine = previous; resetRunGlobals() })
			client := &copilotfake.Client{Send: func(cfg *copilot.CreateSessionOptions, _ copilot.MessageOptions) ([]copilot.SessionEvent, error) {
				path := filepath.Join(cfg.WorkingDirectory, "large.bin")
				var err error
				switch tc.actor {
				case "remove":
					err = os.Remove(path)
				case "grow":
					err = os.Truncate(path, 16*1024*1024+1)
				default:
					return nil, fmt.Errorf("actor must not be invoked for this fixture")
				}
				return []copilot.SessionEvent{{Data: &copilot.AssistantMessageData{Content: "done"}}}, err
			}}
			newRunEngine = func(models.Config) (execution.AgentEngine, error) { return client.Engine(), nil }
			dir := t.TempDir()
			eval := fmt.Sprintf(`schemaVersion: "1.4"
name: capture-precheck
skill: example
config:
  executor: copilot-sdk
  model: actor-model
  trials_per_task: 1
  timeout_seconds: 30
  disabled_skills: ["*"]
  workspace_capture_precheck: %t
metrics: [{name: capture, weight: 1, threshold: 1}]
tasks: [task.yaml]
`, tc.precheck)
			task := fmt.Sprintf(`id: repo
name: staged repository
inputs:
  prompt: inspect
  workdir: checkout
  repos:
    - type: worktree
      source: %q
      commit: %q
      dest: checkout
`, repo, tc.revision)
			require.Empty(t, validation.ValidateEvalBytes([]byte(eval)))
			require.Empty(t, validation.ValidateTaskBytes([]byte(task)))
			evalPath, resultPath := filepath.Join(dir, "eval.yaml"), filepath.Join(dir, "result.json")
			require.NoError(t, os.WriteFile(evalPath, []byte(eval), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o600))
			t.Chdir(dir)
			cmd := newRunCommand()
			args := []string{evalPath, "--output", resultPath}
			if tc.keep {
				args = append(args, "--keep-workspace")
			}
			cmd.SetArgs(args)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			err := cmd.Execute()
			var diagnostics bytes.Buffer
			if tc.fail {
				var benchmarkErr *BenchmarkError
				require.ErrorAs(t, err, &benchmarkErr)
				require.Equal(t, ExitError, reportExit(&diagnostics, err))
			} else {
				require.NoError(t, err)
				require.Equal(t, ExitSuccess, reportExit(&diagnostics, err))
			}
			outcome, err := models.LoadEvaluationOutcome(resultPath)
			require.NoError(t, err)
			require.Len(t, outcome.TestOutcomes, 1)
			require.Len(t, outcome.TestOutcomes[0].Runs, 1)
			run := outcome.TestOutcomes[0].Runs[0]
			if tc.fail {
				require.Equal(t, models.StatusError, run.Status)
				require.Contains(t, run.ErrorMsg, `"checkout/large.bin"`)
				require.NotNil(t, run.InfrastructureDiagnostic)
				require.Equal(t, models.CaptureFileBytes, run.InfrastructureDiagnostic.Code)
				require.EqualValues(t, 16*1024*1024, run.InfrastructureDiagnostic.Limit)
				require.False(t, run.InfrastructureDiagnostic.AdditionalFailure)
				require.Empty(t, run.Validations)
			} else {
				require.Equal(t, models.StatusPassed, run.Status)
			}
			if tc.actor == "" {
				require.Zero(t, client.Creates.Load(), "precheck must precede CreateSession")
				require.Empty(t, run.SessionDigest.SessionID)
				require.Nil(t, run.Usage)
				require.NotNil(t, outcome.EvaluationUsage)
				require.Empty(t, outcome.EvaluationUsage.Sessions)
			} else {
				require.EqualValues(t, 1, client.Creates.Load())
			}
			if tc.keep {
				require.DirExists(t, run.WorkspaceDir)
				t.Cleanup(func() { require.NoError(t, os.RemoveAll(run.WorkspaceDir)) })
			} else {
				require.NoDirExists(t, run.WorkspaceDir)
			}
			require.NotContains(t, precheckCLIGit(t, repo, "worktree", "list", "--porcelain"), run.WorkspaceDir)
			info, err := os.Stat(largePath)
			require.NoError(t, err)
			require.EqualValues(t, 1, info.Size(), "the dirty source repository must remain unchanged")
			if tc.fail && tc.actor == "" && !tc.keep {
				assertPrecheckCLIProcessExit(t, dir, evalPath, repo)
			}
		})
	}
}

func assertPrecheckCLIProcessExit(t *testing.T, dir, evalPath, repo string) {
	t.Helper()
	resultPath := filepath.Join(dir, "process-result.json")
	marker := filepath.Join(dir, "actor-created")
	probe := &precheckProcessClient{Client: &copilotfake.Client{}, marker: marker}
	_, err := probe.CreateSession(t.Context(), &copilot.CreateSessionOptions{})
	require.ErrorContains(t, err, "unexpected actor session")
	require.FileExists(t, marker)
	require.NoError(t, os.Remove(marker))

	executable, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestRunWorkspaceCapturePrecheckProcessHelper$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"WAZA_TEST_PRECHECK_EVAL="+evalPath,
		"WAZA_TEST_PRECHECK_RESULT="+resultPath,
		"WAZA_TEST_PRECHECK_ACTOR_MARKER="+marker,
		"WAZA_NO_UPDATE_CHECK=1",
		"HOME="+dir, "XDG_CACHE_HOME="+dir, "LocalAppData="+dir,
	)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, string(output))
	require.Equal(t, 2, exit.ExitCode(), string(output))
	require.NoFileExists(t, marker, "precheck must prevent CreateSession")

	outcome, err := models.LoadEvaluationOutcome(resultPath)
	require.NoError(t, err)
	require.Len(t, outcome.TestOutcomes, 1)
	require.Len(t, outcome.TestOutcomes[0].Runs, 1)
	run := outcome.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusError, run.Status)
	require.Contains(t, run.ErrorMsg, `"checkout/large.bin"`)
	require.NotNil(t, run.InfrastructureDiagnostic)
	require.Equal(t, models.CaptureFileBytes, run.InfrastructureDiagnostic.Code)
	require.EqualValues(t, 16*1024*1024, run.InfrastructureDiagnostic.Limit)
	require.Empty(t, run.SessionDigest.SessionID)
	require.Nil(t, run.Usage)
	require.NotEmpty(t, run.WorkspaceDir)
	require.NoDirExists(t, run.WorkspaceDir)
	require.NotContains(t, precheckCLIGit(t, repo, "worktree", "list", "--porcelain"), run.WorkspaceDir)
}

func TestRunWorkspaceCapturePrecheckProcessHelper(t *testing.T) {
	evalPath := os.Getenv("WAZA_TEST_PRECHECK_EVAL")
	if evalPath == "" {
		return
	}
	resultPath := os.Getenv("WAZA_TEST_PRECHECK_RESULT")
	marker := os.Getenv("WAZA_TEST_PRECHECK_ACTOR_MARKER")
	require.NotEmpty(t, resultPath)
	require.NotEmpty(t, marker)
	client := &precheckProcessClient{Client: &copilotfake.Client{}, marker: marker}
	newRunEngine = func(models.Config) (execution.AgentEngine, error) {
		return execution.NewCopilotEngineBuilder("actor-model", &execution.CopilotEngineBuilderOptions{
			NewCopilotClient: func(*copilot.ClientOptions) execution.CopilotClient { return client },
		}).Build(), nil
	}
	os.Args = []string{"waza", "--no-telemetry", "--no-update-check", "run", evalPath, "--output", resultPath}
	main()
}
