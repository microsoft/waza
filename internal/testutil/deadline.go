package testutil

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// deadlineAfterBound only detects a stuck call or an unreachable readiness
// point; ordering never depends on it.
const deadlineAfterBound = time.Minute

// DeadlineAfter runs call under a context whose deadline expires only after
// ready reports true, then joins call. It replaces a wall-clock timeout that
// must land after some observable point, which a slow start can overrun.
// The test fails if call is seen to return before its deadline expires or if
// readiness or the post-deadline return is not observed within a minute. A
// return that races expiry itself is indistinguishable from one caused by it,
// so callers still assert the deadline's effect.
func DeadlineAfter(t testing.TB, ready func() bool, call func(context.Context)) {
	t.Helper()
	if err := deadlineAfter(ready, call, deadlineAfterBound); err != nil {
		t.Fatal(err)
	}
}

func deadlineAfter(ready func() bool, call func(context.Context), bound time.Duration) error {
	return startGatedCall(call).expireAfter(ready, bound)
}

type gatedCall struct {
	ctx      *gatedDeadline
	returned chan struct{}
}

func startGatedCall(call func(context.Context)) *gatedCall {
	gated := &gatedCall{ctx: &gatedDeadline{done: make(chan struct{})}, returned: make(chan struct{})}
	go func() {
		defer close(gated.returned)
		call(gated.ctx)
	}()
	return gated
}

func (g *gatedCall) expireAfter(ready func() bool, bound time.Duration) error {
	// Observe on this goroutine so readiness checks never outlive the call.
	readyErr := g.awaitReady(ready, bound)
	close(g.ctx.done)
	join := time.NewTimer(bound)
	defer join.Stop()
	select {
	case <-g.returned:
	case <-join.C:
		return errors.Join(readyErr, fmt.Errorf("call did not return within %s after its deadline", bound))
	}
	return readyErr
}

func (g *gatedCall) awaitReady(ready func() bool, bound time.Duration) error {
	expiry := time.NewTimer(bound)
	defer expiry.Stop()
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
	for {
		isReady := ready()
		// Check after ready, since the call can return while ready runs.
		select {
		case <-g.returned:
			return fmt.Errorf("call returned before its deadline expired (ready=%t)", isReady)
		default:
		}
		if isReady {
			return nil
		}
		select {
		case <-g.returned:
		case <-expiry.C:
			return fmt.Errorf("call did not reach readiness within %s", bound)
		case <-poll.C:
		}
	}
}

// gatedDeadline reports DeadlineExceeded once done is closed. It has no
// wall-clock deadline, so it suits only code that observes Done and Err.
type gatedDeadline struct{ done chan struct{} }

func (*gatedDeadline) Deadline() (time.Time, bool) { return time.Time{}, false }

func (c *gatedDeadline) Done() <-chan struct{} { return c.done }

func (c *gatedDeadline) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (*gatedDeadline) Value(any) any { return nil }
