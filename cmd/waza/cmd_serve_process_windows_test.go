package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func observeServeProcess(t *testing.T, process *os.Process, output *serveProcessOutput) func(bool) {
	t.Helper()
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(process.Pid))
	require.NoError(t, err, "opening native serve process %d; output=%s", process.Pid, output.String())
	t.Cleanup(func() {
		if err := windows.CloseHandle(handle); err != nil {
			t.Errorf("closing native process handle for %d: %v", process.Pid, err)
		}
	})
	return func(alive bool) {
		t.Helper()
		state, err := windows.WaitForSingleObject(handle, 0)
		require.NoError(t, err, "observing native serve process %d; output=%s", process.Pid, output.String())
		if alive {
			require.Equal(t, uint32(windows.WAIT_TIMEOUT), state, "serve process %d exited unexpectedly; output=%s", process.Pid, output.String())
		} else {
			require.Equal(t, uint32(windows.WAIT_OBJECT_0), state, "serve process %d survived termination; output=%s", process.Pid, output.String())
		}
	}
}
