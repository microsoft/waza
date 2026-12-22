package usagetelemetry

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestSettingsLockWaitsForWindowsDeletion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.json")
	lock := path + ".lock"
	writeFile(t, lock, "")
	name, err := windows.UTF16PtrFromString(lock)
	require.NoError(t, err)
	holder, err := windows.CreateFile(name, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	t.Cleanup(func() {
		if holder != windows.InvalidHandle {
			require.NoError(t, windows.CloseHandle(holder))
		}
	})
	deleteFile := byte(1)
	require.NoError(t, windows.SetFileInformationByHandle(holder, windows.FileDispositionInfo, &deleteFile, 1))
	probe, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		require.NoError(t, probe.Close())
	}
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED, "fixture must hold a delete-pending lock")
	synctest.Test(t, func(t *testing.T) {
		require.ErrorIs(t, withSettingsLock(path, func() error {
			return fmt.Errorf("callback ran before deletion completed")
		}), errSettingsLocked)

		done := make(chan error, 1)
		go func() { done <- Enable(path) }()
		synctest.Wait()
		require.Empty(t, done, "acquisition must wait for the pending delete")
		require.NoError(t, windows.CloseHandle(holder))
		holder = windows.InvalidHandle
		require.NoError(t, <-done)
	})
	settings, err := LoadSettings(path)
	require.NoError(t, err)
	require.Equal(t, CollectionEnabled, settings.Collection)
	require.NoFileExists(t, lock)
}

func TestSettingsLockPreservesWindowsPermissionError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	sid := user.User.Sid.String()
	const fileAddFile = 0x2
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(D;;0x%x;;;%s)(A;;FA;;;%s)", fileAddFile, sid, sid))
	require.NoError(t, err)
	dacl, _, err := sd.DACL()
	require.NoError(t, err)
	require.NoError(t, windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil))

	synctest.Test(t, func(t *testing.T) {
		done := make(chan error, 1)
		go func() { done <- Enable(path) }()
		synctest.Wait()
		require.Len(t, done, 1, "an unwritable directory must not enter the contention wait")
		openErr := <-done
		require.ErrorIs(t, openErr, fs.ErrPermission)
		require.ErrorIs(t, openErr, windows.ERROR_ACCESS_DENIED)
		var pathErr *os.PathError
		require.ErrorAs(t, openErr, &pathErr)
		require.Equal(t, path+".lock", pathErr.Path)
	})
}
