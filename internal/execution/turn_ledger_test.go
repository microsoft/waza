package execution

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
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
