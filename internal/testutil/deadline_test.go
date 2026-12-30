package testutil

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDeadlineAfterExpiresOnlyAfterReadiness(t *testing.T) {
	reached := make(chan struct{})
	var beforeReady, derivedErr, derivedCause error
	err := deadlineAfter(func() bool {
		select {
		case <-reached:
			return true
		default:
			return false
		}
	}, func(ctx context.Context) {
		time.Sleep(150 * time.Millisecond) // slower than the 100ms deadline this replaces
		beforeReady = ctx.Err()
		derived, cancel := context.WithCancel(ctx)
		defer cancel()
		close(reached)
		<-derived.Done()
		derivedErr, derivedCause = derived.Err(), context.Cause(derived)
	}, time.Minute)
	require.NoError(t, err)
	require.NoError(t, beforeReady, "the deadline must not expire before readiness")
	require.ErrorIs(t, derivedErr, context.DeadlineExceeded)
	require.ErrorIs(t, derivedCause, context.DeadlineExceeded)
}

func TestDeadlineAfterFailures(t *testing.T) {
	never := func() bool { return false }
	always := func() bool { return true }
	unblock := make(chan struct{})
	t.Cleanup(func() { close(unblock) })
	for _, test := range []struct {
		name  string
		ready func() bool
		call  func(context.Context)
		bound time.Duration
		want  string
	}{
		{"returns before readiness", never, func(context.Context) {}, time.Minute, "returned before its deadline expired (ready=false)"},
		{"never ready", never, func(ctx context.Context) { <-ctx.Done() }, 20 * time.Millisecond, "did not reach readiness within 20ms"},
		{"ignores deadline", always, func(context.Context) { <-unblock }, 20 * time.Millisecond, "did not return within 20ms after its deadline"},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.ErrorContains(t, deadlineAfter(test.ready, test.call, test.bound), test.want)
		})
	}
}

func TestDeadlineAfterRejectsReturnDuringReadiness(t *testing.T) {
	release := make(chan struct{})
	gated := startGatedCall(func(context.Context) { <-release })
	err := gated.expireAfter(func() bool {
		close(release)
		<-gated.returned
		return true
	}, time.Minute)
	require.ErrorContains(t, err, "call returned before its deadline expired (ready=true)")
}
