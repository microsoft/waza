package cache

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/microsoft/waza/internal/models"
)

func TestCacheKey_ProcessConfigChangesInvalidateKey(t *testing.T) {
	baseSpec := func() *models.EvalSpec {
		return &models.EvalSpec{
			Name:      "proc-cache",
			SkillName: "demo",
			Config: models.Config{
				EngineType:    "process",
				ModelID:       "test-model",
				TrialsPerTask: 1,
				TimeoutSec:    30,
				Process: &models.ProcessConfig{
					Command:      "adapter",
					Args:         []string{"--mode=a"},
					Env:          map[string]string{"K": "1"},
					EnvAllowlist: []string{"API_KEY"},
				},
			},
		}
	}
	task := &models.TestCase{TestID: "t1", Stimulus: models.TaskStimulus{Message: "hi"}}
	dir := t.TempDir()

	baseKey, err := CacheKey(baseSpec(), task, dir)
	require.NoError(t, err)

	cmdChanged := baseSpec()
	cmdChanged.Config.Process.Command = "adapter-v2"
	k, err := CacheKey(cmdChanged, task, dir)
	require.NoError(t, err)
	require.NotEqual(t, baseKey, k)

	argsChanged := baseSpec()
	argsChanged.Config.Process.Args = []string{"--mode=b"}
	k, err = CacheKey(argsChanged, task, dir)
	require.NoError(t, err)
	require.NotEqual(t, baseKey, k)

	envChanged := baseSpec()
	envChanged.Config.Process.Env["K"] = "2"
	k, err = CacheKey(envChanged, task, dir)
	require.NoError(t, err)
	require.NotEqual(t, baseKey, k)

	allowChanged := baseSpec()
	allowChanged.Config.Process.EnvAllowlist = []string{"API_KEY", "EXTRA_*"}
	k, err = CacheKey(allowChanged, task, dir)
	require.NoError(t, err)
	require.NotEqual(t, baseKey, k)
}
