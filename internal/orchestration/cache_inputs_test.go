package orchestration

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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

func TestConsumedCacheInputsTrimSkillPaths(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "skills")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	spec := &models.EvalSpec{SkillName: "demo", Config: models.Config{
		EngineType: "mock",
		SkillPaths: []string{skillDir + " ", "\t"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
	runner := NewEvalRunner(
		config.NewEvalConfig(spec, config.WithSpecDir(root)),
		execution.NewMockEngine("mock"),
	)

	inputs, err := runner.consumedCacheInputs(task)
	require.NoError(t, err)
	require.Equal(t, []string{skillDir}, inputs.SkillDirs)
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

// #1674: the SDK lists other skills under the eval directory, so they key the cache.
func TestTaskCacheKeyFingerprintsEvalDirSkills(t *testing.T) {
	evalDir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(evalDir, "other"), 0o755))
	writeAgentFile(t, filepath.Join(evalDir, "other"), "SKILL.md", "---\nname: other\n---\nv1\n")
	spec := &models.EvalSpec{SkillName: "demo", Config: models.Config{EngineType: "mock", ModelID: "mock", TimeoutSec: 30, TrialsPerTask: 1}}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(evalDir)), execution.NewMockEngine("mock"))
	tc := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
	base, err := runner.taskCacheKey(spec, tc)
	require.NoError(t, err)
	writeAgentFile(t, filepath.Join(evalDir, "other"), "SKILL.md", "---\nname: other\n---\nv2\n")
	edited, err := runner.taskCacheKey(spec, tc)
	require.NoError(t, err)
	require.NotEqual(t, base, edited)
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

func TestTaskCacheKey_CustomWorkspaceRootFingerprintsSettingsInstructionDirectories(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	specDir := t.TempDir()
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	writeAncestorInstructionFile(t, root, filepath.Join(".github", "copilot", "settings.json"),
		`{"instructionDirectories":["vendor/rules"]}`)
	policy := filepath.Join(root, "vendor", "rules", "policy.instructions.md")
	writeAncestorInstructionFile(t, root, filepath.Join("vendor", "rules", "policy.instructions.md"), "policy v1")

	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "mock", ModelID: "mock", TrialsPerTask: 1, TimeoutSec: 30,
		DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
	runner := NewEvalRunner(config.NewEvalConfig(
		spec,
		config.WithSpecDir(specDir),
		config.WithFixtureDir(specDir),
		config.WithWorkspaceRoot(workspaceRoot),
	), execution.NewMockEngine("mock"))

	inputs, err := runner.consumedCacheInputs(task)
	require.NoError(t, err)
	contents := settingsInstructionContents(inputs.Files)
	require.Len(t, contents, 1)
	require.Regexp(t, `^sha256:[0-9a-f]{64}$`, contents[0])
	originalKey, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(policy, []byte("policy v2"), 0o644))
	editedInputs, err := runner.consumedCacheInputs(task)
	require.NoError(t, err)
	editedContents := settingsInstructionContents(editedInputs.Files)
	require.Len(t, editedContents, 1)
	require.NotEqual(t, contents, editedContents)
	editedKey, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.NotEqual(t, originalKey, editedKey)
}

func TestTaskCacheKey_CustomWorkspaceRootSettingsInstructionDirectoryFiltersFiles(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	specDir := t.TempDir()
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	writeAncestorInstructionFile(t, root,
		filepath.Join(".github", "copilot", "settings.json"),
		`{"instructionDirectories":["."]}`,
	)
	policyPath := filepath.Join(root, "sub", "policy.instructions.md")
	writeAncestorInstructionFile(t, root, filepath.Join("sub", "policy.instructions.md"), "policy v1")
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "mock", ModelID: "mock", TrialsPerTask: 1, TimeoutSec: 30,
		DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
	runner := NewEvalRunner(config.NewEvalConfig(
		spec,
		config.WithSpecDir(specDir),
		config.WithFixtureDir(specDir),
		config.WithWorkspaceRoot(workspaceRoot),
	), execution.NewMockEngine("mock"))

	originalKey, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "optimizer-output"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "optimizer-output", "candidate.json"),
		[]byte(`{"candidate":1}`),
		0o600,
	))
	require.NoError(t, os.WriteFile(filepath.Join(root, "notes.txt"), []byte("unrelated"), 0o600))
	unrelatedKey, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.Equal(t, originalKey, unrelatedKey)

	require.NoError(t, os.WriteFile(policyPath, []byte("policy v2"), 0o600))
	editedKey, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.NotEqual(t, originalKey, editedKey)
}

func TestTaskCacheKey_CustomWorkspaceRootExcludesRunOutputsFromHookDiscovery(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	hookRoot := filepath.Join(root, "vendor", "hooks")
	specDir := t.TempDir()
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	writeAncestorInstructionFile(t, root,
		filepath.Join(".github", "copilot", "settings.json"),
		`{"hookDirectories":["vendor/hooks"]}`,
	)
	writeAncestorInstructionFile(t, root, filepath.Join("vendor", "hooks", "policy.json"), `{"command":"hook"}`)

	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "mock", ModelID: "mock", TrialsPerTask: 1, TimeoutSec: 30,
		DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
	resultCache := cache.New(filepath.Join(hookRoot, "result-cache"))
	resultCache.ExcludeRunOutputs(cache.ExcludeEntry{
		Dir:         hookRoot,
		NamePattern: "session-*",
		DirOnly:     true,
	})
	runner := NewEvalRunner(config.NewEvalConfig(
		spec,
		config.WithSpecDir(specDir),
		config.WithFixtureDir(specDir),
		config.WithWorkspaceRoot(workspaceRoot),
		config.WithOutputPath(filepath.Join(hookRoot, "results.json")),
		config.WithTranscriptDir(filepath.Join(hookRoot, "transcripts")),
	), execution.NewMockEngine("mock"), WithCache(resultCache))

	original, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(hookRoot, "result-cache"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hookRoot, "result-cache", "entry.json"), []byte("{}"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(hookRoot, "transcripts"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hookRoot, "transcripts", "task.jsonl"), []byte("{}"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(hookRoot, "results.json"), []byte("{}"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(hookRoot, "session-output"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hookRoot, "session-output", "event.json"), []byte("{}"), 0o600))

	afterOutputs, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.Equal(t, original, afterOutputs)

	require.NoError(t, os.WriteFile(filepath.Join(hookRoot, "policy.json"), []byte(`{"command":"changed"}`), 0o600))
	afterHookEdit, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.NotEqual(t, original, afterHookEdit)
}

func TestTaskCacheKey_CustomWorkspaceRootExcludesRunOutputsThroughSymlinkedParent(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	sharedRoot := filepath.Join(root, "shared")
	hookRoot := filepath.Join(sharedRoot, "hooks")
	vendor := filepath.Join(root, "vendor")
	specDir := t.TempDir()
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	require.NoError(t, os.MkdirAll(hookRoot, 0o755))
	relativeTarget, err := filepath.Rel(filepath.Dir(vendor), sharedRoot)
	require.NoError(t, err)
	if err := os.Symlink(relativeTarget, vendor); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	writeAncestorInstructionFile(t, root,
		filepath.Join(".github", "copilot", "settings.json"),
		`{"hookDirectories":["vendor/hooks"]}`,
	)
	writeAncestorInstructionFile(t, root, filepath.Join("shared", "hooks", "policy.json"), `{"command":"hook"}`)

	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "mock", ModelID: "mock", TrialsPerTask: 1, TimeoutSec: 30,
		DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
	resultCache := cache.New(filepath.Join(hookRoot, "result-cache"))
	runner := NewEvalRunner(config.NewEvalConfig(
		spec,
		config.WithSpecDir(specDir),
		config.WithFixtureDir(specDir),
		config.WithWorkspaceRoot(workspaceRoot),
		config.WithOutputPath(filepath.Join(hookRoot, "results.json")),
	), execution.NewMockEngine("mock"), WithCache(resultCache))

	original, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(hookRoot, "results.json"), []byte("{}"), 0o600))
	afterOutput, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.Equal(t, original, afterOutput)
}

func TestTaskCacheKey_CustomWorkspaceRootFingerprintsAllDiscoveryFamilies(t *testing.T) {
	tests := []struct {
		name     string
		settings string
		path     string
	}{
		{name: "configured hooks", settings: "hookDirectories", path: filepath.Join("vendor", "hooks", "pre.json")},
		{name: "configured agents", settings: "agentDirectories", path: filepath.Join("vendor", "agents", "reviewer.md")},
		{name: "configured skills", settings: "skillDirectories", path: filepath.Join("vendor", "skills", "helper", "SKILL.md")},
		{name: "conventional hooks", path: filepath.Join(".github", "hooks", "hook.json")},
		{name: "conventional agents", path: filepath.Join(".github", "agents", "custom.md")},
		{name: "conventional claude rules", path: filepath.Join(".claude", "rules", "policy.md")},
		{name: "conventional skill bundle", path: filepath.Join(".github", "skills", "helper", "references", "notes.txt")},
		{name: "conventional agents skills", path: filepath.Join(".agents", "skills", "helper", "SKILL.md")},
		{name: "conventional claude commands", path: filepath.Join(".claude", "commands", "review.md")},
		{name: "fixed claude instructions", path: filepath.Join(".claude", "CLAUDE.md")},
		{name: "fixed claude settings", path: filepath.Join(".claude", "settings.json")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			workspaceRoot := filepath.Join(root, "workspaces")
			specDir := t.TempDir()
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			if tc.settings != "" {
				dir := filepath.Dir(filepath.FromSlash(tc.path))
				settings, err := json.Marshal(map[string]any{tc.settings: []string{dir}})
				require.NoError(t, err)
				writeAncestorInstructionFile(t, root, filepath.Join(".github", "copilot", "settings.json"), string(settings))
			}
			writeAncestorInstructionFile(t, root, tc.path, "v1")

			spec := &models.EvalSpec{Config: models.Config{
				EngineType: "mock", ModelID: "mock", TrialsPerTask: 1, TimeoutSec: 30,
				DisabledSkills: []string{"*"},
			}}
			task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
			runner := NewEvalRunner(config.NewEvalConfig(
				spec,
				config.WithSpecDir(specDir),
				config.WithFixtureDir(specDir),
				config.WithWorkspaceRoot(workspaceRoot),
			), execution.NewMockEngine("mock"))

			original, err := runner.taskCacheKey(spec, task)
			require.NoError(t, err)
			writeAncestorInstructionFile(t, root, tc.path, "v2")
			edited, err := runner.taskCacheKey(spec, task)
			require.NoError(t, err)
			require.NotEqual(t, original, edited)
		})
	}
}

func TestWorkspaceAncestorInputsFailClosedForUnsupportedEntries(t *testing.T) {
	t.Run("escaping AGENTS symlink", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
		external := filepath.Join(t.TempDir(), "AGENTS.md")
		require.NoError(t, os.WriteFile(external, []byte("external"), 0o600))
		if err := os.Symlink(external, filepath.Join(root, "AGENTS.md")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}

		_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
		require.Error(t, err)
	})

	t.Run("dangling settings symlink", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot := filepath.Join(root, "workspaces")
		settings := filepath.Join(root, ".github", "copilot", "settings.json")
		require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o755))
		require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
		if err := os.Symlink("missing.json", settings); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}

		_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
		require.Error(t, err)
	})

	t.Run("file at discovery root", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot := filepath.Join(root, "workspaces")
		discovery := filepath.Join(root, ".github", "skills")
		require.NoError(t, os.MkdirAll(filepath.Dir(discovery), 0o755))
		require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
		require.NoError(t, os.WriteFile(discovery, []byte("not a directory"), 0o600))

		_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
		require.ErrorContains(t, err, "not a directory")
	})

	t.Run("directory symlink in discovery root", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot := filepath.Join(root, "workspaces")
		shared := filepath.Join(root, "shared", "reviewer")
		link := filepath.Join(root, ".github", "skills", "reviewer")
		require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
		require.NoError(t, os.MkdirAll(shared, 0o755))
		require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(shared, "SKILL.md"), []byte("skill"), 0o600))
		relativeTarget, err := filepath.Rel(filepath.Dir(link), shared)
		require.NoError(t, err)
		if err := os.Symlink(relativeTarget, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}

		_, err = loadWorkspaceAncestorInstructions(workspaceRoot)
		require.ErrorContains(t, err, "directory symlink")
	})

	t.Run("directory symlink without instruction suffix", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot := filepath.Join(root, "workspaces")
		shared := filepath.Join(root, "shared")
		link := filepath.Join(root, ".github", "instructions", "shared")
		require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
		require.NoError(t, os.MkdirAll(shared, 0o755))
		require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
		relativeTarget, err := filepath.Rel(filepath.Dir(link), shared)
		require.NoError(t, err)
		if err := os.Symlink(relativeTarget, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}

		_, err = loadWorkspaceAncestorInstructions(workspaceRoot)
		require.ErrorContains(t, err, "directory symlink")
	})

	symlink := func(t *testing.T, target, link string) {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	junction := func(t *testing.T, target, link string) {
		if runtime.GOOS != "windows" {
			t.Skip("junction creation is Windows-only")
		}
		out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
		require.NoError(t, err, "mklink /J: %s", out)
	}
	for _, tt := range []struct {
		name   string
		target string
		link   func(t *testing.T, target, link string)
	}{
		{"external absolute directory symlink", "elsewhere/esc-skill", symlink},
		{"in-tree absolute directory symlink", "anc/real", symlink},
		{"external directory junction", "elsewhere/esc-skill", junction},
		{"in-tree directory junction", "anc/real", junction},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			workspaceRoot := filepath.Join(base, "anc", "ws")
			target := filepath.Join(base, filepath.FromSlash(tt.target))
			link := filepath.Join(base, "anc", ".claude", "skills", "linked")
			for _, dir := range []string{workspaceRoot, target, filepath.Dir(link)} {
				require.NoError(t, os.MkdirAll(dir, 0o755))
			}
			tt.link(t, target, link)

			_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
			require.ErrorContains(t, err, `workspace discovery entry ".claude/skills/linked" is a directory symlink or junction`)
		})
	}

	// Windows reports junctions as ModeIrregular. Pair that mode with an
	// escaping link so the classification is also covered on other platforms.
	t.Run("irregular directory link entry", func(t *testing.T) {
		root, target := t.TempDir(), t.TempDir()
		link := filepath.Join(root, "linked")
		symlink(t, target, link)
		ancestorRoot, err := os.OpenRoot(root)
		require.NoError(t, err)
		defer func() { require.NoError(t, ancestorRoot.Close()) }()

		err = validateWorkspaceDiscoveryEntry(ancestorRoot, "linked", irregularDirEntry{name: "linked"})
		require.ErrorContains(t, err, `workspace discovery entry "linked" is a directory symlink or junction`)
	})
}

type irregularDirEntry struct{ name string }

func (e irregularDirEntry) Name() string               { return e.name }
func (e irregularDirEntry) IsDir() bool                { return false }
func (e irregularDirEntry) Type() fs.FileMode          { return fs.ModeIrregular }
func (e irregularDirEntry) Info() (fs.FileInfo, error) { return nil, fs.ErrInvalid }

func TestWorkspaceAncestorInstructionsRejectImportedPolicy(t *testing.T) {
	for _, imported := range []string{"@docs/policy.md", "@POLICY"} {
		t.Run(imported, func(t *testing.T) {
			root := t.TempDir()
			workspaceRoot := filepath.Join(root, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			require.NoError(t, os.WriteFile(
				filepath.Join(root, "AGENTS.md"),
				[]byte("base instructions\n"+imported+"\n"),
				0o600,
			))

			_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
			require.ErrorContains(t, err, "@-imported instruction files")

			spec := &models.EvalSpec{Config: models.Config{
				EngineType: "mock", ModelID: "mock", DisabledSkills: []string{"*"},
			}}
			task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "go"}}
			runner := NewEvalRunner(config.NewEvalConfig(
				spec,
				config.WithSpecDir(t.TempDir()),
				config.WithWorkspaceRoot(workspaceRoot),
			), execution.NewMockEngine("mock"))
			_, err = runner.taskCacheKey(spec, task)
			require.ErrorContains(t, err, "@-imported instruction files")
		})
	}
}

func TestWorkspaceRootAncestorSettingsInstructionsHonorLocalOverride(t *testing.T) {
	tests := []struct {
		name     string
		local    string
		included bool
	}{
		{
			name:     "empty list clears checked-in directories",
			local:    `{"instructionDirectories":[]}`,
			included: false,
		},
		{
			name:     "omitted key inherits checked-in directories",
			local:    `{"editor":"vscode"}`,
			included: true,
		},
		{
			name:     "null key inherits checked-in directories",
			local:    `{"instructionDirectories":null}`,
			included: true,
		},
		{
			name:     "wrong-case key inherits checked-in directories",
			local:    `{"InstructionDirectories":[]}`,
			included: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			workspaceRoot := filepath.Join(root, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			writeAncestorInstructionFile(t, root, filepath.Join(".github", "copilot", "settings.json"),
				`{"instructionDirectories":["vendor/rules"]}`)
			writeAncestorInstructionFile(t, root, filepath.Join(".github", "copilot", "settings.local.json"), tc.local)
			writeAncestorInstructionFile(t, root, filepath.Join("vendor", "rules", "policy.instructions.md"), "policy")

			files, err := loadWorkspaceAncestorInstructions(workspaceRoot)
			require.NoError(t, err)
			require.Equal(t, tc.included, len(settingsInstructionContents(files)) > 0)
		})
	}
}

func TestWorkspaceRootAncestorSettingsNormalizeDiscoveryDirectories(t *testing.T) {
	for _, configured := range []string{"./policies", "policies/", " policies "} {
		t.Run(configured, func(t *testing.T) {
			root := t.TempDir()
			workspaceRoot := filepath.Join(root, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			writeAncestorInstructionFile(
				t,
				root,
				filepath.Join(".github", "copilot", "settings.json"),
				`{"instructionDirectories":["`+configured+`"]}`,
			)
			writeAncestorInstructionFile(
				t,
				root,
				filepath.Join("policies", "policy.instructions.md"),
				"policy",
			)

			files, err := loadWorkspaceAncestorInstructions(workspaceRoot)
			require.NoError(t, err)
			contents := settingsInstructionContents(files)
			require.Len(t, contents, 1)
			require.Regexp(t, `^sha256:[0-9a-f]{64}$`, contents[0])
		})
	}
}

func TestWorkspaceAncestorSettingsAndNonInstructionFilesAreHashedWithoutImportScanning(t *testing.T) {
	for _, rel := range []string{
		filepath.Join(".claude", "settings.json"),
		filepath.Join(".github", "hooks", "hook.json"),
		filepath.Join(".github", "agents", "reviewer.md"),
		filepath.Join(".github", "skills", "helper", "SKILL.md"),
	} {
		t.Run(rel, func(t *testing.T) {
			root := t.TempDir()
			workspaceRoot := filepath.Join(root, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			writeAncestorInstructionFile(t, root, rel, "@POLICY\n")

			_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
			require.NoError(t, err)
		})
	}
}

func TestWorkspaceAncestorInstructionsBoundStandaloneImportToken(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "AGENTS.md"),
		[]byte("@"+strings.Repeat("p", maxInstructionImportBytes+1)),
		0o600,
	))

	_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
	require.ErrorContains(t, err, "import token exceeds")
}

func TestWorkspaceAncestorInstructionsRejectImportAfterLongerFence(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "AGENTS.md"),
		[]byte("````md\n```\n````\n@POLICY\n"),
		0o600,
	))

	_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
	require.ErrorContains(t, err, "@-imported instruction files")
}

func TestWorkspaceRootAncestorSettingsApplyDiscoveryOverridesIndependently(t *testing.T) {
	keys := []string{"instructionDirectories", "hookDirectories", "agentDirectories", "skillDirectories"}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			root := t.TempDir()
			workspaceRoot := filepath.Join(root, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			basePath := strings.ReplaceAll(key, "Directories", "-base")
			baseSettings := map[string]any{}
			localSettings := map[string]any{}
			baseSettings[key] = []string{basePath}
			localSettings[key] = []string{}
			base, err := json.Marshal(baseSettings)
			require.NoError(t, err)
			local, err := json.Marshal(localSettings)
			require.NoError(t, err)
			writeAncestorInstructionFile(t, root, filepath.Join(".github", "copilot", "settings.json"), string(base))
			writeAncestorInstructionFile(t, root, filepath.Join(".github", "copilot", "settings.local.json"), string(local))
			writeAncestorInstructionFile(t, root, filepath.Join(basePath, "input.json"), "base")

			files, err := loadWorkspaceAncestorInstructions(workspaceRoot)
			require.NoError(t, err)
			require.NotContains(t, settingsInstructionContents(files), "base")
		})
	}
}

func TestWorkspaceAncestorSettingsInstructionsRejectEscapingDirectory(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "checkout")
	workspaceRoot := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	writeAncestorInstructionFile(t, root, filepath.Join(".github", "copilot", "settings.json"),
		`{"instructionDirectories":["../outside"]}`)
	writeAncestorInstructionFile(t, parent, filepath.Join("outside", "secret.instructions.md"), "outside policy")

	_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
	require.ErrorContains(t, err, "escapes ancestor")
}

func TestResolveWorkspaceSettingsInstructionDirectoryRejectsRootedAndVolumePaths(t *testing.T) {
	ancestor := t.TempDir()
	canonicalAncestor, err := filepath.EvalSymlinks(ancestor)
	require.NoError(t, err)

	for _, path := range []string{"/rules", `\rules`, "C:rules"} {
		t.Run(path, func(t *testing.T) {
			_, _, err := resolveWorkspaceSettingsInstructionDirectory(ancestor, canonicalAncestor, path)
			require.ErrorContains(t, err, "configured workspace instruction directory")
		})
	}
}

func TestWorkspaceAncestorSettingsInstructionsRejectMalformedConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
	}{
		{name: "invalid JSON", content: "{"},
		{name: "wrong instruction type", content: `{"instructionDirectories":"vendor/rules"}`},
		{name: "wrong hook type", content: `{"hookDirectories":"vendor/hooks"}`},
		{name: "wrong agent type", content: `{"agentDirectories":"vendor/agents"}`},
		{name: "wrong skill type", content: `{"skillDirectories":"vendor/skills"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			workspaceRoot := filepath.Join(root, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			writeAncestorInstructionFile(t, root, filepath.Join(".github", "copilot", "settings.json"), tc.content)

			_, err := loadWorkspaceAncestorInstructions(workspaceRoot)
			require.ErrorContains(t, err, "parsing workspace ancestor settings")
		})
	}
}

func TestWorkspaceAncestorSettingsRejectsAbsoluteDiscoveryDirectories(t *testing.T) {
	for _, key := range []string{
		"hookDirectories",
		"agentDirectories",
		"skillDirectories",
	} {
		t.Run(key, func(t *testing.T) {
			root := t.TempDir()
			workspaceRoot := filepath.Join(root, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			content, err := json.Marshal(map[string]any{key: []string{filepath.Join(t.TempDir(), "absolute")}})
			require.NoError(t, err)
			writeAncestorInstructionFile(t, root, filepath.Join(".github", "copilot", "settings.json"), string(content))

			_, err = loadWorkspaceAncestorInstructions(workspaceRoot)
			require.ErrorContains(t, err, "is absolute")
		})
	}
}

func TestRunBenchmark_AbsoluteSettingsInstructionDirectoryBypassesCache(t *testing.T) {
	parent := t.TempDir()
	workspaceRoot := filepath.Join(parent, "checkout", "workspaces")
	externalDir := filepath.Join(parent, "external-rules")
	specDir := filepath.Join(parent, "suite")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	require.NoError(t, os.MkdirAll(externalDir, 0o755))
	require.NoError(t, os.MkdirAll(specDir, 0o755))

	policyPath := filepath.Join(externalDir, "policy.instructions.md")
	require.NoError(t, os.WriteFile(policyPath, []byte("policy v1"), 0o600))
	settings, err := json.Marshal(map[string]any{"instructionDirectories": []string{externalDir}})
	require.NoError(t, err)
	writeAncestorInstructionFile(t, filepath.Dir(workspaceRoot),
		filepath.Join(".github", "copilot", "settings.json"), string(settings))
	require.NoError(t, os.WriteFile(
		filepath.Join(specDir, "task.yaml"),
		[]byte("id: cache-task\nname: Cache task\ninputs:\n  prompt: run\n"),
		0o600,
	))

	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "absolute-instruction-cache"},
		SkillName:    "example",
		Tasks:        []string{"task.yaml"},
		Config: models.Config{
			EngineType: "mock", ModelID: "mock", TrialsPerTask: 1, TimeoutSec: 30,
			DisabledSkills: []string{"*"},
		},
	}
	engine := &hookCacheEngine{AgentEngine: execution.NewMockEngine("mock")}
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })
	resultCache := cache.New(t.TempDir())
	cfg := config.NewEvalConfig(
		spec,
		config.WithSpecDir(specDir),
		config.WithFixtureDir(specDir),
		config.WithWorkspaceRoot(workspaceRoot),
	)
	runner := NewEvalRunner(cfg, engine, WithCache(resultCache), WithSkipGraders())

	first, err := runner.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.False(t, first.TestOutcomes[0].Cached)
	require.Equal(t, 1, engine.calls)

	require.NoError(t, os.WriteFile(policyPath, []byte("policy v2"), 0o600))
	second, err := runner.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.False(t, second.TestOutcomes[0].Cached)
	require.Equal(t, 2, engine.calls)
}

func writeAncestorInstructionFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func settingsInstructionContents(files []cache.ConsumedFile) []string {
	var contents []string
	for _, file := range files {
		if strings.Contains(file.Path, "/settings-") {
			contents = append(contents, string(file.Content))
		}
	}
	return contents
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

func TestTaskCacheKeyAgentTreeChangesWithoutSkills(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agents")
	require.NoError(t, os.MkdirAll(agentDir, 0o755))
	agentFile := filepath.Join(agentDir, "helper.agent.md")
	require.NoError(t, os.WriteFile(agentFile, []byte("name: helper\nbody: v1\n"), 0o644))
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "mock", ModelID: "mock", TimeoutSec: 30, AgentPaths: models.AgentPathList{"agents"},
		DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), execution.NewMockEngine("mock"))

	first, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(agentFile, []byte("name: helper\nbody: v2\n"), 0o644))
	second, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.NotEqual(t, first, second)
}

func TestTaskCacheInputsRejectSDKTrimmedAgentDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows path handling does not preserve trailing directory spaces")
	}

	root := t.TempDir()
	plain := filepath.Join(root, "agents")
	space := plain + " "
	require.NoError(t, os.Mkdir(plain, 0o755))
	require.NoError(t, os.Mkdir(space, 0o755))

	for _, tt := range []struct {
		name    string
		specDir string
		path    string
	}{
		{name: "raw trailing whitespace", specDir: root, path: "agents "},
		{name: "resolved trailing whitespace", specDir: space, path: "."},
		{name: "absolute cleaned trailing whitespace", specDir: root, path: space + string(filepath.Separator) + "."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec := &models.EvalSpec{Config: models.Config{
				EngineType: "copilot-sdk", ModelID: "gpt-5", TimeoutSec: 30,
				AgentPaths: models.AgentPathList{tt.path},
			}}
			task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}
			runner := NewEvalRunner(
				config.NewEvalConfig(spec, config.WithSpecDir(tt.specDir)),
				execution.NewMockEngine("gpt-5"),
				WithCache(cache.New(t.TempDir())),
			)

			require.False(t, runner.taskCacheEligible(spec, task))
			_, err := runner.taskCacheKey(spec, task)
			require.ErrorContains(t, err, "leading or trailing whitespace")
			_, err = runner.buildExecutionRequest(task)
			require.ErrorContains(t, err, "leading or trailing whitespace")
		})
	}
}

func TestTaskCacheKeyExcludesRunOutputsInsideAgentTree(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agents")
	require.NoError(t, os.MkdirAll(agentDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentDir, "helper.agent.md"), []byte("profile"), 0o644))
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "mock", ModelID: "mock", TimeoutSec: 30, AgentPaths: models.AgentPathList{"agents"},
		DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}
	outputDir := filepath.Join(agentDir, "results")
	cacheStore := cache.New(filepath.Join(agentDir, "cache"))
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir), config.WithOutputPath(filepath.Join(outputDir, "out.json"))),
		execution.NewMockEngine("mock"), WithCache(cacheStore))
	cacheStore.ExcludeRunOutputs(cache.ExcludeEntry{Dir: outputDir, NamePattern: "generated-*"})

	first, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(outputDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "generated-1.json"), []byte("run"), 0o644))
	second, err := runner.taskCacheKey(spec, task)
	require.NoError(t, err)
	require.Equal(t, first, second)
}

func TestTaskCacheEligible_InspectsEffectiveAgentModels(t *testing.T) {
	tests := []struct {
		name      string
		filename  string
		content   string
		taskPaths *models.AgentPathList
		cacheable bool
	}{
		{
			name:      "dynamic auto",
			filename:  "helper.agent.md",
			content:   "---\nname: helper\ndescription: helper\nmodel: auto\n---\nbody",
			cacheable: false,
		},
		{
			name:      "dynamic hydrafusion",
			filename:  "helper.agent.md",
			content:   "---\nname: helper\nmodel: hydrafusion\n---\nbody",
			cacheable: false,
		},
		{
			name:      "dynamic case and CRLF with BOM",
			filename:  "helper.agent.md",
			content:   "\ufeff---\r\nname: helper\r\nmodel: AUTO\r\n---\r\nbody",
			cacheable: false,
		},
		{
			name:      "sequence model fallback",
			filename:  "helper.agent.md",
			content:   "---\nname: helper\nmodel: [gpt-5, claude-sonnet]\n---\nbody",
			cacheable: false,
		},
		{
			name:      "merged dynamic model",
			filename:  "helper.agent.md",
			content:   "---\nselection: &selection\n  model: auto\n<<: *selection\n---\nbody",
			cacheable: false,
		},
		{
			name:      "malformed frontmatter",
			filename:  "helper.agent.md",
			content:   "---\nname: [\n---\nbody",
			cacheable: false,
		},
		{
			name:      "nonmapping frontmatter",
			filename:  "helper.agent.md",
			content:   "---\n- auto\n---\nbody",
			cacheable: false,
		},
		{
			name:      "unconfigured model inherits parent",
			filename:  "helper.agent.md",
			content:   "---\nname: helper\ndescription: helper\n---\nbody",
			cacheable: true,
		},
		{
			name:      "pinned model",
			filename:  "helper.agent.md",
			content:   "---\nname: helper\nmodel: claude-sonnet-4\n---\nbody",
			cacheable: true,
		},
		{
			name:      "plain markdown dynamic model",
			filename:  "reviewer.md",
			content:   "---\nmodel: auto\n---\nbody",
			cacheable: false,
		},
		{
			name:      "markdown suffix is case insensitive",
			filename:  "REVIEWER.MD",
			content:   "---\nmodel: auto\n---\nbody",
			cacheable: false,
		},
		{
			name:      "markdown without frontmatter ignored",
			filename:  "README.md",
			content:   "# Read me\nmodel: auto",
			cacheable: true,
		},
		{
			name:      "non markdown ignored",
			filename:  "notes.txt",
			content:   "---\nmodel: auto\n---\nbody",
			cacheable: true,
		},
		{
			name:      "task clears eval agent directories",
			filename:  "helper.agent.md",
			content:   "---\nname: helper\nmodel: auto\n---\nbody",
			taskPaths: agentPathList(),
			cacheable: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			agentDir := filepath.Join(dir, "agents")
			require.NoError(t, os.MkdirAll(agentDir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(agentDir, tt.filename), []byte(tt.content), 0o644))
			spec := &models.EvalSpec{Config: models.Config{
				EngineType: "copilot-sdk", ModelID: "gpt-5", TimeoutSec: 30, TrialsPerTask: 1,
				AgentPaths: models.AgentPathList{"agents"}, DisabledSkills: []string{"*"},
			}}
			task := &models.TestCase{
				TestID: "task", DisplayName: "Task", AgentPaths: tt.taskPaths,
				Stimulus: models.TaskStimulus{Message: "hello"},
			}
			runner := NewEvalRunner(
				config.NewEvalConfig(spec, config.WithSpecDir(dir)),
				execution.NewMockEngine("gpt-5"),
				WithCache(cache.New(t.TempDir())),
			)

			require.Equal(t, tt.cacheable, runner.taskCacheEligible(spec, task))
		})
	}
}

func TestRunTest_DynamicHelperModelAlwaysExecutes(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agents")
	require.NoError(t, os.MkdirAll(agentDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(agentDir, "reviewer.md"),
		[]byte("---\nname: helper\ndescription: helper\nmodel: auto\n---\nbody"),
		0o644,
	))
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "copilot-sdk", ModelID: "gpt-5", TimeoutSec: 30, TrialsPerTask: 1,
		AgentPaths: models.AgentPathList{"agents"}, DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{
		TestID: "task", DisplayName: "Task", Stimulus: models.TaskStimulus{Message: "hello"},
	}
	engine := &captureCacheEngine{MockEngine: execution.NewMockEngine("gpt-5")}
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })
	runner := NewEvalRunner(
		config.NewEvalConfig(spec, config.WithSpecDir(dir)),
		engine,
		WithCache(cache.New(t.TempDir())),
	)

	for i := 0; i < 2; i++ {
		outcome, cached := runner.runTest(t.Context(), task, 1, 1)
		require.Equal(t, models.StatusPassed, outcome.Status)
		require.False(t, cached)
	}
	require.Len(t, engine.requests, 2)
}

func TestInspectAgentFile_RejectsNonRegularProfile(t *testing.T) {
	path := t.TempDir()
	info, err := os.Stat(path)
	require.NoError(t, err)

	safe, err := inspectAgentFile(path, "reviewer.md", info)
	require.NoError(t, err)
	require.False(t, safe)
}

func TestTaskCacheEligible_RejectsNonRegularNonProfileRoot(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "agent.pipe")
	makeAgentFIFO(t, fifo)
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "copilot-sdk", ModelID: "gpt-5", TimeoutSec: 30, TrialsPerTask: 1,
		AgentPaths: models.AgentPathList{"agent.pipe"}, DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}
	runner := NewEvalRunner(
		config.NewEvalConfig(spec, config.WithSpecDir(dir)),
		execution.NewMockEngine("gpt-5"),
		WithCache(cache.New(t.TempDir())),
	)

	require.False(t, runner.taskCacheEligible(spec, task))
}

func TestInspectAgentDirectory_RejectsProfileSymlinkToDirectory(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	require.NoError(t, os.Mkdir(target, 0o755))
	profile := filepath.Join(root, "reviewer.md")
	if err := os.Symlink(target, profile); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	safe, err := inspectAgentDirectory(profile)
	require.NoError(t, err)
	require.False(t, safe)
}

func TestInspectAgentDirectory_HandlesDanglingSymlinks(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "missing")
	notes := filepath.Join(root, "notes.txt")
	helper := filepath.Join(root, "helper.agent.md")
	if err := os.Symlink(target, notes); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	safe, err := inspectAgentDirectory(root)
	require.NoError(t, err)
	require.True(t, safe, "dangling non-Markdown symlinks do not affect agent discovery")

	require.NoError(t, os.Symlink(target, helper))
	safe, err = inspectAgentDirectory(root)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.False(t, safe, "dangling profile symlinks fail closed")
}

func TestTaskCacheEligible_RejectsProfileInsideCacheSkippedDirectory(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, "agents", ".git")
	require.NoError(t, os.MkdirAll(gitDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(gitDir, "helper.md"),
		[]byte("---\nname: helper\nmodel: claude-sonnet-4\n---\nbody"),
		0o644,
	))
	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "copilot-sdk", ModelID: "gpt-5", TimeoutSec: 30, TrialsPerTask: 1,
		AgentPaths: models.AgentPathList{"agents"}, DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}
	runner := NewEvalRunner(
		config.NewEvalConfig(spec, config.WithSpecDir(dir)),
		execution.NewMockEngine("gpt-5"),
		WithCache(cache.New(t.TempDir())),
	)

	require.False(t, runner.taskCacheEligible(spec, task))
}

func TestTaskCacheEligible_InspectsRunOutputsInAgentDirectories(t *testing.T) {
	for _, tt := range []struct {
		name       string
		helperPath string
		cacheable  bool
	}{
		{name: "ordinary artifact", cacheable: true},
		{
			name:       "excluded entry helper profile",
			helperPath: "generated-output.agent.md",
			cacheable:  false,
		},
		{
			name:       "helper profile inside excluded path",
			helperPath: filepath.Join("result-cache", "helper.agent.md"),
			cacheable:  false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			agentDir := filepath.Join(dir, "agents")
			cacheDir := filepath.Join(agentDir, "result-cache")
			require.NoError(t, os.MkdirAll(cacheDir, 0o755))
			require.NoError(t, os.WriteFile(
				filepath.Join(cacheDir, "results.json"),
				[]byte(`{"status":"passed"}`),
				0o644,
			))
			if tt.helperPath != "" {
				require.NoError(t, os.WriteFile(
					filepath.Join(agentDir, tt.helperPath),
					[]byte("---\nname: generated-output\nmodel: claude-sonnet-4\n---\nbody"),
					0o644,
				))
			}
			spec := &models.EvalSpec{Config: models.Config{
				EngineType: "copilot-sdk", ModelID: "gpt-5", TimeoutSec: 30, TrialsPerTask: 1,
				AgentPaths: models.AgentPathList{"agents"}, DisabledSkills: []string{"*"},
			}}
			task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}
			store := cache.New(cacheDir)
			store.ExcludeRunOutputs(cache.ExcludeEntry{Dir: agentDir, NamePattern: "generated-*.agent.md"})
			runner := NewEvalRunner(
				config.NewEvalConfig(spec, config.WithSpecDir(dir)),
				execution.NewMockEngine("gpt-5"),
				WithCache(store),
			)

			require.Equal(t, tt.cacheable, runner.taskCacheEligible(spec, task))
		})
	}
}

func TestTaskCacheEligible_RejectsNameExcludedAgentSymlink(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agents")
	require.NoError(t, os.MkdirAll(agentDir, 0o755))
	target := filepath.Join(dir, "pinned.agent.md")
	require.NoError(t, os.WriteFile(
		target,
		[]byte("---\nname: pinned\nmodel: claude-sonnet-4\n---\nbody"),
		0o644,
	))
	if err := os.Symlink(target, filepath.Join(agentDir, "generated-helper.agent.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "copilot-sdk", ModelID: "gpt-5", TimeoutSec: 30, TrialsPerTask: 1,
		AgentPaths: models.AgentPathList{"agents"}, DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}
	store := cache.New(filepath.Join(agentDir, "result-cache"))
	store.ExcludeRunOutputs(cache.ExcludeEntry{Dir: agentDir, NamePattern: "generated-*.agent.md"})
	runner := NewEvalRunner(
		config.NewEvalConfig(spec, config.WithSpecDir(dir)),
		execution.NewMockEngine("gpt-5"),
		WithCache(store),
	)

	require.False(t, runner.taskCacheEligible(spec, task))
}

func TestTaskCacheEligible_RejectsProfileInsideNameExcludedDirectorySymlink(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agents")
	externalDir := filepath.Join(dir, "external")
	require.NoError(t, os.MkdirAll(agentDir, 0o755))
	require.NoError(t, os.MkdirAll(externalDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(externalDir, "helper.agent.md"),
		[]byte("---\nname: pinned\nmodel: claude-sonnet-4\n---\nbody"),
		0o644,
	))
	if err := os.Symlink(externalDir, filepath.Join(agentDir, "generated-output")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	spec := &models.EvalSpec{Config: models.Config{
		EngineType: "copilot-sdk", ModelID: "gpt-5", TimeoutSec: 30, TrialsPerTask: 1,
		AgentPaths: models.AgentPathList{"agents"}, DisabledSkills: []string{"*"},
	}}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}
	store := cache.New(filepath.Join(agentDir, "result-cache"))
	store.ExcludeRunOutputs(cache.ExcludeEntry{Dir: agentDir, NamePattern: "generated-*"})
	runner := NewEvalRunner(
		config.NewEvalConfig(spec, config.WithSpecDir(dir)),
		execution.NewMockEngine("gpt-5"),
		WithCache(store),
	)

	require.False(t, runner.taskCacheEligible(spec, task))
}

func agentPathList(paths ...string) *models.AgentPathList {
	result := models.AgentPathList(paths)
	return &result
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
