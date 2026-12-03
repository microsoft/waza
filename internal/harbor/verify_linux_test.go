//go:build linux

package harbor

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestVerifyRejectsFIFOWithoutBlocking(t *testing.T) {
	workspace, private := t.TempDir(), t.TempDir()
	require.NoError(t, unix.Mkfifo(filepath.Join(workspace, "output"), 0o600))
	path, reward := filepath.Join(private, MetadataFile), filepath.Join(private, "reward.json")
	require.NoError(t, writeMetadata(path, Metadata{SchemaVersion: 1, TaskID: "test", OutputFile: "output"}))
	require.ErrorContains(t, Verify(context.Background(), path, workspace, reward), "regular files")
	require.NoFileExists(t, reward)
}
