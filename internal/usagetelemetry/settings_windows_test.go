package usagetelemetry

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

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
	denySettingsLockAccess(t, filepath.Dir(path), windows.FILE_LIST_DIRECTORY)
	dir, err := os.Open(filepath.Dir(path))
	if err == nil {
		require.NoError(t, dir.Close())
	}
	require.ErrorIs(t, err, fs.ErrPermission, "fixture must deny directory listing")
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
	const fileAddFile = 0x2
	denySettingsLockAccess(t, dir, fileAddFile)

	synctest.Test(t, func(t *testing.T) {
		done := make(chan error, 1)
		go func() { done <- Enable(path) }()
		synctest.Wait()
		require.Len(t, done, 1, "an unwritable directory must not enter the contention wait")
		requireSettingsLockPermissionError(t, <-done, "open", path+".lock")
	})
}

func TestSettingsLockPreservesWindowsStaleRemovalError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	lock := path + ".lock"
	writeFile(t, lock, "")
	// Either DELETE on the lock or FILE_DELETE_CHILD on its parent can authorize removal.
	const fileDeleteChild = 0x40
	denySettingsLockAccess(t, lock, windows.DELETE)
	denySettingsLockAccess(t, dir, fileDeleteChild)
	requireSettingsLockPermissionError(t, os.Remove(lock), "remove", lock)

	synctest.Test(t, func(t *testing.T) {
		old := time.Now().Add(-2 * staleLockAge)
		require.NoError(t, os.Chtimes(lock, old, old))
		requireSettingsLockPermissionError(t, Enable(path), "remove", lock)
	})
	require.FileExists(t, lock)
}

func TestSettingsLockPreservesWindowsStatError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	lock := path + ".lock"
	writeFile(t, lock, "")
	denySettingsLockAccess(t, lock, windows.FILE_READ_ATTRIBUTES)
	denySettingsLockAccess(t, dir, windows.FILE_LIST_DIRECTORY)
	_, statErr := os.Stat(lock)
	require.ErrorIs(t, statErr, fs.ErrPermission)
	require.ErrorIs(t, Enable(path), fs.ErrPermission)
}

func requireSettingsLockPermissionError(t *testing.T, err error, op, path string) {
	t.Helper()
	require.ErrorIs(t, err, fs.ErrPermission)
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	var pathErr *os.PathError
	require.ErrorAs(t, err, &pathErr)
	require.Equal(t, op, pathErr.Op)
	require.Equal(t, path, pathErr.Path)
}

func denySettingsLockAccess(t *testing.T, path string, access uint32) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	sid := user.User.Sid.String()
	orig, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	origDACL, _, err := orig.DACL()
	require.NoError(t, err)
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(D;;0x%x;;;%s)(A;;FA;;;%s)", access, sid, sid))
	require.NoError(t, err)
	dacl, _, err := sd.DACL()
	require.NoError(t, err)
	require.NoError(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil))
	t.Cleanup(func() {
		require.NoError(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION, nil, nil, origDACL, nil))
	})
}
