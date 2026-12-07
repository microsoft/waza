package orchestration

import (
	"context"
	"fmt"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/stretchr/testify/require"
)

func TestDynamicModelBypassesResultCache(t *testing.T) {
	tests := []struct {
		name           string
		actor          string
		responder      *string
		dynamic        bool
		expectedModels []string
	}{
		{name: "auto actor", actor: "auto", dynamic: true, expectedModels: []string{"auto"}},
		{name: "runtime-selected actor", actor: "", dynamic: true, expectedModels: []string{""}},
		{name: "fusion actor", actor: "fusion", dynamic: true, expectedModels: []string{"fusion"}},
		{name: "legacy routing actor", actor: "hydrafusion-max", dynamic: true, expectedModels: []string{"hydrafusion-max"}},
		{name: "auto responder", actor: "fixed-actor", responder: ptrModel("auto"), dynamic: true, expectedModels: []string{"fixed-actor", "auto"}},
		{name: "inherited dynamic responder", actor: "auto", responder: ptrModel(""), dynamic: true, expectedModels: []string{"auto", "auto"}},
		{name: "inherited fixed responder", actor: "fixed-actor", responder: ptrModel(""), expectedModels: []string{"fixed-actor", "fixed-actor"}},
		{name: "fixed models", actor: "fixed-actor", responder: ptrModel("fixed-responder"), expectedModels: []string{"fixed-actor", "fixed-responder"}},
		{name: "fixed actor", actor: "fixed-actor", expectedModels: []string{"fixed-actor"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			spec := &models.EvalSpec{
				Config: models.Config{
					EngineType: "copilot-sdk", ModelID: tt.actor, TimeoutSec: 30,
					TrialsPerTask: 1, DisabledSkills: []string{"*"},
				},
				Graders: []models.GraderConfig{{
					Kind: models.GraderKindText, Identifier: "content",
					Parameters: models.TextGraderParameters{RegexMatch: []string{"fresh output"}},
				}},
			}
			task := &models.TestCase{TestID: "fresh", DisplayName: "fresh", Stimulus: models.TaskStimulus{Message: "hello"}}
			if tt.responder != nil {
				task.Stimulus.Responder = &models.ResponderConfig{
					Model: *tt.responder, Instructions: "Stop when done.", MaxFollowups: 1,
				}
			}
			var seen []string
			client := &copilotfake.Client{Send: func(options *copilot.CreateSessionOptions, _ copilot.MessageOptions) ([]copilot.SessionEvent, error) {
				seen = append(seen, options.Model)
				for _, tool := range options.Tools.Definitions {
					if tool.Name == "responder_stop" {
						if _, err := tool.Handler(copilot.ToolInvocation{ToolName: tool.Name, Arguments: map[string]any{}}); err != nil {
							return nil, err
						}
					}
				}
				return []copilot.SessionEvent{{Data: &copilot.AssistantMessageData{Content: "fresh output"}}}, nil
			}}
			engine := execution.NewCopilotEngineBuilder(tt.actor, &execution.CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) execution.CopilotClient { return client },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })

			cfg := config.NewEvalConfig(spec, config.WithSpecDir(dir), config.WithFixtureDir(dir))
			resultCache := cache.New(t.TempDir())
			runner := NewEvalRunner(cfg, engine, WithCache(resultCache))
			key, err := runner.taskCacheKey(spec, task)
			require.NoError(t, err)
			stale := &models.TestOutcome{TestID: "stale", Status: models.StatusPassed,
				Runs: []models.RunResult{{RunNumber: 1, Status: models.StatusPassed, FinalOutput: "stale output"}}}
			require.NoError(t, resultCache.Put(key, stale))

			first, cached := runner.runTest(t.Context(), task, 1, 1)
			if !tt.dynamic {
				require.True(t, cached)
				require.Equal(t, "stale", first.TestID)
				require.Empty(t, seen)
			} else {
				require.False(t, cached)
				require.Equal(t, "fresh", first.TestID)
				require.Equal(t, models.StatusPassed, first.Status)
				require.Equal(t, tt.expectedModels, seen)
				got, found := resultCache.Get(key)
				require.True(t, found)
				require.Equal(t, "stale", got.TestID, "a bypass must not overwrite an existing entry")
			}

			seen = nil
			resultCache = cache.New(t.TempDir())
			runner = NewEvalRunner(cfg, engine, WithCache(resultCache))
			key, err = runner.taskCacheKey(spec, task)
			require.NoError(t, err)
			first, cached = runner.runTest(t.Context(), task, 1, 1)
			require.False(t, cached)
			require.Equal(t, models.StatusPassed, first.Status, fmt.Sprintf("model %q", tt.actor))
			require.Equal(t, tt.expectedModels, seen)
			_, found := resultCache.Get(key)
			require.Equal(t, !tt.dynamic, found, "cache writes follow the same policy as reads")
			_, cached = runner.runTest(t.Context(), task, 1, 1)
			require.Equal(t, !tt.dynamic, cached)
			if tt.dynamic {
				require.Equal(t, append(append([]string{}, tt.expectedModels...), tt.expectedModels...), seen)
			} else {
				require.Equal(t, tt.expectedModels, seen)
			}
		})
	}
}

func ptrModel(model string) *string { return &model }

func TestMockAutoModelStillCaches(t *testing.T) {
	dir := t.TempDir()
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "mock", ModelID: "auto", TimeoutSec: 30, TrialsPerTask: 1,
		DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "mock", DisplayName: "mock", Stimulus: models.TaskStimulus{Message: "hello"}}
	engine := execution.NewMockEngine("auto")
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir), config.WithFixtureDir(dir)),
		engine, WithCache(cache.New(t.TempDir())), WithSkipGraders())
	_, cached := runner.runTest(t.Context(), task, 1, 1)
	require.False(t, cached)
	_, cached = runner.runTest(t.Context(), task, 1, 1)
	require.True(t, cached)
}
