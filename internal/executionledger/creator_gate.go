package executionledger

// SetCreatorGateContendedHookForTesting installs fn on this ledger. When it is
// set, Distinct and Complete first try the creator gate and call fn, with their
// method name, only after that attempt fails because the gate is held, just
// before the same blocking acquisition production uses. It is a test seam for
// proving serialization: install it before starting the calls it observes.
// Production ledgers leave it unset and only take the blocking acquisition.
func (l *Ledger) SetCreatorGateContendedHookForTesting(fn func(operation string)) {
	l.gateContended = fn
}

func (l *Ledger) lockCreatorGate(state *creator, operation string) {
	if hook := l.gateContended; hook != nil {
		if state.mu.TryLock() {
			return
		}
		hook(operation)
	}
	state.mu.Lock()
}
