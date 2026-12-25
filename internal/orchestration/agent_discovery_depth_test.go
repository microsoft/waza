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

// newDepthFixtureRunner builds the #1466 layout with an eval-level echoer.agent.md.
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
	for name, cwd := range map[string]string{"eval dir": evalDir, "parent": filepath.Dir(evalDir),
		"two levels up": filepath.Join(root, "polroot"), "three levels up": root, "unrelated sibling": t.TempDir()} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(cwd)
			req, err := runner.buildExecutionRequest(&models.TestCase{})
			require.NoError(t, err)
			require.Equal(t, evalDir, req.EvalDir)
			require.Equal(t, execution.ToolPolicyAllowList, req.ToolPolicy.Mode)
			require.True(t, req.ToolPolicy.IsAllowed("view"))
			require.False(t, req.ToolPolicy.IsAllowed("powershell"))
			graders, err := runner.effectiveGraders(&models.TestCase{})
			require.NoError(t, err)
			require.Len(t, graders, 1)
			require.Equal(t, "agent_tools_implicit", graders[0].Identifier)
		})
	}
	writeAgentFile(t, root, "echoer.agent.md", "---\nname: echoer\ntools: []\n---\n")
	t.Chdir(root)
	req, err := runner.buildExecutionRequest(&models.TestCase{})
	require.NoError(t, err)
	require.Equal(t, execution.ToolPolicyDenyAll, req.ToolPolicy.Mode, "the working directory precedes the eval dir")
}

// #1674: routing follows the SDK skill roots (cwd and skill_directories), warning when omitted.
func TestTriggerSkillRoutingFollowsSDKSkillRoots(t *testing.T) {
	evalDir := t.TempDir()
	writeAgentFile(t, evalDir, "SKILL.md", "---\nname: my-skill\ndescription: test\n---\nbody\n")
	inject := false
	for _, tc := range []struct {
		cwd   string
		paths []string
		want  bool
	}{{evalDir, nil, true}, {t.TempDir(), nil, false}, {t.TempDir(), []string{"."}, true}} {
		t.Run(tc.cwd, func(t *testing.T) {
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
			require.Equal(t, tc.want, req.TriggerSkillRouting)
			require.Equal(t, !tc.want, strings.Contains(logs.String(), "trigger_skill_routing requested"))
		})
	}
}

// #1688: an agent-only target cannot be invoked through the skill tool.
func TestTriggerSkillRoutingOmittedForAgentOnlyTarget(t *testing.T) {
	evalDir := t.TempDir()
	writeAgentFile(t, evalDir, "echoer.agent.md", "---\nname: echoer\ndescription: test\ntools: [view]\n---\nEcho only.\n")
	inject := false
	spec := &models.EvalSpec{SkillName: "echoer", Config: models.Config{EngineType: "mock", ModelID: "mock",
		InjectSkillBody: &inject, TriggerSkillRouting: true}}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(evalDir)), execution.NewMockEngine("mock"))
	t.Chdir(evalDir)
	req, err := runner.buildExecutionRequest(&models.TestCase{})
	require.NoError(t, err)
	require.False(t, req.TriggerSkillRouting)
	require.Equal(t, execution.ToolPolicyAllowList, req.ToolPolicy.Mode, "the agent still supplies the tools policy")
}
