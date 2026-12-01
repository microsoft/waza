//go:build linux

package execution

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// childReaped reports whether a former child of this process has been
// reaped, observing it without reaping it.
func childReaped(t *testing.T, pid int) bool {
	t.Helper()
	var info unix.Siginfo
	err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
	if errors.Is(err, unix.ECHILD) {
		return true
	}
	require.NoError(t, err)
	return false
}

func startDecoyRuntime(t *testing.T, exe string) *exec.Cmd {
	t.Helper()
	decoy := exec.Command(exe)
	decoy.Env = append(os.Environ(), fakeStdioRuntimeEnv+"=1", fakeStdioRuntimeHang+"=1",
		fakeStdioRuntimePIDFile+"=", runtimeOwnerEnv+"=decoy")
	stdin, err := decoy.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, decoy.Start())
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = decoy.Process.Kill()
		_ = decoy.Wait()
	})
	return decoy
}

func ownedStdioEngine(t *testing.T, exe, pidFile, hang string) *CopilotEngine {
	t.Helper()
	t.Setenv("COPILOT_CLI_PATH", exe)
	t.Setenv(fakeStdioRuntimeEnv, "1")
	t.Setenv(fakeStdioRuntimeHang, hang)
	t.Setenv(fakeStdioRuntimePIDFile, pidFile)
	return NewCopilotEngineBuilder("fixed-model", &CopilotEngineBuilderOptions{
		OwnClient: true, DisableCommandMocks: true,
		DiagnosticObserver: func(ExecutionDiagnostic) error { return nil },
	}).Build()
}

func readRuntimePID(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	pid, err := strconv.Atoi(string(raw))
	require.NoError(t, err)
	return pid
}

// SDK ForceStop kills the runtime without joining its reaper; the runner then
// exits, leaving an unreaped child. ForceStop must return only once reaped.
func TestForceStoppedOwnedRuntimeIsReapedBeforeReturn(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	decoy := startDecoyRuntime(t, exe)
	for i := range 10 {
		pidFile := filepath.Join(t.TempDir(), "runtime.pid")
		engine := ownedStdioEngine(t, exe, pidFile, "1")
		require.NoError(t, engine.Initialize(t.Context()))
		pid := readRuntimePID(t, pidFile)
		require.False(t, childReaped(t, pid), "iteration %d: runtime must be live before stop", i)

		require.True(t, engine.ForceStopRunnerText())
		require.True(t, childReaped(t, pid), "iteration %d: force-stopped runtime %d was not reaped", i, pid)
		require.NoError(t, engine.Shutdown(t.Context()))
	}
	require.NoError(t, decoy.Process.Signal(syscall.Signal(0)), "an unrelated child must not be signaled")
	require.False(t, childReaped(t, decoy.Process.Pid), "an unrelated child must not be reaped")
}

func TestStoppedOwnedRuntimeIsReapedBeforeReturn(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	pidFile := filepath.Join(t.TempDir(), "runtime.pid")
	engine := ownedStdioEngine(t, exe, pidFile, "0")
	require.NoError(t, engine.Initialize(t.Context()))
	pid := readRuntimePID(t, pidFile)
	require.NoError(t, engine.Shutdown(t.Context()))
	require.True(t, childReaped(t, pid))
}

// The confirmation never reaps: with no other waiter it reports a bounded
// failure, and the real owner can still collect the exit status afterwards.
func TestOwnedRuntimeWaitNeverStealsReap(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	child := startDecoyRuntime(t, exe)
	owned, err := locateOwnedRuntime("decoy")
	require.NoError(t, err)
	require.NotNil(t, owned)
	other, err := locateOwnedRuntime("not-the-decoy")
	require.NoError(t, err)
	require.Nil(t, other)

	require.NoError(t, child.Process.Kill())
	err = owned.wait(100 * time.Millisecond)
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "was not reaped"), err.Error())
	require.False(t, childReaped(t, child.Process.Pid))

	state, err := child.Process.Wait()
	require.NoError(t, err)
	require.False(t, state.Success())
	require.True(t, childReaped(t, child.Process.Pid))
}

// A restarted client spawns a new child; confirmation must follow it rather
// than the former, already resolved one.
func TestRestartedOwnedRuntimeIsReapedBeforeReturn(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	pidFile := filepath.Join(t.TempDir(), "runtime.pid")
	t.Setenv(fakeStdioRuntimeEnv, "1")
	t.Setenv(fakeStdioRuntimeHang, "1")
	t.Setenv(fakeStdioRuntimePIDFile, pidFile)
	client := newCopilotClient(&copilot.ClientOptions{Mode: copilot.ModeCodingAgent, Runtime: copilot.SpawnedStdioConnection{Path: exe}})
	t.Cleanup(func() { _ = client.Stop() })
	force, ok := client.(interface{ ForceStop() })
	require.True(t, ok, "owned client must support ForceStop")
	seen := map[int]bool{}
	for i := range 3 {
		require.NoError(t, client.Start(t.Context()))
		pid := readRuntimePID(t, pidFile)
		require.False(t, seen[pid], "iteration %d must spawn a new runtime", i)
		seen[pid] = true
		force.ForceStop()
		require.True(t, childReaped(t, pid), "iteration %d: restarted runtime %d was not reaped", i, pid)
	}
}
