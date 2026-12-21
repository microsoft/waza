package errortriage_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/errortriage"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// groupLabelOwners are the only tracked files that may name the group labels,
// because a labeled issue suppresses its group's proposal. Each is listed
// exactly, so a new file needs a reviewed edit here. Workflows and scripts
// are code-owner reviewed, so this byte scan backs up that review; it cannot
// see other text encodings such as UTF-16. Issue forms are not code-owned,
// so TestIssueFormsDoNotApplyGroupLabels decodes them.
var groupLabelOwners = []string{
	".github/scripts/waza-error-triage.sh",
	"docs/USAGE-TELEMETRY.md",
	"internal/errortriage/issues.go",
	"internal/errortriage/labels_test.go",
	"internal/errortriage/plan_test.go",
	"internal/errortriage/testdata/demo-issues.json",
	"internal/errortriage/testdata/demo-plan.json",
	"schemas/usage-error-triage-plan-1.0.schema.json",
	"site/src/content/docs/guides/usage-telemetry.mdx",
}

// groupLabelMentions lists files under dir, binary ones included, that name
// either label in any case, because GitHub matches label names
// case-insensitively.
func groupLabelMentions(t *testing.T, dir string, extra ...string) []string {
	t.Helper()
	args := append(append([]string{"-C", dir, "grep"}, extra...), "-lziF", "-e", errortriage.GroupLabel, "-e", errortriage.GroupLabelPrefix)
	out, err := exec.Command("git", args...).Output()
	if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil
	}
	require.NoError(t, err)
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}

func TestOnlyTriageSourcesNameGroupLabels(t *testing.T) {
	require.ElementsMatch(t, groupLabelOwners, groupLabelMentions(t, filepath.Join("..", "..")),
		"only the triage planner and workflow may apply error-group labels; list a new owner exactly and drop stale ones")

	dir := t.TempDir()
	for name, content := range map[string]string{
		"form.yml":     "labels: [Telemetry:Error-Group]\n",
		"workflow.yml": "run: gh issue edit --add-label ERROR-GROUP:run_spec_invalid\n",
		"binary.dat":   "\x00\x01gh issue edit --add-label error-group:run_spec_invalid\n",
		"near.md":      "error-groups snapshot; telemetry error group; errorgroup:x\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	require.ElementsMatch(t, []string{"binary.dat", "form.yml", "workflow.yml"}, groupLabelMentions(t, dir, "--no-index"))
}

// frontMatter ends at a whole --- line: a key such as ---note is still YAML.
var frontMatter = regexp.MustCompile(`(?s)\A---\n(.*?\n)?---(?:\n|\z)`)

// formLabels decodes the labels an issue form or Markdown template applies,
// so YAML quoting and escapes cannot hide a group label. Only a template's
// front matter is YAML; its Markdown body need not parse.
func formLabels(t *testing.T, data []byte) []string {
	t.Helper()
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if match := frontMatter.FindSubmatch(data); match != nil {
		data = match[1]
	}
	var form struct{ Labels any }
	require.NoError(t, yaml.Unmarshal(data, &form))
	switch labels := form.Labels.(type) {
	case string:
		return strings.Split(labels, ",")
	case []any:
		names := make([]string, 0, len(labels))
		for _, label := range labels {
			names = append(names, fmt.Sprint(label))
		}
		return names
	}
	return nil
}

func appliesGroupLabel(labels []string) bool {
	return slices.ContainsFunc(labels, func(label string) bool {
		label = strings.ToLower(strings.TrimSpace(label))
		return label == errortriage.GroupLabel || strings.HasPrefix(label, errortriage.GroupLabelPrefix)
	})
}

func TestIssueFormsDoNotApplyGroupLabels(t *testing.T) {
	root := filepath.Join("..", "..")
	listing, err := exec.Command("git", "-C", root, "ls-files", "-z", "--", ".github/ISSUE_TEMPLATE").Output()
	require.NoError(t, err)
	for name := range strings.SplitSeq(strings.TrimSuffix(string(listing), "\x00"), "\x00") {
		if name == "" || !slices.Contains([]string{".yml", ".yaml", ".md"}, filepath.Ext(name)) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		require.NoError(t, err)
		require.False(t, appliesGroupLabel(formLabels(t, data)), "%s applies an error-group label", name)
	}
	for source, want := range map[string]bool{
		"labels: [\"telemetry\\x3aerror-group\"]\n":                                                 true,
		"---\r\nlabels: bug, Error-Group:run_spec_invalid\r\n---\r\n\t- a: b: c\r\n":                true,
		"labels:\n  - ' TELEMETRY:ERROR-GROUP'\n":                                                   true,
		"---\nname: Bug\n---note: ignored\nlabels: [\"error-group\\u003arun_spec_invalid\"]\n---\n": true,
		"---\nlabels: [\"telemetry\\u003aerror-group\"]\n---":                                       true,
		"labels: [bug, error-groups, telemetry]\n":                                                  false,
		"---\nlabels: triage\n---\nlabels: [telemetry:error-group]\n":                               false,
		"---\nlabels: bug\n---\n## Steps\n\t- a: b: c\n":                                            false,
		"name: Bug\nbody: []\n":                                                                     false,
	} {
		require.Equal(t, want, appliesGroupLabel(formLabels(t, []byte(source))), source)
	}
}
