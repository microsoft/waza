package orchestration

import (
	"testing"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestNativeSnapshotAgentDirectoriesAreUnsupported(t *testing.T) {
	newSpec := func() *models.EvalSpec {
		return &models.EvalSpec{
			Config: models.Config{EngineType: "copilot-sdk", ModelID: "model", DisabledSkills: []string{"*"}},
			Graders: []models.GraderConfig{{
				Identifier: "text", Kind: models.GraderKindText,
				Parameters: models.TextGraderParameters{Contains: []string{"ok"}},
			}},
		}
	}
	newTask := func() *models.TestCase {
		return &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}
	}

	require.NoError(t, ValidateNativeSnapshotConfiguration(newSpec(), newTask()))
	spec := newSpec()
	spec.Config.AgentPaths = models.AgentPathList{"agents"}
	require.ErrorContains(t, ValidateNativeSnapshotConfiguration(spec, newTask()), "unsupported native model/skill/agent configuration")
	task := newTask()
	paths := models.AgentPathList{}
	task.AgentPaths = &paths
	require.ErrorContains(t, ValidateNativeSnapshotConfiguration(newSpec(), task), "unsupported native model/skill/agent configuration")

	req := &execution.ExecutionRequest{
		NoSkills: true, SkipWorkspaceCapture: true,
		ToolPolicy: &execution.ToolPolicy{Mode: execution.ToolPolicyDenyAll},
		AgentPaths: []string{"agents"},
	}
	_, err := FreezeCapturedNativeRequest(req)
	require.ErrorContains(t, err, "unsupported captured native request")
}

func TestControlledAgentDirectoriesAreUnsupported(t *testing.T) {
	newSpec := func() *models.EvalSpec {
		return &models.EvalSpec{
			Config: models.Config{EngineType: "mock", DisabledSkills: []string{"*"}},
			Graders: []models.GraderConfig{{
				Identifier: "text", Kind: models.GraderKindText,
				Parameters: models.TextGraderParameters{Contains: []string{"ok"}},
			}},
		}
	}
	newTask := func() *models.TestCase { return &models.TestCase{TestID: "task"} }
	require.NoError(t, ValidateControlledConfiguration(newSpec(), newTask()))

	spec := newSpec()
	spec.Config.AgentPaths = models.AgentPathList{"agents"}
	require.ErrorContains(t, ValidateControlledConfiguration(spec, newTask()), "discovered skill/agent definitions")
	task := newTask()
	paths := models.AgentPathList{}
	task.AgentPaths = &paths
	require.ErrorContains(t, ValidateControlledConfiguration(newSpec(), task), "discovered skill/agent definitions")

	_, err := freezeControlledInput(&execution.ExecutionRequest{AgentPaths: []string{"agents"}})
	require.ErrorContains(t, err, "unsupported session/dependency capabilities")
}
