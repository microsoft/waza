package orchestration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestRunTest_CacheMissesWhenConsumedBytesChangeInPlace(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		path := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	write("skills/demo/SKILL.md", "---\nname: demo\ndescription: demo\n---\nv1")
	write("skills/demo/references/notes.md", "notes v1")
	write("fixtures/input.txt", "input v1")
	write("AGENTS.md", "instructions v1")

	spec := &models.EvalSpec{
		SkillName: "demo",
		Config: models.Config{
			EngineType: "mock", ModelID: "mock-model", TimeoutSec: 30, TrialsPerTask: 1,
			SkillPaths: []string{"skills"}, InstructionFiles: []string{"AGENTS.md"},
		},
	}
	tc := &models.TestCase{TestID: "task", DisplayName: "Task", Stimulus: models.TaskStimulus{
		Message:  "go",
		Metadata: map[string]any{"fixture": "fixtures"},
	}}
	engine := execution.NewMockEngine("mock-model")
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir), config.WithFixtureDir(dir)),
		engine, WithCache(cache.New(t.TempDir())))

	run := func() bool {
		outcome, cached := runner.runTest(t.Context(), tc, 1, 1)
		require.Equal(t, models.StatusPassed, outcome.Status)
		return cached
	}
	require.False(t, run(), "first run executes")
	require.True(t, run(), "unchanged consumed bytes hit")

	for _, edit := range []struct{ path, content string }{
		{"skills/demo/SKILL.md", "---\nname: demo\ndescription: demo\n---\nv2"},
		{"skills/demo/references/notes.md", "notes v2"},
		{"fixtures/input.txt", "input v2"},
		{"AGENTS.md", "instructions v2"},
	} {
		write(edit.path, edit.content)
		require.False(t, run(), "editing %s in place must miss", edit.path)
		require.True(t, run(), "re-run after editing %s hits", edit.path)
	}

	require.NoError(t, os.Remove(filepath.Join(dir, "AGENTS.md")))
	_, err := runner.taskCacheKey(spec, tc)
	require.Error(t, err, "an unreadable consumed input disables caching")
}

func TestRunTest_CacheHitsWithCacheDirBeneathSkillRoot(t *testing.T) {
	skillDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: demo\ndescription: demo\n---\nbody"), 0o644))
	spec := &models.EvalSpec{SkillName: "demo", Config: models.Config{
		EngineType: "mock", ModelID: "mock-model", TimeoutSec: 30, TrialsPerTask: 1, SkillPaths: []string{skillDir},
	}}
	tc := &models.TestCase{TestID: "task", DisplayName: "Task", Stimulus: models.TaskStimulus{Message: "go"}}
	engine := execution.NewMockEngine("mock-model")
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(skillDir)), engine,
		WithCache(cache.New(filepath.Join(skillDir, "result-cache"))))

	_, cached := runner.runTest(t.Context(), tc, 1, 1)
	require.False(t, cached)
	_, cached = runner.runTest(t.Context(), tc, 1, 1)
	require.True(t, cached, "cache entries beneath the skill root must not change the key")
}

func TestTaskCacheKey_FingerprintsSkillDiscoveredFromWorkingDirectory(t *testing.T) {
	writeSkill := func(root string) {
		require.NoError(t, os.MkdirAll(filepath.Join(root, "demo", "references"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "demo", "SKILL.md"), []byte("---\nname: demo\ndescription: demo\n---\nbody"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "demo", "references", "guide.md"), []byte("v1"), 0o644))
	}

	first, second := t.TempDir(), t.TempDir()
	writeSkill(first)
	writeSkill(second)
	spec := &models.EvalSpec{SkillName: "demo", Config: models.Config{EngineType: "mock", ModelID: "mock-model", TimeoutSec: 30, TrialsPerTask: 1}}
	tc := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir())), execution.NewMockEngine("mock-model"))
	key := func() string {
		k, err := runner.taskCacheKey(spec, tc)
		require.NoError(t, err)
		return k
	}

	t.Chdir(first)
	base := key()
	require.Equal(t, base, key())
	require.NoError(t, os.WriteFile(filepath.Join(first, "demo", "references", "guide.md"), []byte("v2"), 0o644))
	edited := key()
	require.NotEqual(t, base, edited, "editing the selected skill's references must miss")

	require.NoError(t, os.WriteFile(filepath.Join(second, "demo", "references", "guide.md"), []byte("v2"), 0o644))
	t.Chdir(second)
	require.NotEqual(t, edited, key(), "an identical skill at a different injected directory must miss")
}

func TestConsumedCacheInputsMarksCustomWorkspaceRootMode(t *testing.T) {
	spec := &models.EvalSpec{Config: models.Config{EngineType: "mock", DisabledSkills: []string{"*"}}}
	task := &models.TestCase{TestID: "task"}
	cfg := config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir()), config.WithWorkspaceRoot(t.TempDir()))
	runner := NewEvalRunner(cfg, execution.NewMockEngine("mock"))
	inputs, err := runner.consumedCacheInputs(task)
	require.NoError(t, err)
	require.True(t, inputs.CustomWorkspaceRoot)
}

func TestTaskCacheKey_CustomWorkspaceRootFingerprintsAncestorInstructions(t *testing.T) {
	rootA, rootB := t.TempDir(), t.TempDir()
	workspaceA := filepath.Join(rootA, "not-created", "workspaces")
	workspaceB := filepath.Join(rootB, "not-created", "workspaces")
	specDir := t.TempDir()
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "mock", ModelID: "mock", TrialsPerTask: 1, TimeoutSec: 30,
		DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{
		TestID: "task", DisplayName: "Task",
		Stimulus: models.TaskStimulus{Message: "go"},
	}
	runner := func(root string, resultCache *cache.Cache) *EvalRunner {
		return NewEvalRunner(config.NewEvalConfig(
			spec,
			config.WithSpecDir(specDir),
			config.WithFixtureDir(specDir),
			config.WithWorkspaceRoot(root),
		), execution.NewMockEngine("mock"), WithCache(resultCache))
	}
	key := func(root string) string {
		t.Helper()
		value, err := runner(root, nil).taskCacheKey(spec, task)
		require.NoError(t, err)
		return value
	}
	write := func(root, rel, content string) {
		t.Helper()
		path := filepath.Join(root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}

	require.Equal(t, key(workspaceA), key(workspaceB), "absolute custom roots must not affect cache identity")

	write(rootA, "AGENTS.md", "A instructions")
	originalA := key(workspaceA)
	write(rootB, "AGENTS.md", "B instructions")
	require.NotEqual(t, originalA, key(workspaceB))
	write(rootA, "AGENTS.md", "edited A instructions")
	require.NotEqual(t, originalA, key(workspaceA), "editing ancestor instructions must invalidate the key")

	require.NoError(t, os.Remove(filepath.Join(rootA, "AGENTS.md")))
	require.NoError(t, os.Remove(filepath.Join(rootB, "AGENTS.md")))
	write(rootA, filepath.Join(".github", "copilot-instructions.md"), "copilot A")
	write(rootB, filepath.Join(".github", "copilot-instructions.md"), "copilot B")
	require.NotEqual(t, key(workspaceA), key(workspaceB))

	require.NoError(t, os.RemoveAll(filepath.Join(rootA, ".github")))
	require.NoError(t, os.RemoveAll(filepath.Join(rootB, ".github")))
	write(rootA, filepath.Join(".github", "instructions", "style.instructions.md"), "style A")
	write(rootB, filepath.Join(".github", "instructions", "style.instructions.md"), "style B")
	require.NotEqual(t, key(workspaceA), key(workspaceB))

	resultCache := cache.New(t.TempDir())
	runnerA := runner(workspaceA, resultCache)
	runnerB := runner(workspaceB, resultCache)
	_, cached := runnerA.runTest(t.Context(), task, 1, 1)
	require.False(t, cached)
	_, cached = runnerB.runTest(t.Context(), task, 1, 1)
	require.False(t, cached, "different effective ancestor instructions must not share a cache entry")
}

func TestTaskCacheKey_CustomWorkspaceRootIgnoresEmptyAncestorDepth(t *testing.T) {
	base := t.TempDir()
	rootA := filepath.Join(base, "rootA")
	rootB := filepath.Join(base, "rootB")
	workspaceA := filepath.Join(rootA, "sub", "ws")
	workspaceB := filepath.Join(rootB, "a", "b", "ws")
	for _, ancestor := range []string{rootA, rootB} {
		require.NoError(t, os.MkdirAll(ancestor, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(ancestor, "AGENTS.md"), []byte("same instructions"), 0o644))
	}

	specDir := t.TempDir()
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "mock", ModelID: "mock", TrialsPerTask: 1, TimeoutSec: 30,
		DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
	key := func(root string) string {
		t.Helper()
		runner := NewEvalRunner(config.NewEvalConfig(
			spec,
			config.WithSpecDir(specDir),
			config.WithFixtureDir(specDir),
			config.WithWorkspaceRoot(root),
		), execution.NewMockEngine("mock"))
		value, err := runner.taskCacheKey(spec, task)
		require.NoError(t, err)
		return value
	}

	require.Equal(t, key(workspaceA), key(workspaceB),
		"equal instruction precedence must not depend on the number of empty ancestor directories")
}

func TestRunBenchmark_BaselineCacheIsolatedFromSkillBytes(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	skillFile := filepath.Join(dir, "skills", "demo", "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(skillFile), 0o755))
	require.NoError(t, os.WriteFile(skillFile, []byte("---\nname: demo\ndescription: demo\n---\nv1"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte("id: task-001\nname: Task 1\ninputs:\n  prompt: hello\n"), 0o600))
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "baseline-eval"},
		SkillName:    "demo",
		Baseline:     true,
		Tasks:        []string{"task.yaml"},
		Config: models.Config{
			EngineType: "mock", ModelID: "mock", TrialsPerTask: 1, TimeoutSec: 30,
			SkillPaths: []string{"skills"},
		},
	}
	engine := &captureCacheEngine{MockEngine: execution.NewMockEngine("mock")}
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), engine, WithCache(cache.New(t.TempDir())))
	run := func() {
		outcome, err := runner.RunBenchmark(t.Context())
		require.NoError(t, err)
		require.True(t, outcome.IsBaseline)
	}

	run()
	require.Len(t, engine.requests, 2, "treatment and baseline must not share a cache entry")
	run()
	require.Len(t, engine.requests, 2, "unchanged inputs hit for both passes")

	require.NoError(t, os.WriteFile(skillFile, []byte("---\nname: demo\ndescription: demo\n---\nv2"), 0o644))
	run()
	require.Len(t, engine.requests, 3, "editing skill bytes misses only the treatment pass")
	require.False(t, engine.requests[2].NoSkills)
}
