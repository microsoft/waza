//go:build windows

package harborengine

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// startEscapedChild leaves an orphaned heartbeat grandchild in a new process
// group. Its parent has exited, so a parent-tree kill cannot find it.
func startEscapedChild() error {
	middle := helperCmd("middle")
	middle.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	return middle.Run()
}
