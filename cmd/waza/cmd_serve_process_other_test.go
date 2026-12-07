//go:build !windows

package main

import (
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func observeServeProcess(t *testing.T, process *os.Process, output *serveProcessOutput) func(bool) {
	t.Helper()
	return func(alive bool) {
		t.Helper()
		err := process.Signal(syscall.Signal(0))
		if alive {
			require.NoError(t, err, "serve process %d exited unexpectedly; output=%s", process.Pid, output.String())
		} else {
			require.ErrorIs(t, err, os.ErrProcessDone, "serve process %d survived termination; output=%s", process.Pid, output.String())
		}
	}
}
