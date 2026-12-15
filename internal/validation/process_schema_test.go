package validation

import (
	"strings"
	"testing"

	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
)

func TestValidateEvalBytes_ProcessExecutor(t *testing.T) {
	valid := `name: process-suite
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 60
  executor: process
  model: test-model
  reasoning_effort: high
  judge_reasoning_effort: low
  process:
    command: my-agent-adapter
    args: ["--stdio"]
    env:
      AGENT_MODE: eval
    env_allowlist:
      - AGENT_API_KEY
      - AGENT_*
graders:
  - name: judge
    type: prompt
    config:
      prompt: Check the answer
      reasoning_effort: medium
      evidence_context: {}
metrics:
  - name: accuracy
    weight: 1.0
    threshold: 0.8
tasks:
  - tasks/*.yaml
`
	require.Empty(t, ValidateEvalBytes([]byte(valid)))

	// Scenario 2.0 with native_user_input is valid for process.
	scenario := `schemaVersion: "2.0"
name: process-scenario
scenario: interactive
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 60
  executor: process
  model: test-model
  native_user_input: true
  process:
    command: my-agent-adapter
metrics:
  - name: accuracy
    weight: 1.0
    threshold: 0.8
tasks:
  - tasks/*.yaml
`
	require.Empty(t, ValidateEvalBytes([]byte(scenario)))

	// Missing config.process fails schema validation.
	noProcess := strings.Replace(scenario, "  process:\n    command: my-agent-adapter\n", "", 1)
	require.NotEmpty(t, ValidateEvalBytes([]byte(noProcess)))

	// config.process on mock fails schema validation.
	processOnMock := strings.Replace(scenario, "executor: process", "executor: mock", 1)
	processOnMock = strings.Replace(processOnMock, "  native_user_input: true\n", "", 1)
	require.NotEmpty(t, ValidateEvalBytes([]byte(processOnMock)))

	// continue_session: true rejected on process.
	cont := strings.Replace(valid, "      evidence_context: {}\n", "      continue_session: true\n", 1)
	require.NotEmpty(t, ValidateEvalBytes([]byte(cont)))

	// mcp_mocks, mcp_servers, command_mocks, workspace_capture_precheck rejected on process.
	withMCPMocks := valid + "mcp_mocks:\n  - name: srv\n    tools:\n      t: {}\n"
	require.NotEmpty(t, ValidateEvalBytes([]byte(withMCPMocks)))

	withMCPServers := strings.Replace(valid, "  model: test-model\n", "  model: test-model\n  mcp_servers:\n    srv: {command: echo}\n", 1)
	require.NotEmpty(t, ValidateEvalBytes([]byte(withMCPServers)))

	withCmdMocks := valid + "command_mocks:\n  - name: gh\n    responses: [{stdout: ok}]\n"
	require.NotEmpty(t, ValidateEvalBytes([]byte(withCmdMocks)))

	withPrecheck := strings.Replace(valid, "  model: test-model\n", "  model: test-model\n  workspace_capture_precheck: true\n", 1)
	require.NotEmpty(t, ValidateEvalBytes([]byte(withPrecheck)))

	withFirstEvent := strings.Replace(valid, "  model: test-model\n", "  model: test-model\n  first_event_timeout_seconds: 5\n", 1)
	require.NotEmpty(t, ValidateEvalBytes([]byte(withFirstEvent)))
	withZeroFirstEvent := strings.Replace(valid, "  model: test-model\n", "  model: test-model\n  first_event_timeout_seconds: 0\n", 1)
	require.Empty(t, ValidateEvalBytes([]byte(withZeroFirstEvent)))
}

func TestProcessExecutorProtocolSchemaCompiles(t *testing.T) {
	sch := mustCompileSchema(schemas.ProcessExecutorSchemaJSON, "process-executor-0.1.schema.json")
	require.NotNil(t, sch)
}
