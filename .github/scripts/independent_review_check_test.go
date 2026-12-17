package scripts

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestIndependentReviewPullCheck(t *testing.T) {
	path := filepath.Join("..", "independent-review", "pull-check.test.cjs")
	cmd := exec.CommandContext(t.Context(), "node", "--test", path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("independent-review pull check contract: %v\n%s", err, output)
	}
}
