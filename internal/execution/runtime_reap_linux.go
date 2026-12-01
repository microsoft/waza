//go:build linux

package execution

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// errRuntimeReapUnsupported reports a kernel or seccomp policy without
// pidfd_open (Linux 5.3+); confirmation is then skipped, as before this check.
var errRuntimeReapUnsupported = errors.New("pidfd process tracking is unavailable")

// reapPollInterval is how often a zombie is rechecked: Linux reports exit to
// a pidfd but has no event for another waiter reaping the child.
const reapPollInterval = 2 * time.Millisecond

type linuxOwnedRuntime struct {
	pid   int
	pidfd int
}

// locateOwnedRuntime finds the live direct child carrying token. Only a
// running child exposes its environment, so call it before stopping.
func locateOwnedRuntime(token string) (ownedRuntime, error) {
	if token == "" {
		return nil, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("listing processes: %w", err)
	}
	self := os.Getpid()
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !ownsRuntime(pid, self, token) {
			continue
		}
		pidfd, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			if errors.Is(err, unix.ESRCH) {
				return nil, nil
			}
			if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) {
				return nil, fmt.Errorf("%w: %w", errRuntimeReapUnsupported, err)
			}
			return nil, fmt.Errorf("opening runtime process %d: %w", pid, err)
		}
		// The pidfd pins the process; recheck that the PID was not reused
		// between the scan and opening it.
		if !ownsRuntime(pid, self, token) {
			_ = unix.Close(pidfd)
			return nil, nil
		}
		return &linuxOwnedRuntime{pid: pid, pidfd: pidfd}, nil
	}
	return nil, nil
}

func ownsRuntime(pid, self int, token string) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	// The command name may contain spaces or parentheses; fields resume
	// after its final ')': state, then ppid.
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return false
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 2 || fields[1] != strconv.Itoa(self) {
		return false
	}
	environ, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		return false
	}
	want := runtimeOwnerEnv + "=" + token
	found := false
	for _, entry := range bytes.Split(environ, []byte{0}) {
		if strings.HasPrefix(string(entry), runtimeOwnerEnv+"=") {
			found = string(entry) == want
		}
	}
	return found
}

func (r *linuxOwnedRuntime) wait(timeout time.Duration) error {
	defer func() { _ = unix.Close(r.pidfd) }()
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("copilot runtime process %d was not reaped within %s", r.pid, timeout)
		}
		// A pidfd becomes readable once the process exits.
		fds := []unix.PollFd{{Fd: int32(r.pidfd), Events: unix.POLLIN}}
		ms := int(min(remaining, reapPollInterval).Milliseconds())
		if _, err := unix.Poll(fds, max(ms, 1)); err != nil && !errors.Is(err, unix.EINTR) {
			return fmt.Errorf("waiting for copilot runtime process %d: %w", r.pid, err)
		}
		if fds[0].Revents == 0 {
			continue
		}
		// Observe without reaping: the SDK's monitor is the only reaper.
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PIDFD, r.pidfd, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
		switch {
		case errors.Is(err, unix.ECHILD):
			return nil
		case errors.Is(err, unix.EINTR):
		case errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EPERM):
			// waitid(P_PIDFD) needs Linux 5.4 and may be filtered by seccomp.
			return fmt.Errorf("%w: waitid(P_PIDFD): %w", errRuntimeReapUnsupported, err)
		case err != nil:
			return fmt.Errorf("checking copilot runtime process %d: %w", r.pid, err)
		}
		time.Sleep(min(time.Until(deadline), reapPollInterval))
	}
}
