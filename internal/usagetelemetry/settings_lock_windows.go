package usagetelemetry

import (
	"errors"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openSettingsLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return f, err
	}

	// CreateFile reports both delete-pending and access denied as access
	// denied. Retry the exclusive create with the native status available.
	handle, nativeErr := openSettingsLockNative(path, windows.FILE_GENERIC_WRITE, windows.FILE_CREATE)
	switch {
	case nativeErr == nil:
		return os.NewFile(uintptr(handle), path), nil
	case errors.Is(nativeErr, windows.STATUS_DELETE_PENDING):
		return nil, errSettingsLockDeleting
	case errors.Is(nativeErr, windows.STATUS_OBJECT_NAME_COLLISION):
		return nil, fs.ErrExist
	default:
		return nil, err
	}
}

func settingsLockRemovalContended(path string, err error) bool {
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_DELETE_PENDING) {
		return true
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return false
	}
	handle, probeErr := openSettingsLockNative(path, windows.SYNCHRONIZE, windows.FILE_OPEN)
	if probeErr == nil {
		_ = windows.CloseHandle(handle) // No mutation or data I/O was performed.
		return false
	}
	return errors.Is(probeErr, windows.STATUS_DELETE_PENDING) || errors.Is(probeErr, windows.STATUS_OBJECT_NAME_NOT_FOUND)
}

var rtlFreeUnicodeString = windows.NewLazySystemDLL("ntdll.dll").NewProc("RtlFreeUnicodeString")

func openSettingsLockNative(path string, access, disposition uint32) (windows.Handle, error) {
	dosName, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	var name windows.NTUnicodeString
	if err := windows.RtlDosPathNameToNtPathName(dosName, &name, nil, nil); err != nil {
		return windows.InvalidHandle, err
	}
	defer func() {
		// RtlFreeUnicodeString returns void; Proc.Call reports unrelated last-error state.
		_, _, _ = rtlFreeUnicodeString.Call(uintptr(unsafe.Pointer(&name)))
	}()
	attrs := windows.OBJECT_ATTRIBUTES{
		ObjectName: &name,
		Attributes: windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, access, &attrs, &status, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		disposition, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return handle, err
}
