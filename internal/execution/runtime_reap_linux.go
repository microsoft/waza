//go:build linux

package execution

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// reapPollInterval is how often the runtime's process entry is rechecked:
// Linux has no event for another waiter reaping a child.
const reapPollInterval = 2 * time.Millisecond

// linuxOwnedRuntime identifies a direct child by PID and kernel start time,
// so a reused PID is never mistaken for it. It needs only procfs, not pidfd.
// It is a comparable value: equal identities describe the same process.
type linuxOwnedRuntime struct {
	pid   int
	start string
}

// runtimeReapSupported reports that a killed runtime can remain an unreaped
// zombie that confirmation must wait out.
const runtimeReapSupported = true

// runtimeReapObserved, when set by tests, receives each PID whose reap was
// confirmed, so they can prove a stop waited rather than merely raced.
var runtimeReapObserved atomic.Pointer[func(pid int)]

// childrenFileSupported reports whether the kernel lists each thread's
// children (CONFIG_PROC_CHILDREN); the main thread's ID is the process ID.
var childrenFileSupported = sync.OnceValue(func() bool {
	_, err := os.Stat(fmt.Sprintf("/proc/self/task/%d/children", os.Getpid()))
	return err == nil
})

// locateOwnedRuntime finds the live direct child carrying token by scanning
// every process. Only a running child exposes its environment, so call it
// before stopping.
func locateOwnedRuntime(token string) (ownedRuntime, error) {
	if token == "" {
		return nil, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("listing processes: %w", err)
	}
	pids := make([]int, 0, len(entries))
	for _, entry := range entries {
		if pid, err := strconv.Atoi(entry.Name()); err == nil {
			pids = append(pids, pid)
		}
	}
	return ownedAmong(token, pids), nil
}

// pollOwnedRuntime is a cheaper locateOwnedRuntime for repeated polling. The
// kernel's children lists may skip an entry while siblings change, which a
// later poll repeats, so single-shot lookups use the full scan instead.
func pollOwnedRuntime(token string) (ownedRuntime, error) {
	if token == "" || !childrenFileSupported() {
		return locateOwnedRuntime(token)
	}
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return nil, fmt.Errorf("listing threads: %w", err)
	}
	var pids []int
	for _, task := range tasks {
		// A thread can exit between listing and reading; its children were
		// reparented to another thread, which is read too.
		raw, err := os.ReadFile("/proc/self/task/" + task.Name() + "/children")
		if err != nil {
			continue
		}
		for _, field := range strings.Fields(string(raw)) {
			if pid, err := strconv.Atoi(field); err == nil {
				pids = append(pids, pid)
			}
		}
	}
	return ownedAmong(token, pids), nil
}

func ownedAmong(token string, pids []int) ownedRuntime {
	self := strconv.Itoa(os.Getpid())
	for _, pid := range pids {
		start, ok := childStart(pid, self)
		if !ok || !carriesOwnerToken(pid, token) {
			continue
		}
		// The environment must describe the same process as the start time:
		// recheck that the PID was not reused between the two reads.
		if again, ok := childStart(pid, self); !ok || again != start {
			continue
		}
		return linuxOwnedRuntime{pid: pid, start: start}
	}
	return nil
}

// procStat returns the fields after the command name, which may contain
// spaces or parentheses: state, ppid, ..., starttime at index 19.
func procStat(pid int) ([]string, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return nil, err
	}
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return nil, fmt.Errorf("malformed /proc/%d/stat", pid)
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 20 {
		return nil, fmt.Errorf("malformed /proc/%d/stat", pid)
	}
	return fields, nil
}

func childStart(pid int, self string) (string, bool) {
	fields, err := procStat(pid)
	if err != nil || fields[1] != self {
		return "", false
	}
	return fields[19], true
}

func carriesOwnerToken(pid int, token string) bool {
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

// running reports whether the same process is still executing; a zombie has
// exited and awaits only the SDK's reap.
func (r linuxOwnedRuntime) running() bool {
	fields, err := procStat(r.pid)
	return err == nil && fields[19] == r.start && fields[0] != "Z" && fields[0] != "X"
}

// wait observes the process entry without signaling or reaping it: the SDK's
// monitor is the only reaper. The entry persists while the child is a zombie
// and disappears, or is reused with another start time, once it is reaped.
func (r linuxOwnedRuntime) wait(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		fields, err := procStat(r.pid)
		reaped := false
		switch {
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH):
			reaped = true
		case err != nil:
			return fmt.Errorf("checking copilot runtime process %d: %w", r.pid, err)
		case fields[19] != r.start:
			reaped = true
		}
		if reaped {
			if observe := runtimeReapObserved.Load(); observe != nil {
				(*observe)(r.pid)
			}
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("copilot runtime process %d was not reaped within %s", r.pid, timeout)
		}
		time.Sleep(reapPollInterval)
	}
}
