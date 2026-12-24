package orchestration

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

// newDepthFixtureRunner builds the #1466 layout <root>/polroot/samples/agentmin
// with an eval-level echoer.agent.md and no configured skill directories.
func newDepthFixtureRunner(t *testing.T) (root, evalDir string, runner *EvalRunner) {
	t.Helper()
	root = t.TempDir()
	evalDir = filepath.Join(root, "polroot", "samples", "agentmin")
	require.NoError(t, os.MkdirAll(evalDir, 0o755))
	writeAgentFile(t, evalDir, "echoer.agent.md", "---\nname: echoer\ndescription: test\ntools:\n  - view\n---\nAnswer briefly.\n")
	spec := &models.EvalSpec{SkillName: "echoer", Config: models.Config{EngineType: "mock", ModelID: "mock"}}
	return root, evalDir, NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(evalDir)), execution.NewMockEngine("mock"))
}

func TestAgentPolicyAppliedFromEveryLaunchDepth(t *testing.T) {
	root, evalDir, runner := newDepthFixtureRunner(t)
	for name, cwd := range map[string]string{
		"eval dir":          evalDir,
		"parent":            filepath.Dir(evalDir),
		"two levels up":     filepath.Join(root, "polroot"),
		"three levels up":   root,
		"unrelated sibling": t.TempDir(),
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(cwd)
			req, err := runner.buildExecutionRequest(&models.TestCase{})
			require.NoError(t, err)
			require.Equal(t, evalDir, req.EvalDir)
			require.NotNil(t, req.ToolPolicy)
			require.Equal(t, execution.ToolPolicyAllowList, req.ToolPolicy.Mode)
			require.True(t, req.ToolPolicy.IsAllowed("view"))
			require.False(t, req.ToolPolicy.IsAllowed("powershell"))

			graders, err := runner.effectiveGraders(&models.TestCase{})
			require.NoError(t, err)
			require.Len(t, graders, 1)
			require.Equal(t, "agent_tools_implicit", graders[0].Identifier)
			require.Equal(t, models.GraderKindToolConstraint, graders[0].Kind)
		})
	}
}

func TestAgentDefinitionInWorkingDirectoryPrecedesEvalDir(t *testing.T) {
	root, _, runner := newDepthFixtureRunner(t)
	writeAgentFile(t, root, "echoer.agent.md", "---\nname: echoer\ntools: []\n---\n")
	t.Chdir(root)
	req, err := runner.buildExecutionRequest(&models.TestCase{})
	require.NoError(t, err)
	require.Equal(t, execution.ToolPolicyDenyAll, req.ToolPolicy.Mode)
}

// #1674: routing follows the SDK's skill roots (cwd and skill_directories). The
// eval directory is not one, so from elsewhere the control is omitted with a
// warning unless skill_directories names it.
func TestTriggerSkillRoutingFollowsSDKSkillRoots(t *testing.T) {
	evalDir := t.TempDir()
	writeAgentFile(t, evalDir, "SKILL.md", "---\nname: my-skill\ndescription: test\n---\nbody\n")
	inject := false
	for name, tc := range map[string]struct {
		cwd   string
		paths []string
		want  bool
	}{
		"eval dir":                           {cwd: evalDir, want: true},
		"unrelated":                          {cwd: t.TempDir()},
		"unrelated with skill_directories .": {cwd: t.TempDir(), paths: []string{"."}, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			spec := &models.EvalSpec{SkillName: "my-skill", Config: models.Config{EngineType: "mock", ModelID: "mock",
				InjectSkillBody: &inject, TriggerSkillRouting: true, SkillPaths: tc.paths}}
			runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(evalDir)), execution.NewMockEngine("mock"))
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })
			t.Chdir(tc.cwd)
			req, err := runner.buildExecutionRequest(&models.TestCase{})
			require.NoError(t, err)
			require.True(t, req.SuppressSkillBody)
			require.Equal(t, tc.want, req.TriggerSkillRouting)
			require.Equal(t, !tc.want, strings.Contains(logs.String(), "trigger_skill_routing requested"))
		})
	}
}
