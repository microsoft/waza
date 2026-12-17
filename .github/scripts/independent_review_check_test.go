package scripts

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestIndependentReviewEvidence(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "node", "--test")
	cmd.Dir = filepath.Join("..", "independent-review")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("independent-review evidence contract: %v\n%s", err, output)
	}
}
