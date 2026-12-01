//go:build !linux

package execution

import "errors"

var errRuntimeReapUnsupported = errors.New("runtime reap confirmation is supported only on Linux")

func locateOwnedRuntime(string) (ownedRuntime, error) { return nil, errRuntimeReapUnsupported }
