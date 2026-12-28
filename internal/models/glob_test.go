package models

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveTestFiles_BasePathWithGlobMetacharacters(t *testing.T) {
	dirNames := []string{
		filepath.Join("routes", "[id]"),
		"eval[1",
	}
	if runtime.GOOS != "windows" {
		dirNames = append(dirNames, `ws*a?b\c`)
	}

	for _, relDir := range dirNames {
		t.Run(relDir, func(t *testing.T) {
			root := t.TempDir()
			base := filepath.Join(root, relDir)
			tasksDir := filepath.Join(base, "tasks")
			sharedDir := filepath.Join(filepath.Dir(base), "shared")
			require.NoError(t, os.MkdirAll(tasksDir, 0o755))
			require.NoError(t, os.MkdirAll(sharedDir, 0o755))

			taskA := filepath.Join(tasksDir, "a.yaml")
			taskB := filepath.Join(tasksDir, "b.yaml")
			sharedTask := filepath.Join(sharedDir, "s.yaml")
			for _, p := range []string{taskA, taskB, sharedTask} {
				require.NoError(t, os.WriteFile(p, []byte("id: t\n"), 0o600))
			}

			// Standard glob pattern under literal basePath with metacharacters.
			got, err := (&EvalSpec{Tasks: []string{"tasks/*.yaml"}}).ResolveTestFiles(base)
			require.NoError(t, err)
			require.Equal(t, []string{taskA, taskB}, got)

			// Pattern metacharacters remain active while basePath stays literal.
			got, err = (&EvalSpec{Tasks: []string{"tasks/[a]*.yaml"}}).ResolveTestFiles(base)
			require.NoError(t, err)
			require.Equal(t, []string{taskA}, got)

			// Literal file path without glob metacharacters.
			got, err = (&EvalSpec{Tasks: []string{"tasks/a.yaml"}}).ResolveTestFiles(base)
			require.NoError(t, err)
			require.Equal(t, []string{taskA}, got)

			// Parent traversal ".." resolves relative to basePath.
			got, err = (&EvalSpec{Tasks: []string{"../shared/*.yaml"}}).ResolveTestFiles(base)
			require.NoError(t, err)
			require.Equal(t, []string{sharedTask}, got)

			// Leading separator preserves filepath.Join semantics (rooted under basePath).
			got, err = (&EvalSpec{Tasks: []string{"/tasks/*.yaml"}}).ResolveTestFiles(base)
			require.NoError(t, err)
			require.Equal(t, []string{taskA, taskB}, got)

			// Malformed pattern still returns filepath.ErrBadPattern.
			_, err = (&EvalSpec{Tasks: []string{"tasks/[bad"}}).ResolveTestFiles(base)
			require.ErrorIs(t, err, filepath.ErrBadPattern)
		})
	}

	t.Run("empty basePath resolves against cwd", func(t *testing.T) {
		dir := t.TempDir()
		tasksDir := filepath.Join(dir, "tasks")
		require.NoError(t, os.MkdirAll(tasksDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(tasksDir, "a.yaml"), []byte("id: t\n"), 0o600))
		t.Chdir(dir)

		got, err := (&EvalSpec{Tasks: []string{"tasks/*.yaml"}}).ResolveTestFiles("")
		require.NoError(t, err)
		require.Equal(t, []string{filepath.Join("tasks", "a.yaml")}, got)

		// "missing" does not exist: the pattern is cleaned before matching.
		got, err = (&EvalSpec{Tasks: []string{"missing/../tasks/*.yaml"}}).ResolveTestFiles("")
		require.NoError(t, err)
		require.Equal(t, []string{filepath.Join("tasks", "a.yaml")}, got)

		// Rooted patterns stay rooted, as with filepath.Join("", pattern).
		got, err = (&EvalSpec{Tasks: []string{filepath.Join(tasksDir, "*.yaml")}}).ResolveTestFiles("")
		require.NoError(t, err)
		require.Equal(t, []string{filepath.Join(tasksDir, "a.yaml")}, got)
	})

	t.Run("non-listable parent directory", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("POSIX non-root chmod 0111 check")
		}
		parent := filepath.Join(t.TempDir(), "sealed")
		base := filepath.Join(parent, "[id]")
		tasksDir := filepath.Join(base, "tasks")
		require.NoError(t, os.MkdirAll(tasksDir, 0o755))
		taskA := filepath.Join(tasksDir, "a.yaml")
		require.NoError(t, os.WriteFile(taskA, []byte("id: t\n"), 0o600))
		require.NoError(t, os.Chmod(parent, 0o111))
		t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

		got, err := (&EvalSpec{Tasks: []string{"tasks/*.yaml"}}).ResolveTestFiles(base)
		require.NoError(t, err)
		require.Equal(t, []string{taskA}, got)
	})
}
