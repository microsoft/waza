package models

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEvalModelDefaultPreservesSourcePresence(t *testing.T) {
	tests := []struct {
		name       string
		modelField string
		want       string
	}{
		{name: "omitted", want: "project-model"},
		{name: "explicit model", modelField: "  model: fixed-model\n", want: "fixed-model"},
		{name: "explicit empty", modelField: "  model: \"\"\n", want: ""},
		{name: "explicit null", modelField: "  model: null\n", want: ""},
		{name: "merged model", modelField: "  <<: &model_defaults {model: merged-model}\n", want: "merged-model"},
		{name: "merged null", modelField: "  <<: &model_defaults {model: null}\n", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := fmt.Sprintf("name: test\nversion: '1.0'\nconfig:\n  executor: copilot-sdk\n  trials_per_task: 1\n  timeout_seconds: 30\n%s", tt.modelField)
			spec, err := ParseEvalSpec([]byte(source), "eval.yaml")
			require.NoError(t, err)
			require.NoError(t, spec.ApplyModelDefault("project-model"))
			require.Equal(t, tt.want, spec.Config.ModelID)
			require.Equal(t, source, string(spec.SourceBytes()), "defaults must not rewrite the authored source")
		})
	}
}

func TestEvalModelDefaultDoesNotInventProgrammaticPresence(t *testing.T) {
	spec := &EvalSpec{Config: Config{ModelID: ""}}
	require.NoError(t, spec.ApplyModelDefault("project-model"))
	require.Empty(t, spec.Config.ModelID)
}
