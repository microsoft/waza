package executionledger

// SetCreatorGateContendedHookForTesting installs fn on this ledger. Distinct
// and Complete call it, with their method name, only after observing that the
// creator gate is already held and immediately before blocking on it. It is a
// test seam for proving serialization: install it before starting the calls it
// observes. Production ledgers leave it unset.
func (l *Ledger) SetCreatorGateContendedHookForTesting(fn func(operation string)) {
	l.gateContended = fn
}

func (l *Ledger) lockCreatorGate(state *creator, operation string) {
	if state.mu.TryLock() {
		return
	}
	if l.gateContended != nil {
		l.gateContended(operation)
	}
	state.mu.Lock()
}