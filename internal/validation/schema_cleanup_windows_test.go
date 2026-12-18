package validation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/microsoft/waza/internal/testutil/fixturedir"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func schemaCLILockDetail(dir string, err error) string {
	var pathErr *os.PathError
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || !errors.As(err, &pathErr) ||
		!strings.EqualFold(filepath.Clean(pathErr.Path), filepath.Join(dir, "waza.exe")) {
		return ""
	}
	holders, err := schemaCLICandidateHolders(pathErr.Path)
	switch {
	case err != nil:
		return fmt.Sprintf("Restart Manager query failed: %v", err)
	case len(holders) == 0:
		return "Restart Manager reported no candidate holders"
	default:
		return fmt.Sprintf("Restart Manager candidate holders (snapshot, not proof of lock ownership): %v", holders)
	}
}

// restartManagerProcessInfo mirrors RM_PROCESS_INFO from restartmanager.h.
type restartManagerProcessInfo struct {
	pid         uint32
	start       windows.Filetime
	name        [256]uint16
	service     [64]uint16
	appType     uint32
	appStatus   uint32
	sessionID   uint32
	restartable int32
}

func schemaCLICandidateHolders(path string) (holders []string, err error) {
	filename, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	dll := windows.NewLazySystemDLL("Rstrtmgr.dll")
	start, end := dll.NewProc("RmStartSession"), dll.NewProc("RmEndSession")
	register, list := dll.NewProc("RmRegisterResources"), dll.NewProc("RmGetList")
	for _, proc := range []*windows.LazyProc{start, end, register, list} {
		if err := proc.Find(); err != nil {
			return nil, err
		}
	}
	var session uint32
	var key [33]uint16
	// Restart Manager returns the Win32 status directly, not through GetLastError.
	status, _, _ := start.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0])))
	if status != 0 {
		return nil, fmt.Errorf("RmStartSession: %w", syscall.Errno(status))
	}
	defer func() {
		status, _, _ := end.Call(uintptr(session))
		if status != 0 {
			err = errors.Join(err, fmt.Errorf("RmEndSession: %w", syscall.Errno(status)))
		}
	}()
	files := [1]*uint16{filename}
	status, _, _ = register.Call(uintptr(session), 1, uintptr(unsafe.Pointer(&files[0])), 0, 0, 0, 0)
	if status != 0 {
		return nil, fmt.Errorf("RmRegisterResources: %w", syscall.Errno(status))
	}
	entries, err := restartManagerList(list, session)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := "<unknown>"
		if app := windows.UTF16ToString(entry.name[:]); app != "" {
			name = filepath.Base(app)
		}
		holders = append(holders, fmt.Sprintf("pid=%d app=%q", entry.pid, name))
	}
	sort.Strings(holders)
	return holders, nil
}

// restartManagerList sizes the buffer from RmGetList itself: the first call
// passes no buffer, so any holder exercises the ERROR_MORE_DATA growth path.
func restartManagerList(list *windows.LazyProc, session uint32) ([]restartManagerProcessInfo, error) {
	const maxAttempts = 3
	var entries []restartManagerProcessInfo
	for range maxAttempts {
		var needed, reboot uint32
		count := uint32(len(entries))
		var buffer uintptr
		if count > 0 {
			buffer = uintptr(unsafe.Pointer(&entries[0]))
		}
		status, _, _ := list.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)),
			uintptr(unsafe.Pointer(&count)), buffer, uintptr(unsafe.Pointer(&reboot)))
		switch syscall.Errno(status) {
		case 0:
			if count > uint32(len(entries)) {
				return nil, fmt.Errorf("RmGetList returned invalid candidate count %d", count)
			}
			return entries[:count], nil
		case windows.ERROR_MORE_DATA:
			entries = make([]restartManagerProcessInfo, needed)
		default:
			return nil, fmt.Errorf("RmGetList (reported candidate count %d): %w", needed, syscall.Errno(status))
		}
	}
	return nil, fmt.Errorf("RmGetList candidate count kept growing after %d attempts", maxAttempts)
}

func TestSchemaCLICleanupReportsCandidateHolder(t *testing.T) {
	const childEnv = "WAZA_TEST_SCHEMA_CLI_LOCK_CHILD"
	if os.Getenv(childEnv) == "1" {
		lockSchemaCLIThroughCleanup(t)
		return
	}

	executable, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestSchemaCLICleanupReportsCandidateHolder$")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	output, err := cmd.CombinedOutput()
	require.NoError(t, ctx.Err(), "%s", output)
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "%s", output)
	require.Equal(t, 1, exit.ExitCode(), "%s", output)
	require.Contains(t, string(output), "removing owned schema CLI fixture")
	require.Contains(t, string(output), "Restart Manager candidate holders")
	require.Contains(t, string(output), "still held after", "an owned holder must outlast the bounded wait")
	require.Contains(t, string(output), fmt.Sprintf("pid=%d ", exit.Pid()))

	dir := t.TempDir()
	require.Empty(t, schemaCLILockDetail(dir, &os.PathError{
		Op: "unlinkat", Path: filepath.Join(dir, "other.exe"), Err: windows.ERROR_SHARING_VIOLATION,
	}))
}

func lockSchemaCLIThroughCleanup(t *testing.T) {
	t.Helper()
	var dir string
	var handle windows.Handle
	t.Cleanup(func() {
		if handle != 0 && handle != windows.InvalidHandle {
			require.NoError(t, windows.CloseHandle(handle))
		}
		if dir != "" {
			require.NoError(t, fixturedir.RemoveAll(dir))
		}
	})
	dir = isolatedSchemaCLIDir(t)
	path := filepath.Join(dir, "waza.exe")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	filename, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	handle, err = windows.CreateFile(filename, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
}
