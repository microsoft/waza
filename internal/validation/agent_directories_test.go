package validation

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAgentDirectoriesSchemaValidation(t *testing.T) {
	validEval := replaceEvalModel(validEvalYAML, "  agent_directories: [./agents]\n")

	require.Empty(t, ValidateEvalBytes([]byte(validEval)))
	require.Empty(t, ValidateTaskBytes([]byte(validTaskYAML+"agent_directories: null\n")))
	require.Empty(t, ValidateTaskBytes([]byte(validTaskYAML+"agent_directories: []\n")))
	require.Empty(t, ValidateTaskBytes([]byte(validTaskYAML+"agent_directories: [./agents]\n")))
	require.Empty(t, ValidateTaskBytes([]byte(validTaskYAML+"agent_directories: [my agents]\n")))
	require.NotEmpty(t, ValidateEvalBytes([]byte(replaceEvalModel(validEvalYAML, "  agent_directories: null\n"))))

	for _, value := range []string{"42", "{}", `""`, "[123]", "[true]", "[null]", `[""]`, `["   "]`, `["\t\n"]`, `["\u00a0"]`, `["agents "]`, `[" agents"]`} {
		t.Run("eval/"+value, func(t *testing.T) {
			require.NotEmpty(t, ValidateEvalBytes([]byte(replaceEvalModel(validEvalYAML, "  agent_directories: "+value+"\n"))))
		})
		t.Run("task/"+value, func(t *testing.T) {
			require.NotEmpty(t, ValidateTaskBytes([]byte(validTaskYAML+"agent_directories: "+value+"\n")))
		})
	}
}

func TestAgentDirectoriesMergedSchemaParity(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config string
		valid  bool
	}{
		{
			name:   "merged null",
			config: "  <<: {agent_directories: null}\n",
		},
		{
			name:   "explicit empty overrides merged null",
			config: "  <<: {agent_directories: null}\n  agent_directories: []\n",
			valid:  true,
		},
		{
			name:   "anchored merged null",
			config: "  mcp_servers: &defaults {agent_directories: null}\n  <<: *defaults\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			eval := replaceEvalModel(validEvalYAML, tt.config)
			errs := ValidateEvalBytes([]byte(eval))
			require.Equal(t, tt.valid, len(errs) == 0, "%v", errs)
		})
	}
}

func TestAgentDirectoriesJSONSchemaValidation(t *testing.T) {
	eval := `{"name":"json","skill":"skill","version":"1.0","config":{"trials_per_task":1,"timeout_seconds":30,"executor":"mock","model":"model","agent_directories":["./agents"]},"metrics":[{"name":"accuracy","weight":1,"threshold":0.8}],"tasks":["task.yaml"]}`
	task := `{"id":"task","name":"Task","inputs":{"prompt":"hello"},"agent_directories":[]}`
	require.Empty(t, ValidateEvalBytes([]byte(eval)))
	require.Empty(t, ValidateTaskBytes([]byte(task)))
	require.NotEmpty(t, ValidateEvalBytes([]byte(strings.Replace(eval, `["./agents"]`, `[123]`, 1))))
	require.NotEmpty(t, ValidateTaskBytes([]byte(strings.Replace(task, `[]`, `[true]`, 1))))
	require.Empty(t, ValidateEvalBytes([]byte(strings.Replace(eval, `["./agents"]`, `["my agents"]`, 1))))
	require.Empty(t, ValidateTaskBytes([]byte(strings.Replace(task, `[]`, `["my agents"]`, 1))))

	for _, value := range []string{`null`, `[]`, `""`, `["   "]`, `["\t\n"]`, `["\u00a0"]`, `["agents "]`, `[" agents"]`, `[123]`, `[true]`, `[null]`} {
		evalInput := strings.Replace(eval, `["./agents"]`, value, 1)
		taskInput := strings.Replace(task, `[]`, value, 1)
		t.Run("eval/"+value, func(t *testing.T) {
			invalid := value != `[]`
			require.Equal(t, invalid, len(ValidateEvalBytes([]byte(evalInput))) > 0)
		})
		t.Run("task/"+value, func(t *testing.T) {
			valid := value == `null` || value == `[]`
			require.Equal(t, valid, len(ValidateTaskBytes([]byte(taskInput))) == 0)
		})
	}
}

func replaceEvalModel(eval, extra string) string {
	const marker = "  model: gpt-4o\n"
	for i := 0; i+len(marker) <= len(eval); i++ {
		if eval[i:i+len(marker)] == marker {
			return eval[:i+len(marker)] + extra + eval[i+len(marker):]
		}
	}
	return eval
}
