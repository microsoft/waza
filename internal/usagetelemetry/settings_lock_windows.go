package usagetelemetry

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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
	f, nativeErr := createSettingsLockNative(path)
	switch {
	case nativeErr == nil:
		return f, nil
	case errors.Is(nativeErr, windows.STATUS_DELETE_PENDING):
		return nil, errSettingsLockDeleting
	case errors.Is(nativeErr, windows.STATUS_OBJECT_NAME_COLLISION):
		return nil, fs.ErrExist
	default:
		return nil, err
	}
}

func createSettingsLockNative(path string) (*os.File, error) {
	name, err := windows.NewNTUnicodeString(filepath.Base(path))
	if err != nil {
		return nil, err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer dir.Close() //nolint:errcheck // read-only directory handle
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(dir.Fd()),
		ObjectName:    name,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, windows.FILE_GENERIC_WRITE, &attrs, &status, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}
