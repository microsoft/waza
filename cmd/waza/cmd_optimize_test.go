package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/optimizer"
	"github.com/stretchr/testify/require"
)

func copyOptimizerExample(t *testing.T) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "suite")
	require.NoError(t, os.CopyFS(dst, os.DirFS("../../examples/optimizer")))
	return dst
}

func executeOptimize(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newOptimizeCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestOptimizeCapabilities(t *testing.T) {
	out, err := executeOptimize(t, "capabilities")
	require.NoError(t, err)
	var doc optimizer.CapabilityDocument
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	require.Equal(t, optimizer.Capabilities(), doc)
}

func TestOptimizeRunExample(t *testing.T) {
	prevShutdown := shutdownSharedClientForRun
	t.Cleanup(func() { shutdownSharedClientForRun = prevShutdown })
	shutdowns := 0
	shutdownSharedClientForRun = func(context.Context) error { shutdowns++; return nil }
	suite := copyOptimizerExample(t)
	outDir := filepath.Join(t.TempDir(), "out")
	base := []string{"run", filepath.Join(suite, "eval.yaml"), "--seed", filepath.Join(suite, "seed"),
		"--target", "context-overlay", "--optimization-tag", "optimization", "--qualification-tag", "qualification", "--output-dir", outDir}

	out, err := executeOptimize(t, append(base, "--adapter", "fake", "--fake-script", filepath.Join(suite, "fake-script.json"))...)
	require.NoError(t, err)
	require.Contains(t, out, "accepted")
	data, err := os.ReadFile(filepath.Join(outDir, "report.json"))
	require.NoError(t, err)
	var report optimizer.Report
	require.NoError(t, json.Unmarshal(data, &report))
	require.Equal(t, optimizer.OutcomeAccepted, report.Outcome)
	require.Equal(t, 1, shutdowns, "the shared SDK client is shut down after the run")

	_, err = executeOptimize(t, append(base[:len(base)-1], filepath.Join(t.TempDir(), "consent"),
		"--adapter", "command", "--adapter-command", os.Args[0])...)
	exitErr, ok := errors.AsType[*ExitCodeError](err)
	require.True(t, ok, "consent failures exit nonzero: %v", err)
	require.Equal(t, 1, exitErr.Code)
	require.ErrorContains(t, err, optimizer.CategoryConsentRequired)
}

func TestOptimizeRunWorkspaceRootFlagAndEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag bool
	}{
		{name: "environment"},
		{name: "flag", flag: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suite := copyOptimizerExample(t)
			parent := t.TempDir()
			cwd := filepath.Join(parent, "cwd")
			require.NoError(t, os.Mkdir(cwd, 0o755))
			t.Chdir(cwd)
			envRoot := filepath.Join(parent, "env-root")
			t.Setenv(workspaceRootEnv, envRoot)
			previous := newRunEngine
			engine := &workspaceRootCaptureEngine{MockEngine: execution.NewMockEngine("mock")}
			newRunEngine = func(models.Config) (execution.AgentEngine, error) { return engine, nil }
			t.Cleanup(func() { newRunEngine = previous })
			previousShutdown := shutdownSharedClientForRun
			shutdownSharedClientForRun = func(context.Context) error { return nil }
			t.Cleanup(func() { shutdownSharedClientForRun = previousShutdown })

			args := []string{"run", filepath.Join(suite, "eval.yaml"), "--seed", filepath.Join(suite, "seed"),
				"--target", "context-overlay", "--optimization-tag", "optimization", "--qualification-tag", "qualification",
				"--output-dir", filepath.Join(t.TempDir(), "out"), "--adapter", "fake",
				"--fake-script", filepath.Join(suite, "fake-script.json")}
			expectedRoot := envRoot
			if tc.flag {
				expectedRoot = filepath.Join(parent, "flag-root")
				args = append(args, "--workspace-root", expectedRoot)
			}
			_, err := executeOptimize(t, args...)
			require.NoError(t, err)
			require.Equal(t, expectedRoot, engine.root)
		})
	}
}

func TestOptimizeRunValidation(t *testing.T) {
	suite := copyOptimizerExample(t)
	spec := filepath.Join(suite, "eval.yaml")
	cases := map[string][]string{
		"missing seed":     {"run", spec, "--optimization-tag", "optimization", "--qualification-tag", "qualification"},
		"missing tags":     {"run", spec, "--seed", filepath.Join(suite, "seed")},
		"unknown adapter":  {"run", spec, "--seed", filepath.Join(suite, "seed"), "--optimization-tag", "optimization", "--qualification-tag", "qualification", "--adapter", "nope", "--output-dir", filepath.Join(t.TempDir(), "o")},
		"unknown target":   {"run", spec, "--target", "prompt"},
		"negative timeout": {"run", spec, "--seed", filepath.Join(suite, "seed"), "--optimization-tag", "optimization", "--qualification-tag", "qualification", "--timeout", "-1s", "--output-dir", filepath.Join(t.TempDir(), "neg")},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := executeOptimize(t, args...)
			require.Error(t, err)
			if name == "negative timeout" {
				require.ErrorContains(t, err, "--timeout must not be negative")
			}
		})
	}
}

func TestOptimizeRunRejectsWorkspaceRootInsidePinnedInputs(t *testing.T) {
	for _, tc := range []struct {
		name string
		root func(string) string
		want string
	}{
		{
			name: "context fixtures",
			root: func(suite string) string { return filepath.Join(suite, "fixtures", "workspaces") },
			want: "cannot be inside fixture directory",
		},
		{
			name: "spec directory digest",
			root: func(suite string) string { return filepath.Join(suite, "generated", "workspaces") },
			want: "workspace root overlaps pinned spec directory",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suite := copyOptimizerExample(t)
			root := tc.root(suite)
			outDir := filepath.Join(t.TempDir(), "out")
			_, err := executeOptimize(t, "run", filepath.Join(suite, "eval.yaml"),
				"--seed", filepath.Join(suite, "seed"),
				"--target", "context-overlay",
				"--optimization-tag", "optimization",
				"--qualification-tag", "qualification",
				"--output-dir", outDir,
				"--workspace-root", root)
			require.ErrorContains(t, err, tc.want)
			require.NoDirExists(t, root)
		})
	}
}
