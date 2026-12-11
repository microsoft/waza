//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package orchestration

import (
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func makeAgentFIFO(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, syscall.Mkfifo(path, 0o600))
}
