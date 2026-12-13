package skill

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeSkillTestFile(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("---\nname: x\n---\n"), 0o600))
}

func TestSkillFileDirectoriesRequiresExactSkillFileName(t *testing.T) {
	root := t.TempDir()
	writeSkillTestFile(t, filepath.Join(root, "lower", "skill.md"))
	writeSkillTestFile(t, filepath.Join(root, "exact", "SKILL.md"))

	candidates, err := SkillFileDirectories(root)
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(root, "exact")}, candidates)

	direct, err := SkillFileDirectories(filepath.Join(root, "lower"))
	require.NoError(t, err)
	require.Empty(t, direct)
}

func TestSkillFileDirectoriesTreatsConfiguredPathLiterally(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "collection[1]"), 0o700))
	writeSkillTestFile(t, filepath.Join(root, "collection1", "wanted", "SKILL.md"))

	candidates, err := SkillFileDirectories(filepath.Join(root, "collection[1]"))
	require.NoError(t, err)
	require.Empty(t, candidates)
}

func TestSkillFileDirectoriesCleansBeforeEnumerating(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory symlinks require elevated privileges on Windows")
	}
	root := t.TempDir()
	other := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(other, "nested"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(other, "nested"), filepath.Join(root, "link")))
	writeSkillTestFile(t, filepath.Join(root, "wanted", "SKILL.md"))

	candidates, err := SkillFileDirectories(filepath.Join(root, "link") + string(filepath.Separator) + "..")
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(root, "wanted")}, candidates)
}

func TestSkillFileDirectoriesIgnoresFilePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	candidates, err := SkillFileDirectories(path)
	require.NoError(t, err)
	require.Empty(t, candidates)
}

func TestSkillFileDirectoriesKeepsUnlistableSkillChild(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires POSIX directory permissions as a non-root user")
	}
	root := t.TempDir()
	child := filepath.Join(root, "wanted")
	writeSkillTestFile(t, filepath.Join(child, "SKILL.md"))
	require.NoError(t, os.Mkdir(filepath.Join(root, "unrelated"), 0o700))
	require.NoError(t, os.Chmod(filepath.Join(root, "unrelated"), 0o111))
	require.NoError(t, os.Chmod(child, 0o111))
	t.Cleanup(func() {
		_ = os.Chmod(child, 0o700)
		_ = os.Chmod(filepath.Join(root, "unrelated"), 0o700)
	})

	candidates, err := SkillFileDirectories(root)
	require.NoError(t, err)
	require.Equal(t, []string{child}, candidates)
}
