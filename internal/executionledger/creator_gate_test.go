package executionledger

import "testing"

func TestCreatorGateHookSilentWhenUncontended(t *testing.T) {
	ctx := t.Context()
	ledger, _, _, binding := ownerFixture(t)
	calls := []string{}
	ledger.SetCreatorGateContendedHookForTesting(func(operation string) {
		calls = append(calls, operation)
	})
	capability, _ := reserveFixture(t, ledger, binding)
	if _, err := ledger.Distinct(ctx, capability); err != nil {
		t.Fatal(err)
	}
	digest := ownerPublication(t, ledger, binding, true)
	if _, err := ledger.Complete(ctx, capability, digest); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatalf("contended hook fired for a free creator gate: %v", calls)
	}
}
