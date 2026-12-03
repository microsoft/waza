//go:build !windows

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

// runProcessTree runs Harbor in its own process group. Cancellation freezes
// the group, walks the parent/child tree to find descendants that left the
// group (for example with setsid), freezes those too, then SIGKILLs the group
// and every process found. Processes that were already orphaned (reparented
// away from the Harbor tree) before cancellation cannot be identified this
// way; see the Harbor engine docs.
func runProcessTree(_ context.Context, cmd *exec.Cmd) (runErr, treeErr error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var cancelErr error
	cmd.Cancel = func() error {
		cancelErr = stopTree(cmd.Process.Pid)
		return cancelErr
	}
	if err := cmd.Start(); err != nil {
		return err, nil
	}
	runErr = cmd.Wait()
	// Reap anything still in Harbor's group after a normal exit.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, syscall.EPERM) {
		cancelErr = errors.Join(cancelErr, fmt.Errorf("killing Harbor process group: %w", err))
	}
	return runErr, cancelErr
}

func stopTree(root int) error {
	var errs []error
	signal := func(pid int, sig syscall.Signal) {
		if err := syscall.Kill(pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, fmt.Errorf("signaling process %d: %w", pid, err))
		}
	}
	signal(-root, syscall.SIGSTOP)
	found := map[int]bool{root: true}
	for range maxDescendantScans {
		parents, err := processParents()
		if err != nil {
			errs = append(errs, fmt.Errorf("listing Harbor descendants: %w", err))
			break
		}
		added := false
		for _, pid := range descendants(parents, root) {
			if !found[pid] {
				found[pid] = true
				added = true
				signal(pid, syscall.SIGSTOP)
			}
		}
		if !added {
			break
		}
	}
	signal(-root, syscall.SIGKILL)
	for pid := range found {
		signal(pid, syscall.SIGKILL)
	}
	return errors.Join(errs...)
}

// descendants returns every transitive child of root in a pid->ppid map.
func descendants(parents map[int]int, root int) []int {
	children := map[int][]int{}
	for pid, ppid := range parents {
		children[ppid] = append(children[ppid], pid)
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
