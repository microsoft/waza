package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestEvidenceSavedGradeEffectiveModelAndRealExecutorAdmission(t *testing.T) {
	for _, tc := range []struct{ name, actor, judge, grader, override, want string }{
		{"eval fallback", "actor-model", "", "", "", "actor-model"},
		{"auto fallback", "", "", "", "", "auto"},
		{"judge default", "actor-model", "judge-model", "", "", "judge-model"},
		{"CLI default", "actor-model", "judge-model", "", "cli-model", "cli-model"},
		{"grader override", "actor-model", "judge-model", "grader-model", "cli-model", "grader-model"},
	} {
		for _, taskLevel := range []bool{false, true} {
			name := tc.name + "/eval"
			if taskLevel {
				name = tc.name + "/task"
			}

			t.Run(name, func(t *testing.T) {
				spec, source, original := savedEvidenceFixture(t)
				body, err := os.ReadFile(spec)
				require.NoError(t, err)
				text := strings.Replace(string(body), "model: actor-model, judge_model: judge-model, ", "", 1)
				settings := ""
				if tc.actor != "" {
					settings += "model: " + tc.actor + ", "
				}
				if tc.judge != "" {
					settings += "judge_model: " + tc.judge + ", "
				}
				text = strings.Replace(text, "config: {", "config: {"+settings, 1)
				if tc.grader != "" {
					text = strings.Replace(text, "      evidence_context:", "      model: "+tc.grader+"\n      evidence_context:", 1)
				}
				if taskLevel {
					head, graders, found := strings.Cut(text, "graders:\n")
					require.True(t, found)
					task := filepath.Join(filepath.Dir(spec), "task.yaml")
					body, err := os.ReadFile(task)
					require.NoError(t, err)
					require.NoError(t, os.WriteFile(task, append(body, []byte("graders:\n"+graders)...), 0600))
					text = head
				}
				require.NoError(t, os.WriteFile(spec, []byte(text), 0600))
				require.NoError(t, saveOutcome(original, source))
				calls := 0
				success := successfulSavedEvidenceJudge(t, &calls)
				judge := savedEvidenceJudge(func(request *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
					require.Equal(t, tc.want, request.ModelID)
					require.Empty(t, request.SessionID)
					require.Empty(t, request.WorkspaceDir)
					return success(request)
				})
				require.NoError(t, runGradeWithJudge(t.Context(), io.Discard, io.Discard, spec, "task", source, "", tc.override, "", false, "", judge))
				require.Equal(t, 1, calls)
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				err = runGradeWithJudge(ctx, io.Discard, io.Discard, spec, "task", source, "", tc.override, "", false, "", execution.NewEvidenceJudgeExecutor())
				require.ErrorIs(t, err, context.Canceled, "the real executor must admit the effective model before observing cancellation")
				require.NotContains(t, err.Error(), "request profile")
			})
		}
	}
}

func TestEvidenceSavedGradeUsesRecordedModelOnlyWhenEvalModelOmitted(t *testing.T) {
	for _, tt := range []struct {
		name        string
		modelConfig string
		override    string
		want        string
	}{
		{name: "omitted", want: "recorded-model"},
		{name: "explicit", modelConfig: "model: authored-model, ", want: "authored-model"},
		{name: "empty", modelConfig: `model: "", `, want: "auto"},
		{name: "null", modelConfig: "model: null, ", want: "auto"},
		{name: "merged", modelConfig: "<<: &model_defaults {model: merged-model}, ", want: "merged-model"},
		{name: "judge override", override: "judge-override", want: "judge-override"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec, source, original := savedEvidenceFixture(t)
			dir := filepath.Dir(spec)
			t.Chdir(dir)
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"),
				[]byte("defaults:\n  model: unrelated-ambient-model\n"), 0o600))
			body, err := os.ReadFile(spec)
			require.NoError(t, err)
			text := strings.Replace(string(body), "model: actor-model, judge_model: judge-model, ", tt.modelConfig, 1)
			require.NotEqual(t, string(body), text, "the test must replace the fixture model")
			require.NoError(t, os.WriteFile(spec, []byte(text), 0o600))
			original.Setup.ModelID = "recorded-model"
			require.NoError(t, saveOutcome(original, source))
			var calls int
			success := successfulSavedEvidenceJudge(t, &calls)
			judge := savedEvidenceJudge(func(request *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
				require.Equal(t, tt.want, request.ModelID)
				return success(request)
			})
			output := filepath.Join(dir, "regraded.json")
			require.NoError(t, runGradeWithJudge(t.Context(), io.Discard, io.Discard, spec, "task", source,
				"", tt.override, output, false, "", judge))
			require.Equal(t, 1, calls)
			regraded, err := models.LoadEvaluationOutcome(output)
			require.NoError(t, err)
			require.Equal(t, "recorded-model", regraded.Setup.ModelID)
			require.Equal(t, models.StatusPassed, regraded.TestOutcomes[0].Status)
			require.Equal(t, tt.want, regraded.TestOutcomes[0].Runs[0].PromptJudging[0].Model)
		})
	}
}
