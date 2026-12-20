package errortriage_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/errortriage"
	"github.com/stretchr/testify/require"
)

// groupLabelOwners are the only tracked paths that may name the group labels.
// Anything else, such as an issue form or a workflow, could apply them, and a
// labeled issue suppresses its group's proposal. Entries are shrink-only.
var groupLabelOwners = []string{
	"docs/USAGE-TELEMETRY.md",
	"internal/errortriage/",
	"schemas/usage-error-triage-plan-1.0.schema.json",
	"site/src/content/docs/guides/usage-telemetry.mdx",
}

// groupLabelMentions lists files under dir that name either label in any case,
// because GitHub matches label names case-insensitively.
func groupLabelMentions(t *testing.T, dir string, extra ...string) []string {
	t.Helper()
	args := append(append([]string{"-C", dir, "grep"}, extra...), "-lzIiF", "-e", errortriage.GroupLabel, "-e", errortriage.GroupLabelPrefix)
	out, err := exec.Command("git", args...).Output()
	if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil
	}
	require.NoError(t, err)
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}

func TestOnlyTriageSourcesNameGroupLabels(t *testing.T) {
	mentions := groupLabelMentions(t, filepath.Join("..", ".."))
	require.Contains(t, mentions, "internal/errortriage/issues.go", "the scan must see the labels' definition")
	for _, owner := range groupLabelOwners {
		require.True(t, slices.ContainsFunc(mentions, func(name string) bool { return strings.HasPrefix(name, owner) }), "stale owner %s", owner)
	}
	for _, name := range mentions {
		if !slices.ContainsFunc(groupLabelOwners, func(owner string) bool {
			return name == owner || strings.HasSuffix(owner, "/") && strings.HasPrefix(name, owner)
		}) {
			t.Errorf("%s names an error-group label; only the triage planner and workflow may apply them", name)
		}
	}

	dir := t.TempDir()
	for name, content := range map[string]string{
		"form.yml":     "labels: [Telemetry:Error-Group]\n",
		"workflow.yml": "run: gh issue edit --add-label ERROR-GROUP:run_spec_invalid\n",
		"near.md":      "error-groups snapshot; telemetry error group; errorgroup:x\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	require.ElementsMatch(t, []string{"form.yml", "workflow.yml"}, groupLabelMentions(t, dir, "--no-index"))
}
