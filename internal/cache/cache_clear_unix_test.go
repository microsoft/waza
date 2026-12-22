//go:build unix

package cache

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestCache_ClearRejectsFIFO(t *testing.T) {
	const childDir = "WAZA_TEST_CACHE_CLEAR_FIFO_DIR"
	if dir := os.Getenv(childDir); dir != "" {
		require.ErrorContains(t, New(dir).Clear(), "non-cache JSON file")
		return
	}

	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe.json")
	require.NoError(t, unix.Mkfifo(pipe, 0o600))

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCache_ClearRejectsFIFO$")
	cmd.Env = append(os.Environ(), childDir+"="+dir)
	output, err := cmd.CombinedOutput()
	require.NoError(t, ctx.Err(), "Clear waited for a FIFO writer")
	require.NoError(t, err, "%s", output)

	require.DirExists(t, dir)
	info, err := os.Lstat(pipe)
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeNamedPipe)
}
