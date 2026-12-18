package fixturedir

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// TestRemoveAllOutlastsExternalHandle reproduces #1282: another process holds
// a fixture file open without FILE_SHARE_DELETE when cleanup starts.
func TestRemoveAllOutlastsExternalHandle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fixture")
	require.NoError(t, os.Mkdir(dir, 0o700))
	path := filepath.Join(dir, "waza.exe")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	name, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	t.Cleanup(func() {
		if handle != windows.InvalidHandle {
			require.NoError(t, windows.CloseHandle(handle))
		}
	})

	var held error
	release := func(path string) error {
		err := os.RemoveAll(path)
		if held == nil {
			held = err
			require.NoError(t, windows.CloseHandle(handle))
			handle = windows.InvalidHandle
		}
		return err
	}
	require.NoError(t, removeAll(dir, release, sharingViolation, time.Now, time.Sleep))
	require.ErrorIs(t, held, windows.ERROR_SHARING_VIOLATION, "bare os.RemoveAll must fail while the handle is held")
	require.NoDirExists(t, dir)
}
