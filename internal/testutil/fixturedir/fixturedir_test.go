package fixturedir

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var errHeld = errors.New("held by another process")

type fakeRemoval struct {
	results  []error
	calls    int
	clock    time.Time
	sleeps   []time.Duration
	released bool
}

func (f *fakeRemoval) remove(string) error {
	f.calls++
	if f.calls <= len(f.results) {
		return f.results[f.calls-1]
	}
	if f.released {
		return nil
	}
	return errHeld
}

func (f *fakeRemoval) run() error {
	return removeAll("fixture", f.remove, func(err error) bool { return errors.Is(err, errHeld) },
		func() time.Time { return f.clock }, func(d time.Duration) { f.sleeps = append(f.sleeps, d); f.clock = f.clock.Add(d) })
}

func TestRemoveAllWaitsForTransientHolderToRelease(t *testing.T) {
	removal := &fakeRemoval{results: []error{errHeld, errHeld}, released: true}
	require.NoError(t, removal.run())
	require.Equal(t, 3, removal.calls)
	require.Equal(t, []time.Duration{time.Millisecond, 2 * time.Millisecond}, removal.sleeps)
}

func TestRemoveAllReportsPersistentHolderAfterBound(t *testing.T) {
	removal := &fakeRemoval{}
	err := removal.run()
	require.ErrorIs(t, err, errHeld)
	require.ErrorContains(t, err, "still held after")
	var waited time.Duration
	for _, sleep := range removal.sleeps {
		require.LessOrEqual(t, sleep, maxDelay)
		waited += sleep
	}
	require.Equal(t, SharingViolationBound, waited, "the wait must stop exactly at the bound")
	require.Equal(t, len(removal.sleeps)+1, removal.calls)
}

func TestRemoveAllReturnsOtherErrorsWithoutWaiting(t *testing.T) {
	denied := errors.New("access denied")
	for name, results := range map[string][]error{
		"first attempt":   {denied},
		"after a holder":  {errHeld, denied},
		"immediate clean": {nil},
	} {
		t.Run(name, func(t *testing.T) {
			removal := &fakeRemoval{results: results}
			require.Equal(t, results[len(results)-1], removal.run())
			require.Equal(t, len(results), removal.calls)
			require.Len(t, removal.sleeps, len(results)-1)
		})
	}
}
