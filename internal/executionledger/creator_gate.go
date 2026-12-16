package executionledger

// SetCreatorGateContendedHookForTesting installs fn on this ledger. When it is
// set, Distinct and Complete first try the creator gate and call fn, with their
// method name, only after that attempt fails because the gate is held, just
// before falling back to a blocking acquisition. It is a test seam for proving
// serialization: install it before starting the calls it observes. Production
// ledgers leave it unset and acquire the gate with a plain blocking lock.
func (l *Ledger) SetCreatorGateContendedHookForTesting(fn func(operation string)) {
	l.gateContended = fn
}

func (l *Ledger) lockCreatorGate(state *creator, operation string) {
	if l.gateContended == nil {
		state.mu.Lock()
		return
	}
	if state.mu.TryLock() {
		return
	}
	l.gateContended(operation)
	state.mu.Lock()
}
