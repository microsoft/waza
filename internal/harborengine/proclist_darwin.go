//go:build darwin

package harborengine

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

// zombieState is SZOMB from <sys/proc.h>.
const zombieState = 5

func timevalMicros(tv unix.Timeval) uint64 {
	return uint64(tv.Sec)*1_000_000 + uint64(tv.Usec)
}

// processTable lists pid -> (ppid, start time) in one kern.proc.all snapshot.
func processTable() (map[int]procInfo, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	table := make(map[int]procInfo, len(procs))
	for i := range procs {
		p := &procs[i]
		table[int(p.Proc.P_pid)] = procInfo{ppid: int(p.Eproc.Ppid), start: timevalMicros(p.Proc.P_starttime)}
	}
	return table, nil
}

func kinfoProc(pid int) (*unix.KinfoProc, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	// kern.proc.pid returns no data (reported as EIO) for a missing PID.
	if errors.Is(err, unix.EIO) || errors.Is(err, unix.ESRCH) || (err == nil && int(kp.Proc.P_pid) != pid) {
		return nil, errProcessGone
	}
	return kp, err
}

func procStartTime(pid int) (uint64, error) {
	kp, err := kinfoProc(pid)
	if err != nil {
		return 0, err
	}
	return timevalMicros(kp.Proc.P_starttime), nil
}

// openProcess records the listed start time; macOS has no pidfd, so each
// signal re-checks it and skips a PID that now names a different process.
func openProcess(pid int, info procInfo) (procHandle, error) {
	h := startTimeHandle{pid: pid, start: info.start, readStart: procStartTime, kill: syscall.Kill}
	start, err := procStartTime(pid)
	if err != nil {
		return nil, err
	}
	if start != info.start {
		return nil, errProcessGone
	}
	return h, nil
}

// waitExited blocks until the child pid exits without reaping it, using a
// kqueue NOTE_EXIT filter. A one-second poll of the zombie state guards
// against an exit that happened before the filter was registered.
func waitExited(pid int) error {
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(kq) }()
	var change unix.Kevent_t
	unix.SetKevent(&change, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	change.Fflags = unix.NOTE_EXIT
	changes := []unix.Kevent_t{change}
	events := make([]unix.Kevent_t, 1)
	timeout := unix.NsecToTimespec(1_000_000_000)
	for {
		n, err := unix.Kevent(kq, changes, events, &timeout)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		changes = nil
		if n > 0 {
			ev := events[0]
			if ev.Flags&unix.EV_ERROR != 0 {
				if errno := syscall.Errno(ev.Data); errno != unix.ESRCH {
					return errno
				}
				return nil
			}
			if ev.Fflags&unix.NOTE_EXIT != 0 {
				return nil
			}
		}
		kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if err == nil && kp.Proc.P_stat == zombieState {
			return nil
		}
	}
}
