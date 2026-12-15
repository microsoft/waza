//go:build !windows

package execution

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWriteProcessWorkspaceFiles_RejectsFIFOWithoutBlocking(t *testing.T) {
	ws := t.TempDir()
	fifoPath := filepath.Join(ws, "blocked.pipe")
	require.NoError(t, syscall.Mkfifo(fifoPath, 0o600))

	err := writeProcessWorkspaceFiles(ws, map[string]string{"blocked.pipe": "payload"}, nil)
	require.ErrorContains(t, err, "is not a regular file")
}

func TestWriteProcessWorkspaceFiles_PreservesExistingExecutableMode(t *testing.T) {
	ws := t.TempDir()
	scriptPath := filepath.Join(ws, "run.sh")
	require.NoError(t, os.WriteFile(scriptPath, []byte("#!/bin/sh\necho old\n"), 0o755))
	require.NoError(t, os.Chmod(scriptPath, 0o755))

	require.NoError(t, writeProcessWorkspaceFiles(ws, map[string]string{"run.sh": "#!/bin/sh\necho new\n"}, nil))
	info, err := os.Stat(scriptPath)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "replacing an existing executable file must preserve its mode")
}
