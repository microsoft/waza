package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/harbor"
	"github.com/microsoft/waza/internal/harborengine"
	"github.com/microsoft/waza/internal/harborimport"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/registry"
	"github.com/stretchr/testify/require"
)

func TestHarborRunFlagAdmission(t *testing.T) {
	for _, test := range []struct {
		name   string
		engine string
		args   []string
		err    string
	}{
		{"defaults", "harbor", nil, ""},
		{"batch flags", "harbor", []string{"--agent", "oracle", "--sandbox", "daytona", "--n-concurrent", "2", "--trials", "3", "--model", "test", "--output", "results.json"}, ""},
		{"native agent", "mock", []string{"--agent", "oracle"}, "requires --engine harbor"},
		{"no native cache", "harbor", []string{"--cache"}, "--cache is not supported"},
		{"no native filters", "harbor", []string{"--task", "first"}, "--task is not supported"},
		{"no native snapshots", "harbor", []string{"--snapshot", "out"}, "--snapshot is not supported"},
		{"no native baseline", "harbor", []string{"--baseline"}, "--baseline is not supported"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := newRunCommand()
			require.NoError(t, cmd.ParseFlags(test.args))
			err := validateHarborRunFlags(cmd, test.engine)
			if test.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, test.err)
			}
		})
	}
	// Command construction resets the package-level native flag destinations.
	newRunCommand()
}

func TestHarborRunRejectsWorkspaceRootSources(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     bool
		invalid bool
		want    string
	}{
		{
			name: "flag",
			want: "--workspace-root and WAZA_WORKSPACE_ROOT are not supported by the Harbor engine",
		},
		{
			name: "environment",
			env:  true,
			want: "--workspace-root and WAZA_WORKSPACE_ROOT are not supported by the Harbor engine",
		},
		{
			name:    "invalid root",
			invalid: true,
			want:    "invalid workspace root",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "workspaces")
			if tc.invalid {
				require.NoError(t, os.WriteFile(root, []byte("not a directory"), 0o600))
			}
			t.Setenv(workspaceRootEnv, "")
			args := []string(nil)
			if tc.env {
				t.Setenv(workspaceRootEnv, root)
			} else {
				args = []string{"--workspace-root", root}
			}
			cmd := newRunCommand()
			t.Cleanup(func() { newRunCommand() })
			require.NoError(t, cmd.ParseFlags(args))
			require.ErrorContains(t, validateHarborRunFlags(cmd, "harbor"), tc.want)
		})
	}
}

type capturedHarborEngine struct {
	err error
}

func (*capturedHarborEngine) Initialize(context.Context) error { return nil }
func (e *capturedHarborEngine) RunBenchmark(context.Context) (*harborimport.Result, error) {
	return nil, e.err
}
func (*capturedHarborEngine) Shutdown(context.Context) error { return nil }
func (*capturedHarborEngine) Workspace() string              { return "" }

func TestHarborRunRejectsEffectiveSDKReasoning(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(path, []byte("name: effective\nskill: test\nconfig:\n  executor: copilot-sdk\n  reasoning_effort: high\n  timeout_seconds: 10\n  trials_per_task: 1\n"), 0o600))
	cmd := newRunCommand()
	t.Cleanup(func() { newRunCommand() })
	require.NoError(t, cmd.ParseFlags([]string{"--engine", "harbor"}))
	_, err := runCommandForSpec(cmd, skillSpecPath{evalSpecPath: path}, nil, nil)
	require.ErrorContains(t, err, "reasoning_effort")
}

func TestHarborRunValidatesRequiredSkillsBeforeInitialization(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(path, []byte("name: required\nskill: missing\nconfig:\n  executor: harbor\n  timeout_seconds: 10\n  trials_per_task: 1\n  skill_directories: [skills]\n  required_skills: [missing]\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "skills"), 0o700))
	cmd := newRunCommand()
	cmd.SetContext(t.Context())
	t.Cleanup(func() { newRunCommand() })
	t.Setenv("PATH", t.TempDir())
	_, err := runCommandForSpec(cmd, skillSpecPath{evalSpecPath: path}, nil, nil)
	require.ErrorContains(t, err, "missing")
	require.NotContains(t, err.Error(), "Harbor CLI")
}

func TestHarborRunRequiredSkillCollections(t *testing.T) {
	for _, tc := range []struct {
		name, path, required, disabled string
		missing                        bool
	}{
		{name: "child", path: "skills", required: "wanted"},
		{name: "direct", path: "skills/wanted", required: "wanted"},
		{name: "missing", path: "skills", required: "missing", missing: true},
		{name: "disabled child", path: "skills", required: "wanted", disabled: "  disabled_skills: [wanted]\n", missing: true},
		{name: "enabled sibling", path: "skills", required: "other", disabled: "  disabled_skills: [wanted]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"wanted", "other"} {
				skillDir := filepath.Join(dir, "skills", name)
				require.NoError(t, os.MkdirAll(skillDir, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"),
					[]byte("---\nname: "+name+"\n---\nBody\n"), 0o600))
			}
			eval := "schemaVersion: '2.0'\nname: required\nscenario: inventory\nconfig:\n" +
				"  executor: harbor\n  timeout_seconds: 10\n  trials_per_task: 1\n" +
				"  skill_directories: [" + tc.path + "]\n  required_skills: [" + tc.required + "]\n" + tc.disabled
			path := filepath.Join(dir, "eval.yaml")
			require.NoError(t, os.WriteFile(path, []byte(eval), 0o600))
			originalFactory := newHarborEngine
			t.Cleanup(func() { newHarborEngine = originalFactory; newRunCommand() })
			reached := errors.New("batch reached")
			called := false
			newHarborEngine = func(opts harborengine.Options) harborBatchEngine {
				called = true
				require.Equal(t, []string{tc.path}, opts.Export.EvalSpec.Config.SkillPaths)
				return &capturedHarborEngine{err: reached}
			}
			cmd := newRunCommand()
			cmd.SetContext(t.Context())
			_, err := runCommandForSpec(cmd, skillSpecPath{evalSpecPath: path}, nil, nil)
			if tc.missing {
				require.ErrorContains(t, err, "required skills not found")
				require.Contains(t, err.Error(), tc.required)
				require.False(t, called)
			} else {
				require.ErrorIs(t, err, reached)
				require.True(t, called)
			}
		})
	}
}

func TestHarborRunPreservesWorkspaceDefaultsAndLockedGraders(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("WAZA_MODULE_CACHE", cache)
	commit := "0123456789abcdef0123456789abcdef01234567"
	module := filepath.Join(cache, "example.com", "acme", "graders", commit)
	require.NoError(t, os.MkdirAll(module, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(module, "report.yaml"), []byte("name: report_exists\ntype: file\nconfig:\n  must_exist: [report.json]\n"), 0o600))
	digest, err := registry.DigestDirectory(module)
	require.NoError(t, err)
	ref := "example.com/acme/graders/report.yaml@v1.0.0"
	dir := t.TempDir()
	path := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(path, []byte("name: effective\nskill: test\nconfig:\n  executor: harbor\n  timeout_seconds: 10\n  trials_per_task: 1\ngraders:\n  - ref: "+ref+"\n"), 0o600))
	lock := models.NewLockfile()
	lock.UpsertGrader(models.LockfileGrader{Ref: ref, Commit: commit, Digest: digest, URL: "https://example.com/acme/graders"})
	require.NoError(t, models.WriteLockfile(filepath.Join(dir, models.LockfileName), lock))
	skill := filepath.Join(dir, "skills", "test")
	require.NoError(t, os.MkdirAll(skill, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: test\ndescription: A test skill\n---\nTest\n"), 0o600))
	originalFactory := newHarborEngine
	t.Cleanup(func() { newHarborEngine = originalFactory; newRunCommand() })
	reached := errors.New("batch reached")
	called := false
	newHarborEngine = func(opts harborengine.Options) harborBatchEngine {
		called = true
		require.Equal(t, []string{skill}, opts.Export.EvalSpec.Config.SkillPaths)
		require.Equal(t, models.GraderKindFile, opts.Export.EvalSpec.Graders[0].Kind)
		require.Equal(t, "report_exists", opts.Export.EvalSpec.Graders[0].Identifier)
		return &capturedHarborEngine{err: reached}
	}
	cmd := newRunCommand()
	cmd.SetContext(t.Context())
	_, err = runCommandForSpec(cmd, skillSpecPath{evalSpecPath: path}, []string{skill}, nil)
	require.ErrorIs(t, err, reached)
	require.True(t, called)
}

func TestHarborRunAndExportResolveSameWorkspaceSkills(t *testing.T) {
	root := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write(filepath.Join(root, ".waza.yaml"), "paths:\n  skills: custom-skills\n  evals: evals\n")
	write(filepath.Join(root, "custom-skills", "demo-skill", "SKILL.md"), "---\nname: demo-skill\ndescription: demo\n---\n# Demo\n")
	evalBody := func(skill string) string {
		named := ""
		if skill != "" {
			named = "skill: " + skill + "\n"
		}
		return "name: eval\n" + named + "config:\n  executor: harbor\n  model: mock\n  trials_per_task: 1\n  timeout_seconds: 60\ntasks:\n  - tasks/*.yaml\n"
	}
	task := "id: task-001\nname: task\ninputs:\n  prompt: go\n"
	write(filepath.Join(root, "evals", "demo-skill", "tasks", "t.yaml"), task)
	write(filepath.Join(root, "evals", "demo-skill", "eval.yaml"), evalBody("demo-skill"))
	write(filepath.Join(root, "tools", "local-demo", "SKILL.md"), "---\nname: local-demo\ndescription: local\n---\n# Local\n")
	write(filepath.Join(root, "tools", "local-demo", "tasks", "t.yaml"), task)
	write(filepath.Join(root, "tools", "local-demo", "eval.yaml"), evalBody("local-demo"))
	write(filepath.Join(root, "tools", "local", "local", "SKILL.md"), "---\nname: local\ndescription: nested\n---\n# Local\n")
	write(filepath.Join(root, "tools", "local", "tasks", "t.yaml"), task)
	write(filepath.Join(root, "tools", "local", "eval.yaml"), evalBody("local"))
	write(filepath.Join(root, "tools", "local", "eval-unnamed.yaml"), evalBody(""))

	verifier := filepath.Join(t.TempDir(), "waza")
	header := make([]byte, 64)
	copy(header, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	binary.LittleEndian.PutUint16(header[16:], 2)
	binary.LittleEndian.PutUint16(header[18:], 62)
	binary.LittleEndian.PutUint32(header[20:], 1)
	binary.LittleEndian.PutUint16(header[52:], 64)
	require.NoError(t, os.WriteFile(verifier, header, 0o700))

	exportedSkills := func(t *testing.T, eval string, opts harbor.Options) []string {
		t.Helper()
		opts.OutDir = filepath.Join(t.TempDir(), "out")
		opts.VerifierBinary = verifier
		_, err := harbor.Export(eval, opts)
		require.NoError(t, err)
		entries, err := os.ReadDir(filepath.Join(opts.OutDir, "task-001", "environment", "skills"))
		require.NoError(t, err)
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return names
	}

	t.Chdir(root)
	originalFactory := newHarborEngine
	t.Cleanup(func() { newHarborEngine = originalFactory; newRunCommand() })
	outside := t.TempDir()
	for _, tc := range []struct{ name, cwd, eval, want string }{
		{"workspace skills", root, filepath.Join("evals", "demo-skill", "eval.yaml"), "demo-skill"},
		{"adjacent skill", root, filepath.Join("tools", "local-demo", "eval.yaml"), "local-demo"},
		{"nested child skill", root, filepath.Join("tools", "local", "eval.yaml"), "local"},
		{"unnamed eval", root, filepath.Join("tools", "local", "eval-unnamed.yaml"), "demo-skill"},
		{"eval outside cwd workspace", outside, filepath.Join("evals", "demo-skill", "eval.yaml"), "demo-skill"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(tc.cwd)
			eval := filepath.Join(root, tc.eval)
			reached := errors.New("batch reached")
			var captured harbor.Options
			newHarborEngine = func(opts harborengine.Options) harborBatchEngine {
				captured = opts.Export
				return &capturedHarborEngine{err: reached}
			}
			cmd := newRunCommand()
			cmd.SetArgs([]string{eval, "--engine", "harbor"})
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			require.ErrorIs(t, cmd.ExecuteContext(t.Context()), reached)
			require.NotNil(t, captured.EvalSpec)

			fromRun := exportedSkills(t, eval, captured)
			require.Contains(t, fromRun, tc.want)
			require.Equal(t, exportedSkills(t, eval, harbor.Options{}), fromRun)
		})
	}
}
