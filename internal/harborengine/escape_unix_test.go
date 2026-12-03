//go:build !windows

package harborengine

import "syscall"

// startEscapedChild starts a heartbeat child in a new session, outside
// Harbor's process group, and leaves it running.
func startEscapedChild() error {
	child := helperCmd("child")
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return child.Start()
}
