package execution

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each row replays a review-thread scenario through the ledger's site helpers
// and asserts whether the turn is coded or mixed.
func TestTurnLedgerCodesOnlySingleCauseTurns(t *testing.T) {
	sendErr := errors.New("send: transport closed")
	sendCoded := &CopilotFailure{Code: CodeSend, Err: sendErr}
	for name, tc := range map[string]struct {
		run   func(*TurnLedger)
		coded bool
	}{
		"send failure alone": {
			run:   func(l *TurnLedger) { l.Observe(sendErr, sendErr, sendCoded) },
			coded: true,
		},
		"1760-a send then failed teardown": {
			run: func(l *TurnLedger) {
				l.Observe(sendErr, sendErr, sendCoded)
				l.observeTeardown(errors.New("disconnect failed"), false)
			},
		},
		"1760-b send after a denial": {
			run: func(l *TurnLedger) {
				l.Observe(sendErr, sendErr, sendCoded)
				l.note(errors.New(ToolPolicyViolationMessage(1)))
			},
		},
		"T4 send then teardown canceled independently": {
			run: func(l *TurnLedger) {
				l.Observe(sendErr, sendErr, sendCoded)
				l.observeTeardown(context.Canceled, false)
			},
		},
		"T6 wrapped mixed teardown": {
			run: func(l *TurnLedger) {
				l.Observe(sendErr, sendErr, sendCoded)
				l.observeTeardown(fmt.Errorf("disconnect: %w", errors.Join(context.Canceled, errors.New("transport"))), false)
			},
		},
		"send error wrapping a cancellation": {
			run: func(l *TurnLedger) {
				err := fmt.Errorf("send: %w", errors.Join(errors.Join(context.Canceled, sendErr)))
				l.Observe(err, err, &CopilotFailure{Code: CodeSend, Err: err})
			},
		},
		"abandoned teardown": {
			run: func(l *TurnLedger) {
				l.Observe(sendErr, sendErr, sendCoded)
				l.observeTeardown(nil, true)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ledger := &TurnLedger{}
			tc.run(ledger)
			cause := ledger.Cause()
			_, coded := errors.AsType[*CopilotFailure](cause)
			assert.Equal(t, tc.coded, coded)
			assert.ErrorContains(t, cause, "transport")
		})
	}
}

func TestSplitLeavesWalksEveryLeaf(t *testing.T) {
	transport := errors.New("transport")
	for name, tc := range map[string]struct {
		err         error
		independent int
		canceled    bool
	}{
		"nil":                 {nil, 0, false},
		"cancellation":        {fmt.Errorf("x: %w", context.Canceled), 0, true},
		"shutdown":            {fmt.Errorf("x: %w", errEngineShuttingDown), 0, true},
		"wrapped mixed join":  {fmt.Errorf("x: %w", errors.Join(context.Canceled, transport)), 1, true},
		"single-child joins":  {errors.Join(errors.Join(context.DeadlineExceeded, transport)), 1, true},
		"two independent":     {errors.Join(transport, errors.New("other")), 2, false},
		"single independent":  {fmt.Errorf("x: %w", transport), 1, false},
		"deadline wraps text": {fmt.Errorf("trial timed out: %w", context.DeadlineExceeded), 0, true},
	} {
		independent, canceled := splitLeaves(tc.err)
		assert.Len(t, independent, tc.independent, name)
		assert.Equal(t, tc.canceled, canceled, name)
	}
}

// The #1763 thread scenarios that involve an owned preemption. fired reports
// whether the watchdog or trial deadline has fired when each site observes.
func TestTurnLedgerAttributesOwnedPreemptions(t *testing.T) {
	transport := errors.New("transport")
	timeout := fmt.Errorf("trial timed out: %w", context.DeadlineExceeded)
	sendErr := errors.New("send failed")
	sendCoded := &CopilotFailure{Code: CodeSend, Err: sendErr}
	for name, tc := range map[string]struct {
		run   func(l *TurnLedger, fire func())
		coded error
	}{
		"T2 watchdog with an independent send error": {run: func(l *TurnLedger, fire func()) {
			fire()
			l.Observe(errors.Join(context.Canceled, transport), timeout, nil)
		}},
		"watchdog alone": {run: func(l *TurnLedger, fire func()) {
			fire()
			l.Observe(context.Canceled, timeout, nil)
			l.observeTeardown(context.Canceled, false)
		}, coded: &FirstEventTimeoutError{}},
		"T3 rejection and denial": {run: func(l *TurnLedger, _ func()) {
			l.note(errors.New("user input rejected"))
			l.record(errors.New(ToolPolicyViolationMessage(1)), &ToolPolicyViolationError{Count: 1})
		}},
		"denial alone": {run: func(l *TurnLedger, _ func()) {
			l.record(errors.New(ToolPolicyViolationMessage(1)), &ToolPolicyViolationError{Count: 1})
		}, coded: &ToolPolicyViolationError{}},
		"T5 watchdog then real teardown": {run: func(l *TurnLedger, fire func()) {
			fire()
			l.Observe(context.Canceled, timeout, nil)
			l.observeTeardown(errors.Join(context.Canceled, transport), false)
		}},
		"T6 watchdog then wrapped mixed teardown": {run: func(l *TurnLedger, fire func()) {
			fire()
			l.Observe(context.Canceled, timeout, nil)
			l.observeTeardown(fmt.Errorf("disconnect: %w", errors.Join(context.Canceled, transport)), false)
		}},
		"T7 deadline then abandoned send": {run: func(l *TurnLedger, fire func()) {
			fire()
			l.Observe(context.DeadlineExceeded, timeout, nil)
			l.note(errors.New("abandoned unresponsive Copilot session after force stop"))
		}},
		"T8 deadline during teardown after a good send": {run: func(l *TurnLedger, fire func()) {
			fire()
			l.observeTeardown(context.DeadlineExceeded, false)
		}, coded: &FirstEventTimeoutError{}},
		"T9 send failure then deadline in teardown": {run: func(l *TurnLedger, fire func()) {
			l.Observe(sendErr, sendErr, sendCoded)
			fire()
			l.observeTeardown(context.DeadlineExceeded, false)
		}},
		"T9b send failure then deadline after teardown": {run: func(l *TurnLedger, fire func()) {
			l.Observe(sendErr, sendErr, sendCoded)
			l.observeTeardown(nil, false)
			fire()
		}, coded: sendCoded},
		"T10 deadline in nested single-child joins": {run: func(l *TurnLedger, fire func()) {
			fire()
			l.Observe(errors.Join(errors.Join(context.DeadlineExceeded, transport)), timeout, nil)
		}},
		"unowned cancellation": {run: func(l *TurnLedger, _ func()) {
			l.Observe(context.Canceled, fmt.Errorf("canceled: %w", context.Canceled), nil)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			var fired bool
			ledger := &TurnLedger{}
			ledger.Own(func() bool { return fired }, timeout, &FirstEventTimeoutError{Err: timeout})
			tc.run(ledger, func() { fired = true })
			cause := ledger.Cause()
			require.Error(t, cause)
			if tc.coded == nil {
				for _, marker := range []error{&FirstEventTimeoutError{}, &ToolPolicyViolationError{}, &CopilotFailure{}} {
					assert.NotEqual(t, fmt.Sprintf("%T", marker), fmt.Sprintf("%T", cause), "a mixed turn carries no marker")
				}
				return
			}
			assert.Equal(t, fmt.Sprintf("%T", tc.coded), fmt.Sprintf("%T", cause))
		})
	}
}

// The watchdog stays the cause once it fired, even if the caller cancels
// before a site observes the failure; a caller cancel that came first is not
// the watchdog's.
func TestFirstEventWatchdogOwnershipIsStable(t *testing.T) {
	for name, watchdogFirst := range map[string]bool{"watchdog first": true, "caller first": false} {
		t.Run(name, func(t *testing.T) {
			caller, cancelCaller := context.WithCancel(t.Context())
			defer cancelCaller()
			watchdog, fire := context.WithCancelCause(caller)
			if watchdogFirst {
				fire(errFirstEventTimeout)
				cancelCaller()
			} else {
				cancelCaller()
				fire(errFirstEventTimeout)
			}
			ledger := &TurnLedger{}
			ledger.ownFirstEventWatchdog(watchdog, time.Second)
			ledger.Observe(context.Canceled, fmt.Errorf("canceled: %w", context.Canceled), nil)
			_, coded := errors.AsType[*FirstEventTimeoutError](ledger.Cause())
			assert.Equal(t, watchdogFirst, coded)
		})
	}
}
