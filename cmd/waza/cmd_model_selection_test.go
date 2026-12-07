package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

type modelSelectionClient struct {
	copilotfake.Client
	createErr    error
	models       []string
	catalogCalls int
	metrics      *rpc.UsageGetMetricsResult
}

func (c *modelSelectionClient) CreateSession(ctx context.Context, cfg *copilot.CreateSessionOptions) (execution.CopilotSession, error) {
	c.models = append(c.models, cfg.Model)
	if c.createErr != nil {
		return nil, c.createErr
	}
	session, err := c.Client.CreateSession(ctx, cfg)
	if err != nil || c.metrics == nil {
		return session, err
	}
	return &modelSelectionSession{CopilotSession: session, metrics: c.metrics}, nil
}

func (c *modelSelectionClient) ListModels(context.Context) ([]copilot.Model, error) {
	c.catalogCalls++
	return nil, nil
}

type modelSelectionSession struct {
	execution.CopilotSession
	metrics *rpc.UsageGetMetricsResult
}

func (s *modelSelectionSession) UsageMetrics(context.Context) (*rpc.UsageGetMetricsResult, error) {
	return s.metrics, nil
}

type runModelSelectionRecoveryCase struct {
	name        string
	project     bool
	projectLine string
	modelField  string
	custom      bool
	override    string
	reasoning   bool
	failure     error
	createFail  bool
	verbose     bool
	graderFail  bool
	wantModel   string
	wantError   string
	wantHint    bool
	wantSession bool
}

func TestRunCommandModelSelectionAndRecovery(t *testing.T) {
	unavailable := &copilot.RPCError{Code: -32603, Message: `Execution failed: Model "unavailable-model" is not available.`}
	for _, tt := range []runModelSelectionRecoveryCase{
		{name: "fresh default", wantModel: "auto", wantSession: true},
		{name: "project default", project: true, wantModel: "project-model", wantSession: true},
		{name: "project explicit empty", project: true, projectLine: "  model: \"\"\n", wantSession: true},
		{name: "project explicit null", project: true, projectLine: "  model: null\n", wantSession: true},
		{name: "project alias key null", project: true, projectLine: "  judgeModel: &k model\n  *k: null\n", wantSession: true},
		{name: "project merged model", project: true, projectLine: "  <<: &project_defaults {model: merged-project-model}\n", wantModel: "merged-project-model", wantSession: true},
		{name: "explicit model", project: true, modelField: "  model: fixed-model\n", wantModel: "fixed-model", wantSession: true},
		{name: "explicit empty", project: true, modelField: "  model: \"\"\n", wantSession: true},
		{name: "explicit null", project: true, modelField: "  model: null\n", wantSession: true},
		{name: "merged model", project: true, modelField: "  <<: &defaults {model: merged-model}\n", wantModel: "merged-model", wantSession: true},
		{name: "custom provider omitted model", custom: true, wantSession: true},
		{name: "valid override", modelField: "  model: unavailable-model\n", override: "available-model", wantModel: "available-model", wantSession: true},
		{name: "unavailable send", modelField: "  model: unavailable-model\n", failure: unavailable, wantModel: "unavailable-model", wantError: unavailable.Error(), wantHint: true, wantSession: true},
		{name: "unavailable create verbose", modelField: "  model: unavailable-model\n", failure: unavailable, createFail: true, verbose: true, wantModel: "unavailable-model", wantError: unavailable.Error(), wantHint: true, wantSession: true},
		{name: "unavailable send and grader failure", modelField: "  model: unavailable-model\n", failure: unavailable, graderFail: true, wantModel: "unavailable-model", wantError: unavailable.Error(), wantHint: true, wantSession: true},
		{name: "unrelated send", modelField: "  model: unavailable-model\n", failure: errors.New("authentication unavailable"), wantModel: "unavailable-model", wantError: "authentication unavailable", wantSession: true},
		{name: "auto reasoning requires concrete model", reasoning: true, wantModel: "auto", wantError: "requires an explicit model"},
	} {
		t.Run(tt.name, func(t *testing.T) { testRunCommandModelSelectionAndRecovery(t, tt) })
	}
}

func testRunCommandModelSelectionAndRecovery(t *testing.T, tt runModelSelectionRecoveryCase) {
	t.Helper()
	client, cmd, output := prepareRunModelSelectionRecovery(t, tt)
	var runErr error
	console := captureStdout(t, func() { runErr = cmd.Execute() })
	outcome, err := models.LoadEvaluationOutcome(output)
	require.NoError(t, err)
	require.Equal(t, tt.wantModel, outcome.Setup.ModelID)
	require.Len(t, outcome.TestOutcomes, 1)
	require.Len(t, outcome.TestOutcomes[0].Runs, 1)
	require.Zero(t, client.catalogCalls)
	assertModelSelectionSessions(t, client, tt)
	assertRunModelSelectionOutcome(t, tt, outcome, runErr, console)
}

func prepareRunModelSelectionRecovery(t *testing.T, tt runModelSelectionRecoveryCase) (*modelSelectionClient, *cobra.Command, string) {
	t.Helper()
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	t.Setenv("COPILOT_BASE_URL", "")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
	if tt.custom {
		t.Setenv("COPILOT_BASE_URL", "https://provider.example/v1")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	writeRunModelSelectionProject(t, dir, tt)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"),
		[]byte("id: model-task\nname: Model task\ninputs: {prompt: hello}\n"), 0o600))
	specPath := writeRunModelSelectionSpec(t, dir, tt)
	client := newRunModelSelectionClient(tt)
	newCopilotClientFn = func(*copilot.ClientOptions) execution.CopilotClient { return client }
	output := filepath.Join(dir, "results.json")
	cmd := newRunCommand()
	cmd.SetArgs(runModelSelectionArgs(tt, specPath, output))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return client, cmd, output
}

func writeRunModelSelectionProject(t *testing.T, dir string, tt runModelSelectionRecoveryCase) {
	t.Helper()
	if !tt.project {
		return
	}
	line := "  model: project-model\n"
	if tt.projectLine != "" {
		line = tt.projectLine
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"),
		[]byte("defaults:\n"+line), 0o600))
}

func writeRunModelSelectionSpec(t *testing.T, dir string, tt runModelSelectionRecoveryCase) string {
	t.Helper()
	reasoning := ""
	if tt.reasoning {
		reasoning = "  reasoning_effort: high\n"
	}
	spec := fmt.Sprintf("name: model-test\nskill: test-skill\nversion: '1.0'\nconfig:\n  executor: copilot-sdk\n  trials_per_task: 1\n  timeout_seconds: 30\n%s%stasks: [task.yaml]\n", tt.modelField, reasoning)
	if tt.graderFail {
		spec += "graders:\n  - name: broken\n    type: file\n    config: {must_exist: [../outside-workspace]}\n"
	}
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o600))
	return specPath
}

func newRunModelSelectionClient(tt runModelSelectionRecoveryCase) *modelSelectionClient {
	client := &modelSelectionClient{}
	if tt.createFail {
		client.createErr = tt.failure
	}
	client.Send = func(_ *copilot.CreateSessionOptions, _ copilot.MessageOptions) ([]copilot.SessionEvent, error) {
		if tt.failure != nil && !tt.createFail {
			return nil, tt.failure
		}
		return []copilot.SessionEvent{{Data: &copilot.AssistantMessageData{Content: "completed"}}}, nil
	}
	return client
}

func runModelSelectionArgs(tt runModelSelectionRecoveryCase, specPath, output string) []string {
	args := []string{specPath, "--no-skills", "--output", output}
	if !tt.graderFail {
		args = append(args, "--skip-graders")
	}
	if tt.override != "" {
		args = append(args, "--model", tt.override)
	}
	if tt.verbose {
		args = append(args, "--verbose")
	}
	return args
}

func assertModelSelectionSessions(t *testing.T, client *modelSelectionClient, tt runModelSelectionRecoveryCase) {
	t.Helper()
	if tt.wantSession {
		require.Equal(t, []string{tt.wantModel}, client.models)
		return
	}
	require.Empty(t, client.models)
}

func assertRunModelSelectionOutcome(t *testing.T, tt runModelSelectionRecoveryCase, outcome *models.EvaluationOutcome, runErr error, console string) {
	t.Helper()
	if tt.wantError == "" {
		require.NoError(t, runErr)
		require.Equal(t, models.StatusSkipped, outcome.TestOutcomes[0].Status)
		require.Equal(t, "completed", outcome.TestOutcomes[0].Runs[0].FinalOutput)
		return
	}
	require.Error(t, runErr)
	var diagnostics bytes.Buffer
	require.Equal(t, 2, reportExit(&diagnostics, runErr))
	console += diagnostics.String()
	require.Equal(t, models.StatusError, outcome.TestOutcomes[0].Status)
	require.Equal(t, 1, outcome.Digest.Errors)
	message := outcome.TestOutcomes[0].Runs[0].ErrorMsg
	require.Contains(t, message, tt.wantError)
	require.Contains(t, console, tt.wantError)
	if tt.graderFail {
		require.Contains(t, message, "running graders:")
	}
	assertModelRecoveryHint(t, message, console, tt.wantHint, tt.reasoning)
}

func TestRunCommandCheckpointJudgeUnavailableRetainsCauseAndHint(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	t.Setenv("COPILOT_BASE_URL", "")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, os.WriteFile("task.yaml", []byte(`id: checkpoint-model-task
name: Checkpoint model task
inputs: {prompt: hello}
checkpoints:
  - after_turn: 1
    graders:
      - name: checkpoint-judge
        type: prompt
        config:
          prompt: Grade the response.
`), 0o600))
	require.NoError(t, os.WriteFile("eval.yaml", []byte(`name: checkpoint-model-test
skill: test-skill
version: '1.0'
config:
  executor: copilot-sdk
  model: actor-model
  judge_model: unavailable-checkpoint-judge
  trials_per_task: 1
  timeout_seconds: 30
tasks: [task.yaml]
`), 0o600))

	unavailable := &copilot.RPCError{
		Code:    -32603,
		Message: `Execution failed: Model "unavailable-checkpoint-judge" is not available.`,
	}
	client := &modelSelectionClient{}
	client.Send = func(cfg *copilot.CreateSessionOptions, _ copilot.MessageOptions) ([]copilot.SessionEvent, error) {
		if cfg.Model == "unavailable-checkpoint-judge" {
			return nil, unavailable
		}
		return []copilot.SessionEvent{{Data: &copilot.AssistantMessageData{Content: "completed"}}}, nil
	}
	newCopilotClientFn = func(*copilot.ClientOptions) execution.CopilotClient { return client }
	output := filepath.Join(dir, "results.json")
	cmd := newRunCommand()
	cmd.SetArgs([]string{"eval.yaml", "--no-skills", "--output", output})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	var runErr error
	console := captureStdout(t, func() { runErr = cmd.Execute() })
	require.Error(t, runErr)
	var benchmark *BenchmarkError
	require.ErrorAs(t, runErr, &benchmark)
	var rpcErr *copilot.RPCError
	require.ErrorAs(t, runErr, &rpcErr)
	var diagnostics bytes.Buffer
	require.Equal(t, 2, reportExit(&diagnostics, runErr))
	console += diagnostics.String()
	require.Contains(t, console, unavailable.Error())
	for _, hint := range []string{"waza models", "--model <id>", "config.model"} {
		require.Contains(t, console, hint)
	}

	outcome, err := models.LoadEvaluationOutcome(output)
	require.NoError(t, err)
	require.Equal(t, 1, outcome.Digest.Errors)
	require.Zero(t, outcome.Digest.Failed)
	require.Len(t, outcome.TestOutcomes, 1)
	require.Len(t, outcome.TestOutcomes[0].Runs, 1)
	run := outcome.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusError, run.Status)
	require.Contains(t, run.ErrorMsg, unavailable.Error())
	require.Len(t, run.Checkpoints, 1)
	require.Equal(t, models.StatusError, run.Checkpoints[0].Status)
	require.Contains(t, run.Checkpoints[0].Validations["_checkpoint_error"].Feedback, unavailable.Error())
}

func TestRunCommandSavesRequestedAndObservedModelProvenance(t *testing.T) {
	for _, tt := range []struct {
		name        string
		usageEvent  bool
		eventModel  string
		metricModel string
	}{
		{name: "observed model with attributed usage", usageEvent: true, eventModel: "observed-model", metricModel: "observed-model"},
		{name: "observed model without attributed usage", usageEvent: true, eventModel: "observed-model"},
		{name: "no model observation"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			t.Setenv("COPILOT_BASE_URL", "")
			t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
			dir := t.TempDir()
			t.Chdir(dir)
			require.NoError(t, os.WriteFile("task.yaml",
				[]byte("id: model-task\nname: Model task\ninputs: {prompt: hello}\n"), 0o600))
			require.NoError(t, os.WriteFile("eval.yaml",
				[]byte("name: model-test\nskill: test-skill\nversion: '1.0'\nconfig:\n  executor: copilot-sdk\n  trials_per_task: 1\n  timeout_seconds: 30\ntasks: [task.yaml]\n"), 0o600))

			zero := 0.0
			metrics := &rpc.UsageGetMetricsResult{TotalNanoAiu: &zero}
			if tt.metricModel != "" {
				metrics.ModelMetrics = map[string]rpc.UsageMetricsModelMetric{
					tt.metricModel: {TotalNanoAiu: &zero, Usage: rpc.UsageMetricsModelMetricUsage{InputTokens: 7}},
				}
			}
			client := &modelSelectionClient{metrics: metrics}
			client.Send = func(_ *copilot.CreateSessionOptions, _ copilot.MessageOptions) ([]copilot.SessionEvent, error) {
				events := []copilot.SessionEvent{{Data: &copilot.AssistantTurnStartData{}}}
				if tt.usageEvent {
					events = append(events, copilot.SessionEvent{Data: &copilot.AssistantUsageData{Model: tt.eventModel}})
				}
				return append(events, copilot.SessionEvent{Data: &copilot.AssistantMessageData{Content: "completed"}}), nil
			}
			newCopilotClientFn = func(*copilot.ClientOptions) execution.CopilotClient { return client }
			output := filepath.Join(dir, "results.json")
			cmd := newRunCommand()
			cmd.SetArgs([]string{"eval.yaml", "--no-skills", "--skip-graders", "--output", output})
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			var runErr error
			captureStdout(t, func() { runErr = cmd.Execute() })
			require.NoError(t, runErr)

			outcome, err := models.LoadEvaluationOutcome(output)
			require.NoError(t, err)
			require.Equal(t, "auto", outcome.Setup.ModelID)
			require.Equal(t, []string{"auto"}, client.models)
			require.Zero(t, client.catalogCalls)
			require.Len(t, outcome.TestOutcomes, 1)
			require.Len(t, outcome.TestOutcomes[0].Runs, 1)
			run := outcome.TestOutcomes[0].Runs[0]
			require.Equal(t, "completed", run.FinalOutput)
			require.NotNil(t, run.Usage)
			require.NotNil(t, run.SessionDigest.Usage)
			require.NotNil(t, outcome.Digest.Usage)
			for _, usage := range []*models.UsageStats{run.Usage, run.SessionDigest.Usage, outcome.Digest.Usage} {
				if tt.metricModel == "" {
					require.Empty(t, usage.ModelMetrics)
				} else {
					require.Len(t, usage.ModelMetrics, 1)
					require.Equal(t, 7, usage.ModelMetrics[tt.metricModel].InputTokens)
				}
				require.NotContains(t, usage.ModelMetrics, "auto")
			}
		})
	}
}

func TestRunCommandRecoveryForExplicitGraderAndResponderModels(t *testing.T) {
	for _, tt := range []struct {
		name          string
		kind          string
		explicitModel string
		wantModels    []string
		wantError     bool
	}{
		{name: "explicit grader wins over judge flag", kind: "grader", explicitModel: "unavailable-judge", wantModels: []string{"available-actor", "unavailable-judge"}, wantError: true},
		{name: "judge flag supplies missing grader model", kind: "grader", wantModels: []string{"available-actor", "available-judge"}},
		{name: "explicit responder wins over actor flag", kind: "responder", explicitModel: "unavailable-responder", wantModels: []string{"available-actor", "unavailable-responder"}, wantError: true},
		{name: "actor flag supplies missing responder model", kind: "responder", wantModels: []string{"available-actor", "available-actor"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			t.Setenv("COPILOT_BASE_URL", "")
			t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
			dir := t.TempDir()
			t.Chdir(dir)
			task := "id: model-task\nname: Model task\ninputs:\n  prompt: hello\n"
			if tt.kind == "responder" {
				task += "  responder:\n    instructions: Stop when done.\n    max_followups: 1\n"
				if tt.explicitModel != "" {
					task += "    model: " + tt.explicitModel + "\n"
				}
			}
			require.NoError(t, os.WriteFile("task.yaml", []byte(task), 0o600))
			spec := "name: model-test\nskill: test-skill\nversion: '1.0'\nconfig:\n  executor: copilot-sdk\n  model: configured-actor\n  trials_per_task: 1\n  timeout_seconds: 30\ntasks: [task.yaml]\n"
			if tt.kind == "grader" {
				spec += "graders:\n  - name: judge\n    type: prompt\n    config:\n      prompt: Grade the answer.\n"
				if tt.explicitModel != "" {
					spec += "      model: " + tt.explicitModel + "\n"
				}
			}
			require.NoError(t, os.WriteFile("eval.yaml", []byte(spec), 0o600))

			client := &modelSelectionClient{}
			client.Send = func(cfg *copilot.CreateSessionOptions, _ copilot.MessageOptions) ([]copilot.SessionEvent, error) {
				if tt.wantError && cfg.Model == tt.explicitModel {
					return nil, &copilot.RPCError{Code: -32603, Message: fmt.Sprintf("Execution failed: Model %q is not available.", cfg.Model)}
				}
				for _, tool := range cfg.Tools.Definitions {
					switch tool.Name {
					case "set_waza_grade_pass":
						if _, err := tool.Handler(copilot.ToolInvocation{ToolName: tool.Name, Arguments: map[string]any{"description": "answer", "reason": "correct"}}); err != nil {
							return nil, err
						}
					case "responder_stop":
						if _, err := tool.Handler(copilot.ToolInvocation{ToolName: tool.Name, Arguments: map[string]any{}}); err != nil {
							return nil, err
						}
					}
				}
				return []copilot.SessionEvent{{Data: &copilot.AssistantMessageData{Content: "completed"}}}, nil
			}
			newCopilotClientFn = func(*copilot.ClientOptions) execution.CopilotClient { return client }
			output := filepath.Join(dir, "results.json")
			args := []string{"eval.yaml", "--no-skills", "--model", "available-actor", "--output", output}
			if tt.kind == "grader" {
				args = append(args, "--judge-model", "available-judge")
			} else {
				args = append(args, "--skip-graders")
			}
			cmd := newRunCommand()
			cmd.SetArgs(args)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			var runErr error
			console := captureStdout(t, func() { runErr = cmd.Execute() })
			outcome, err := models.LoadEvaluationOutcome(output)
			require.NoError(t, err)
			require.Equal(t, tt.wantModels, client.models)
			require.Zero(t, client.catalogCalls)
			require.Len(t, outcome.TestOutcomes, 1)
			require.Len(t, outcome.TestOutcomes[0].Runs, 1)
			if !tt.wantError {
				require.NoError(t, runErr)
				require.NotEqual(t, models.StatusError, outcome.TestOutcomes[0].Status)
				return
			}
			require.Error(t, runErr)
			var diagnostics bytes.Buffer
			require.Equal(t, 2, reportExit(&diagnostics, runErr))
			console += diagnostics.String()
			require.Equal(t, models.StatusError, outcome.TestOutcomes[0].Status)
			message := outcome.TestOutcomes[0].Runs[0].ErrorMsg
			require.Contains(t, message, tt.explicitModel)
			require.Contains(t, message, "prompt grader's explicit config.model takes precedence over --judge-model")
			require.Contains(t, message, "inputs.responder.model takes precedence over the actor model")
			assertModelRecoveryHint(t, message, console, true, false)
		})
	}
}

func assertModelRecoveryHint(t *testing.T, message, console string, wantHint, reasoning bool) {
	t.Helper()
	if wantHint {
		for _, hint := range []string{"waza models", "--model <id>", "config.model"} {
			require.Contains(t, message, hint)
			require.Contains(t, console, hint)
		}
	} else if !reasoning {
		require.NotContains(t, message, "waza models")
		require.NotContains(t, console, "waza models")
	}
}

func TestQualityAndSuggestCommandModelSelectionAndRecovery(t *testing.T) {
	for _, command := range []string{"quality", "suggest"} {
		for _, tt := range []struct {
			name     string
			project  bool
			empty    bool
			byok     string
			override string
			want     string
		}{
			{name: "fresh default", want: "auto"},
			{name: "project default", project: true, want: "project-model"},
			{name: "explicit override", project: true, override: "override-model", want: "override-model"},
			{name: "BYOK base URL without project model", byok: "COPILOT_BASE_URL"},
			{name: "BYOK provider base URL without project model", byok: "COPILOT_PROVIDER_BASE_URL"},
			{name: "BYOK explicit project empty", project: true, empty: true, byok: "COPILOT_BASE_URL"},
			{name: "BYOK explicit override", byok: "COPILOT_BASE_URL", override: "override-model", want: "override-model"},
		} {
			t.Run(command+"/"+tt.name, func(t *testing.T) {
				t.Setenv("COPILOT_BASE_URL", "")
				t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
				if tt.byok != "" {
					t.Setenv(tt.byok, "https://provider.example/v1")
				}
				dir := t.TempDir()
				t.Chdir(dir)
				if tt.project {
					model := "project-model"
					if tt.empty {
						model = ""
					}
					require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"),
						[]byte(fmt.Sprintf("defaults:\n  model: %q\n", model)), 0o600))
				}
				client := &modelSelectionClient{createErr: &copilot.RPCError{
					Code: -32603, Message: fmt.Sprintf("Execution failed: Model %q is not available.", tt.want),
				}}
				build := func(model string) execution.AgentEngine {
					return execution.NewCopilotEngineBuilder(model, &execution.CopilotEngineBuilderOptions{
						NewCopilotClient: func(*copilot.ClientOptions) execution.CopilotClient { return client },
					}).Build()
				}
				var cmd *cobra.Command
				var skill string
				if command == "quality" {
					original := newQualityEngine
					newQualityEngine = build
					t.Cleanup(func() { newQualityEngine = original })
					cmd = newQualityCommand()
					skill = writeQualitySkill(t)
				} else {
					original := newSuggestEngine
					newSuggestEngine = build
					t.Cleanup(func() { newSuggestEngine = original })
					cmd = newSuggestCommand()
					skill = writeSuggestSkill(t)
				}
				args := []string{skill}
				if tt.override != "" {
					args = append(args, "--model", tt.override)
				}
				cmd.SetArgs(args)
				cmd.SetOut(io.Discard)
				cmd.SetErr(io.Discard)
				err := cmd.Execute()
				require.Error(t, err)
				if tt.byok == "" {
					require.ErrorContains(t, err, "waza models")
					require.ErrorContains(t, err, "--model <id>")
				} else {
					require.NotContains(t, err.Error(), "waza models")
				}
				require.Equal(t, 2, reportExit(io.Discard, err))
				require.Equal(t, []string{tt.want}, client.models)
				require.Zero(t, client.catalogCalls)
			})
		}
	}
}
