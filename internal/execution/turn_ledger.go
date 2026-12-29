package execution

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// turnCause is one failure recorded during a turn.
type turnCause struct {
	err     error
	coded   error
	display bool
}

// TurnLedger records a turn's failure causes as they happen, so a turn is
// coded only when exactly one cause explains it. Its verdict never depends on
// the shape of an error tree.
type TurnLedger struct {
	mu     sync.Mutex
	causes []turnCause
	owned  []*preemption
}

// preemption is a cancellation the turn's owner fires on purpose, such as a
// watchdog or the trial deadline. It already knows the cause it explains.
type preemption struct {
	fired    func() bool
	display  error
	coded    error
	recorded bool
}

// Own registers a preemption: once fired reports true, a site that fails only
// through cancellation records coded, displayed as display, instead of itself.
func (l *TurnLedger) Own(fired func() bool, display, coded error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.owned = append(l.owned, &preemption{fired: fired, display: display, coded: coded})
}

// turnLedger returns the caller's ledger for this turn, or a fresh one.
func (r *ExecutionRequest) turnLedger() *TurnLedger {
	if r.Causes != nil {
		return r.Causes
	}
	return &TurnLedger{}
}

// ownFirstEventWatchdog registers the first-event watchdog, which cancels
// watchdogCtx, as the turn's preemption. watchdogCtx keeps errFirstEventTimeout
// as its cause only when the watchdog fired before any caller cancellation.
func (l *TurnLedger) ownFirstEventWatchdog(watchdogCtx context.Context, timeout time.Duration) {
	err := fmt.Errorf("session start timeout: no first turn within %s (no turn event arrived): %w", timeout, errFirstEventTimeout)
	l.Own(func() bool { return errors.Is(context.Cause(watchdogCtx), errFirstEventTimeout) },
		err, &FirstEventTimeoutError{Err: err})
}

// preempt records each fired preemption once and reports whether any fired.
func (l *TurnLedger) preempt() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	var anyFired bool
	for _, p := range l.owned {
		if !p.fired() {
			continue
		}
		anyFired = true
		if !p.recorded {
			p.recorded = true
			l.causes = append(l.causes, turnCause{err: p.display, coded: p.coded, display: true})
		}
	}
	return anyFired
}

// record appends a displayed cause. coded is the cause's typed marker, or nil
// when it has no code.
func (l *TurnLedger) record(err, coded error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.causes = append(l.causes, turnCause{err: err, coded: coded, display: true})
}

// note appends a sibling cause that the response reports only in ErrorMsg.
func (l *TurnLedger) note(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.causes = append(l.causes, turnCause{err: err})
}

// Observe records a site's failure as it happens. raw is the error the site
// saw and display the text it reports. Cancellation in raw is attributed to a
// fired preemption, which then explains a cancellation-only failure. coded,
// the site's marker, applies only to a single independent leaf.
func (l *TurnLedger) Observe(raw, display, coded error) {
	if raw == nil {
		return
	}
	independent, canceled := splitLeaves(raw)
	if canceled && l.preempt() && len(independent) == 0 {
		return
	}
	if len(independent) != 1 || canceled {
		coded = nil
	}
	l.record(display, coded)
}

// observeTeardown notes a failed or abandoned session teardown. A teardown
// canceled only by a fired preemption is its consequence, not another cause.
func (l *TurnLedger) observeTeardown(err error, abandoned bool) {
	if err == nil && !abandoned {
		return
	}
	independent, canceled := splitLeaves(err)
	if canceled && l.preempt() && len(independent) == 0 && !abandoned {
		return
	}
	if err == nil {
		err = errors.New("session cleanup abandoned after cancellation grace")
	}
	l.note(err)
}

// Cause returns the turn's retained cause: the typed marker when the ledger
// holds exactly one coded cause, otherwise the displayed causes, which carry
// no marker.
func (l *TurnLedger) Cause() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.causes) == 1 && l.causes[0].coded != nil {
		return l.causes[0].coded
	}
	var displayed []error
	for _, cause := range l.causes {
		if cause.display {
			displayed = append(displayed, cause.err)
		}
	}
	if len(displayed) == 1 {
		return displayed[0]
	}
	return errors.Join(displayed...)
}

// settle sets the response's retained cause once the turn's causes are final.
func (l *TurnLedger) settle(resp *ExecutionResponse, expose func(error) error) {
	if resp != nil {
		resp.ExecutionCause = expose(l.Cause())
	}
}

// splitLeaves walks every leaf of err, through single and multi unwrapping,
// and separates context cancellations, including engine shutdown, from
// independent failures.
func splitLeaves(err error) (independent []error, canceled bool) {
	switch node := err.(type) { //nolint:errorlint // Exact leaf walk; errors.Is matches any descendant.
	case nil:
		return nil, false
	case interface{ Unwrap() []error }:
		for _, part := range node.Unwrap() {
			parts, partCanceled := splitLeaves(part)
			independent = append(independent, parts...)
			canceled = canceled || partCanceled
		}
		return independent, canceled
	case interface{ Unwrap() error }:
		if inner := node.Unwrap(); inner != nil {
			return splitLeaves(inner)
		}
	}
	if err == context.Canceled || err == context.DeadlineExceeded || err == errEngineShuttingDown { //nolint:errorlint // Leaves only; wrappers are walked above.
		return nil, true
	}
	return []error{err}, false
}
