//go:build !linux

package execution

// runtimeReapSupported is false: Windows has no zombie processes, and on
// macOS launchd adopts and reaps orphaned children.
const runtimeReapSupported = false

// locateOwnedRuntime reports that confirmation is unavailable.
func locateOwnedRuntime(string) (ownedRuntime, error) { return nil, errRuntimeReapUnsupported }

// pollOwnedRuntime reports that confirmation is unavailable.
func pollOwnedRuntime(string) (ownedRuntime, error) { return nil, errRuntimeReapUnsupported }
