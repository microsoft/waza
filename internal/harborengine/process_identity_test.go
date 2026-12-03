//go:build linux || darwin

package harborengine

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"testing"
)

// TestSuperviseExitRunsStopWhenExitRacesCancel covers Harbor exiting at the
// same moment the context is canceled: select may take either branch, and stop
// must run exactly once in both cases. This only verifies that stop is invoked;
// detached descendants already reparented to init by Harbor's exit are out of
// reach and remain a documented residual.
func TestSuperviseExitRunsStopWhenExitRacesCancel(t *testing.T) {
	for range 200 {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		exited := make(chan error, 1)
		exited <- nil
		var stops []int
		err := superviseExit(ctx, 42, exited, func(pid int) error {
			stops = append(stops, pid)
			return nil
		})
		if err != nil {
			t.Fatalf("superviseExit error = %v", err)
		}
		if len(stops) != 1 || stops[0] != 42 {
			t.Fatalf("stop calls = %v, want [42]", stops)
		}
	}
}

func TestSuperviseExitSkipsStopOnNormalExit(t *testing.T) {
	exited := make(chan error, 1)
	exited <- nil
	stopped := false
	if err := superviseExit(context.Background(), 42, exited, func(int) error {
		stopped = true
		return nil
	}); err != nil || stopped {
		t.Fatalf("superviseExit = %v, stopped = %v; want nil, false", err, stopped)
	}
}

func TestSuperviseExitStopsTreeWhenExitUnobservable(t *testing.T) {
	exited := make(chan error, 1)
	exited <- syscall.EINVAL
	stops := 0
	err := superviseExit(context.Background(), 42, exited, func(int) error {
		stops++
		return nil
	})
	if stops != 1 || !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("stops = %d, err = %v; want 1 and EINVAL", stops, err)
	}
}

func TestStartTimeHandleSkipsReusedPID(t *testing.T) {
	for _, tc := range []struct {
		name      string
		current   uint64
		readErr   error
		wantErr   error
		wantKills int
	}{
		{name: "same process", current: 100, wantKills: 1},
		{name: "pid reused", current: 200, wantErr: errProcessGone},
		{name: "process gone", readErr: errProcessGone, wantErr: errProcessGone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kills := 0
			h := startTimeHandle{
				pid:       4242,
				start:     100,
				readStart: func(int) (uint64, error) { return tc.current, tc.readErr },
				kill: func(pid int, sig syscall.Signal) error {
					if pid != 4242 || sig != syscall.SIGKILL {
						t.Errorf("kill(%d, %v)", pid, sig)
					}
					kills++
					return nil
				},
			}
			if err := h.signal(syscall.SIGKILL); !errors.Is(err, tc.wantErr) {
				t.Fatalf("signal error = %v, want %v", err, tc.wantErr)
			}
			if kills != tc.wantKills {
				t.Fatalf("kill called %d times, want %d", kills, tc.wantKills)
			}
		})
	}
}

func TestOpenProcessRejectsStartTimeMismatch(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	pid := cmd.Process.Pid
	table, err := processTable()
	if err != nil {
		t.Fatal(err)
	}
	info, ok := table[pid]
	if !ok {
		t.Fatalf("process %d missing from process table", pid)
	}
	if info.ppid != syscall.Getpid() {
		t.Fatalf("ppid = %d, want %d", info.ppid, syscall.Getpid())
	}

	stale := info
	stale.start++
	if h, err := openProcess(pid, stale); !errors.Is(err, errProcessGone) || h != nil {
		t.Fatalf("openProcess with mismatched start = %v, %v; want errProcessGone", h, err)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("process was signaled despite start-time mismatch: %v", err)
	}

	h, err := openProcess(pid, info)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	if err := h.signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("wait = %v, want SIGKILL", err)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); !ok || status.Signal() != syscall.SIGKILL {
		t.Fatalf("wait = %v, want SIGKILL", err)
	}
}
