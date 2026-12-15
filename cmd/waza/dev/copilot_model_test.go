package dev

import (
	"bytes"
	"testing"

	"github.com/microsoft/waza/internal/execution"
	"github.com/stretchr/testify/require"
)

func TestRunDev_CopilotDefaultModel(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		args    []string
		want    string
		report  string
	}{
		{name: "hosted default", want: "auto", report: "written by `auto` "},
		{name: "custom provider keeps no model", baseURL: "http://localhost:1234/v1", want: "", report: "written by the provider's default model "},
		{name: "custom provider explicit model", baseURL: "http://localhost:1234/v1", args: []string{"--model", "my-model"}, want: "my-model", report: "written by `my-model` "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			skillDir := writeSkillFixture(t, "default-model", "---\nname: default-model\ndescription: \"desc\"\n---\n# Body\n")
			t.Chdir(t.TempDir())
			t.Setenv("COPILOT_BASE_URL", tt.baseURL)
			t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
			withDevTestEngine(t, &copilotTestEngine{skillName: "default-model", suggestionOutput: "1. Suggestion."})
			build := newDevEngine
			var got string
			newDevEngine = func(modelID string) execution.AgentEngine {
				got = modelID
				return build(modelID)
			}

			var out bytes.Buffer
			cmd := NewCommand()
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{skillDir, "--copilot"}, tt.args...))

			require.NoError(t, cmd.Execute())
			require.Equal(t, tt.want, got)
			require.Contains(t, out.String(), tt.report)
		})
	}
}
