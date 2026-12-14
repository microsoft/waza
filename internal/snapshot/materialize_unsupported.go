//go:build !linux && !darwin

package snapshot

import "errors"

// errMaterializationUnsupported keeps materialization fail-closed on platforms
// without the rooted, no-follow restore primitives.
var errMaterializationUnsupported = errors.New("snapshot: secure workspace materialization is unsupported on this platform")

func materializeVerifiedWorkspace(*Snapshot, []string) (*MaterializedWorkspace, error) {
	return nil, errMaterializationUnsupported
}
