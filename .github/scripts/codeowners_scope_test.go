package scripts

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// codeOwnersRules is the exact CODEOWNERS rule set. Only CI-privileged paths
// have an owner, so ordinary PRs can merge on the independent bot approval
// while workflow and action changes need a human code owner. Changing this
// list is a deliberate review-policy change: see
// docs/CI-CD-GUIDE.md#workflow-changes-need-a-code-owner.
var codeOwnersRules = []string{
	"/.github/workflows/ @spboyer",
	"/.github/actions/ @spboyer",
	"/.github/CODEOWNERS @spboyer",
}

// normalizedCodeOwnersRules returns each non-comment rule with its fields
// joined by single spaces and any trailing comment removed.
func normalizedCodeOwnersRules(source string) []string {
	var rules []string
	for _, line := range strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n") {
		if index := strings.Index(line, "#"); index >= 0 {
			line = line[:index]
		}
		if fields := strings.Fields(line); len(fields) > 0 {
			rules = append(rules, strings.Join(fields, " "))
		}
	}
	return rules
}

func checkCodeOwnersScope(source string) error {
	if got := normalizedCodeOwnersRules(source); !slices.Equal(got, codeOwnersRules) {
		return fmt.Errorf("CODEOWNERS rules = %q, want exactly %q", got, codeOwnersRules)
	}
	return nil
}

func TestCodeOwnersScopeCIPrivilegedPaths(t *testing.T) {
	data, err := os.ReadFile("../CODEOWNERS")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	if err := checkCodeOwnersScope(source); err != nil {
		t.Fatal(err)
	}
	if err := checkCodeOwnersScope(strings.ReplaceAll(source, "\n", "\r\n") + "  # trailing comment\n"); err != nil {
		t.Errorf("CRLF and comment control rejected: %v", err)
	}

	for _, mutation := range []struct{ name, source string }{
		{"catch-all owner", source + "\n* @spboyer\n"},
		{"ordinary directory owner", source + "\ndocs/ @spboyer\n"},
		{"later ownerless rule", source + "\n/.github/workflows/future.yml\n"},
		{"non-recursive workflows glob", strings.Replace(source, "/.github/workflows/ ", "/.github/workflows/* ", 1)},
		{"different owner", strings.Replace(source, "/.github/actions/ @spboyer", "/.github/actions/ @someone-else", 1)},
		{"workflows removed", strings.Replace(source, "/.github/workflows/ @spboyer", "", 1)},
		{"codeowners removed", strings.Replace(source, "/.github/CODEOWNERS @spboyer", "", 1)},
		{"empty file", ""},
	} {
		if mutation.source == source {
			t.Fatalf("mutation %q did not change CODEOWNERS", mutation.name)
		}
		if err := checkCodeOwnersScope(mutation.source); err == nil {
			t.Errorf("mutation %q was accepted", mutation.name)
		}
	}
}
