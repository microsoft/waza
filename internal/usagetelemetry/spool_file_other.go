//go:build !windows

package usagetelemetry

import "os"

func createSpoolFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}
