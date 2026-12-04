//go:build linux || darwin

package harborengine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
)

// maxDescendantScans bounds how often cancellation re-lists processes to
// catch children forked while earlier descendants were being stopped.
const maxDescendantScans = 5

// errProcessGone means a listed process exited or its PID now belongs to a
// different process, so it must not be signaled.
var errProcessGone = errors.New("process exited or its PID was reused")

// procInfo is one process table entry. start is the kernel start time, which
// together with the PID identifies a process across PID reuse.
type procInfo struct {
	ppid  int
	start uint64
}

// procHandle signals one discovered descendant only while it is still the
// process that was listed.
type procHandle interface {
	signal(sig syscall.Signal) error
	close()
}

// runProcessTree runs Harbor in its own process group. Harbor is not reaped
// until every group signal has been sent: waitExited observes its exit without
// reaping, so Harbor's PID (and therefore its PGID) stays reserved as a zombie
// and cannot be reused by an unrelated process while waza signals -pid.
// cmd.Wait, which reaps, runs last. exec's own context cancellation is
// disabled because it could fire after cmd.Wait has reaped Harbor.
//
// Cancellation freezes the group, walks the parent/child tree to find
// descendants that left the group (for example with setsid), freezes those
// too, then SIGKILLs the group and every process found. Descendants are
// signaled through identity-checked handles (see openProcess). Processes that
// were already orphaned away from the Harbor tree before cancellation cannot
// be identified this way, and neither can detached descendants (outside
// Harbor's group) that outlive Harbor's own exit: the kernel reparents them
// to init as soon as Harbor exits, even while Harbor is unreaped. This is a
// documented residual; see the Harbor engine docs.
func runProcessTree(ctx context.Context, cmd *exec.Cmd) (runErr, treeErr error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return nil }
	if err := cmd.Start(); err != nil {
		return err, nil
	}
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- waitExited(pid) }()
	treeErr = superviseExit(ctx, pid, exited, stopTree)
	// Reap anything left in Harbor's group after exit; Harbor is still an
	// unreaped zombie here, so the PGID cannot have been reused.
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, syscall.EPERM) {
		treeErr = errors.Join(treeErr, fmt.Errorf("killing Harbor process group: %w", err))
	}
	return cmd.Wait(), treeErr
}

// superviseExit waits until Harbor (pid) has exited without reaping it, and
// runs stop on the tree when the context is canceled. If Harbor exits as the
// context is canceled, select may pick the exit branch, so cancellation is
// re-checked afterwards and stop still runs while Harbor is unreaped. That
// stops Harbor's group and any descendants still attached to the tree, but
// detached descendants were reparented to init when Harbor exited and cannot
// be found through ppid; they are a documented residual.
func superviseExit(ctx context.Context, pid int, exited <-chan error, stop func(int) error) error {
	var waitErr, treeErr error
	stopped := false
	select {
	case waitErr = <-exited:
	case <-ctx.Done():
		treeErr = stop(pid)
		stopped = true
		waitErr = <-exited
	}
	if !stopped && (waitErr != nil || ctx.Err() != nil) {
		treeErr = stop(pid)
	}
	if waitErr != nil {
		// Harbor's exit could not be observed; it is still unreaped, so the
		// group was stopped safely above before cmd.Wait reaps it.
		treeErr = errors.Join(treeErr, fmt.Errorf("waiting for Harbor: %w", waitErr))
	}
	return treeErr
}

type procKey struct {
	pid   int
	start uint64
}

// stopTree must only be called while root is an unreaped child, so that the
// group signals below cannot reach a process that reused root's PID.
func stopTree(root int) error {
	var errs []error
	signalGroup := func(sig syscall.Signal) {
		if err := syscall.Kill(-root, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, fmt.Errorf("signaling Harbor process group: %w", err))
		}
	}
	signal := func(key procKey, h procHandle, sig syscall.Signal) {
		if err := h.signal(sig); err != nil && !errors.Is(err, errProcessGone) {
			errs = append(errs, fmt.Errorf("signaling process %d: %w", key.pid, err))
		}
	}
	signalGroup(syscall.SIGSTOP)
	handles := map[procKey]procHandle{}
	defer func() {
		for _, h := range handles {
			h.close()
		}
	}()
	for range maxDescendantScans {
		table, err := processTable()
		if err != nil {
			errs = append(errs, fmt.Errorf("listing Harbor descendants: %w", err))
			break
		}
		added := false
		for _, pid := range descendants(table, root) {
			key := procKey{pid: pid, start: table[pid].start}
			if _, ok := handles[key]; ok {
				continue
			}
			h, err := openProcess(pid, table[pid])
			if errors.Is(err, errProcessGone) {
				continue
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("opening process %d: %w", pid, err))
				continue
			}
			handles[key] = h
			added = true
			signal(key, h, syscall.SIGSTOP)
		}
		if !added {
			break
		}
	}
	signalGroup(syscall.SIGKILL)
	for key, h := range handles {
		signal(key, h, syscall.SIGKILL)
	}
	return errors.Join(errs...)
}

// startTimeHandle re-reads the process start time immediately before each
// signal and skips the signal when the PID now names a different process.
// A PID reused between that read and the kill is not excluded, but start
// times are re-checked per signal, which narrows the window to a few syscalls.
type startTimeHandle struct {
	pid       int
	start     uint64
	readStart func(pid int) (uint64, error)
	kill      func(pid int, sig syscall.Signal) error
}

func (h startTimeHandle) signal(sig syscall.Signal) error {
	start, err := h.readStart(h.pid)
	if err != nil {
		return err
	}
	if start != h.start {
		return errProcessGone
	}
	if err := h.kill(h.pid, sig); errors.Is(err, syscall.ESRCH) {
		return errProcessGone
	} else if err != nil {
		return err
	}
	return nil
}

func (startTimeHandle) close() {}

// descendants returns every transitive child of root in the process table.
func descendants(table map[int]procInfo, root int) []int {
	children := map[int][]int{}
	for pid, info := range table {
		children[info.ppid] = append(children[info.ppid], pid)
	}
	var out []int
	queue := []int{root}
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, child := range children[pid] {
			if !seen[child] {
				seen[child] = true
				out = append(out, child)
				queue = append(queue, child)
			}
		}
	}
	return out
}
