//go:build linux

package execution

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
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

func TestGracefulStopDeadlineForcesOwnedRuntimeBeforeShutdownReturns(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	pidFile := filepath.Join(t.TempDir(), "runtime.pid")
	engine := ownedStdioEngine(t, exe, pidFile, "1")
	t.Cleanup(func() { engine.ForceStopRunnerText() })
	require.NoError(t, engine.Initialize(t.Context()))
	pid := readRuntimePID(t, pidFile)
	require.False(t, childReaped(t, pid))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.Error(t, engine.Shutdown(ctx))
	require.NoError(t, ctx.Err(), "cleanup must finish inside the runner shutdown bound")
	require.True(t, childReaped(t, pid), "the owned runtime was still alive or unreaped after shutdown")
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

// A PID whose entry is gone, or that now belongs to a process with another
// start time, was reaped; a live process with the recorded identity was not.
func TestOwnedRuntimeIdentityUsesStartTime(t *testing.T) {
	self := os.Getpid()
	fields, err := procStat(self)
	require.NoError(t, err)
	require.Error(t, (linuxOwnedRuntime{pid: self, start: fields[19]}).wait(10*time.Millisecond))
	require.NoError(t, (linuxOwnedRuntime{pid: self, start: fields[19] + "0"}).wait(time.Second))
	require.NoError(t, (linuxOwnedRuntime{pid: math.MaxInt32, start: "1"}).wait(time.Second))
}

// observeRuntimeReaps records each PID whose reap a stop path confirmed.
func observeRuntimeReaps(t *testing.T) func() []int {
	t.Helper()
	var mu sync.Mutex
	var pids []int
	observe := func(pid int) {
		mu.Lock()
		defer mu.Unlock()
		pids = append(pids, pid)
	}
	runtimeReapObserved.Store(&observe)
	t.Cleanup(func() { runtimeReapObserved.Store(nil) })
	return func() []int {
		mu.Lock()
		defer mu.Unlock()
		return append([]int(nil), pids...)
	}
}

// silentStdioClient spawns a runtime that never answers the handshake, so
// Start returns only once its context ends.
func silentStdioClient(t *testing.T) (*copilotClientWrapper, string) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	pidFile := filepath.Join(t.TempDir(), "runtime.pid")
	t.Setenv(fakeStdioRuntimeEnv, "1")
	t.Setenv(fakeStdioRuntimeHang, "1")
	t.Setenv(fakeStdioRuntimeSilent, "1")
	t.Setenv(fakeStdioRuntimePIDFile, pidFile)
	client := newCopilotClient(&copilot.ClientOptions{Mode: copilot.ModeCodingAgent, Runtime: copilot.SpawnedStdioConnection{Path: exe}})
	t.Cleanup(func() { _ = client.Stop() })
	wrapper, ok := client.(*copilotClientWrapper)
	require.True(t, ok)
	return wrapper, pidFile
}

// awaitRuntimePID waits until the spawned runtime has published its PID.
func awaitRuntimePID(t *testing.T, path string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(string(raw))
		return err == nil
	}, 10*time.Second, time.Millisecond)
	return pid
}

func awaitResult[T any](t *testing.T, results <-chan T, what string) T {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(10 * time.Second):
		require.FailNow(t, what+" did not return")
		panic("unreachable")
	}
}

// Canceling an in-flight Start makes the SDK kill the runtime it spawned
// without joining its reaper; Start must confirm the reap before failing.
func TestCanceledStartRuntimeIsReapedBeforeReturn(t *testing.T) {
	reaps := observeRuntimeReaps(t)
	client, pidFile := silentStdioClient(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan error, 1)
	go func() { started <- client.Start(ctx) }()

	pid := awaitRuntimePID(t, pidFile)
	cancel()
	require.ErrorIs(t, awaitResult(t, started, "Start"), context.Canceled)
	require.Contains(t, reaps(), pid, "Start returned before confirming the reap")
	require.True(t, childReaped(t, pid))
}

// The production startup path can force-stop before Start runs; the SDK still
// spawns for an already canceled context and kills the runtime unjoined.
func TestStartAfterForceStopWithCanceledContextReapsRuntime(t *testing.T) {
	reaps := observeRuntimeReaps(t)
	client, _ := silentStdioClient(t)
	require.NoError(t, client.ForceStop())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.ErrorIs(t, client.Start(ctx), context.Canceled)
	// The runtime can be killed before it publishes its PID, so use the
	// owned child whose reap was confirmed.
	confirmed := reaps()
	require.Len(t, confirmed, 1, "Start returned before confirming the reap")
	require.True(t, childReaped(t, confirmed[0]))
}

// ForceStop can begin while Start has not yet spawned its runtime: holding the
// fork lock parks Start in exec until ForceStop is waiting. The runtime spawned
// afterwards must still be confirmed reaped before both return.
func TestForceStopDuringUnspawnedStartReapsRuntime(t *testing.T) {
	reaps := observeRuntimeReaps(t)
	client, pidFile := silentStdioClient(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	syscall.ForkLock.RLock()
	forkLockHeld := true
	defer func() {
		if forkLockHeld {
			syscall.ForkLock.RUnlock()
		}
	}()
	started := make(chan error, 1)
	go func() { started <- client.Start(ctx) }()
	// A pending writer, the spawn, makes further read locks fail.
	require.Eventually(t, func() bool {
		if syscall.ForkLock.TryRLock() {
			syscall.ForkLock.RUnlock()
			return false
		}
		return true
	}, 10*time.Second, time.Millisecond, "Start never reached the spawn")
	_, err := os.Stat(pidFile)
	require.ErrorIs(t, err, fs.ErrNotExist, "the runtime must not have spawned yet")

	cancel()
	stopped := make(chan error, 1)
	go func() {
		stopped <- client.ForceStop()
	}()
	require.Eventually(t, func() bool {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		return strings.Contains(stacks, "awaitStartSettled") ||
			strings.Contains(stacks, "copilot-sdk/go/v2.(*Client).ForceStop")
	}, 10*time.Second, time.Millisecond, "ForceStop never began waiting")
	syscall.ForkLock.RUnlock()
	forkLockHeld = false

	require.NoError(t, awaitResult(t, stopped, "ForceStop"))
	require.Error(t, awaitResult(t, started, "Start"))
	confirmed := reaps()
	require.Len(t, confirmed, 1, "stop paths returned before confirming the reap")
	require.True(t, childReaped(t, confirmed[0]))
}

func TestDelayedSpawnWithoutIdentificationReportsUnconfirmedCleanup(t *testing.T) {
	reaps := observeRuntimeReaps(t)
	client, pidFile := silentStdioClient(t)
	locatorEntered := make(chan struct{})
	releaseLocator := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseLocator) }) }
	hook := func() {
		close(locatorEntered)
		<-releaseLocator
	}
	runtimeStartLocateHook.Store(&hook)
	t.Cleanup(func() { runtimeStartLocateHook.Store(nil) })
	defer release()

	syscall.ForkLock.RLock()
	forkLockHeld := true
	defer func() {
		if forkLockHeld {
			syscall.ForkLock.RUnlock()
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan error, 1)
	go func() { started <- client.Start(ctx) }()
	awaitResult(t, locatorEntered, "locator")
	require.Eventually(t, func() bool {
		if syscall.ForkLock.TryRLock() {
			syscall.ForkLock.RUnlock()
			return false
		}
		return true
	}, 10*time.Second, time.Millisecond, "Start never reached the spawn")
	_, err := os.Stat(pidFile)
	require.ErrorIs(t, err, fs.ErrNotExist)
	client.runtimeMu.Lock()
	attempt := client.attempt
	client.runtimeMu.Unlock()
	require.NotNil(t, attempt)

	cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- client.ForceStop() }()
	require.ErrorIs(t, awaitResult(t, stopped, "ForceStop"), ErrRuntimeReapUnconfirmed)
	require.ErrorIs(t, client.Stop(), ErrRuntimeReapUnconfirmed)
	syscall.ForkLock.RUnlock()
	forkLockHeld = false
	awaitResult(t, attempt.returned, "SDK Start")
	release()
	require.ErrorIs(t, awaitResult(t, started, "Start"), context.Canceled)
	require.Empty(t, reaps(), "the test must withhold process identification")
	require.ErrorIs(t, client.Stop(), ErrRuntimeReapUnconfirmed)
}

func TestDelayedSpawnTaintSurvivesConfirmedReap(t *testing.T) {
	reaps := observeRuntimeReaps(t)
	client, pidFile := silentStdioClient(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	syscall.ForkLock.RLock()
	forkLockHeld := true
	defer func() {
		if forkLockHeld {
			syscall.ForkLock.RUnlock()
		}
	}()
	started := make(chan error, 1)
	go func() { started <- client.Start(ctx) }()
	require.Eventually(t, func() bool {
		if syscall.ForkLock.TryRLock() {
			syscall.ForkLock.RUnlock()
			return false
		}
		return true
	}, 10*time.Second, time.Millisecond, "Start never reached the spawn")
	client.runtimeMu.Lock()
	attempt := client.attempt
	client.runtimeMu.Unlock()
	require.NotNil(t, attempt)
	stopped := make(chan error, 1)
	go func() { stopped <- client.ForceStop() }()
	require.ErrorIs(t, awaitResult(t, stopped, "ForceStop"), ErrRuntimeReapUnconfirmed)
	require.Eventually(t, func() bool {
		buf := make([]byte, 1<<20)
		return strings.Contains(string(buf[:runtime.Stack(buf, true)]), "copilot-sdk/go/v2.(*Client).ForceStop")
	}, 10*time.Second, time.Millisecond, "background ForceStop never reached the SDK")
	syscall.ForkLock.RUnlock()
	forkLockHeld = false

	pid := awaitRuntimePID(t, pidFile)
	awaitResult(t, attempt.settled, "runtime identification")
	require.True(t, attempt.located.Load())
	cancel()
	require.ErrorIs(t, awaitResult(t, started, "Start"), context.Canceled)
	require.Contains(t, reaps(), pid)
	require.True(t, childReaped(t, pid))
	require.ErrorIs(t, client.Stop(), ErrRuntimeReapUnconfirmed)
}

func TestManagedStartupTimeoutReportsUnconfirmedCleanup(t *testing.T) {
	client, _ := silentStdioClient(t)
	managed := manageStartup(client)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	syscall.ForkLock.RLock()
	forkLockHeld := true
	defer func() {
		if forkLockHeld {
			syscall.ForkLock.RUnlock()
		}
	}()
	started := make(chan error, 1)
	go func() { started <- managed.Start(ctx) }()
	require.Eventually(t, func() bool {
		if syscall.ForkLock.TryRLock() {
			syscall.ForkLock.RUnlock()
			return false
		}
		return true
	}, 10*time.Second, time.Millisecond, "Start never reached the spawn")
	cancel()
	err := awaitResult(t, started, "managed Start")
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, ErrRuntimeReapUnconfirmed)

	syscall.ForkLock.RUnlock()
	forkLockHeld = false
	awaitResult(t, managed.done, "managed SDK Start")
	awaitResult(t, managed.stopDone, "managed cleanup")
	require.ErrorIs(t, managed.Stop(), ErrRuntimeReapUnconfirmed)
}

type failingOwnedRuntime struct {
	err error
}

func (r failingOwnedRuntime) wait(time.Duration) error { return r.err }
func (r failingOwnedRuntime) running() bool            { return false }

func TestUnconfirmedOwnedRuntimeFailureIsSticky(t *testing.T) {
	client, _ := silentStdioClient(t)
	failure := errors.New("reap check failed")
	client.runtimeMu.Lock()
	client.runtimes = []*runtimeReap{{owned: failingOwnedRuntime{err: failure}}}
	client.runtimeMu.Unlock()

	err := client.ForceStop()
	require.ErrorIs(t, err, failure)
	require.ErrorIs(t, err, ErrRuntimeReapUnconfirmed)
	require.ErrorIs(t, client.Stop(), ErrRuntimeReapUnconfirmed)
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
	force, ok := client.(interface{ ForceStop() error })
	require.True(t, ok, "owned client must support ForceStop")
	seen := map[int]bool{}
	for i := range 3 {
		require.NoError(t, client.Start(t.Context()))
		pid := readRuntimePID(t, pidFile)
		require.False(t, seen[pid], "iteration %d must spawn a new runtime", i)
		seen[pid] = true
		require.NoError(t, force.ForceStop())
		require.True(t, childReaped(t, pid), "iteration %d: restarted runtime %d was not reaped", i, pid)
	}
}

func TestStartedRuntimeReplacesStaleRecordWhenLocatorMisses(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	pidFile := filepath.Join(t.TempDir(), "runtime.pid")
	t.Setenv(fakeStdioRuntimeEnv, "1")
	t.Setenv(fakeStdioRuntimeHang, "1")
	t.Setenv(fakeStdioRuntimePIDFile, pidFile)
	created := newCopilotClient(&copilot.ClientOptions{Mode: copilot.ModeCodingAgent, Runtime: copilot.SpawnedStdioConnection{Path: exe}})
	client, ok := created.(*copilotClientWrapper)
	require.True(t, ok)
	t.Cleanup(func() { _ = client.ForceStop() })

	stale := &runtimeReap{owned: linuxOwnedRuntime{pid: math.MaxInt32, start: "1"}}
	client.runtimeMu.Lock()
	client.runtimes = []*runtimeReap{stale}
	client.runtimeMu.Unlock()
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	hook := func() { close(entered); <-release }
	runtimeStartLocateHook.Store(&hook)
	t.Cleanup(func() { runtimeStartLocateHook.Store(nil); unblock() })

	started := make(chan error, 1)
	go func() { started <- client.Start(t.Context()) }()
	awaitResult(t, entered, "locator")
	client.runtimeMu.Lock()
	attempt := client.attempt
	client.runtimeMu.Unlock()
	require.NotNil(t, attempt)
	awaitResult(t, attempt.returned, "SDK Start")
	unblock()
	require.NoError(t, awaitResult(t, started, "Start"))
	require.False(t, attempt.located.Load(), "the test must exercise the post-Start fallback")
	pid := readRuntimePID(t, pidFile)
	client.runtimeMu.Lock()
	tracked := append([]*runtimeReap(nil), client.runtimes...)
	client.runtimeMu.Unlock()
	require.Len(t, tracked, 2)
	require.Same(t, stale, tracked[0])
	owned, ok := tracked[1].owned.(linuxOwnedRuntime)
	require.True(t, ok)
	require.Equal(t, pid, owned.pid)
	require.NoError(t, client.ForceStop())
	require.True(t, childReaped(t, pid))
}

// After the runtime exits unexpectedly, the SDK replaces it inside a later
// request without a wrapper Start. ForceStop must confirm the replacement's
// reap rather than the former, already reaped child.
func TestForceStopAfterSDKRestartReapsReplacementRuntime(t *testing.T) {
	reaps := observeRuntimeReaps(t)
	exe, err := os.Executable()
	require.NoError(t, err)
	pidFile := filepath.Join(t.TempDir(), "runtime.pid")
	t.Setenv(fakeStdioRuntimeEnv, "1")
	t.Setenv(fakeStdioRuntimeHang, "1")
	t.Setenv(fakeStdioRuntimePIDFile, pidFile)
	client := newCopilotClient(&copilot.ClientOptions{Mode: copilot.ModeCodingAgent, Runtime: copilot.SpawnedStdioConnection{Path: exe}})
	t.Cleanup(func() { _ = client.Stop() })
	wrapper, ok := client.(*copilotClientWrapper)
	require.True(t, ok)

	require.NoError(t, client.Start(t.Context()))
	former := readRuntimePID(t, pidFile)
	require.NoError(t, os.Remove(pidFile))
	require.NoError(t, syscall.Kill(former, syscall.SIGKILL))
	require.Eventually(t, func() bool { return childReaped(t, former) }, 10*time.Second, time.Millisecond,
		"the SDK must reap the unexpectedly exited runtime")

	// A request on the lost connection makes the SDK spawn a replacement.
	require.Eventually(t, func() bool {
		_, err := client.GetAuthStatus(t.Context())
		return err == nil
	}, 10*time.Second, 10*time.Millisecond, "the SDK never restarted the runtime")
	replacement := awaitRuntimePID(t, pidFile)
	require.NotEqual(t, former, replacement)
	require.False(t, childReaped(t, replacement), "the replacement must be live before stop")

	require.NoError(t, wrapper.ForceStop())
	require.Contains(t, reaps(), replacement, "ForceStop returned before confirming the replacement's reap")
	require.True(t, childReaped(t, replacement))
}
