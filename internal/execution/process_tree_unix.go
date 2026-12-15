//go:build !windows

package execution

import (
	"errors"
	"os/exec"
	"syscall"
)

type ownedProcessTree interface {
	terminate()
	cleanup()
}

type unixProcessTree struct {
	pid int
}

// startOwnedProcessTree starts cmd in its own process group so termination
// kills the adapter and any descendants it spawned.
func startOwnedProcessTree(cmd *exec.Cmd) (ownedProcessTree, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &unixProcessTree{pid: cmd.Process.Pid}, nil
}

// terminate kills the entire owned process group. Callers must invoke it before
// cmd.Wait() reaps the leader so u.pid/PGID cannot have been reused.
func (u *unixProcessTree) terminate() {
	if u == nil || u.pid <= 0 {
		return
	}
	if err := syscall.Kill(-u.pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(u.pid, syscall.SIGKILL)
	}
}

func (u *unixProcessTree) cleanup() {}

func processPIDAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
