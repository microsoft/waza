//go:build !windows

package usagetelemetry

import "os"

func openSettingsLock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}

func settingsLockRemovalContended(string, error) bool { return false }
