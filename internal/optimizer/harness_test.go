package optimizer

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

const exampleDir = "../../examples/optimizer"

func copySuite(t *testing.T) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "suite")
	require.NoError(t, os.CopyFS(dst, os.DirFS(exampleDir)))
	return dst
}

func mockFactory(cfg models.Config) (execution.AgentEngine, error) {
	return execution.NewMockEngine(cfg.ModelID), nil
}

func harnessConfig(t *testing.T, suite string, adapter Adapter) Config {
	t.Helper()
	pin, err := PinSuite(SuiteOptions{
		SpecPath:          filepath.Join(suite, "eval.yaml"),
		Target:            TargetContextOverlay,
		OptimizationTags:  []string{"optimization"},
		QualificationTags: []string{"qualification"},
		WazaVersion:       "test",
	})
	require.NoError(t, err)
	seed, err := LoadSeed(filepath.Join(suite, "seed"), TargetContextOverlay)
	require.NoError(t, err)
	out := filepath.Join(t.TempDir(), "out")
	return Config{
		Adapter: adapter, Pin: pin, Target: TargetContextOverlay, Seed: seed, OutputDir: out,
		Evaluator: &HarnessEvaluator{Pin: pin, Target: TargetContextOverlay, EngineFactory: mockFactory, OutputDir: out, WazaVersion: "test"},
	}
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		tree[p] = string(data)
		return err
	}))
	return tree
}

func TestSuitePinExcludesOptimizerOutputFromWorkspaceDiscoveryDigest(t *testing.T) {
	root := t.TempDir()
	suite := filepath.Join(root, "suite")
	require.NoError(t, os.CopyFS(suite, os.DirFS(exampleDir)))
	workspaceRoot := filepath.Join(root, "workspaces")
	hookRoot := filepath.Join(root, "vendor", "hooks")
	outputDir := filepath.Join(hookRoot, "optimizer-output")
	require.NoError(t, os.MkdirAll(hookRoot, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".github", "copilot"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, ".github", "copilot", "settings.json"),
		[]byte(`{"hookDirectories":["vendor/hooks"]}`),
		0o600,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(hookRoot, "policy.json"),
		[]byte(`{"command":"hook"}`),
		0o600,
	))
	pin, err := PinSuite(SuiteOptions{
		SpecPath:          filepath.Join(suite, "eval.yaml"),
		WorkspaceRoot:     workspaceRoot,
		Target:            TargetContextOverlay,
		OptimizationTags:  []string{"optimization"},
		QualificationTags: []string{"qualification"},
		ExcludeDirs:       []string{outputDir},
		WazaVersion:       "test",
	})
	require.NoError(t, err)

	require.NoError(t, os.MkdirAll(outputDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(outputDir, "candidate.json"),
		[]byte(`{"candidate":1}`),
		0o600,
	))
	require.NoError(t, pin.Verify([]string{outputDir}))

	require.NoError(t, os.WriteFile(
		filepath.Join(hookRoot, "policy.json"),
		[]byte(`{"command":"changed"}`),
		0o600,
	))
	require.ErrorContains(t, pin.Verify([]string{outputDir}), "suite_changed")
}

func TestHarnessEndToEndAccepted(t *testing.T) {
	suite := copySuite(t)
	before := readTree(t, suite)
	fake, err := LoadFakeScript(filepath.Join(suite, "fake-script.json"))
	require.NoError(t, err)
	cfg := harnessConfig(t, suite, fake)

	r, err := Run(context.Background(), cfg)
	require.NoError(t, err)
	require.Equal(t, OutcomeAccepted, r.Outcome, r.Failure)
	require.Equal(t, 0.5, *r.Qualification.SeedScore)
	require.Equal(t, 1.0, *r.Qualification.CandidateScore)
	require.Equal(t, before, readTree(t, suite), "the suite and fixtures are never modified")

	for _, ev := range r.Evaluations {
		require.NotNil(t, ev.Evidence, "every evaluation writes harness evidence")
		data, err := os.ReadFile(filepath.Join(cfg.OutputDir, ev.Evidence.Path))
		require.NoError(t, err)
		var outcome models.EvaluationOutcome
		require.NoError(t, json.Unmarshal(data, &outcome))
		split := cfg.Pin.Optimization
		if ev.Split == SplitQualification {
			split = cfg.Pin.Qualification
		}
		require.Len(t, outcome.TestOutcomes, len(split.TestIDs))
	}
	best := filepath.Join(cfg.OutputDir, "candidates", strings.TrimPrefix(r.BestCandidateID, "sha256:")[:16], "style-guide.md")
	require.FileExists(t, best)
	validateReportSchema(t, cfg.OutputDir)

	for _, req := range fake.Requests() {
		data, err := json.Marshal(req)
		require.NoError(t, err)
		for _, id := range cfg.Pin.Qualification.TestIDs {
			require.NotContains(t, string(data), id, "qualification tasks never reach the adapter")
		}
	}
}

func TestHarnessRejectsWorkspaceAncestorInstructionDrift(t *testing.T) {
	fixtureRoot, err := filepath.Abs(exampleDir)
	require.NoError(t, err)
	t.Chdir(t.TempDir())
	tests := []struct {
		name   string
		mutate func(t *testing.T, root string)
	}{
		{
			name: "edited AGENTS",
			mutate: func(t *testing.T, root string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("rule v2"), 0o600))
			},
		},
		{
			name: "added copilot instructions",
			mutate: func(t *testing.T, root string) {
				t.Helper()
				githubDir := filepath.Join(root, ".github")
				require.NoError(t, os.MkdirAll(githubDir, 0o755))
				require.NoError(t, os.WriteFile(
					filepath.Join(githubDir, "copilot-instructions.md"),
					[]byte("new rule"),
					0o600,
				))
			},
		},
		{
			name: "added agents skill",
			mutate: func(t *testing.T, root string) {
				t.Helper()
				path := filepath.Join(root, ".agents", "skills", "helper", "SKILL.md")
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte("helper v2"), 0o600))
			},
		},
		{
			name: "added claude instructions",
			mutate: func(t *testing.T, root string) {
				t.Helper()
				path := filepath.Join(root, ".claude", "CLAUDE.md")
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte("claude rule"), 0o600))
			},
		},
		{
			name: "added claude settings",
			mutate: func(t *testing.T, root string) {
				t.Helper()
				path := filepath.Join(root, ".claude", "settings.json")
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(`{"editor":"new"}`), 0o600))
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			suite := filepath.Join(parent, "suite")
			require.NoError(t, os.CopyFS(suite, os.DirFS(fixtureRoot)))
			workspaceRoot := filepath.Join(parent, "workspaces")
			require.NoError(t, os.Mkdir(workspaceRoot, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(parent, "AGENTS.md"), []byte("rule v1"), 0o600))

			pin, err := PinSuite(SuiteOptions{
				SpecPath:          filepath.Join(suite, "eval.yaml"),
				WorkspaceRoot:     workspaceRoot,
				Target:            TargetContextOverlay,
				OptimizationTags:  []string{"optimization"},
				QualificationTags: []string{"qualification"},
			})
			require.NoError(t, err)
			require.NoError(t, pin.Verify(nil))

			tc.mutate(t, parent)
			require.ErrorContains(t, pin.Verify(nil), "workspace ancestor instructions changed")

			factoryCalled := false
			h := HarnessEvaluator{
				Pin:           pin,
				Target:        TargetContextOverlay,
				WorkspaceRoot: workspaceRoot,
				OutputDir:     filepath.Join(parent, "out"),
				EngineFactory: func(models.Config) (execution.AgentEngine, error) {
					factoryCalled = true
					return execution.NewMockEngine("mock"), nil
				},
			}

			ev := h.Evaluate(t.Context(), EvaluateRequest{Split: pin.Optimization})
			require.Equal(t, CategorySuiteChanged, ev.State)
			require.False(t, factoryCalled)
		})
	}
}

func TestPinSuiteRejectsImportedWorkspaceInstructions(t *testing.T) {
	for _, imported := range []string{"@docs/policy.md", "@POLICY"} {
		t.Run(imported, func(t *testing.T) {
			parent := t.TempDir()
			suite := filepath.Join(parent, "suite")
			require.NoError(t, os.CopyFS(suite, os.DirFS(exampleDir)))
			workspaceRoot := filepath.Join(parent, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			require.NoError(t, os.WriteFile(
				filepath.Join(parent, "AGENTS.md"),
				[]byte(imported+"\n"),
				0o600,
			))

			_, err := PinSuite(SuiteOptions{
				SpecPath:          filepath.Join(suite, "eval.yaml"),
				WorkspaceRoot:     workspaceRoot,
				Target:            TargetContextOverlay,
				OptimizationTags:  []string{"optimization"},
				QualificationTags: []string{"qualification"},
			})
			require.ErrorContains(t, err, "@-imported instruction files")
			require.Equal(t, CategoryInvalidSuite, CategoryOf(err))
		})
	}
}

func TestHarnessRejectsSettingsInstructionDirectoryDrift(t *testing.T) {
	parent := t.TempDir()
	suite := filepath.Join(parent, "suite")
	require.NoError(t, os.CopyFS(suite, os.DirFS(exampleDir)))
	workspaceRoot := filepath.Join(parent, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	settingsPath := filepath.Join(parent, ".github", "copilot", "settings.json")
	policyPath := filepath.Join(parent, "vendor", "rules", "policy.instructions.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(settingsPath), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(policyPath), 0o755))
	require.NoError(t, os.WriteFile(settingsPath, []byte(`{"instructionDirectories":["vendor/rules"]}`), 0o600))
	require.NoError(t, os.WriteFile(policyPath, []byte("policy v1"), 0o600))

	pin, err := PinSuite(SuiteOptions{
		SpecPath:          filepath.Join(suite, "eval.yaml"),
		WorkspaceRoot:     workspaceRoot,
		Target:            TargetContextOverlay,
		OptimizationTags:  []string{"optimization"},
		QualificationTags: []string{"qualification"},
	})
	require.NoError(t, err)
	require.NoError(t, pin.Verify(nil))

	require.NoError(t, os.WriteFile(policyPath, []byte("policy v2"), 0o600))
	require.ErrorContains(t, pin.Verify(nil), "workspace ancestor instructions changed")

	factoryCalled := false
	h := HarnessEvaluator{
		Pin:           pin,
		Target:        TargetContextOverlay,
		WorkspaceRoot: workspaceRoot,
		OutputDir:     filepath.Join(parent, "out"),
		EngineFactory: func(models.Config) (execution.AgentEngine, error) {
			factoryCalled = true
			return execution.NewMockEngine("mock"), nil
		},
	}
	ev := h.Evaluate(t.Context(), EvaluateRequest{Split: pin.Optimization})
	require.Equal(t, CategorySuiteChanged, ev.State)
	require.False(t, factoryCalled)
}

func TestHarnessIgnoresUnrelatedFilesInBroadInstructionDirectory(t *testing.T) {
	parent := t.TempDir()
	suite := filepath.Join(parent, "suite")
	require.NoError(t, os.CopyFS(suite, os.DirFS(exampleDir)))
	workspaceRoot := filepath.Join(parent, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	settingsPath := filepath.Join(parent, ".github", "copilot", "settings.json")
	policyPath := filepath.Join(parent, "sub", "policy.instructions.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(settingsPath), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(policyPath), 0o755))
	require.NoError(t, os.WriteFile(settingsPath, []byte(`{"instructionDirectories":["."]}`), 0o600))
	require.NoError(t, os.WriteFile(policyPath, []byte("policy v1"), 0o600))

	pin, err := PinSuite(SuiteOptions{
		SpecPath:          filepath.Join(suite, "eval.yaml"),
		WorkspaceRoot:     workspaceRoot,
		Target:            TargetContextOverlay,
		OptimizationTags:  []string{"optimization"},
		QualificationTags: []string{"qualification"},
	})
	require.NoError(t, err)
	require.NoError(t, pin.Verify(nil))

	require.NoError(t, os.MkdirAll(filepath.Join(parent, "optimizer-output"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(parent, "optimizer-output", "candidate.json"),
		[]byte(`{"candidate":1}`),
		0o600,
	))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "notes.txt"), []byte("unrelated"), 0o600))
	require.NoError(t, pin.Verify(nil))

	require.NoError(t, os.WriteFile(policyPath, []byte("policy v2"), 0o600))
	require.ErrorContains(t, pin.Verify(nil), "workspace ancestor instructions changed")
}

func TestHarnessRejectsRepositoryDiscoveryDirectoryDrift(t *testing.T) {
	tests := []struct {
		name       string
		settings   string
		path       string
		configured bool
	}{
		{name: "configured hook", settings: "hookDirectories", path: filepath.Join("vendor", "hooks", "pre.json"), configured: true},
		{name: "configured agent", settings: "agentDirectories", path: filepath.Join("vendor", "agents", "reviewer.md"), configured: true},
		{name: "configured skill", settings: "skillDirectories", path: filepath.Join("vendor", "skills", "helper", "SKILL.md"), configured: true},
		{name: "conventional hook", path: filepath.Join(".github", "hooks", "hook.json")},
		{name: "conventional agent", path: filepath.Join(".github", "agents", "custom.md")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			suite := filepath.Join(parent, "suite")
			require.NoError(t, os.CopyFS(suite, os.DirFS(exampleDir)))
			workspaceRoot := filepath.Join(parent, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			changedPath := filepath.Join(parent, tc.path)
			require.NoError(t, os.MkdirAll(filepath.Dir(changedPath), 0o755))
			require.NoError(t, os.WriteFile(changedPath, []byte("v1"), 0o600))
			if tc.configured {
				settingsPath := filepath.Join(parent, ".github", "copilot", "settings.json")
				require.NoError(t, os.MkdirAll(filepath.Dir(settingsPath), 0o755))
				data, err := json.Marshal(map[string]any{tc.settings: []string{filepath.Dir(tc.path)}})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(settingsPath, data, 0o600))
			}

			pin, err := PinSuite(SuiteOptions{
				SpecPath:          filepath.Join(suite, "eval.yaml"),
				WorkspaceRoot:     workspaceRoot,
				Target:            TargetContextOverlay,
				OptimizationTags:  []string{"optimization"},
				QualificationTags: []string{"qualification"},
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(changedPath, []byte("v2"), 0o600))
			err = pin.Verify(nil)
			require.ErrorContains(t, err, "workspace ancestor instructions changed")
			require.Equal(t, CategorySuiteChanged, CategoryOf(err))
		})
	}
}

func TestPinSuiteRejectsAbsoluteRepositoryDiscoveryDirectories(t *testing.T) {
	for _, key := range []string{"hookDirectories", "agentDirectories", "skillDirectories"} {
		t.Run(key, func(t *testing.T) {
			parent := t.TempDir()
			suite := filepath.Join(parent, "suite")
			require.NoError(t, os.CopyFS(suite, os.DirFS(exampleDir)))
			workspaceRoot := filepath.Join(parent, "workspaces")
			require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
			settingsPath := filepath.Join(parent, ".github", "copilot", "settings.json")
			require.NoError(t, os.MkdirAll(filepath.Dir(settingsPath), 0o755))
			data, err := json.Marshal(map[string]any{key: []string{filepath.Join(t.TempDir(), "absolute")}})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(settingsPath, data, 0o600))

			_, err = PinSuite(SuiteOptions{
				SpecPath:          filepath.Join(suite, "eval.yaml"),
				WorkspaceRoot:     workspaceRoot,
				Target:            TargetContextOverlay,
				OptimizationTags:  []string{"optimization"},
				QualificationTags: []string{"qualification"},
			})
			require.ErrorContains(t, err, "is absolute")
		})
	}
}

func TestPinSuiteRejectsAbsoluteSettingsInstructionDirectory(t *testing.T) {
	parent := t.TempDir()
	suite := filepath.Join(parent, "suite")
	require.NoError(t, os.CopyFS(suite, os.DirFS(exampleDir)))
	workspaceRoot := filepath.Join(parent, "workspaces")
	externalDir := filepath.Join(parent, "external-rules")
	require.NoError(t, os.Mkdir(workspaceRoot, 0o755))
	require.NoError(t, os.Mkdir(externalDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(externalDir, "policy.instructions.md"),
		[]byte("policy"),
		0o600,
	))
	settingsPath := filepath.Join(parent, ".github", "copilot", "settings.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(settingsPath), 0o755))
	settings, err := json.Marshal(map[string]any{"instructionDirectories": []string{externalDir}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(settingsPath, settings, 0o600))

	_, err = PinSuite(SuiteOptions{
		SpecPath:          filepath.Join(suite, "eval.yaml"),
		WorkspaceRoot:     workspaceRoot,
		Target:            TargetContextOverlay,
		OptimizationTags:  []string{"optimization"},
		QualificationTags: []string{"qualification"},
	})
	require.ErrorContains(t, err, "is absolute")
}

func TestHarnessRejectsClearedWorkspaceRoot(t *testing.T) {
	suite := copySuite(t)
	workspaceRoot := filepath.Join(t.TempDir(), "workspaces")
	require.NoError(t, os.Mkdir(workspaceRoot, 0o755))
	pin, err := PinSuite(SuiteOptions{
		SpecPath:          filepath.Join(suite, "eval.yaml"),
		WorkspaceRoot:     workspaceRoot,
		Target:            TargetContextOverlay,
		OptimizationTags:  []string{"optimization"},
		QualificationTags: []string{"qualification"},
	})
	require.NoError(t, err)

	factoryCalled := false
	h := HarnessEvaluator{
		Pin:       pin,
		Target:    TargetContextOverlay,
		OutputDir: filepath.Join(t.TempDir(), "out"),
		EngineFactory: func(models.Config) (execution.AgentEngine, error) {
			factoryCalled = true
			return execution.NewMockEngine("mock"), nil
		},
	}
	ev := h.Evaluate(t.Context(), EvaluateRequest{Split: pin.Optimization})
	require.Equal(t, CategorySuiteChanged, ev.State)
	require.Contains(t, ev.Error, "workspace root changed")
	require.False(t, factoryCalled)
}

func TestHarnessReportSchemaAcceptsWorkspaceRoot(t *testing.T) {
	suite := copySuite(t)
	workspaceRoot := filepath.Join(t.TempDir(), "workspaces")
	require.NoError(t, os.Mkdir(workspaceRoot, 0o755))
	pin, err := PinSuite(SuiteOptions{
		SpecPath:          filepath.Join(suite, "eval.yaml"),
		WorkspaceRoot:     workspaceRoot,
		Target:            TargetContextOverlay,
		OptimizationTags:  []string{"optimization"},
		QualificationTags: []string{"qualification"},
		WazaVersion:       "test",
	})
	require.NoError(t, err)
	seed, err := LoadSeed(filepath.Join(suite, "seed"), TargetContextOverlay)
	require.NoError(t, err)
	out := filepath.Join(t.TempDir(), "out")
	cfg := Config{
		Adapter:   NewFakeAdapter(),
		Pin:       pin,
		Target:    TargetContextOverlay,
		Seed:      seed,
		OutputDir: out,
		Evaluator: &HarnessEvaluator{
			Pin:           pin,
			Target:        TargetContextOverlay,
			EngineFactory: mockFactory,
			OutputDir:     out,
			WazaVersion:   "test",
			WorkspaceRoot: workspaceRoot,
		},
	}

	_, err = Run(t.Context(), cfg)
	require.NoError(t, err)
	validateReportSchema(t, out)
}

// mutatingAdapter edits a task file before proposing, simulating a suite
// change during a run.
type mutatingAdapter struct {
	*FakeAdapter
	path string
}

func (m *mutatingAdapter) Propose(ctx context.Context, req ProposeRequest) (ProposeResponse, error) {
	data, err := os.ReadFile(m.path)
	if err != nil {
		return ProposeResponse{}, err
	}
	if err := os.WriteFile(m.path, append(data, '\n'), 0o600); err != nil {
		return ProposeResponse{}, err
	}
	return m.FakeAdapter.Propose(ctx, req)
}

func TestHarnessDetectsSuiteChange(t *testing.T) {
	suite := copySuite(t)
	fake, err := LoadFakeScript(filepath.Join(suite, "fake-script.json"))
	require.NoError(t, err)
	cfg := harnessConfig(t, suite, &mutatingAdapter{FakeAdapter: fake, path: filepath.Join(suite, "tasks", "new-command.yaml")})
	r, err := Run(context.Background(), cfg)
	require.NoError(t, err)
	require.Equal(t, OutcomeFailed, r.Outcome)
	require.Equal(t, CategorySuiteChanged, r.Failure.Category)
	require.Equal(t, 1, r.ExitCode())
}

func TestPinSuiteAdmission(t *testing.T) {
	cases := map[string]struct {
		edit     func(t *testing.T, suite string)
		opts     func(*SuiteOptions)
		target   Target
		contains string
	}{
		"hooks":        {edit: appendFile("eval.yaml", "hooks:\n  before_run:\n    - command: echo hi\n"), contains: "hooks"},
		"baseline":     {edit: appendFile("eval.yaml", "baseline: true\n"), contains: "baseline"},
		"overlap":      {opts: func(o *SuiteOptions) { o.QualificationTags = []string{"qualification", "optimization"} }, contains: "both"},
		"empty split":  {opts: func(o *SuiteOptions) { o.QualificationTags = []string{"nope"} }, contains: "no active tasks"},
		"missing tags": {opts: func(o *SuiteOptions) { o.OptimizationTags = nil }, contains: "required"},
		"duplicate id": {edit: replaceInFile("tasks/bug-fix.yaml", "id: bug-fix", "id: deprecation"), contains: "duplicate"},
		"context dir":  {edit: appendFile("tasks/bug-fix.yaml", "context_dir: elsewhere\n"), contains: "context_dir"},
		"context fixture": {edit: replaceInFile("tasks/bug-fix.yaml", "inputs:\n", "inputs:\n  context:\n    fixture: fixtures/style-guide.md\n"),
			contains: "inputs.context.fixture"},
		"eval update snapshots": {edit: replaceInFile("eval.yaml", "graders:\n", "graders:\n  - type: diff\n    name: snap\n    config:\n      update_snapshots: true\n      expected_files:\n        - path: out.md\n          snapshot: snap.md\n"),
			contains: "update_snapshots"},
		"task update snapshots": {edit: appendFile("tasks/bug-fix.yaml", "  - name: snap\n    type: diff\n    config:\n      update_snapshots: true\n      expected_files:\n        - path: out.md\n          snapshot: snap.md\n"),
			contains: "update_snapshots"},
		"checkpoint update snapshots": {edit: appendFile("tasks/bug-fix.yaml", "checkpoints:\n  - after_turn: 1\n    graders:\n      - name: snap\n        type: diff\n        config:\n          update_snapshots: true\n          expected_files:\n            - path: out.md\n              snapshot: snap.md\n"),
			contains: "update_snapshots"},
		"relative schema file": {edit: replaceInFile("eval.yaml", "graders:\n", "graders:\n  - type: json_schema\n    name: shape\n    config:\n      schema_file: judge.json\n"),
			contains: "schema_file"},
		"relative rubric file": {edit: appendFile("tasks/bug-fix.yaml", "  - name: judge\n    type: prompt\n    config:\n      prompt: Grade it.\n      rubric: rubrics/custom.md\n"),
			contains: "rubric"},
		"relative trigger skill": {edit: appendFile("tasks/bug-fix.yaml", "  - name: trigger\n    type: trigger\n    config:\n      skill_path: skill/SKILL.md\n      mode: positive\n"),
			contains: "skill_path"},
		"relative snapshot": {edit: appendFile("tasks/bug-fix.yaml", "  - name: snap\n    type: diff\n    config:\n      expected_files:\n        - path: out.md\n          snapshot: snap.md\n"),
			contains: "snapshot"},
		"external snapshot": {edit: func(t *testing.T, suite string) {
			outside := filepath.Join(filepath.Dir(suite), "snap.md")
			appendFile("tasks/bug-fix.yaml", "  - name: snap\n    type: diff\n    config:\n      context_dir: '"+suite+"'\n      expected_files:\n        - path: out.md\n          snapshot: '"+outside+"'\n")(t, suite)
		}, contains: "outside the pinned"},
		"relative program script": {edit: appendFile("tasks/bug-fix.yaml", "  - name: judge\n    type: program\n    config:\n      command: python3\n      args: [judge.py]\n      timeout: 30\n"),
			contains: "program input"},
		"external program script": {edit: func(t *testing.T, suite string) {
			outside := filepath.Join(filepath.Dir(suite), "judge.py")
			replaceInFile("eval.yaml", "graders:\n", "graders:\n  - type: program\n    name: judge\n    config:\n      command: python3\n      args: ['"+outside+"']\n      timeout: 30\n")(t, suite)
		}, contains: "outside the pinned"},
		"program default timeout": {edit: appendFile("tasks/bug-fix.yaml", "  - name: judge\n    type: program\n    config:\n      command: \"true\"\n"),
			contains: "timeout"},
		"external rubric file": {edit: func(t *testing.T, suite string) {
			outside := filepath.Join(filepath.Dir(suite), "rubric.md")
			appendFile("tasks/bug-fix.yaml", "  - name: judge\n    type: prompt\n    config:\n      prompt: Grade it.\n      rubric: '"+outside+"'\n")(t, suite)
		}, contains: "outside the pinned"},
		"external task file": {edit: func(t *testing.T, suite string) {
			shared := filepath.Join(filepath.Dir(suite), "shared")
			require.NoError(t, os.MkdirAll(shared, 0o755))
			data, err := os.ReadFile(filepath.Join(suite, "tasks", "bug-fix.yaml"))
			require.NoError(t, err)
			require.NoError(t, os.Remove(filepath.Join(suite, "tasks", "bug-fix.yaml")))
			require.NoError(t, os.WriteFile(filepath.Join(shared, "bug-fix.yaml"), data, 0o600))
			replaceInFile("eval.yaml", "  - \"tasks/*.yaml\"\n", "  - \"tasks/*.yaml\"\n  - \"../shared/*.yaml\"\n")(t, suite)
		}, contains: "outside the suite directory"},
		"parent path": {edit: replaceInFile("tasks/bug-fix.yaml", "    - path: style-guide.md", "    - path: ../outside.md"), contains: "outside the pinned"},
		"symlink": {edit: func(t *testing.T, suite string) {
			require.NoError(t, os.Symlink(filepath.Join(suite, "eval.yaml"), filepath.Join(suite, "link.yaml")))
		}, contains: "symlink"},
		"disabled skills": {edit: replaceInFile("eval.yaml", "  model: mock\n", "  model: mock\n  disabled_skills: [\"*\"]\n"),
			target: TargetSkillDirectory, contains: "disabled_skills"},
		"disabled candidate dir": {edit: replaceInFile("eval.yaml", "  model: mock\n", "  model: mock\n  disabled_skills: [\"skill\"]\n"),
			target: TargetSkillDirectory, contains: "disabled_skills"},
		"retrying suite": {edit: replaceInFile("eval.yaml", "  model: mock\n", "  model: mock\n  max_attempts: 2\n"), contains: "max_attempts"},
		"repos on skill target": {edit: replaceInFile("tasks/bug-fix.yaml", "inputs:\n", "inputs:\n  repos:\n    - type: worktree\n      source: repo\n      dest: repo\n"),
			target: TargetSkillDirectory, contains: "inputs.repos"},
		"relative task context_dir": {edit: replaceInFile("tasks/bug-fix.yaml", "inputs:\n", "context_dir: fixtures\ninputs:\n"),
			target: TargetSkillDirectory, contains: "relative context_dir"},
		"external task context_dir": {edit: func(t *testing.T, suite string) {
			outside := filepath.Join(filepath.Dir(suite), "elsewhere")
			require.NoError(t, os.MkdirAll(outside, 0o755))
			replaceInFile("tasks/bug-fix.yaml", "inputs:\n", "context_dir: '"+outside+"'\ninputs:\n")(t, suite)
		}, target: TargetSkillDirectory, contains: "outside the pinned"},
		"ambient skill": {edit: func(t *testing.T, _ string) {
			cwd := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(cwd, "SKILL.md"), []byte("---\nname: release-notes-writer\n---\nAmbient.\n"), 0o600))
			t.Chdir(cwd)
		}, target: TargetSkillDirectory, contains: "discoverable from the working directory"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			suite := copySuite(t)
			if tc.edit != nil {
				tc.edit(t, suite)
			}
			target := tc.target
			if target == "" {
				target = TargetContextOverlay
			}
			opts := SuiteOptions{SpecPath: filepath.Join(suite, "eval.yaml"), Target: target,
				OptimizationTags: []string{"optimization"}, QualificationTags: []string{"qualification"}}
			if tc.opts != nil {
				tc.opts(&opts)
			}
			_, err := PinSuite(opts)
			require.ErrorContains(t, err, tc.contains)
		})
	}
}

func appendFile(rel, text string) func(*testing.T, string) {
	return func(t *testing.T, suite string) {
		p := filepath.Join(suite, rel)
		data, err := os.ReadFile(p)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p, append(data, []byte(text)...), 0o600))
	}
}

func replaceInFile(rel, old, repl string) func(*testing.T, string) {
	return func(t *testing.T, suite string) {
		p := filepath.Join(suite, rel)
		data, err := os.ReadFile(p)
		require.NoError(t, err)
		// Windows checkouts may use CRLF line endings.
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		require.Contains(t, text, old, "edit anchor missing from %s", rel)
		require.NoError(t, os.WriteFile(p, []byte(strings.Replace(text, old, repl, 1)), 0o600))
	}
}

// skillEchoEngine answers with the candidate SKILL.md it was given, so a
// skill-directory candidate changes the score.
type skillEchoEngine struct{ *execution.MockEngine }

func (e skillEchoEngine) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	resp, err := e.MockEngine.Execute(ctx, req)
	if err != nil || len(req.SkillPaths) == 0 {
		return resp, err
	}
	data, readErr := os.ReadFile(filepath.Join(req.SkillPaths[0], "SKILL.md"))
	if readErr != nil {
		return nil, readErr
	}
	resp.FinalOutput = string(data)
	return resp, nil
}

func skillTargetSuite(t *testing.T) (*SuitePin, []FileContent) {
	t.Helper()
	suite := copySuite(t)
	require.NoError(t, os.RemoveAll(filepath.Join(suite, "fixtures")))
	for _, f := range []string{"breaking-change", "bug-fix", "deprecation", "new-command", "security-fix"} {
		replaceInFile("tasks/"+f+".yaml", "  files:\n    - path: style-guide.md\n", "")(t, suite)
	}
	seedDir := filepath.Join(t.TempDir(), "skill")
	require.NoError(t, os.MkdirAll(seedDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(seedDir, "SKILL.md"), []byte("---\nname: release-notes-writer\n---\nWrite release notes.\n"), 0o600))

	pin, err := PinSuite(SuiteOptions{SpecPath: filepath.Join(suite, "eval.yaml"), Target: TargetSkillDirectory,
		OptimizationTags: []string{"optimization"}, QualificationTags: []string{"qualification"}})
	require.NoError(t, err)
	seed, err := LoadSeed(seedDir, TargetSkillDirectory)
	require.NoError(t, err)
	return pin, seed
}

func TestHarnessSkillDirectoryTarget(t *testing.T) {
	pin, seed := skillTargetSuite(t)
	out := filepath.Join(t.TempDir(), "out")
	factory := func(cfg models.Config) (execution.AgentEngine, error) {
		return skillEchoEngine{execution.NewMockEngine(cfg.ModelID)}, nil
	}
	improved := "---\nname: release-notes-writer\n---\nWrite release notes. Call out every breaking change with migration steps, tell users to upgrade for security fixes, and show an example.\n"
	r, err := Run(context.Background(), Config{
		Adapter: NewFakeAdapter(FakeProposal{Files: map[string]string{"SKILL.md": improved}}),
		Pin:     pin, Target: TargetSkillDirectory, Seed: seed, OutputDir: out,
		Evaluator: &HarnessEvaluator{Pin: pin, Target: TargetSkillDirectory, EngineFactory: factory, OutputDir: out},
	})
	require.NoError(t, err)
	require.Equal(t, OutcomeAccepted, r.Outcome, r.Failure)
}

func TestHarnessSkillCandidateMustKeepSkillName(t *testing.T) {
	pin, seed := skillTargetSuite(t)
	out := filepath.Join(t.TempDir(), "out")
	factory := func(cfg models.Config) (execution.AgentEngine, error) {
		return skillEchoEngine{execution.NewMockEngine(cfg.ModelID)}, nil
	}
	renamed := "---\nname: something-else\n---\nWrite release notes. Call out every breaking change with migration steps, tell users to upgrade for security fixes, and show an example.\n"
	r, err := Run(context.Background(), Config{
		Adapter: NewFakeAdapter(FakeProposal{Files: map[string]string{"SKILL.md": renamed}}),
		Pin:     pin, Target: TargetSkillDirectory, Seed: seed, OutputDir: out,
		Evaluator: &HarnessEvaluator{Pin: pin, Target: TargetSkillDirectory, EngineFactory: factory, OutputDir: out},
	})
	require.NoError(t, err)
	require.Equal(t, OutcomeNoImprovement, r.Outcome, r.Failure)
	require.Equal(t, StateIncomplete, r.Evaluations[1].State)
	require.Contains(t, r.Evaluations[1].Error, "does not resolve as skill")
}

// TestAdaptersAreInterchangeable runs the fake, external-command, and
// reflect adapters against the same harness evaluator.
func TestAdaptersAreInterchangeable(t *testing.T) {
	reflectOut := "<<<WAZA-FILE path=\"style-guide.md\">>>\nFlag each breaking change with migration steps; tell users to upgrade; show an example.\n<<<WAZA-END>>>"
	adapters := map[string]func(t *testing.T) (Adapter, bool){
		"fake": func(*testing.T) (Adapter, bool) {
			return NewFakeAdapter(FakeProposal{Files: map[string]string{"style-guide.md": "breaking change migration upgrade example\n"}}), false
		},
		"command": func(t *testing.T) (Adapter, bool) { return helperAdapter(t, "plus", 0), true },
		"reflect": func(*testing.T) (Adapter, bool) {
			return NewReflectAdapter((&scriptedEngine{}).withOutput(reflectOut), "m"), true
		},
	}
	for name, mk := range adapters {
		t.Run(name, func(t *testing.T) {
			adapter, paid := mk(t)
			cfg := harnessConfig(t, copySuite(t), adapter)
			cfg.AllowPaidCalls = paid
			cfg.AdapterPaid = paid
			cfg.MaxIterations = 2
			r, err := Run(context.Background(), cfg)
			require.NoError(t, err)
			require.Contains(t, []string{OutcomeAccepted, OutcomeNoImprovement}, r.Outcome, r.Failure)
			require.Equal(t, 0, r.ExitCode())
			require.NotEmpty(t, r.Proposals)
		})
	}
}

func TestGraderEvaluationErrorsCountsFinalAndCheckpointResults(t *testing.T) {
	broken := models.GraderResults{Details: map[string]any{"evaluation_errors": map[int]string{0: "boom"}}}
	clean := models.GraderResults{Details: map[string]any{"evaluation_errors": map[int]string{}}}
	programDown := models.GraderResults{Details: map[string]any{"exit_error": "exec: not found", graders.ProgramOperationalErrorKey: "launch_failed"}}
	programFailed := models.GraderResults{Details: map[string]any{"exit_error": "exit status 1"}}
	outcome := &models.EvaluationOutcome{TestOutcomes: []models.TestOutcome{{Runs: []models.RunResult{{
		Validations: map[string]models.GraderResults{"final": broken, "ok": clean, "prog-failed": programFailed},
		Checkpoints: []models.CheckpointOutcome{{Validations: map[string]models.GraderResults{"cp": broken, "prog-down": programDown}}},
	}}}}}
	require.Equal(t, 3, graderEvaluationErrors(outcome))
}

// stalledShutdownEngine never finishes Shutdown on its own.
type stalledShutdownEngine struct{ *execution.MockEngine }

func (stalledShutdownEngine) Shutdown(ctx context.Context) error {
	<-ctx.Done()
	select {} // ignores cancellation, like a wedged client
}

func TestHarnessEvaluatorBoundsStalledShutdown(t *testing.T) {
	suite := copySuite(t)
	cfg := harnessConfig(t, suite, NewFakeAdapter())
	h, ok := cfg.Evaluator.(*HarnessEvaluator)
	require.True(t, ok)
	h.EngineFactory = func(c models.Config) (execution.AgentEngine, error) {
		return stalledShutdownEngine{execution.NewMockEngine(c.ModelID)}, nil
	}
	h.ShutdownGrace, h.ShutdownTimeout = 10*time.Millisecond, 10*time.Millisecond
	require.NoError(t, os.MkdirAll(cfg.OutputDir, 0o755))
	start := time.Now()
	ev := h.Evaluate(context.Background(), EvaluateRequest{Index: 1, CandidateID: "sha256:" + strings.Repeat("a", 64), Files: cfg.Seed, Split: cfg.Pin.Optimization})
	require.Equal(t, CategoryInfrastructureFailure, ev.State, ev.Error)
	require.Contains(t, ev.Error, "shutting down engine")
	require.NotNil(t, ev.Evidence, "the completed outcome is kept as evidence")
	require.Nil(t, ev.Score)
	require.Less(t, time.Since(start), 20*time.Second)
}

// suiteEditingEngine edits the pinned suite while executing and reports usage.
type suiteEditingEngine struct {
	*execution.MockEngine
	suite string
}

func (e suiteEditingEngine) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	resp, err := e.MockEngine.Execute(ctx, req)
	if resp != nil {
		resp.Usage = &models.UsageStats{InputTokens: 11, OutputTokens: 3}
	}
	if writeErr := os.WriteFile(filepath.Join(e.suite, "drift.md"), []byte(time.Now().String()), 0o600); writeErr != nil {
		return nil, writeErr
	}
	return resp, err
}

func TestHarnessSuiteChangeDuringRunKeepsSpendAndEvidence(t *testing.T) {
	suite := copySuite(t)
	cfg := harnessConfig(t, suite, NewFakeAdapter())
	h, ok := cfg.Evaluator.(*HarnessEvaluator)
	require.True(t, ok)
	h.EngineFactory = func(c models.Config) (execution.AgentEngine, error) {
		return suiteEditingEngine{execution.NewMockEngine(c.ModelID), suite}, nil
	}
	require.NoError(t, os.MkdirAll(cfg.OutputDir, 0o755))
	ev := h.Evaluate(context.Background(), EvaluateRequest{Index: 1, CandidateID: "sha256:" + strings.Repeat("a", 64), Files: cfg.Seed, Split: cfg.Pin.Optimization})
	require.Equal(t, CategorySuiteChanged, ev.State, ev.Error)
	require.Equal(t, SpendMeasured, ev.Spend.Status)
	require.Positive(t, ev.Spend.InputTokens)
	require.NotNil(t, ev.Evidence)
	require.Nil(t, ev.Score)
}

// TestHarnessAmbientSkillAfterPinIsSchemaValid covers an evaluation-time
// invalid_suite failure and checks the report still matches its schema.
func TestHarnessAmbientSkillAfterPinIsSchemaValid(t *testing.T) {
	pin, seed := skillTargetSuite(t)
	cwd := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "SKILL.md"), []byte("---\nname: release-notes-writer\n---\nAmbient.\n"), 0o600))
	t.Chdir(cwd)
	out := filepath.Join(t.TempDir(), "out")
	r, err := Run(context.Background(), Config{
		Adapter: NewFakeAdapter(), Pin: pin, Target: TargetSkillDirectory, Seed: seed, OutputDir: out,
		Evaluator: &HarnessEvaluator{Pin: pin, Target: TargetSkillDirectory, OutputDir: out,
			EngineFactory: func(cfg models.Config) (execution.AgentEngine, error) {
				return execution.NewMockEngine(cfg.ModelID), nil
			}},
	})
	require.NoError(t, err)
	require.Equal(t, OutcomeFailed, r.Outcome)
	require.Equal(t, CategoryInvalidSuite, r.Failure.Category)
	require.Equal(t, CategoryInvalidSuite, r.Evaluations[0].State)
	validateReportSchema(t, out)
}

// TestPinSuiteRejectsIndependentJudgeUnderMock pins the invariant paid-call
// consent relies on: evidence_context prompt graders call a separate Copilot
// judge, so a suite can only use them with the copilot-sdk executor, which
// already requires --allow-paid-calls.
func TestPinSuiteRejectsIndependentJudgeUnderMock(t *testing.T) {
	suite := copySuite(t)
	appendFile("tasks/bug-fix.yaml", "  - name: judge\n    type: prompt\n    config:\n      prompt: Grade it.\n      evidence_context:\n        files: [notes.md]\n")(t, suite)
	_, err := PinSuite(SuiteOptions{SpecPath: filepath.Join(suite, "eval.yaml"), Target: TargetContextOverlay,
		OptimizationTags: []string{"optimization"}, QualificationTags: []string{"qualification"}})
	require.ErrorContains(t, err, "evidence_context requires executor copilot-sdk")
	require.Equal(t, CategoryInvalidSuite, CategoryOf(err))
}

func TestPinSuiteRejectsAgentDirectories(t *testing.T) {
	spec := &models.EvalSpec{Config: models.Config{AgentPaths: models.AgentPathList{"agents"}}}
	err := admitSpec(spec, TargetSkillDirectory)
	require.Equal(t, CategoryInvalidSuite, CategoryOf(err))
	require.ErrorContains(t, err, "agent_directories is not supported")

	paths := models.AgentPathList{"agents"}
	err = admitTask(&models.TestCase{AgentPaths: &paths}, TargetSkillDirectory)
	require.Equal(t, CategoryInvalidSuite, CategoryOf(err))
	require.ErrorContains(t, err, "agent_directories is not supported")
}
