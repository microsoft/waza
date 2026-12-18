package scripts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A job-level always() still runs after cancel-in-progress cancels the run, so the
// superseded run keeps its concurrency group and the new head waits (#1441).
var jobAlwaysCall = regexp.MustCompile(`\balways\s*\(`)

const localWorkflowPrefix = "./.github/workflows/"

type cancellableWorkflow struct {
	Concurrency yaml.Node `yaml:"concurrency"`
	Jobs        map[string]struct {
		If   yaml.Node `yaml:"if"`
		Uses string    `yaml:"uses"`
	} `yaml:"jobs"`
}

// cancelsInProgress treats any cancel-in-progress other than literal false as
// canceling, because an expression can evaluate true at run time.
func cancelsInProgress(concurrency *yaml.Node) bool {
	node := workflowNode(concurrency)
	if node.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == "cancel-in-progress" {
			value := workflowNode(node.Content[i+1])
			return value.Kind != yaml.ScalarNode || value.Tag != "!!bool" || !strings.EqualFold(value.Value, "false")
		}
	}
	return false
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// cancellableWorkflows returns each cancellable workflow and every local reusable
// workflow it calls, transitively, mapped to the cancellable root that runs it.
func cancellableWorkflows(parsed map[string]cancellableWorkflow) (map[string]string, error) {
	roots := map[string]string{}
	var queue []string
	for _, name := range sortedKeys(parsed) {
		workflow := parsed[name]
		if cancelsInProgress(&workflow.Concurrency) {
			roots[name] = name
			queue = append(queue, name)
		}
	}
	var errs []error
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		for _, jobName := range sortedKeys(parsed[name].Jobs) {
			callee, local := strings.CutPrefix(parsed[name].Jobs[jobName].Uses, localWorkflowPrefix)
			if !local {
				continue
			}
			if _, known := parsed[callee]; !known {
				errs = append(errs, fmt.Errorf("%s job %q calls unknown local workflow %q", name, jobName, callee))
				continue
			}
			if _, seen := roots[callee]; !seen {
				roots[callee] = roots[name]
				queue = append(queue, callee)
			}
		}
	}
	return roots, errors.Join(errs...)
}

// checkCancellableJobConditions rejects job-level always() in every workflow that a
// cancel-in-progress run executes. It returns the checked workflow names.
func checkCancellableJobConditions(workflows map[string][]byte) ([]string, error) {
	parsed := make(map[string]cancellableWorkflow, len(workflows))
	for name, source := range workflows {
		var workflow cancellableWorkflow
		if err := yaml.Unmarshal(source, &workflow); err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		parsed[name] = workflow
	}
	roots, err := cancellableWorkflows(parsed)
	errs := []error{err}
	checked := sortedKeys(roots)
	for _, name := range checked {
		for _, jobName := range sortedKeys(parsed[name].Jobs) {
			job := parsed[name].Jobs[jobName]
			condition := workflowNode(&job.If)
			if condition.Kind == yaml.ScalarNode && jobAlwaysCall.MatchString(condition.Value) {
				errs = append(errs, fmt.Errorf("%s job %q runs under cancel-in-progress (%s) but its if uses always(); use %s so a superseded run stops",
					name, jobName, roots[name], goNotCancelled))
			}
		}
	}
	return checked, errors.Join(errs...)
}

func readRepositoryWorkflows(t *testing.T) map[string][]byte {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "workflows", "*.y*ml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("list workflows: %v (%d files)", err, len(files))
	}
	workflows := make(map[string][]byte, len(files))
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		workflows[filepath.Base(file)] = source
	}
	return workflows
}

func TestCancellableWorkflowJobsDoNotUseAlways(t *testing.T) {
	checked, err := checkCancellableJobConditions(readRepositoryWorkflows(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"go-ci.yml", "go-native-shards.yml", "native-platform.yml", "native-package-smoke.yml", "site-ci.yml", "web-ci.yml"} {
		if !slices.Contains(checked, want) {
			t.Errorf("%s must be checked as a cancel-in-progress workflow; checked %v", want, checked)
		}
	}
}

func TestCancellableWorkflowJobsRejectRestoredAlways(t *testing.T) {
	for _, mutation := range []struct{ file, job, old, replacement string }{
		{"go-ci.yml", "lint", "    if: ${{ " + goNotCancelled + " && " + goValidationIf + " }}", "    if: ${{ always() && " + goValidationIf + " }}"},
		{"go-ci.yml", "completeness", "    if: ${{ " + goNotCancelled + " && (github.event_name == 'pull_request' || github.event_name == 'merge_group')", "    if: ${{ always() && (github.event_name == 'pull_request' || github.event_name == 'merge_group')"},
		{"native-package-smoke.yml", "evidence", "    if: ${{ " + goNotCancelled + " }}\n", "    if: always()\n"},
	} {
		t.Run(mutation.file+"/"+mutation.job, func(t *testing.T) {
			workflows := readRepositoryWorkflows(t)
			source := strings.ReplaceAll(string(workflows[mutation.file]), "\r\n", "\n")
			if !strings.Contains(source, mutation.old) {
				t.Fatalf("%s no longer contains %q", mutation.file, mutation.old)
			}
			workflows[mutation.file] = []byte(strings.Replace(source, mutation.old, mutation.replacement, 1))
			_, err := checkCancellableJobConditions(workflows)
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%s job %q", mutation.file, mutation.job)) {
				t.Fatalf("restored always() in %s job %s was accepted: %v", mutation.file, mutation.job, err)
			}
		})
	}
}

func TestCancellableJobConditionControls(t *testing.T) {
	const caller = "concurrency:\n  group: g\n  cancel-in-progress: %s\njobs:\n  gate:\n    if: %s\n    steps:\n      - if: always()\n        run: true\n"
	for _, tc := range []struct {
		name      string
		workflows map[string]string
		reject    string
	}{
		{name: "cancellable always", workflows: map[string]string{"a.yml": fmt.Sprintf(caller, "true", "always()")}, reject: `a.yml job "gate"`},
		{name: "cancellable expression always", workflows: map[string]string{"a.yml": fmt.Sprintf(caller, "${{ github.event_name == 'pull_request' }}", "${{ always() && github.ref != '' }}")}, reject: `a.yml job "gate"`},
		{name: "cancellable not canceled", workflows: map[string]string{"a.yml": fmt.Sprintf(caller, "true", "${{ "+goNotCancelled+" && github.ref != '' }}")}},
		{name: "near-miss needs name", workflows: map[string]string{"a.yml": fmt.Sprintf(caller, "true", "needs.always-on.result == 'success'")}},
		{name: "non-canceling always", workflows: map[string]string{"a.yml": fmt.Sprintf(caller, "false", "always()")}},
		{name: "group-only concurrency", workflows: map[string]string{"a.yml": "concurrency: g\njobs:\n  gate:\n    if: always()\n"}},
		{name: "cancellable caller reaches callee", workflows: map[string]string{
			"a.yml": "concurrency:\n  group: g\n  cancel-in-progress: true\njobs:\n  call:\n    uses: ./.github/workflows/b.yml\n",
			"b.yml": "on: workflow_call\njobs:\n  evidence:\n    if: always()\n",
		}, reject: `b.yml job "evidence" runs under cancel-in-progress (a.yml)`},
		{name: "non-canceling caller callee", workflows: map[string]string{
			"a.yml": "concurrency:\n  group: g\n  cancel-in-progress: false\njobs:\n  call:\n    uses: ./.github/workflows/b.yml\n",
			"b.yml": "on: workflow_call\njobs:\n  evidence:\n    if: always()\n",
		}},
		{name: "unknown callee", workflows: map[string]string{"a.yml": "concurrency:\n  group: g\n  cancel-in-progress: true\njobs:\n  call:\n    uses: ./.github/workflows/missing.yml\n"}, reject: "unknown local workflow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workflows := map[string][]byte{}
			for name, source := range tc.workflows {
				workflows[name] = []byte(source)
			}
			_, err := checkCancellableJobConditions(workflows)
			if tc.reject == "" && err != nil {
				t.Fatalf("unexpected rejection: %v", err)
			}
			if tc.reject != "" && (err == nil || !strings.Contains(err.Error(), tc.reject)) {
				t.Fatalf("want rejection containing %q, got %v", tc.reject, err)
			}
		})
	}
}
