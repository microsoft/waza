//go:build !windows && !linux && !darwin

package harborengine

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
)

// runProcessTree refuses to run Harbor where waza cannot contain its process
// tree. waza releases target Linux, macOS and Windows.
func runProcessTree(context.Context, *exec.Cmd) (runErr, treeErr error) {
	return nil, fmt.Errorf("%w: unsupported on %s", errProcessTreeSetup, runtime.GOOS)
}
