package orchestration

import "testing"

func makeAgentFIFO(t *testing.T, path string) {
	t.Helper()
	t.Skip("FIFOs are not supported on Windows")
}
