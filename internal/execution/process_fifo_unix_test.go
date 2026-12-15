//go:build !windows

package execution

import (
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
