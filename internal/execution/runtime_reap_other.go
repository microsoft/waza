//go:build !linux

package execution

// runtimeReapSupported is false because reap confirmation is implemented
// only for Linux.
const runtimeReapSupported = false

// locateOwnedRuntime reports that confirmation is unavailable.
func locateOwnedRuntime(string) (ownedRuntime, error) { return nil, errRuntimeReapUnsupported }

// pollOwnedRuntime reports that confirmation is unavailable.
func pollOwnedRuntime(string) (ownedRuntime, error) { return nil, errRuntimeReapUnsupported }
