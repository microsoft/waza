package execution

import (
	"context"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"
)

func executeSkillSequence(t *testing.T, req *ExecutionRequest, events []copilot.SkillInvokedData) (*ExecutionResponse, []string) {
	t.Helper()
	client, emitted := NewSkillSequenceClient(t, "session-target-cancel", events)
	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(_ *copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()
	require.NoError(t, engine.Initialize(context.Background()))
	req.Message = "probe"
	req.SourceDir = t.TempDir()
	req.CancelOnSkillInvocation = true
	resp, err := engine.Execute(context.Background(), req)
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.Empty(t, resp.ErrorMsg)
	return resp, *emitted
}

func TestCopilotExecute_CancelOnSkillName(t *testing.T) {
	unrelated := copilot.SkillInvokedData{Name: "skill-b", Path: "/skills/skill-b/SKILL.md"}
	target := copilot.SkillInvokedData{Name: "skill-a", Path: "/skills/skill-a/SKILL.md"}
	pathOnly := copilot.SkillInvokedData{Path: "/skills/skill-a/SKILL.md"}
	after := copilot.SkillInvokedData{Name: "skill-c"}

	for _, tt := range []struct {
		name        string
		cancelName  string
		events      []copilot.SkillInvokedData
		wantEmitted int
		wantNames   []string
	}{
		{name: "unrelated_then_target_cancels_at_target", cancelName: "skill-a",
			events: []copilot.SkillInvokedData{unrelated, target, after}, wantEmitted: 2, wantNames: []string{"skill-b", "skill-a"}},
		{name: "unrelated_then_completion", cancelName: "skill-a",
			events: []copilot.SkillInvokedData{unrelated}, wantEmitted: 1, wantNames: []string{"skill-b"}},
		{name: "path_only_does_not_cancel", cancelName: "skill-a",
			events: []copilot.SkillInvokedData{pathOnly, after}, wantEmitted: 2, wantNames: []string{"", "skill-c"}},
		{name: "name_match_is_exact", cancelName: "skill-a",
			events: []copilot.SkillInvokedData{{Name: "Skill-A"}, after}, wantEmitted: 2, wantNames: []string{"Skill-A", "skill-c"}},
		{name: "unfiltered_preserves_first_event_cancel",
			events: []copilot.SkillInvokedData{unrelated, target}, wantEmitted: 1, wantNames: []string{"skill-b"}},
		{name: "unfiltered_path_only_still_cancels",
			events: []copilot.SkillInvokedData{pathOnly, target}, wantEmitted: 1, wantNames: []string{""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp, emitted := executeSkillSequence(t, &ExecutionRequest{CancelOnSkillName: tt.cancelName}, tt.events)
			require.Len(t, emitted, tt.wantEmitted)
			var names []string
			for _, si := range resp.SkillInvocations {
				names = append(names, si.Name)
			}
			require.Equal(t, tt.wantNames, names)
		})
	}
}
