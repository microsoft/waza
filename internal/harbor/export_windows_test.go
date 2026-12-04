//go:build windows

package harbor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestReadRegularAcceptsWindowsShortPaths(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a-long-regular-file-name.txt")
	require.NoError(t, os.WriteFile(path, []byte("regular"), 0o644))
	name, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	buffer := make([]uint16, 32768)
	n, err := windows.GetShortPathName(name, &buffer[0], uint32(len(buffer)))
	require.NoError(t, err)
	require.Less(t, int(n), len(buffer))
	data, err := readRegular(windows.UTF16ToString(buffer[:n]))
	require.NoError(t, err)
	require.Equal(t, "regular", string(data))
}
