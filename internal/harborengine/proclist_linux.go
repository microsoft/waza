//go:build linux

package harborengine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// processTable reads pid -> (ppid, start time) from /proc. Processes that
// exit while the table is read are skipped.
func processTable() (map[int]procInfo, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	table := map[int]procInfo{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		info, err := readProcStat(pid)
		if errors.Is(err, errProcessGone) {
			continue
		}
		if err != nil {
			return nil, err
		}
		table[pid] = info
	}
	return table, nil
}

func readProcStat(pid int) (procInfo, error) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return procInfo{}, errProcessGone
	}
	if err != nil {
		return procInfo{}, err
	}
	// The command name may contain spaces or ')'; fields resume after the last
	// ')' with field 3 (state). ppid is field 4 and starttime is field 22.
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return procInfo{}, fmt.Errorf("unexpected /proc/%d/stat format", pid)
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 20 {
		return procInfo{}, fmt.Errorf("unexpected /proc/%d/stat format", pid)
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return procInfo{}, fmt.Errorf("unexpected /proc/%d/stat parent: %w", pid, err)
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return procInfo{}, fmt.Errorf("unexpected /proc/%d/stat start time: %w", pid, err)
	}
	return procInfo{ppid: ppid, start: start}, nil
}

func procStartTime(pid int) (uint64, error) {
	info, err := readProcStat(pid)
	return info.start, err
}

// openProcess pins a listed process with a pidfd, then confirms the pidfd
// names the listed process (same start time). Signals through the pidfd can
// never reach a later process that reuses the PID. Kernels without pidfd
// support fall back to re-checking the start time before each signal.
func openProcess(pid int, info procInfo) (procHandle, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	switch {
	case errors.Is(err, unix.ESRCH):
		return nil, errProcessGone
	case errors.Is(err, unix.ENOSYS):
		return startTimeHandle{pid: pid, start: info.start, readStart: procStartTime, kill: syscall.Kill}, nil
	case err != nil:
		return nil, err
	}
	start, err := procStartTime(pid)
	if err == nil && start != info.start {
		err = errProcessGone
	}
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return pidfdHandle(fd), nil
}

type pidfdHandle int

func (h pidfdHandle) signal(sig syscall.Signal) error {
	err := unix.PidfdSendSignal(int(h), sig, nil, 0)
	if errors.Is(err, unix.ESRCH) {
		return errProcessGone
	}
	return err
}

func (h pidfdHandle) close() { _ = unix.Close(int(h)) }

// waitExited blocks until the child pid exits without reaping it.
func waitExited(pid int) error {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
