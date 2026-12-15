package scripts

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const directWorkAndReviewRule = `Implement work directly: do not invoke the Squad agent or role-play Squad
charters. Use at most one general-purpose subagent, with a stated goal, success
criteria, exact files, and a 30-minute budget (45 minutes maximum); if it has not
handed off by 45 minutes, take over and never reuse it. Every PR gets exactly one
independent agent-run code review from a different model family than the author,
in addition to any reviews the repository ruleset requires (Copilot pull request
review does not count as that review): a MAI-authored PR gets a ` + "`gpt-6*`" + `
reviewer, a Fusion-authored PR gets ` + "`mai-code-2`" + `, and any other author gets
Fusion (` + "`hydrafusion`" + `), then ` + "`mai-code-2`" + `. Count the review only when the author's and reviewer's actual model
families are confirmed to differ; if either is routed and unconfirmed, use the
next option. Never use the author's model,
and record the author and reviewer models in the PR.`

var retiredDelegationMandates = []string{"--agent squad", "For Squad delegation", "availability probe"}

func normalizeProse(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func checkAgentPolicy(file, text string) error {
	source := normalizeProse(text)
	if !strings.Contains(source, normalizeProse(directWorkAndReviewRule)) {
		return fmt.Errorf("%s: missing the direct-implementation and single cross-family review rule", file)
	}
	for _, mandate := range retiredDelegationMandates {
		if strings.Contains(source, mandate) {
			return fmt.Errorf("%s: retains retired Squad delegation mandate %q", file, mandate)
		}
	}
	return nil
}

func TestAgentInstructionsShareDirectWorkAndReviewRule(t *testing.T) {
	t.Parallel()

	files := []string{"AGENTS.md", filepath.Join(".github", "copilot-instructions.md")}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join("..", "..", file))
		require.NoError(t, err)
		require.NoError(t, checkAgentPolicy(file, string(data)))
	}

	data, err := os.ReadFile(filepath.Join("..", "..", "AGENTS.md"))
	require.NoError(t, err)
	valid := string(data)
	weakened := strings.Replace(valid, "Every PR gets exactly one", "Every PR gets at least one", 1)
	require.NotEqual(t, valid, weakened, "weakened-review mutation did not apply")
	require.ErrorContains(t, checkAgentPolicy("AGENTS.md", weakened), "missing the direct-implementation")
	reintroduced := valid + "\nUse `--agent squad --model hydrafusion` for Squad delegation.\n"
	require.ErrorContains(t, checkAgentPolicy("AGENTS.md", reintroduced), "retired Squad delegation mandate")
	crlf := strings.ReplaceAll(valid, "\n", "\r\n")
	require.NoError(t, checkAgentPolicy("AGENTS.md", crlf))
}
