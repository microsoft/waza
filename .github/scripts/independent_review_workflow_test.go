package scripts

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var independentReviewLocks = map[string]string{
	"independent-review-gpt.lock.yml": "gpt-6.1-sol",
	"independent-review-mai.lock.yml": "mai-code-2",
}

// Patterns that submit an approving PR review from workflow or script source.
var approvalPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bevent["']?\s*[:=]\s*["']APPROVE["']`),
	regexp.MustCompile(`(?i)(createReview|submitReview|pulls/[^\s"']*/reviews)[\s\S]{0,400}["']APPROVE["']`),
	regexp.MustCompile(`(?i)["']APPROVE["'][\s\S]{0,400}(createReview|submitReview|pulls/[^\s"']*/reviews)`),
	regexp.MustCompile(`(?i)\bgh\s+pr\s+review\b[^\n]*(--approve|\s-a\b)`),
	regexp.MustCompile(`(?i)-f\s+event=APPROVE\b`),
}

func submitsApproval(source string) bool {
	for _, pattern := range approvalPatterns {
		if pattern.MatchString(source) {
			return true
		}
	}
	return false
}

// approvalSubmitterAllowlist names the only files, relative to .github, that may
// contain APPROVE review submissions: the deterministic gate and its tests.
var approvalSubmitterAllowlist = map[string]bool{
	"scripts/independent-review-gate.cjs":         true,
	"scripts/independent-review-gate.test.cjs":    true,
	"scripts/independent_review_workflow_test.go": true,
}

// approvalSourceExtensions are file types that can run in or define CI.
var approvalSourceExtensions = map[string]bool{
	".yml": true, ".yaml": true, ".md": true, ".cjs": true, ".js": true, ".mjs": true,
	".ts": true, ".sh": true, ".py": true, ".ps1": true, ".go": true,
}

// approvalSubmitters returns files, keyed relative to .github, that can submit
// an APPROVE review outside the allowlist.
func approvalSubmitters(files map[string]string) []string {
	var found []string
	for name, source := range files {
		if approvalSubmitterAllowlist[name] {
			continue
		}
		if submitsApproval(source) {
			found = append(found, name)
		}
	}
	sort.Strings(found)
	return found
}

type independentReviewWorkflow struct {
	Jobs map[string]struct {
		Permissions map[string]string `yaml:"permissions"`
		Steps       []struct {
			If   string            `yaml:"if"`
			Uses string            `yaml:"uses"`
			With map[string]string `yaml:"with"`
			Env  map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// readOnlyAgentViolation reports any write permission other than copilot-requests.
func readOnlyAgentViolation(permissions map[string]string) error {
	if len(permissions) == 0 {
		return fmt.Errorf("agent job must declare explicit permissions")
	}
	for scope, level := range permissions {
		if level == "read" || level == "none" || (scope == "copilot-requests" && level == "write") {
			continue
		}
		return fmt.Errorf("agent job must be read-only, found %s: %s", scope, level)
	}
	return nil
}

func validateIndependentReviewLock(source []byte, model string) error {
	var workflow independentReviewWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	for _, name := range []string{"agent", "detection"} {
		job, ok := workflow.Jobs[name]
		if !ok {
			return fmt.Errorf("missing %s job", name)
		}
		if err := readOnlyAgentViolation(job.Permissions); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	submit, ok := workflow.Jobs["submit_independent_review"]
	if !ok {
		return fmt.Errorf("missing submit_independent_review job")
	}
	want := map[string]string{"contents": "read", "pull-requests": "write"}
	if fmt.Sprint(submit.Permissions) != fmt.Sprint(want) {
		return fmt.Errorf("submit job permissions = %v, want %v", submit.Permissions, want)
	}
	var gated, checkout bool
	for _, step := range submit.Steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			checkout = step.With["ref"] == "${{ github.event.pull_request.base.sha }}" && step.With["persist-credentials"] == "false"
		}
		if strings.HasPrefix(step.Uses, "actions/github-script@") {
			gated = step.If == "needs.detection.outputs.detection_success == 'true'" &&
				step.Env["WAZA_REVIEWER_MODEL"] == model &&
				strings.Contains(step.With["script"], "require('./.github/scripts/independent-review-gate.cjs')")
		}
	}
	if !checkout {
		return fmt.Errorf("submit job must check out the base SHA without persisted credentials")
	}
	if !gated {
		return fmt.Errorf("submit job must run the gate only after successful detection with reviewer model %s", model)
	}
	if !strings.Contains(string(source), "COPILOT_MODEL: "+model+"\n") {
		return fmt.Errorf("agent model must be pinned to %s", model)
	}
	return nil
}

func readApprovalSurface(t *testing.T) map[string]string {
	t.Helper()
	root := ".."
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !approvalSourceExtensions[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(source)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range approvalSubmitterAllowlist {
		if _, ok := files[name]; !ok {
			t.Fatalf("approval surface scan did not read allowlisted %s", name)
		}
	}
	if _, ok := files["workflows/go-ci.yml"]; !ok {
		t.Fatal("approval surface scan did not read workflows/go-ci.yml")
	}
	return files
}

func TestIndependentReviewIsTheOnlyApprover(t *testing.T) {
	files := readApprovalSurface(t)
	if found := approvalSubmitters(files); len(found) != 0 {
		t.Fatalf("only the independent-review gate may submit APPROVE reviews; found %v", found)
	}
	gate, err := os.ReadFile("independent-review-gate.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if !submitsApproval(string(gate)) {
		t.Fatal("approval detector no longer recognizes the gate's APPROVE submission")
	}

	// Mutation controls: approval code added anywhere else must be detected.
	for _, mutation := range []string{
		"await github.rest.pulls.createReview({ owner, repo, pull_number: 1, event: 'APPROVE' });",
		"gh api repos/o/r/pulls/1/reviews -f event=APPROVE",
		"run: gh pr review 1 --approve",
		`{"event": "APPROVE"}`,
	} {
		for _, bad := range []string{"workflows/bad.yml", "actions/nested/deep/action.yml", "scripts/sub/approve.py", "workflows/independent-review-gate.cjs"} {
			mutated := map[string]string{"workflows/ok.yml": "run: echo ok", bad: mutation}
			if found := approvalSubmitters(mutated); len(found) != 1 || found[0] != bad {
				t.Errorf("mutation %q in %s was not detected: %v", mutation, bad, found)
			}
		}
	}
}

func TestIndependentReviewLockContracts(t *testing.T) {
	for name, model := range independentReviewLocks {
		source, err := os.ReadFile(filepath.Join("..", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := validateIndependentReviewLock(source, model); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		mutated := strings.Replace(string(source), "      pull-requests: read", "      pull-requests: write", 1)
		if mutated == string(source) {
			t.Fatalf("%s: mutation control did not change the agent permissions", name)
		}
		if err := validateIndependentReviewLock([]byte(mutated), model); err == nil {
			t.Errorf("%s: write permission on the agent job was not rejected", name)
		}
	}
	if err := readOnlyAgentViolation(map[string]string{"contents": "write", "copilot-requests": "write"}); err == nil {
		t.Error("contents: write must be rejected for the agent job")
	}
}
