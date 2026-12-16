//go:build windows

package orchestration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateWorkspaceRootOverlapRejectsExtendedLengthAlias(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	if after, ok := strings.CutPrefix(base, `\\?\UNC\`); ok {
		base = `\\` + after
	} else {
		base = strings.TrimPrefix(base, `\\?\`)
	}

	t.Run("existing fixture contains extended workspace root", func(t *testing.T) {
		workspaceRoot := windowsExtendedPath(t, filepath.Join(base, "workspaces"))
		require.ErrorContains(t,
			ValidateWorkspaceRootOverlap(workspaceRoot, base),
			"cannot be inside fixture directory",
		)
	})

	t.Run("existing workspace root contains extended fixture", func(t *testing.T) {
		fixtureDir := windowsExtendedPath(t, filepath.Join(base, "fixtures"))
		require.ErrorContains(t,
			ValidateWorkspaceRootOverlap(base, fixtureDir),
			"cannot be inside workspace root",
		)
	})

	t.Run("both paths are missing", func(t *testing.T) {
		workspaceRoot := filepath.Join(base, "new")
		fixtureDir := windowsExtendedPath(t, filepath.Join(workspaceRoot, "child"))
		require.ErrorContains(t,
			ValidateWorkspaceRootOverlap(workspaceRoot, fixtureDir),
			"cannot be inside workspace root",
		)
		require.ErrorContains(t,
			ValidateWorkspaceRootOverlap(windowsExtendedPath(t, workspaceRoot), filepath.Join(workspaceRoot, "child")),
			"cannot be inside workspace root",
		)
	})

	t.Run("disjoint sibling", func(t *testing.T) {
		fixtureDir := filepath.Join(base, "fixture")
		siblingDir := filepath.Join(base, "sibling")
		require.NoError(t, os.MkdirAll(fixtureDir, 0o755))
		require.NoError(t, os.MkdirAll(siblingDir, 0o755))
		require.NoError(t, ValidateWorkspaceRootOverlap(windowsExtendedPath(t, siblingDir), fixtureDir))
	})
}

func windowsExtendedPath(t *testing.T, path string) string {
	t.Helper()
	if strings.HasPrefix(path, `\\?\`) {
		return path
	}
	if after, ok := strings.CutPrefix(path, `\\`); ok {
		return `\\?\UNC\` + after
	}
	require.GreaterOrEqual(t, len(path), 3)
	require.True(t, path[1] == ':' && path[2] == '\\')
	return `\\?\` + path
}
