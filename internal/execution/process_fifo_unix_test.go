//go:build !windows

package execution

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWriteProcessWorkspaceFiles_RejectsFIFOWithoutBlocking(t *testing.T) {
	ws := t.TempDir()
	fifoPath := filepath.Join(ws, "blocked.pipe")
	require.NoError(t, syscall.Mkfifo(fifoPath, 0o600))

	err := writeProcessWorkspaceFiles(context.Background(), ws, map[string]string{"blocked.pipe": "payload"}, nil)
	require.ErrorContains(t, err, "is not a regular file")
}

func TestProcessEngine_ExecuteRejectsFIFOWorkspaceFileWithoutHanging(t *testing.T) {
	ws := t.TempDir()
	fifoPath := filepath.Join(ws, "blocked.pipe")
	require.NoError(t, syscall.Mkfifo(fifoPath, 0o600))

	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(context.Background()) }()

	resp, err := eng.Execute(ctx, &ExecutionRequest{
		Message:      "write-fifo",
		WorkspaceDir: ws,
	})
	require.ErrorContains(t, err, "is not a regular file")
	require.NotNil(t, resp)
	require.False(t, resp.Success)
	require.NotEmpty(t, resp.SessionID)
	require.NotNil(t, resp.Usage)
	require.Equal(t, 7, resp.Usage.InputTokens)
}

func TestWriteProcessWorkspaceFiles_PreservesExistingExecutableMode(t *testing.T) {
	ws := t.TempDir()
	scriptPath := filepath.Join(ws, "run.sh")
	require.NoError(t, os.WriteFile(scriptPath, []byte("#!/bin/sh\necho old\n"), 0o755))
	require.NoError(t, os.Chmod(scriptPath, 0o755))

	require.NoError(t, writeProcessWorkspaceFiles(context.Background(), ws, map[string]string{"run.sh": "#!/bin/sh\necho new\n"}, nil))
	info, err := os.Stat(scriptPath)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "replacing an existing executable file must preserve its mode")
}
