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
	Permissions map[string]string `yaml:"permissions"`
	Jobs        map[string]struct {
		Permissions map[string]string `yaml:"permissions"`
		Steps       []struct {
			If   string            `yaml:"if"`
			Uses string            `yaml:"uses"`
			With map[string]string `yaml:"with"`
			Env  map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// readOnlyAgentViolation reports any write permission other than copilot-requests
// and id-token (OIDC), neither of which can write to the repository or review PRs.
func readOnlyAgentViolation(permissions map[string]string) error {
	if len(permissions) == 0 {
		return fmt.Errorf("agent job must declare explicit permissions")
	}
	for scope, level := range permissions {
		if level == "read" || level == "none" || ((scope == "copilot-requests" || scope == "id-token") && level == "write") {
			continue
		}
		return fmt.Errorf("job must not write to the repository, found %s: %s", scope, level)
	}
	return nil
}

func validateIndependentReviewLock(source []byte, model string) error {
	var workflow independentReviewWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	for _, name := range []string{"agent", "detection", "submit_independent_review"} {
		if _, ok := workflow.Jobs[name]; !ok {
			return fmt.Errorf("missing %s job", name)
		}
	}
	// The approver workflow holds the only write identity; no job here may write.
	// Jobs without a declaration inherit the empty top-level permissions.
	if workflow.Permissions == nil || len(workflow.Permissions) != 0 {
		return fmt.Errorf("top-level permissions must be {}, got %v", workflow.Permissions)
	}
	for name, job := range workflow.Jobs {
		if job.Permissions == nil && name != "agent" {
			continue
		}
		if err := readOnlyAgentViolation(job.Permissions); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	var uploads bool
	for _, step := range workflow.Jobs["submit_independent_review"].Steps {
		if strings.HasPrefix(step.Uses, "actions/github-script@") || strings.HasPrefix(step.Uses, "actions/checkout@") {
			return fmt.Errorf("submit job must only upload the verdict, found %s", step.Uses)
		}
		if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
			uploads = step.If == "needs.detection.outputs.detection_success == 'true'" && step.With["name"] == "independent-review-verdict"
		}
	}
	if !uploads {
		return fmt.Errorf("submit job must upload independent-review-verdict only after successful detection")
	}
	if !strings.Contains(string(source), "COPILOT_MODEL: "+model+"\n") {
		return fmt.Errorf("agent model must be pinned to %s", model)
	}
	return nil
}

type approverWorkflow struct {
	On struct {
		WorkflowRun struct {
			Workflows []string `yaml:"workflows"`
			Types     []string `yaml:"types"`
		} `yaml:"workflow_run"`
	} `yaml:"on"`
	Permissions map[string]string `yaml:"permissions"`
	Jobs        map[string]struct {
		Environment string            `yaml:"environment"`
		Permissions map[string]string `yaml:"permissions"`
		Steps       []struct {
			ID   string            `yaml:"id"`
			Uses string            `yaml:"uses"`
			With map[string]string `yaml:"with"`
			Env  map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// validateApproverWorkflow checks that the approval identity is reachable only
// from the default branch and only after the review run is verified.
func validateApproverWorkflow(source []byte) error {
	var triggers struct {
		On map[string]any `yaml:"on"`
	}
	if err := yaml.Unmarshal(source, &triggers); err != nil {
		return err
	}
	if len(triggers.On) != 1 || triggers.On["workflow_run"] == nil {
		return fmt.Errorf("approver must trigger only on workflow_run, got %v", triggers.On)
	}
	var workflow approverWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	wantRuns := []string{"Independent Review (GPT)", "Independent Review (MAI)"}
	if fmt.Sprint(workflow.On.WorkflowRun.Workflows) != fmt.Sprint(wantRuns) || fmt.Sprint(workflow.On.WorkflowRun.Types) != "[completed]" {
		return fmt.Errorf("approver must follow completed runs of %v", wantRuns)
	}
	if fmt.Sprint(workflow.Permissions) != fmt.Sprint(map[string]string{"actions": "read", "contents": "read"}) {
		return fmt.Errorf("approver GITHUB_TOKEN must be actions/contents read, got %v", workflow.Permissions)
	}
	job, ok := workflow.Jobs["approve"]
	if len(workflow.Jobs) != 1 || !ok || job.Environment != "independent-review" || job.Permissions != nil {
		return fmt.Errorf("approver must be one approve job in the independent-review environment without job permissions")
	}
	order := map[string]int{}
	for index, step := range job.Steps {
		switch {
		case strings.HasPrefix(step.Uses, "actions/checkout@"):
			if step.With["ref"] != "${{ github.sha }}" || step.With["persist-credentials"] != "false" {
				return fmt.Errorf("approver must check out the default-branch SHA without persisted credentials")
			}
			order["checkout"] = index + 1
		case step.ID == "verify" && strings.Contains(step.With["script"], "verifyReviewRun("):
			order["verify"] = index + 1
		case strings.HasPrefix(step.Uses, "actions/download-artifact@"):
			order["download"] = index + 1
		case strings.HasPrefix(step.Uses, "actions/create-github-app-token@"):
			if step.With["permission-pull-requests"] != "write" || step.With["private-key"] != "${{ secrets.INDEPENDENT_REVIEW_APP_PRIVATE_KEY }}" {
				return fmt.Errorf("app token must use the environment key with pull-requests: write")
			}
			order["token"] = index + 1
		case strings.Contains(step.With["script"], "require('./.github/scripts/independent-review-gate.cjs')") && strings.Contains(step.With["script"], "run(github"):
			if step.Env["WAZA_BASE_REF"] != "${{ github.event.repository.default_branch }}" || step.Env["WAZA_RUN_HEAD_SHA"] != "${{ steps.verify.outputs.head-sha }}" {
				return fmt.Errorf("gate must be bound to the default branch and the verified run head")
			}
			order["gate"] = index + 1
		}
	}
	sequence := []string{"checkout", "verify", "download", "token", "gate"}
	for i, name := range sequence {
		if order[name] == 0 || (i > 0 && order[name] < order[sequence[i-1]]) {
			return fmt.Errorf("approver steps must run in order %v, got %v", sequence, order)
		}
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

func TestIndependentReviewApproverContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "workflows", "independent-review-approve.yml"))
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(data), "\r\n", "\n")
	if err := validateApproverWorkflow([]byte(source)); err != nil {
		t.Fatal(err)
	}
	verify := "      - id: verify\n"
	token := "      - id: app-token\n"
	for _, mutation := range []struct{ name, old, new string }{
		{"pull_request_target trigger", "on:\n", "on:\n  pull_request_target:\n"},
		{"PR head checkout", "ref: ${{ github.sha }}", "ref: ${{ github.event.workflow_run.head_sha }}"},
		{"no environment", "    environment: independent-review\n", ""},
		{"write GITHUB_TOKEN", "  contents: read\n\nconcurrency", "  contents: read\n  pull-requests: write\n\nconcurrency"},
		{"unverified run", "verifyReviewRun(", "Promise.resolve("},
		{"extra followed workflow", "workflows: [Independent Review (GPT), Independent Review (MAI)]", "workflows: [Independent Review (GPT), Independent Review (MAI), CI]"},
		{"verify step not identified", verify, token},
		{"unbound base", "          WAZA_BASE_REF: ${{ github.event.repository.default_branch }}\n", ""},
	} {
		mutated := strings.Replace(source, mutation.old, mutation.new, 1)
		if mutated == source {
			t.Fatalf("mutation %q did not change the workflow", mutation.name)
		}
		if err := validateApproverWorkflow([]byte(mutated)); err == nil {
			t.Errorf("mutation %q was accepted", mutation.name)
		}
	}
}
