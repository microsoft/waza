package execution_test

import (
	"context"
	"encoding/json"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/trigger"
)

// TestTriggerRunnerTargetSkillCancellation drives the production trigger
// runner through the real Copilot engine with a deterministic fake session,
// verifying that only the target skill ends a probe early (#1134).
func TestTriggerRunnerTargetSkillCancellation(t *testing.T) {
	unrelated := copilot.SkillInvokedData{Name: "skill-b", Path: "/skills/skill-b/SKILL.md"}
	target := copilot.SkillInvokedData{Name: "skill-a", Path: "/skills/skill-a/SKILL.md"}
	pathOnly := copilot.SkillInvokedData{Path: "/skills/skill-a/SKILL.md"}
	trailing := copilot.SkillInvokedData{Name: "skill-c"}

	for _, tt := range []struct {
		name          string
		shouldTrigger bool
		events        []copilot.SkillInvokedData
		wantEmitted   int
		wantTriggered bool
		wantError     string
	}{
		{name: "positive_unrelated_then_target", shouldTrigger: true,
			events: []copilot.SkillInvokedData{unrelated, target, trailing}, wantEmitted: 2, wantTriggered: true},
		{name: "negative_unrelated_then_target", shouldTrigger: false,
			events: []copilot.SkillInvokedData{unrelated, target, trailing}, wantEmitted: 2, wantTriggered: true},
		{name: "positive_unrelated_then_completion", shouldTrigger: true,
			events: []copilot.SkillInvokedData{unrelated}, wantEmitted: 1},
		{name: "negative_unrelated_then_completion", shouldTrigger: false,
			events: []copilot.SkillInvokedData{unrelated}, wantEmitted: 1},
		{name: "target_cancels_promptly", shouldTrigger: true,
			events: []copilot.SkillInvokedData{target, unrelated}, wantEmitted: 1, wantTriggered: true},
		{name: "path_only_is_unresolved", shouldTrigger: false,
			events: []copilot.SkillInvokedData{pathOnly, unrelated}, wantEmitted: 2, wantError: "unresolved skill identity"},
		{name: "path_only_then_named_target", shouldTrigger: true,
			events: []copilot.SkillInvokedData{pathOnly, target, trailing}, wantEmitted: 2, wantTriggered: true},
		{name: "identityless_is_unresolved", shouldTrigger: false,
			events: []copilot.SkillInvokedData{{}, unrelated}, wantEmitted: 2, wantError: "without name or path"},
		{name: "identityless_then_named_target", shouldTrigger: true,
			events: []copilot.SkillInvokedData{{}, target, trailing}, wantEmitted: 2, wantTriggered: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client, emitted := execution.NewSkillSequenceClient(t, "session-trigger-target", tt.events)
			engine := execution.NewCopilotEngineBuilder("gpt-4o-mini", &execution.CopilotEngineBuilderOptions{
				NewCopilotClient: func(_ *copilot.ClientOptions) execution.CopilotClient { return client },
			}).Build()
			defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()
			require.NoError(t, engine.Initialize(context.Background()))

			spec := &trigger.TestSpec{Skill: "skill-a"}
			prompt := []trigger.TestPrompt{{Prompt: "probe"}}
			if tt.shouldTrigger {
				spec.ShouldTriggerPrompts = prompt
			} else {
				spec.ShouldNotTriggerPrompts = prompt
			}
			cfg := config.NewEvalConfig(&models.EvalSpec{SkillName: "skill-a", Config: models.Config{TimeoutSec: 30}},
				config.WithSpecDir(t.TempDir()))
			results, metrics, err := trigger.NewRunner(spec, engine, cfg, nil).RunDetailed(t.Context())
			require.NoError(t, err)
			require.Len(t, results, 1)
			require.Len(t, *emitted, tt.wantEmitted)

			if tt.wantError != "" {
				require.Contains(t, results[0].ErrorMsg, tt.wantError)
				require.Equal(t, 1, metrics.Errors)
				// The probe completed; its evidence must survive into the
				// saved result even though classification is indeterminate.
				raw, err := json.Marshal(results)
				require.NoError(t, err)
				var saved []models.TriggerResult
				require.NoError(t, json.Unmarshal(raw, &saved))
				require.Equal(t, "session-trigger-target", saved[0].SessionID)
				require.Equal(t, execution.SkillSequenceFinalOutput, saved[0].FinalOutput)
				require.NotEmpty(t, saved[0].Transcript)
				require.Len(t, saved[0].ToolCalls, 1)
				require.Equal(t, "view", saved[0].ToolCalls[0].Name)
				return
			}
			require.Empty(t, results[0].ErrorMsg)
			require.Zero(t, metrics.Errors)
			require.Equal(t, tt.wantTriggered, results[0].DidTrigger)
		})
	}
}
