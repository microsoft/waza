// Package fixturedir removes test fixture directories that tests allocate with
// os.MkdirTemp instead of testing.T.TempDir.
//
// testing.T.TempDir tolerates Windows processes outside the test, such as
// scanners and hosted-runner agents, that briefly open newly written or
// executed files. Fixtures allocated elsewhere must use RemoveAll to keep that
// tolerance (see https://github.com/microsoft/waza/issues/1282).
package fixturedir

import (
	"fmt"
	"os"
	"time"
)

// SharingViolationBound limits how long RemoveAll waits for another process
// to release a fixture file. A process the test still owns keeps its image
// open for its lifetime, so a leak outlasts the bound and is still reported.
const SharingViolationBound = 10 * time.Second

const (
	initialDelay = time.Millisecond
	maxDelay     = 500 * time.Millisecond
)

// RemoveAll removes path like os.RemoveAll. On Windows, a sharing violation
// is retried until SharingViolationBound elapses; every other error, and the
// last sharing violation after the bound, is returned.
func RemoveAll(path string) error {
	return removeAll(path, os.RemoveAll, sharingViolation, time.Now, time.Sleep)
}

func removeAll(path string, remove func(string) error, transient func(error) bool,
	now func() time.Time, sleep func(time.Duration)) error {
	err := remove(path)
	if err == nil || !transient(err) {
		return err
	}
	start, delay, attempts := now(), initialDelay, 1
	for {
		elapsed := now().Sub(start)
		if elapsed >= SharingViolationBound {
			return fmt.Errorf("%w; still held after %d removal attempts over %s", err, attempts, elapsed)
		}
		sleep(min(delay, SharingViolationBound-elapsed))
		delay = min(2*delay, maxDelay)
		attempts++
		if err = remove(path); err == nil || !transient(err) {
			return err
		}
	}
}
