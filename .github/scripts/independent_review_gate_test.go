package scripts

import (
	"os/exec"
	"regexp"
	"testing"
)

func TestIndependentReviewGateNodeTests(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "node", "--test", "--test-reporter=tap", "independent-review-gate.test.cjs")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("independent review gate tests: %v\n%s", err, output)
	}
	if !regexp.MustCompile(`(?m)^# pass [1-9][0-9]*$`).Match(output) || !regexp.MustCompile(`(?m)^# fail 0$`).Match(output) {
		t.Fatalf("independent review gate tests did not report passing results:\n%s", output)
	}
}
