//go:build windows

package harborengine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// runProcessTree runs Harbor inside a Job Object with KILL_ON_JOB_CLOSE.
// Harbor starts suspended so it cannot spawn a child before it joins the job;
// every descendant, including ones that detach from their parent or console
// group, inherits the job and is terminated on cancellation or when waza
// releases the job. If the job cannot be set up, Harbor is not left running.
func runProcessTree(_ context.Context, cmd *exec.Cmd) (runErr, treeErr error) {
	job, err := newKillOnCloseJob()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errProcessTreeSetup, err)
	}
	// Closing the last handle terminates anything Harbor left behind.
	defer func() { _ = windows.CloseHandle(job) }()

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	// exec calls Cancel from its own goroutine as soon as ctx is done, which
	// can be while Harbor is still being assigned and resumed. setupMu makes
	// Cancel wait for setup so it never races thread resumption or acts on a
	// still-empty job.
	var setupMu sync.Mutex
	var cancelErr error
	cmd.Cancel = func() error {
		setupMu.Lock()
		defer setupMu.Unlock()
		if err := windows.TerminateJobObject(job, 1); err != nil {
			cancelErr = fmt.Errorf("terminating Harbor job object: %w", err)
			return cancelErr
		}
		return nil
	}
	setupMu.Lock()
	if err := cmd.Start(); err != nil {
		setupMu.Unlock()
		return err, nil
	}
	if err := assignAndResume(job, cmd.Process.Pid); err != nil {
		setupMu.Unlock()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("%w: %v", errProcessTreeSetup, err)
	}
	setupMu.Unlock()
	runErr = cmd.Wait()
	return runErr, cancelErr
}

func newKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("creating job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("configuring job object: %w", err)
	}
	return job, nil
}

func assignAndResume(job windows.Handle, pid int) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("opening Harbor process: %w", err)
	}
	defer func() { _ = windows.CloseHandle(process) }()
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return fmt.Errorf("assigning Harbor to job object: %w", err)
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("listing Harbor threads: %w", err)
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	resumed := 0
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != uint32(pid) {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return fmt.Errorf("opening Harbor thread: %w", err)
		}
		_, err = windows.ResumeThread(thread)
		_ = windows.CloseHandle(thread)
		if err != nil {
			return fmt.Errorf("resuming Harbor thread: %w", err)
		}
		resumed++
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return fmt.Errorf("listing Harbor threads: %w", err)
	}
	if resumed == 0 {
		return errors.New("harbor process has no thread to resume")
	}
	return nil
}
