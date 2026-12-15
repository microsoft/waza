package models

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCapabilitiesForExecutor(t *testing.T) {
	sdk := CapabilitiesForExecutor("copilot-sdk")
	require.True(t, sdk.ReasoningEffort)
	require.True(t, sdk.EvidenceContext)
	require.True(t, sdk.ContinueSessionGrading)
	require.True(t, sdk.MCPServers)
	require.True(t, sdk.CommandMocks)
	require.True(t, sdk.RuntimeToolBoundary)
	require.True(t, sdk.NativeUserInput)
	require.True(t, sdk.WorkspaceCapturePrecheck)

	proc := CapabilitiesForExecutor("process")
	require.True(t, proc.ReasoningEffort)
	require.True(t, proc.EvidenceContext)
	require.True(t, proc.NativeUserInput)
	require.False(t, proc.ContinueSessionGrading)
	require.False(t, proc.EvalMCPMocks)
	require.False(t, proc.TaskMCPMocks)
	require.False(t, proc.MCPServers)
	require.False(t, proc.CommandMocks)
	require.False(t, proc.RuntimeToolBoundary)
	require.False(t, proc.WorkspaceCapturePrecheck)
	require.False(t, proc.FirstEventTimeout)

	omitted := CapabilitiesForExecutor("")
	require.True(t, omitted.ContinueSessionGrading)
	require.True(t, omitted.FirstEventTimeout)

	unknown := CapabilitiesForExecutor("unknown")
	require.Equal(t, ExecutorCapabilities{}, unknown)
}

func TestProcessExecutorValidation(t *testing.T) {
	validSpec := func() *EvalSpec {
		return &EvalSpec{
			Name:          "process-eval",
			SkillName:     "demo",
			SchemaVersion: CurrentSchemaVersion,
			Config: Config{
				EngineType:    "process",
				ModelID:       "test-model",
				TrialsPerTask: 1,
				TimeoutSec:    30,
				Process: &ProcessConfig{
					Command:      "my-adapter",
					Args:         []string{"--stdio"},
					Env:          map[string]string{"FOO": "bar"},
					EnvAllowlist: []string{"API_KEY", "AGENT_*"},
				},
				ReasoningEffort:      "high",
				JudgeReasoningEffort: "low",
			},
			Graders: []GraderConfig{{
				Identifier: "judge",
				Kind:       GraderKindPrompt,
				Parameters: PromptGraderParameters{
					Prompt:          "Check output",
					ReasoningEffort: "medium",
					EvidenceContext: &PromptEvidenceContext{},
				},
			}},
		}
	}
	require.NoError(t, validSpec().Validate())

	// Native user input is valid on scenario 2.0 + process.
	scenario := validSpec()
	scenario.SchemaVersion = ScenarioSchemaVersion
	scenario.Scenario = "interactive-flow"
	scenario.Config.NativeUserInput = true
	require.NoError(t, scenario.Validate())

	// Missing command rejected.
	noCmd := validSpec()
	noCmd.Config.Process = &ProcessConfig{}
	require.ErrorContains(t, noCmd.Validate(), "requires config.process.command")

	// config.process on non-process executor rejected.
	wrongExec := validSpec()
	wrongExec.Config.EngineType = "mock"
	wrongExec.Config.ReasoningEffort = ""
	wrongExec.Config.JudgeReasoningEffort = ""
	wrongExec.Graders = nil
	require.ErrorContains(t, wrongExec.Validate(), "config.process requires executor process")

	// Invalid env / env_allowlist rejected.
	badEnv := validSpec()
	badEnv.Config.Process.Env = map[string]string{"BAD=KEY": "1"}
	require.ErrorContains(t, badEnv.Validate(), "invalid variable name")
	badAllow := validSpec()
	badAllow.Config.Process.EnvAllowlist = []string{"FOO=BAR"}
	require.ErrorContains(t, badAllow.Validate(), "env_allowlist[0]")

	// Unsupported features rejected fail-fast.
	cont := validSpec()
	cont.Graders = []GraderConfig{{
		Identifier: "resume",
		Kind:       GraderKindPrompt,
		Parameters: PromptGraderParameters{Prompt: "Grade", ContinueSession: true},
	}}
	require.ErrorContains(t, cont.Validate(), "continue_session is not supported by executor process")

	mcpMock := validSpec()
	mcpMock.MCPMocks = []MCPMockConfig{{Name: "srv", Tools: map[string]MCPMockTool{"t": {}}}}
	require.ErrorContains(t, mcpMock.Validate(), "mcp_mocks requires executor copilot-sdk")

	mcpServer := validSpec()
	mcpServer.Config.ServerConfigs = map[string]any{"srv": map[string]any{"command": "echo"}}
	require.ErrorContains(t, mcpServer.Validate(), "mcp_servers requires executor copilot-sdk")

	cmdMock := validSpec()
	cmdMock.CommandMocks = []CommandMockConfig{{Name: "gh"}}
	require.ErrorContains(t, cmdMock.Validate(), "command_mocks requires executor copilot-sdk")

	precheck := validSpec()
	precheck.Config.WorkspaceCapturePrecheck = true
	require.ErrorContains(t, precheck.Validate(), "workspace_capture_precheck requires executor copilot-sdk")

	firstEvt := validSpec()
	firstEvt.Config.FirstEventTimeoutSec = 5
	require.ErrorContains(t, firstEvt.Validate(), "first_event_timeout_seconds is not supported by executor process")

	// Task-level checks for process executor.
	ans := "yes"
	tcOK := &TestCase{
		TestID:             "t1",
		UserInputResponses: &[]UserInputResponseConfig{{Answer: &ans}},
		Validators: []ValidatorInline{{
			Identifier: "judge",
			Kind:       GraderKindPrompt,
			Parameters: PromptGraderParameters{Prompt: "Check", ReasoningEffort: "low"},
		}},
	}
	require.NoError(t, tcOK.ValidateForExecutor("process"))

	tcCont := &TestCase{
		TestID: "t2",
		Checkpoints: []Checkpoint{{
			AfterTurn: 1,
			Graders: []ValidatorInline{{
				Identifier: "cp-judge",
				Kind:       GraderKindPrompt,
				Parameters: PromptGraderParameters{Prompt: "Check", ContinueSession: true},
			}},
		}},
	}
	require.ErrorContains(t, tcCont.ValidateForExecutor("process"), "continue_session is not supported by executor process")
	require.ErrorContains(t, (&TestCase{TestID: "t3", CommandMocks: &[]CommandMockConfig{}}).ValidateForExecutor("process"), "command_mocks requires executor copilot-sdk")
	require.ErrorContains(t, (&TestCase{TestID: "t4", MCPMocks: []MCPMockConfig{{Name: "m"}}}).ValidateForExecutor("process"), "mcp_mocks requires executor copilot-sdk")
	five := 5
	require.ErrorContains(t, (&TestCase{TestID: "t5", FirstEventTimeoutSec: &five}).ValidateForExecutor("process"), "first_event_timeout_seconds is not supported by executor process")
}
