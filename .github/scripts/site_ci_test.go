package scripts

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var siteFilterPaths = []string{
	"site/**", "docs/**", "README.md", "CHANGELOG.md", "version.txt", "extension.yaml", "registry.json", "go.mod",
	"cmd/waza/cmd_serve.go",
	"cmd/waza/cmd_run_harbor.go", "cmd/waza/cmd_run.go", "cmd/waza/cmd_export.go", "cmd/waza/cmd_results_import.go",
	"examples/harbor-run/**", "examples/harbor-export/**",
	"internal/embedded/**", "internal/models/outcome.go", "internal/models/schema_version.go",
	"internal/runneridentity/testdata/**", "internal/runnerunit/testdata/**", "internal/runnerterminal/testdata/**",
	"schemas/**", "web/package.json", "web/playwright.config.ts",
	"web/e2e/screenshots.spec.ts", "web/e2e/release-screenshots.spec.ts", "web/e2e/release-media.spec.ts",
	"web/e2e/runner-negotiation.spec.ts",
	".github/workflows/site-ci.yml", ".github/workflows/web-ci.yml", ".github/workflows/docker-ci.yml",
	".github/workflows/release-qualification.yml", ".github/workflows/publish-runner-reference.yml",
	".github/workflows/verify-runner-reference.yml", ".github/workflows/pages.yml",
}

var exampleFilterPaths = []string{
	"site/**", "docs/**", "examples/interop/**", "README.md", "registry.json", "cmd/waza/**", "internal/**",
	"schemas/**", "go.mod", "go.sum", "Makefile", "web/**", ".github/workflows/site-ci.yml",
}

var sitePushPaths = []string{
	"site/**", "docs/**", "examples/interop/**", "examples/harbor-run/**", "examples/harbor-export/**",
	"README.md", "CHANGELOG.md", "version.txt", "extension.yaml", "registry.json",
	"cmd/waza/**", "internal/**", "schemas/**", "go.mod", "go.sum", "Makefile",
	"web/**",
	".github/workflows/site-ci.yml", ".github/workflows/web-ci.yml", ".github/workflows/docker-ci.yml",
	".github/workflows/release-qualification.yml", ".github/workflows/publish-runner-reference.yml",
	".github/workflows/verify-runner-reference.yml", ".github/workflows/pages.yml",
}

type siteWorkflow struct {
	On map[string]struct {
		Branches []string
		Paths    []string
	}
	Permissions map[string]string
	Concurrency struct {
		Group            string
		CancelInProgress bool `yaml:"cancel-in-progress"`
	}
	Jobs map[string]releaseJob
}

func validateSiteWorkflow(source []byte) error {
	var workflow siteWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	if !reflect.DeepEqual(workflow.Permissions, map[string]string{"contents": "read", "pull-requests": "read"}) ||
		workflow.Concurrency.Group != "site-ci-${{ github.ref }}${{ inputs.pr_completeness_plan != '' && '-completeness' || '' }}" || !workflow.Concurrency.CancelInProgress {
		return fmt.Errorf("site workflow must retain permissions and cancellation policy")
	}
	// Pull requests reach site checks only through the Go completeness caller.
	_, standalone := workflow.On["pull_request"]
	if _, called := workflow.On["workflow_call"]; len(workflow.On) != 2 || !called || standalone ||
		!reflect.DeepEqual(workflow.On["push"].Branches, []string{"main"}) ||
		!reflect.DeepEqual(workflow.On["push"].Paths, sitePushPaths) {
		return fmt.Errorf("site push filters must remain unchanged and PRs must arrive only through the completeness caller")
	}
	changes, build, examples := workflow.Jobs["changes"], workflow.Jobs["build"], workflow.Jobs["examples"]
	if len(workflow.Jobs) != 3 || len(changes.Needs) != 0 || changes.If != "" || changes.TimeoutMinutes != 5 ||
		len(changes.Steps) != 3 || !strings.HasPrefix(changes.Steps[0].Uses, "actions/checkout@") ||
		changes.Steps[0].If != "inputs.pr_completeness_plan == ''" {
		return fmt.Errorf("change detection must be a short independent checkout/filter prerequisite")
	}
	scope, filter := changes.Steps[1], changes.Steps[2]
	if scope.ID != "scope" || scope.If != "inputs.pr_completeness_plan != ''" || scope.ContinueOnError ||
		scope.Env["SITE_SELECTED"] != "${{ inputs.site }}" || scope.Env["EXAMPLES_SELECTED"] != "${{ inputs.examples }}" {
		return fmt.Errorf("completeness callers must select site scope from their plan, not path filters")
	}
	if filter.ID != "filter" || !strings.HasPrefix(filter.Uses, "dorny/paths-filter@") ||
		filter.If != "inputs.pr_completeness_plan == ''" || filter.ContinueOnError ||
		!reflect.DeepEqual(changes.Outputs, map[string]string{
			"site":     "${{ steps.scope.outputs.site || steps.filter.outputs.site }}",
			"examples": "${{ steps.scope.outputs.examples || steps.filter.outputs.examples }}",
		}) {
		return fmt.Errorf("change detection must expose both genuine filter outputs")
	}
	var paths map[string][]string
	if err := yaml.Unmarshal([]byte(filter.With["filters"]), &paths); err != nil {
		return err
	}
	if len(paths) != 2 || !reflect.DeepEqual(paths["site"], siteFilterPaths) || !reflect.DeepEqual(paths["examples"], exampleFilterPaths) {
		return fmt.Errorf("site and offline example change filters must retain their exact independent scopes")
	}
	if build.Name != "Build site" || examples.Name != "Offline documentation examples" ||
		!reflect.DeepEqual(build.Needs, []string{"changes"}) || !reflect.DeepEqual(examples.Needs, []string{"changes"}) ||
		build.If != "${{ !cancelled() }}" || examples.If != "needs.changes.outputs.examples == 'true' || github.event_name == 'push'" || //nolint:misspell // GitHub's exact status function.
		build.TimeoutMinutes != 15 || examples.TimeoutMinutes != 20 {
		return fmt.Errorf("stable site and example checks must run independently after successful filters")
	}
	steps := releaseSteps(build)
	gate := steps["Require successful change detection"]
	if len(build.Steps) == 0 || build.Steps[0].Name != gate.Name || gate.Name == "" || gate.If != "" || gate.ContinueOnError ||
		gate.Env["CHANGES_RESULT"] != "${{ needs.changes.result }}" || gate.Run != `test "$CHANGES_RESULT" = success` {
		return fmt.Errorf("required Build site check must fail, not skip or succeed, when change detection fails")
	}
	condition := "needs.changes.outputs.site == 'true' || github.event_name == 'push'"
	for _, name := range []string{"Setup Node", "Install dependencies", "Build site", "Typecheck chat and test public metadata",
		"Install Chromium for site regression tests", "Test site", "Test optional chat with mocked service and bot protection"} {
		step, ok := steps[name]
		if !ok || step.If != condition || step.ContinueOnError {
			return fmt.Errorf("site validation %q must retain PR/push selection and fail on error", name)
		}
	}
	if steps["Checkout"].Uses == "" || steps["Setup Node"].With["node-version"] != "24" ||
		steps["Install dependencies"].Run != "cd site && npm ci" ||
		steps["Build site"].Run != "cd site && npm run build" ||
		steps["Typecheck chat and test public metadata"].Run != "cd site && npm run test:chat-types && npm run test:chat-metadata && npm run test:chat-contract" ||
		steps["Install Chromium for site regression tests"].Run != "cd site && npx --no-install playwright install --with-deps chromium" ||
		steps["Test site"].Run != "cd site && npm run test:e2e -- --project=chromium --retries=0 --reporter=github,line,json --output=test-results/site" ||
		steps["Test site"].ID != "tests" || steps["Test site"].Env["CI"] != "true" ||
		steps["Test site"].Env["PLAYWRIGHT_JSON_OUTPUT_NAME"] != "test-results/site-report.json" ||
		steps["Test optional chat with mocked service and bot protection"].Run != "cd site && npm run test:private-chat && PLAYWRIGHT_JSON_OUTPUT_NAME=test-results/chat-report.json npm run test:chat -- --project=chromium --retries=0 --reporter=github,line,json --output=test-results/chat && PLAYWRIGHT_JSON_OUTPUT_NAME=test-results/chat-unavailable-report.json npm run test:chat-unavailable -- --project=chromium --retries=0 --reporter=github,line,json --output=test-results/chat-unavailable" ||
		steps["Test optional chat with mocked service and bot protection"].ID != "chat-tests" ||
		steps["Test optional chat with mocked service and bot protection"].Env["CI"] != "true" ||
		steps["Skip (no site changes)"].If != "needs.changes.outputs.site != 'true' && github.event_name == 'pull_request'" {
		return fmt.Errorf("site job must retain every build, chat, Chromium and non-site PR path")
	}
	evidence := steps["Upload site test evidence"]
	if evidence.If != "always() && (steps.tests.outcome != 'skipped' && steps.tests.outcome != '' || steps.chat-tests.outcome != 'skipped' && steps.chat-tests.outcome != '')" ||
		!strings.HasPrefix(evidence.Uses, "actions/upload-artifact@") ||
		evidence.With["path"] != "site/test-results/" || evidence.With["if-no-files-found"] != "error" {
		return fmt.Errorf("site browser evidence must survive failing browser tests")
	}
	receipt := steps["Capture PR completeness receipt"]
	exampleSteps := releaseSteps(examples)
	if len(examples.Steps) != 9 || exampleSteps["Checkout source and embedded runtime assets"].With["lfs"] != "true" ||
		exampleSteps["Setup Go"].With["go-version"] != "1.26" || exampleSteps["Setup Node"].With["node-version"] != "24" ||
		exampleSteps["Build current CLI with genuine dashboard assets"].Run != "make build" ||
		exampleSteps["Run extracted examples and fail-closed isolation regressions"].Run != `WAZA_BIN="$GITHUB_WORKSPACE/waza" npm --prefix site run test:examples` ||
		!reflect.DeepEqual(examples.Env, map[string]string{
			"CI": "1", "NO_COLOR": "1", "GOMAXPROCS": "2", "WAZA_NO_UPDATE_CHECK": "1",
			"ENABLE_COPILOT_TESTS": "false", "ENABLE_COPILOT_SDK_TESTS": "false", "ENABLE_LIVE_COPILOT_TESTS": "false",
			"COPILOT_CLI_PATH": "${{ github.workspace }}",
		}) {
		return fmt.Errorf("offline examples must retain the actual CLI build, extraction and isolation environment")
	}
	exampleReceipt := exampleSteps["Capture PR completeness receipt"]
	if err := validateSiteReceipts(receipt, exampleReceipt); err != nil {
		return err
	}
	for _, step := range examples.Steps {
		if isSiteCompletenessStep(step) {
			continue
		}
		if step.If != "" || step.ContinueOnError {
			return fmt.Errorf("offline example step %q must not skip or tolerate failures", step.Name)
		}
	}
	return nil
}

func validateSiteReceipts(site, examples releaseStep) error {
	if err := validateSiteBrowserReceipt(site); err != nil {
		return err
	}
	return validateSiteExampleReceipt(examples)
}

func validateSiteBrowserReceipt(receipt releaseStep) error {
	siteCheck := strings.Index(receipt.Run, `pr-completeness.cjs check-steps \
  "$RUNNER_TEMP/pr-completeness-plan/plan.json" site site \
  "$receipt_dir/steps.json"`)
	siteReports := strings.Index(receipt.Run, `node - "$receipt_dir/browser.json"`)
	siteReceipt := strings.Index(receipt.Run, "pr-completeness.cjs receipt")
	if siteCheck < 0 || siteReports <= siteCheck || siteReceipt <= siteReports {
		return fmt.Errorf("site receipt must check required outcomes before reading browser reports")
	}
	return nil
}

func validateSiteExampleReceipt(receipt releaseStep) error {
	exampleCheck := strings.Index(receipt.Run, `pr-completeness.cjs check-steps \
  "$RUNNER_TEMP/pr-completeness-plan/plan.json" examples examples \
  "$receipt_dir/steps.json"`)
	exampleCapture := strings.Index(receipt.Run, "pr-completeness.cjs receipt")
	if exampleCheck < 0 || exampleCapture <= exampleCheck {
		return fmt.Errorf("example receipt must check required outcomes before capture")
	}
	return nil
}

func isSiteCompletenessStep(step releaseStep) bool {
	return strings.Contains(step.If, "pr_completeness_plan") || strings.Contains(step.If, "steps.receipt")
}

func TestSiteWorkflowParallelChecks(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "site-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, variant := range siteWorkflowLineEndings(source) {
		t.Run("line-endings="+variant.name, func(t *testing.T) {
			testSiteWorkflowParallelChecks(t, variant.source)
		})
	}
}

func testSiteWorkflowParallelChecks(t *testing.T, source []byte) {
	t.Helper()
	if err := validateSiteWorkflow(source); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []struct{ name, old, new string }{
		{"examples-wait-on-browser", "    needs: [changes]\n    if: needs.changes.outputs.examples", "    needs: [build]\n    if: needs.changes.outputs.examples"},
		{"build-waits-on-examples", "    needs: [changes]\n    if: ${{ !cancelled() }}", "    needs: [changes, examples]\n    if: ${{ !cancelled() }}"}, //nolint:misspell // GitHub expression.
		{"missing-example-output", "examples: ${{ steps.scope.outputs.examples || steps.filter.outputs.examples }}", "examples: 'true'"},
		{"filtered-completeness-scope", "        if: inputs.pr_completeness_plan == ''\n        uses: dorny", "        uses: dorny"},
		{"stale-filter-step", "if: needs.changes.outputs.site", "if: steps.filter.outputs.site"},
		{"push-path-regression", "      - 'examples/interop/**'\n", ""},
		{"dashboard-source-push-regression", "      - 'web/**'\n", "      - 'web/package.json'\n"},
		{"missing-release-manifest-push", "      - 'extension.yaml'\n", ""},
		{"example-filter-regression", "              - 'examples/interop/**'\n", ""},
		{"site-filter-regression", "              - 'internal/models/outcome.go'\n", ""},
		{"missing-release-manifest-site", "              - 'extension.yaml'\n", ""},
		{"missing-dashboard-media-input", "              - 'web/package.json'\n", ""},
		{"missing-release-media-input", "              - 'web/e2e/release-media.spec.ts'\n", ""},
		{"near-miss-release-media-input", "              - 'web/e2e/release-media.spec.ts'\n", "              - 'web/e2e/release-media-near-miss.spec.ts'\n"},
		{"missing-dashboard-workflow-push", "      - '.github/workflows/web-ci.yml'\n", ""},
		{"broad-dashboard-site-selection", "              - 'web/package.json'\n", "              - 'web/**'\n"},
		{"missing-push-build", "needs.changes.outputs.site == 'true' || github.event_name == 'push'", "needs.changes.outputs.site == 'true'"},
		{"missing-push-examples", "needs.changes.outputs.examples == 'true' || github.event_name == 'push'", "needs.changes.outputs.examples == 'true'"},
		{"unstable-check-name", "name: Build site\n    needs:", "name: Browser build\n    needs:"},
		{"missing-browser-test", "npm run test:e2e -- --project=chromium --retries=0", "true"},
		{"ignored-browser-failure", "      - name: Test site\n", "      - name: Test site\n        continue-on-error: true\n"},
		{"missing-browser-report", "          PLAYWRIGHT_JSON_OUTPUT_NAME: test-results/site-report.json\n", ""},
		{"colliding-chat-reports", "PLAYWRIGHT_JSON_OUTPUT_NAME=test-results/chat-unavailable-report.json", "PLAYWRIGHT_JSON_OUTPUT_NAME=test-results/chat-report.json"},
		{"colliding-chat-output", "--output=test-results/chat-unavailable", "--output=test-results/chat"},
		{"ignored-private-chat-failure", "npm run test:private-chat &&", "npm run test:private-chat;"},
		{"tracked-media-as-evidence", "path: site/test-results/", "path: docs/images/"},
		{"missing-example-isolation", "      ENABLE_LIVE_COPILOT_TESTS: 'false'\n", ""},
		{"failed-filter-bypass", `test "$CHANGES_RESULT" = success`, ":"},
		{"unbound-filter-result", "${{ needs.changes.result }}", "success"},
		{"missing-required-check-gate", "    if: ${{ !cancelled() }}\n", ""}, //nolint:misspell // GitHub expression.
	} {
		t.Run(mutation.name, func(t *testing.T) {
			changed := replaceSiteWorkflowText(t, source, mutation.old, mutation.new)
			if err := validateSiteWorkflow(changed); err == nil {
				t.Fatal("unsafe site workflow mutation was admitted")
			}
		})
	}
	var workflow siteWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	gate := releaseSteps(workflow.Jobs["build"])["Require successful change detection"]
	for _, result := range []string{"success", "failure", "cancelled", "skipped", ""} { //nolint:misspell // GitHub job conclusion.
		cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", gate.Run)
		cmd.Env = append(os.Environ(), "CHANGES_RESULT="+result)
		if err := cmd.Run(); (err == nil) != (result == "success") {
			t.Fatalf("change detection %q: required site check gate error = %v", result, err)
		}
	}
	testSiteFilterSelection(t, source)
}

func siteWorkflowLineEndings(source []byte) []struct {
	name   string
	source []byte
} {
	lf := strings.ReplaceAll(string(source), "\r\n", "\n")
	return []struct {
		name   string
		source []byte
	}{
		{name: "LF", source: []byte(lf)},
		{name: "CRLF", source: []byte(strings.ReplaceAll(lf, "\n", "\r\n"))},
	}
}

func replaceSiteWorkflowText(t *testing.T, source []byte, old, replacement string) []byte {
	t.Helper()
	newline := "\n"
	if bytes.Contains(source, []byte("\r\n")) {
		newline = "\r\n"
	}
	old = strings.ReplaceAll(old, "\n", newline)
	replacement = strings.ReplaceAll(replacement, "\n", newline)
	changed := bytes.Replace(source, []byte(old), []byte(replacement), 1)
	if bytes.Equal(changed, source) {
		t.Fatal("mutation did not alter production site workflow")
	}
	return changed
}

func TestSiteChatEvidenceFailurePropagation(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "site-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow siteWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	step := releaseSteps(workflow.Jobs["build"])["Test optional chat with mocked service and bot protection"]
	for _, failure := range []string{"", "test:private-chat", "test:chat", "test:chat-unavailable"} {
		t.Run("failure="+failure, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"bin", "site"} {
				if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			fixture := `#!/usr/bin/env bash
set -euo pipefail
printf '%s|%s\n' "$2" "${PLAYWRIGHT_JSON_OUTPUT_NAME:-none}" >> "$CALLS"
if [ "$2" = "$FAILURE" ]; then exit 29; fi
`
			if err := os.WriteFile(filepath.Join(dir, "bin", "npm"), []byte(fixture), 0o700); err != nil {
				t.Fatal(err)
			}
			calls := filepath.Join(dir, "calls")
			cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", step.Run)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
				"CALLS="+calls, "FAILURE="+failure, "PLAYWRIGHT_JSON_OUTPUT_NAME=")
			output, err := cmd.CombinedOutput()
			if (err != nil) != (failure != "") {
				t.Fatalf("chat failure=%q: %v\n%s", failure, err, output)
			}
			data, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			expected := []string{"test:private-chat|none", "test:chat|test-results/chat-report.json",
				"test:chat-unavailable|test-results/chat-unavailable-report.json"}
			for i, line := range expected {
				if strings.HasPrefix(line, failure+"|") && failure != "" {
					expected = expected[:i+1]
					break
				}
			}
			if string(data) != strings.Join(expected, "\n")+"\n" {
				t.Fatalf("wrong chat commands/report identities after failure=%q:\n%s", failure, data)
			}
		})
	}
}

func testSiteFilterSelection(t *testing.T, source []byte) {
	t.Helper()
	var workflow siteWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	var filters map[string][]string
	if err := yaml.Unmarshal([]byte(releaseSteps(workflow.Jobs["changes"])["Detect site changes"].With["filters"]), &filters); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(workflow.On["push"].Paths, func(pattern string) bool {
		return siteWorkflowMatchesPattern("web/src/App.tsx", pattern)
	}) {
		t.Fatal("site push trigger must select genuine dashboard source changes")
	}
	if slices.ContainsFunc(filters["site"], func(pattern string) bool {
		return siteWorkflowMatchesPattern("web/src/App.tsx", pattern)
	}) {
		t.Fatal("PR site filter must remain narrow and exclude unrelated dashboard source")
	}
	testSiteFilterCases(t, workflow, filters)
}

func siteWorkflowMatchesPattern(path, pattern string) bool {
	return path == pattern || (strings.HasSuffix(pattern, "/**") &&
		strings.HasPrefix(path, strings.TrimSuffix(pattern, "**")))
}

func testSiteFilterCases(t *testing.T, workflow siteWorkflow, filters map[string][]string) {
	t.Helper()
	for _, tc := range []struct {
		path           string
		site, examples bool
	}{
		{"site/src/pages/index.astro", true, true},
		{"site/src/content/docs/overview.mdx", true, true},
		{"docs/GUIDE.md", true, true},
		{"internal/models/outcome.go", true, true},
		{"cmd/waza/cmd_serve.go", true, true},
		{"internal/embedded/assets/runner", true, true},
		{"internal/execution/copilot.go", false, true},
		{"examples/interop/tasks/example.yaml", false, true},
		{"web/src/App.tsx", false, true},
		{"web/e2e/release-media.spec.ts", true, true},
		{"web/e2e/release-media-near-miss.spec.ts", false, true},
		{"CHANGELOG.md", true, false},
		{"extension.yaml", true, false},
		{"extension.yaml.backup", false, false},
		{".github/workflows/pages.yml", true, false},
		{"AGENTS.md", false, false},
		{".docs/README.md", false, false},
		{".docs/build_deck.py", false, false},
		{"site-near-miss/file", false, false},
	} {
		for _, event := range []string{"pull_request", "push"} {
			for _, kind := range []string{"site", "examples"} {
				testSiteFilterCase(t, workflow, filters, tc.path, tc.site, tc.examples, event, kind)
			}
		}
	}
}

func testSiteFilterCase(
	t *testing.T,
	workflow siteWorkflow,
	filters map[string][]string,
	path string,
	site, examples bool,
	event, kind string,
) {
	t.Helper()
	selected := slices.ContainsFunc(filters[kind], func(pattern string) bool {
		return siteWorkflowMatchesPattern(path, pattern)
	})
	expected := site
	if kind == "examples" {
		expected = examples
	}
	if selected != expected {
		t.Fatalf("%s filter for %q: selected=%t, want=%t", kind, path, selected, expected)
	}
	expression := releaseSteps(workflow.Jobs["build"])["Build site"].If
	if kind == "examples" {
		expression = workflow.Jobs["examples"].If
	}
	expression = strings.ReplaceAll(expression, "needs.changes.outputs."+kind, `"$SELECTED"`)
	expression = strings.ReplaceAll(expression, "github.event_name", `"$EVENT"`)
	cmd := exec.CommandContext(t.Context(), "bash", "-c", "[[ "+expression+" ]]")
	cmd.Env = append(os.Environ(), fmt.Sprintf("SELECTED=%t", selected), "EVENT="+event)
	if err := cmd.Run(); (err == nil) != (expected || event == "push") {
		t.Fatalf("%s %s path=%q: selection error=%v", event, kind, path, err)
	}
}
