package orchestration

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/stretchr/testify/require"
)

type requiredSkillSDKClient struct {
	*copilotfake.Client
	created []copilot.SessionSkillOptions
	resumed []copilot.SessionSkillOptions
}

func (c *requiredSkillSDKClient) CreateSession(ctx context.Context, options *copilot.CreateSessionOptions) (execution.CopilotSession, error) {
	c.created = append(c.created, options.Skills)
	return c.Client.CreateSession(ctx, options)
}

func (c *requiredSkillSDKClient) ResumeSessionWithOptions(ctx context.Context, id string, options *copilot.ResumeSessionOptions) (execution.CopilotSession, error) {
	c.resumed = append(c.resumed, options.Skills)
	return c.Client.ResumeSessionWithOptions(ctx, id, options)
}

func TestRequiredSkillSelectionReachesSDK(t *testing.T) {
	for _, tc := range []struct {
		name      string
		scenario  string
		paths     []string
		disabled  []string
		required  []string
		taskPaths string
		expected  string
		noSkills  bool
		missing   bool
	}{
		{name: "filtered direct paths", scenario: "inventory", paths: []string{"skills/disabled", "skills/enabled"}, disabled: []string{"disabled"}, required: []string{"enabled"}, expected: "skills/enabled"},
		{name: "parent with enabled sibling", scenario: "inventory", paths: []string{"skills"}, disabled: []string{"disabled"}, required: []string{"enabled"}, expected: "skills"},
		{name: "disabled child cannot satisfy admission", scenario: "inventory", paths: []string{"skills"}, disabled: []string{"disabled"}, required: []string{"disabled"}, missing: true},
		{name: "wildcard disables SDK", scenario: "inventory", paths: []string{"skills"}, disabled: []string{"*"}, noSkills: true},
		{name: "none disables SDK", scenario: "inventory", paths: []string{"none"}, noSkills: true},
		{name: "task empty override disables SDK", scenario: "inventory", paths: []string{"skills"}, required: []string{"enabled"}, taskPaths: "skill_directories: []\n", noSkills: true},
		{name: "task override replaces eval path", scenario: "inventory", paths: []string{"skills"}, required: []string{"enabled"}, taskPaths: "skill_directories: [skills/disabled]\n", expected: "skills/disabled"},
		{name: "legacy admission retains unfiltered declarations", paths: []string{"skills/disabled", "skills/enabled"}, disabled: []string{"disabled"}, required: []string{"disabled"}, expected: "skills/enabled"},
		{name: "legacy wildcard skips admission", paths: []string{"skills"}, disabled: []string{"*"}, required: []string{"disabled"}, noSkills: true},
		{name: "legacy none skips admission", paths: []string{"none"}, required: []string{"disabled"}, noSkills: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			work := filepath.Join(root, "cwd")
			require.NoError(t, os.Mkdir(work, 0o700))
			t.Chdir(work)
			for _, name := range []string{"disabled", "enabled"} {
				writeRequiredDefinition(t, root, "skills/"+name+"/SKILL.md", "---\nname: "+name+"\n---\nBody\n")
			}
			require.NoError(t, os.WriteFile(filepath.Join(root, "task.yaml"),
				[]byte("id: sample\nname: Sample\n"+tc.taskPaths+"inputs: {prompt: hello}\n"), 0o600))
			spec := &models.EvalSpec{SpecIdentity: models.SpecIdentity{Name: "required-sdk-selection"}, Scenario: tc.scenario, Tasks: []string{"task.yaml"}, Config: models.Config{
				SkillPaths: tc.paths, DisabledSkills: tc.disabled, RequiredSkills: tc.required,
				EngineType: "copilot-sdk", ModelID: "actor-model", TrialsPerTask: 1, TimeoutSec: 30,
			}}
			events := decodeEventLines(t, wireEvent("assistant.message", `{"content":"done"}`), wireEvent("session.idle", `{}`))
			client := &requiredSkillSDKClient{Client: &copilotfake.Client{
				Send: func(*copilot.CreateSessionOptions, copilot.MessageOptions) ([]copilot.SessionEvent, error) {
					return events, nil
				},
			}}
			engine := execution.NewCopilotEngineBuilder("actor-model", &execution.CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) execution.CopilotClient { return client },
			}).Build()
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
			runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(root)), engine, WithSkipGraders())
			outcome, err := runner.RunBenchmark(t.Context())
			if tc.missing {
				require.ErrorContains(t, err, "required skills not found")
				require.Nil(t, outcome)
				require.Empty(t, client.created)
				return
			}
			require.NoError(t, err)
			require.Len(t, outcome.TestOutcomes, 1)
			require.Len(t, client.created, 1)
			checkRequiredSkillSDKOptions(t, client.created[0], root, work, tc.expected, tc.noSkills)
			tasks, err := runner.loadTestCases()
			require.NoError(t, err)
			require.Len(t, tasks, 1)
			request, err := runner.buildExecutionRequest(tasks[0])
			require.NoError(t, err)
			request.SessionID = "existing"
			request.WorkspaceDir = work
			_, err = engine.Execute(t.Context(), request)
			require.NoError(t, err)
			require.Len(t, client.resumed, 1)
			checkRequiredSkillSDKOptions(t, client.resumed[0], root, work, tc.expected, tc.noSkills)
		})
	}
}

func checkRequiredSkillSDKOptions(t *testing.T, options copilot.SessionSkillOptions, root, work, expected string, noSkills bool) {
	t.Helper()
	require.Empty(t, options.DisabledSkills)
	if noSkills {
		require.NotNil(t, options.Enabled)
		require.False(t, *options.Enabled)
		require.Empty(t, options.Directories)
		return
	}
	require.Nil(t, options.Enabled)
	require.Equal(t, []string{work, filepath.Join(root, filepath.FromSlash(expected))}, options.Directories)
}
