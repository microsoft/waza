package projectconfig

import (
	"errors"
	"io"

	"github.com/microsoft/waza/internal/rootedfile"
)

var errNotRegularFile = errors.New("project configuration is not a regular file")

// readRegularFile reads only regular files. On Unix the open is nonblocking,
// so a FIFO is rejected instead of hanging. On Windows the type check happens
// before opening, so it is not race-free; Windows has no filesystem FIFOs.
func readRegularFile(path string) ([]byte, error) {
	file, err := rootedfile.OpenPath(path)
	if err != nil {
		return nil, err
	}
	defer file.Close() //nolint:errcheck // read-only handle
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegularFile
	}
	return io.ReadAll(file)
}
