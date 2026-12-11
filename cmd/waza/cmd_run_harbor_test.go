package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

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
