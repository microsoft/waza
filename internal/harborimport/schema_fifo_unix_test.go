//go:build unix

package harborimport

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLoadSchemaFileRejectsFIFOWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "pipe.json"), 0o600))
	done := make(chan error, 1)
	go func() {
		_, err := loadSchemaFile(dir, "pipe.json")
		done <- err
	}()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("loadSchemaFile blocked on a FIFO")
	}
}
