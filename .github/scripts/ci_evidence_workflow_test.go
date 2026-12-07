package scripts

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func checkColdInput(declaration yaml.Node) error {
	var input struct {
		Inputs map[string]struct {
			Description string
			Type        string
			Default     yaml.Node
			Required    yaml.Node
		}
	}
	if err := declaration.Decode(&input); err != nil {
		return err
	}
	cold, exists := input.Inputs["cold_observation"]
	// Completeness callers may also pass their plan; it does not affect cold state.
	delete(input.Inputs, "pr_completeness_plan")
	delete(input.Inputs, "pr_completeness")
	if declaration.Kind != yaml.MappingNode || len(declaration.Content) != 2 ||
		!exists || len(input.Inputs) != 1 || cold.Description == "" || cold.Type != "boolean" ||
		cold.Default.Tag != "!!bool" || cold.Default.Value != "false" ||
		cold.Required.Tag != "!!bool" || cold.Required.Value != "false" {
		return fmt.Errorf("cold observation must be an optional typed boolean with explicit default false")
	}
	return nil
}

func checkColdWorkflow(source []byte, file string) error {
	var workflow struct {
		On   map[string]yaml.Node `yaml:"on"`
		Env  map[string]string
		Jobs map[string]releaseJob
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	events, jobID, requested := []string{"workflow_dispatch"}, "build-and-test",
		"${{ github.event_name == 'workflow_dispatch' && inputs.cold_observation }}"
	cache, nodeCache, prepareIf, scope := "${{ env.CI_EVIDENCE_COLD_REQUESTED != 'true' }}",
		"${{ env.CI_EVIDENCE_COLD_REQUESTED != 'true' && 'npm' || '' }}",
		"env.CI_EVIDENCE_COLD_REQUESTED == 'true'", "go-npm web"
	switch file {
	case "go-native-shards.yml":
		events, jobID, requested = []string{"workflow_call"}, "native", "${{ inputs.cold_observation }}"
		cache, nodeCache, prepareIf, scope = "${{ !inputs.cold_observation }}", "", "inputs.cold_observation", "go"
	case "web-ci.yml":
		events, jobID, requested = []string{"workflow_dispatch", "workflow_call"}, "build", "${{ inputs.cold_observation == true }}"
		prepareIf += " && (steps.filter.outputs.web == 'true' || github.event_name != 'pull_request' || inputs.pr_completeness_plan != '')"
	case "go-ci.yml":
		if workflow.Jobs["native-test-shards"].With["cold_observation"] != requested ||
			workflow.Jobs["build-and-test-windows"].Env["CI_EVIDENCE_COLD_REQUESTED"] != "" {
			return fmt.Errorf("cold mode must propagate to native Linux only, without changing Windows")
		}
	default:
		return fmt.Errorf("unsupported cold workflow")
	}
	for _, event := range events {
		if err := checkColdInput(workflow.On[event]); err != nil {
			return err
		}
	}
	job := workflow.Jobs[jobID]
	if file == "go-native-shards.yml" {
		steps := releaseSteps(job)
		fixture := steps["Test shard discovery and failure handling"]
		execute := steps["Execute exhaustive native test shard"]
		_, executeOverride := execute.Env["CI_EVIDENCE_COLD_REQUESTED"]
		if fixture.Run != "bash .github/scripts/go_test_shard_test.sh" ||
			fixture.If != "" || fixture.ContinueOnError || len(fixture.Env) != 1 ||
			fixture.Env["CI_EVIDENCE_COLD_REQUESTED"] != "false" ||
			executeOverride {
			return fmt.Errorf("only the synthetic shard fixture may disable inherited cold observation")
		}
	}
	if workflow.Env["CI_EVIDENCE_COLD_REQUESTED"] != "" ||
		job.Env["CI_EVIDENCE_COLD_REQUESTED"] != requested ||
		job.Env["CI_EVIDENCE_COLD_SETUP_CACHE_DISABLED"] != requested {
		return fmt.Errorf("cold state must be explicitly requested in its owning Linux job")
	}
	prepare, goSetup, nodeSetup := -1, -1, -1
	for i, step := range job.Steps {
		if strings.HasPrefix(step.Uses, "actions/cache") {
			return fmt.Errorf("cold workflow cannot restore or save ambient dependency caches")
		}
		if strings.HasPrefix(step.Uses, "actions/setup-go@") {
			goSetup = i
			if step.With["cache"] != cache {
				return fmt.Errorf("Go cache restore/save must be disabled only for explicit opt-in")
			}
		}
		if strings.HasPrefix(step.Uses, "actions/setup-node@") {
			nodeSetup = i
			if step.With["cache"] != nodeCache || step.With["package-manager-cache"] != cache {
				return fmt.Errorf("Node explicit and automatic caching must both be disabled only for opt-in")
			}
		}
		if step.Name == "Observe initially empty isolated stores" {
			_, prepareOverride := step.Env["CI_EVIDENCE_COLD_REQUESTED"]
			if prepare >= 0 || step.Run != "node .github/scripts/ci-evidence-cache.cjs prepare "+scope ||
				step.If != prepareIf || step.ContinueOnError ||
				prepareOverride {
				return fmt.Errorf("cold preparation must run once with the actual applicable stores and fail explicitly")
			}
			prepare = i
		}
	}
	if goSetup < 0 || nodeSetup < 0 || prepare <= goSetup || prepare <= nodeSetup {
		return fmt.Errorf("both toolchains must be ready before observing isolated stores")
	}
	for _, step := range job.Steps[:prepare] {
		// Completeness receipt bookkeeping runs only for PR completeness callers, never cold dispatches.
		if step.Run != "" && !map[string]bool{"inputs.pr_completeness_plan != ''": true,
			"github.event_name == 'pull_request'": true, "inputs.pr_completeness": true}[step.If] {
			return fmt.Errorf("initial empty observation must precede dependencies, offline guard, discovery and tests")
		}
	}
	return nil
}

func TestCIEvidenceColdWorkflowContracts(t *testing.T) {
	for _, file := range []string{"go-ci.yml", "go-native-shards.yml", "web-ci.yml"} {
		t.Run(file, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join("..", "workflows", file))
			if err != nil {
				t.Fatal(err)
			}
			if err := checkColdWorkflow(source, file); err != nil {
				t.Fatal(err)
			}
			cache := "${{ env.CI_EVIDENCE_COLD_REQUESTED != 'true' }}"
			if file == "go-native-shards.yml" {
				cache = "${{ !inputs.cold_observation }}"
			}
			for _, mutation := range [][2]string{
				{"default: false", "default: true"},
				{"type: boolean", "type: string"},
				{"package-manager-cache: " + cache, "package-manager-cache: true"},
				{"          cache: " + cache, "          cache: true"},
				{"node .github/scripts/ci-evidence-cache.cjs prepare", "echo cache-disabled"},
				{"      - name: Observe initially empty isolated stores\n", "      - name: Warm before observation\n        run: go mod download\n      - name: Observe initially empty isolated stores\n"},
				{"      - name: Observe initially empty isolated stores\n", "      - name: Observe initially empty isolated stores\n        continue-on-error: true\n"},
				{"      - name: Observe initially empty isolated stores\n", "      - name: Observe initially empty isolated stores\n        env:\n          CI_EVIDENCE_COLD_REQUESTED: ''\n"},
				{"      - name: Observe initially empty isolated stores\n", "      - name: Observe initially empty isolated stores\n        env:\n          CI_EVIDENCE_COLD_REQUESTED: null\n"},
			} {
				changed := strings.Replace(string(source), mutation[0], mutation[1], 1)
				if changed == string(source) || checkColdWorkflow([]byte(changed), file) == nil {
					t.Fatalf("unsafe cold workflow mutation admitted: %s", mutation[0])
				}
			}
			if file != "go-native-shards.yml" {
				changed := strings.Replace(string(source),
					"${{ env.CI_EVIDENCE_COLD_REQUESTED != 'true' && 'npm' || '' }}",
					"${{ inputs.cold_observation && '' || 'npm' }}", 1)
				if changed == string(source) || checkColdWorkflow([]byte(changed), file) == nil {
					t.Fatal("falsy cold-cache fallback admitted")
				}
			} else {
				for _, mutation := range [][2]string{
					{"        env:\n          CI_EVIDENCE_COLD_REQUESTED: 'false'\n", ""},
					{"          CI_EVIDENCE_COLD_REQUESTED: 'false'", "          CI_EVIDENCE_COLD_REQUESTED: 'true'"},
					{"          SHARD: ${{ matrix.shard }}", "          CI_EVIDENCE_COLD_REQUESTED: 'false'\n          SHARD: ${{ matrix.shard }}"},
					{"          SHARD: ${{ matrix.shard }}", "          CI_EVIDENCE_COLD_REQUESTED: ''\n          SHARD: ${{ matrix.shard }}"},
					{"          SHARD: ${{ matrix.shard }}", "          CI_EVIDENCE_COLD_REQUESTED: null\n          SHARD: ${{ matrix.shard }}"},
				} {
					changed := strings.Replace(string(source), mutation[0], mutation[1], 1)
					if changed == string(source) || checkColdWorkflow([]byte(changed), file) == nil {
						t.Fatalf("cold fixture isolation mutation admitted: %s", mutation[0])
					}
				}
			}
		})
	}
}

func TestCIEvidenceLintVisibilityContract(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	const command = "go test -count=1 -v ./.github/scripts ./.github/scripts/publish-runner-reference-guard ./.github/scripts/verify-runner-reference-guard ./.github/scripts/release-assets-helper ./.github/scripts/complexity"
	check := func(source []byte) error {
		var workflow releaseWorkflow
		if err := yaml.Unmarshal(source, &workflow); err != nil {
			return err
		}
		job := workflow.Jobs["lint"]
		if job.Name != goRequiredName("Lint", "'Lint'") || job.If != goValidationIf {
			return fmt.Errorf("existing lint job must run for every validation event")
		}
		selected := 0
		for _, step := range job.Steps {
			if step.Name != "Test Go workflow trigger selection" {
				continue
			}
			selected++
			if step.Run != command || step.If != "" || step.ContinueOnError || step.Uses != "" {
				return fmt.Errorf("lint must execute the same complete uncached package selection once with visible test output")
			}
		}
		if selected != 1 {
			return fmt.Errorf("lint must retain exactly one selected production contract step")
		}
		return nil
	}
	if err := check(source); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range [][2]string{
		{command, strings.Replace(command, " -v", "", 1)},
		{command, strings.Replace(command, " -v", " -v -run TestOnly", 1)},
		{command, strings.Replace(command, " -v", " -v -list .", 1)},
		{command, strings.Replace(command, " -count=1", "", 1)},
		{command, "go test -count=1 -v ./.github/scripts"},
		{command, strings.TrimSuffix(command, " ./.github/scripts/complexity")},
		{"      - name: Test Go workflow trigger selection\n", "      - name: Test Go workflow trigger selection\n        if: false\n"},
		{"      - name: Test Go workflow trigger selection\n", "      - name: Test Go workflow trigger selection\n        continue-on-error: true\n"},
		{"'Lint' }}\n    if: " + goValidationIf + "\n", "'Lint' }}\n    if: false\n"},
		{"      - name: Test Go workflow trigger selection\n", "      # " + command + "\n      - name: Unselected contract decoy\n"},
		{"      - name: Test Go workflow trigger selection\n", "      - name: Test Go workflow trigger selection\n        run: " + command + "\n      - name: Test Go workflow trigger selection\n"},
	} {
		changed := strings.Replace(string(source), mutation[0], mutation[1], 1)
		if changed == string(source) || check([]byte(changed)) == nil {
			t.Fatalf("lint visibility mutation admitted: %s", mutation[1])
		}
	}
}

func TestCIEvidenceColdNativeFixtureCaller(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-native-shards.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	step := releaseSteps(workflow.Jobs["native"])["Test shard discovery and failure handling"]
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, isolated := range []bool{false, true} {
		cmd := exec.CommandContext(t.Context(), "bash", "-c", step.Run)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CI_EVIDENCE_COLD_REQUESTED=true", "CI_EVIDENCE_COLD_SETUP_CACHE_DISABLED=true")
		if isolated {
			for name, value := range step.Env {
				cmd.Env = append(cmd.Env, name+"="+value)
			}
		}
		output, err := cmd.CombinedOutput()
		if !isolated {
			if err == nil {
				t.Fatal("unisolated synthetic fixture unexpectedly admitted cold observation")
			}
			continue
		}
		if err != nil {
			t.Fatalf("isolated production fixture caller: %v\n%s", err, output)
		}
		if !strings.Contains(string(output), "Native shard discovery, selection, failure propagation, and required artifact verification: PASS") {
			t.Fatalf("fixture caller did not reach its exhaustive assertions:\n%s", output)
		}
	}
}

func checkNativeEvidence(source, script []byte) error {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	job := workflow.Jobs["native"]
	steps := releaseSteps(job)
	if job.TimeoutMinutes != 40 || workflow.Permissions["contents"] != "read" {
		return fmt.Errorf("native evidence must preserve deadline and permissions")
	}
	setup := steps["Setup Node for sanitized evidence"]
	execute := steps["Execute exhaustive native test shard"]
	upload := steps["Retain sanitized native execution evidence"]
	coverage := steps["Retain coverage and test-selection evidence"]
	if setup.With["node-version"] != "22" || setup.If != "" ||
		execute.ID != "native_tests" || execute.If != "" || execute.ContinueOnError ||
		execute.Env["GO_CACHE_HIT"] != "${{ steps.go.outputs.cache-hit }}" ||
		!strings.Contains(execute.Run, `bash .github/scripts/go_test_shard.sh "$SHARD" "coverage-native-$SHARD.txt"`) ||
		!strings.Contains(execute.Run, `"$COPILOT_CLI_PATH.invoked"`) {
		return fmt.Errorf("native execution, runtime guard and observed cache must remain")
	}
	if upload.If != "always() && steps.native_tests.outcome != 'skipped' && steps.native_tests.outcome != ''" ||
		!strings.HasPrefix(upload.Uses, "actions/upload-artifact@") ||
		upload.With["name"] != "ci-evidence-go-native-${{ github.run_id }}-${{ github.run_attempt }}-${{ matrix.shard }}" ||
		upload.With["path"] != "coverage-native-${{ matrix.shard }}.txt.evidence.json" ||
		upload.With["retention-days"] != "14" {
		return fmt.Errorf("sanitized artifacts must retain failure/attempt/shard identity and bounded retention")
	}
	if coverage.With["path"] != "coverage-native-${{ matrix.shard }}.txt\ncoverage-native-${{ matrix.shard }}.txt.all\ncoverage-native-${{ matrix.shard }}.txt.selected\n" {
		return fmt.Errorf("coverage must retain exact coverage/discovery/selection without duplicating sanitized artifacts")
	}
	for _, required := range []string{
		`node "$scripts/ci-evidence.cjs" init-go "$profile.evidence.json"`,
		`go test -race -covermode=atomic -list . "$package"`,
		`go test -count=1 -json -v=test2json -race -timeout=30m -coverprofile="$profile" -covermode=atomic`,
		`-run "^($pattern)$" "$package" |`,
		`CI_EVIDENCE_INVENTORY_SCOPE=names node "$scripts/ci-evidence.cjs" go`,
		`"$profile.evidence.json" "$profile.all" "$profile.selected"`,
	} {
		if !strings.Contains(string(script), required) {
			return fmt.Errorf("native capture missing %s", required)
		}
	}
	if strings.Count(string(script), "go test ") != 2 {
		return fmt.Errorf("native must have one discovery and one execution, not duplicate suites")
	}
	return nil
}

func checkBrowserEvidence(source []byte) error {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	job := workflow.Jobs["build"]
	steps := releaseSteps(job)
	condition := "steps.filter.outputs.web == 'true' || github.event_name != 'pull_request' || inputs.pr_completeness_plan != ''"
	if workflow.Permissions["contents"] != "read" || workflow.Permissions["pull-requests"] != "read" || len(workflow.Permissions) != 2 || job.TimeoutMinutes != 15 {
		return fmt.Errorf("browser capture must not change permissions or deadline")
	}
	if err := checkBrowserDiscoveryExecution(steps, condition); err != nil {
		return err
	}
	if err := checkBrowserGuardedMediaEvidence(job, steps, condition, source); err != nil {
		return err
	}
	if err := checkBrowserSanitizedArtifacts(steps); err != nil {
		return err
	}
	if err := checkBrowserOutputContracts(steps, condition); err != nil {
		return err
	}
	if err := checkBrowserExecutionCount(job); err != nil {
		return err
	}
	return checkBrowserSourceSelection(source)
}

func checkBrowserDiscoveryExecution(steps map[string]releaseStep, condition string) error {
	discover, execute := steps["Discover dashboard tests without execution"], steps["Test dashboard"]
	if discover.If != condition || discover.ID != "discovery" || discover.Run != "npx --no-install playwright test --project=chromium --retries=0 --list --reporter=json" ||
		discover.Env["PLAYWRIGHT_JSON_OUTPUT_NAME"] != ".ci-evidence-discovery.json" ||
		execute.If != condition || execute.ID != "tests" ||
		execute.Env["PLAYWRIGHT_JSON_OUTPUT_NAME"] != ".ci-evidence-report.json" ||
		execute.Run != "npx --no-install playwright test --project=chromium --retries=0 --reporter=github,line,json" {
		return fmt.Errorf("browser requires nonexecuting discovery and one unchanged retry-disabled execution")
	}
	return nil
}

func checkBrowserSanitizedArtifacts(steps map[string]releaseStep) error {
	sanitize, upload := steps["Sanitize dashboard execution evidence"], steps["Retain sanitized dashboard execution evidence"]
	always := "always() && steps.discovery.outcome != 'skipped' && steps.discovery.outcome != ''"
	if sanitize.If != always || sanitize.Run != "node .github/scripts/ci-evidence.cjs browser web/.ci-evidence-report.json ci-evidence-browser.json web/.ci-evidence-discovery.json" ||
		sanitize.Env["BROWSER_DISCOVERY_OUTCOME"] != "${{ steps.discovery.outcome }}" ||
		sanitize.Env["BROWSER_EXECUTION_OUTCOME"] != "${{ steps.tests.outcome }}" ||
		upload.If != always || !strings.HasPrefix(upload.Uses, "actions/upload-artifact@") ||
		upload.With["name"] != "ci-evidence-browser-${{ github.run_id }}-${{ github.run_attempt }}" ||
		upload.With["path"] != "ci-evidence-browser.json" || upload.With["retention-days"] != "14" {
		return fmt.Errorf("browser evidence must sanitize actual report, retain failure identity and bounded storage")
	}
	return nil
}

func checkBrowserOutputContracts(steps map[string]releaseStep, condition string) error {
	ordinaryUpload := steps["Upload dashboard test evidence"]
	if ordinaryUpload.If != "always() && steps.tests.outcome != 'skipped' && steps.tests.outcome != ''" ||
		ordinaryUpload.With["path"] != "web/test-results/\n" ||
		ordinaryUpload.With["include-hidden-files"] != "true" || ordinaryUpload.With["if-no-files-found"] != "error" {
		return fmt.Errorf("ordinary browser artifacts must retain only current-run Playwright outputs, fail closed, and exclude raw reporter inputs")
	}
	producerTest := steps["Test current browser reporter evidence contract"]
	if producerTest.If != condition || producerTest.Run != "node --test .github/scripts/ci-evidence-playwright.test.cjs" {
		return fmt.Errorf("current Playwright producer contract must execute after install")
	}
	budget := steps["Check dashboard wall-time budget"]
	if budget.If != "steps.tests.outcome == 'success'" || budget.Run != "node .github/scripts/ci-evidence-dashboard-budget.cjs web/.ci-evidence-report.json" {
		return fmt.Errorf("successful dashboard runs must enforce the wall-time budget from the actual report")
	}
	return nil
}

func checkBrowserExecutionCount(job releaseJob) error {
	var commands string
	for _, step := range job.Steps {
		if step.ContinueOnError {
			return fmt.Errorf("browser evidence must not tolerate failing validation")
		}
		commands += step.Run + "\n"
	}
	if strings.Count(commands, "playwright test ") != 3 {
		return fmt.Errorf("browser must have one discovery, one ordinary suite execution, and one targeted smoke execution")
	}
	return nil
}

func checkBrowserGuardedMediaEvidence(job releaseJob, steps map[string]releaseStep, condition string, source []byte) error {
	guard := steps["Install and prove rejecting runtime guard"]
	if err := checkBrowserGuardSetup(guard, condition); err != nil {
		return err
	}
	noLaunch := steps["Reject dashboard Copilot runtime launches"]
	if err := checkBrowserNoLaunch(noLaunch); err != nil {
		return err
	}
	smoke := steps["Smoke release-media screenshot journey"]
	if err := checkBrowserReleaseMedia(smoke, condition); err != nil {
		return err
	}
	if err := checkBrowserRuntimeStepOrder(job, guard, steps["Test dashboard"], smoke, noLaunch); err != nil {
		return err
	}
	if err := checkBrowserReceipt(steps["Capture PR completeness receipt"]); err != nil {
		return err
	}
	return checkBrowserSourceSelectionPaths(source)
}

func checkBrowserGuardSetup(guard releaseStep, condition string) error {
	const command = `offline_env="$(bash .github/scripts/go_offline_env.sh)"
printf '%s\n' "$offline_env" >> "$GITHUB_ENV"
copilot_cli_path="$(printf '%s\n' "$offline_env" | sed -n 's/^COPILOT_CLI_PATH=//p')"
if [ -z "$copilot_cli_path" ]; then
  echo "Rejecting Copilot runtime guard path was unavailable." >&2
  exit 1
fi
printf 'WAZA_E2E_REJECTING_COPILOT_CLI_PATH=%s\n' "$copilot_cli_path" >> "$GITHUB_ENV"`
	if guard.ID != "guard" || guard.If != condition || guard.ContinueOnError ||
		strings.TrimSpace(guard.Run) != command {
		return fmt.Errorf("dashboard fixture Go work must install and propagate the rejecting runtime guard")
	}
	return nil
}

func checkBrowserNoLaunch(noLaunch releaseStep) error {
	const noLaunchCondition = "always() && steps.guard.outcome != 'skipped' && steps.guard.outcome != ''"
	const noLaunchCommand = `if [ "$RUNTIME_GUARD_OUTCOME" != success ]; then
  echo "Dashboard rejecting runtime guard did not complete successfully: $RUNTIME_GUARD_OUTCOME." >&2
  exit 1
fi
if [ -z "${COPILOT_CLI_PATH:-}" ]; then
  echo "Dashboard rejecting runtime guard was unavailable." >&2
  exit 1
fi
if [ ! -f "$COPILOT_CLI_PATH" ]; then
  echo "Dashboard rejecting runtime guard path is missing: $COPILOT_CLI_PATH." >&2
  exit 1
fi
if [ ! -x "$COPILOT_CLI_PATH" ]; then
  echo "Dashboard rejecting runtime guard path is not executable: $COPILOT_CLI_PATH." >&2
  exit 1
fi
if [ -e "${COPILOT_CLI_PATH}.invoked" ]; then
  echo "Dashboard Playwright fixtures attempted to launch the Copilot runtime." >&2
  exit 1
fi`
	if noLaunch.ID != "no_launch" || noLaunch.If != noLaunchCondition || noLaunch.ContinueOnError ||
		noLaunch.Env["RUNTIME_GUARD_OUTCOME"] != "${{ steps.guard.outcome }}" ||
		strings.TrimSpace(noLaunch.Run) != noLaunchCommand {
		return fmt.Errorf("dashboard Playwright must reject unexpected runtime launches even after failure")
	}
	return nil
}

func checkBrowserReleaseMedia(smoke releaseStep, condition string) error {
	if smoke.ID != "release-media" || smoke.If != condition || smoke.ContinueOnError || smoke.WorkingDirectory != "web" ||
		smoke.Env["WAZA_RELEASE_MEDIA_DIR"] != "${{ runner.temp }}/dashboard-release-media" ||
		smoke.Env["PLAYWRIGHT_JSON_OUTPUT_NAME"] != "${{ runner.temp }}/dashboard-release-media-report.json" ||
		!strings.Contains(smoke.Run, "playwright test e2e/release-media.spec.ts --project=chromium --retries=0 --workers=1") ||
		!strings.Contains(smoke.Run, `--output="${{ runner.temp }}/dashboard-release-media-test-results"`) ||
		!strings.Contains(smoke.Run, `node ../.github/scripts/pr-completeness.cjs verify-browser dashboard release_media "$RUNNER_TEMP/dashboard-release-media-report.json"`) {
		return fmt.Errorf("release-media smoke must uniquely select the screenshot journey and verify execution in runner temp")
	}
	return checkReleaseMediaGrep(smoke.Run)
}

func checkReleaseMediaGrep(command string) error {
	grep := regexp.MustCompile(`--grep '([^']+)'`).FindStringSubmatch(command)
	if len(grep) != 2 {
		return fmt.Errorf("release-media smoke must declare one production grep selector")
	}
	selector, err := regexp.Compile(grep[1])
	if err != nil {
		return fmt.Errorf("compile release-media production grep selector: %w", err)
	}
	combined := func(title string) string {
		return strings.Join([]string{"", "chromium", "release-media.spec.ts", title}, " ")
	}
	screenshot := "screenshots: Lab opt-in boundaries, lineage, lifecycle, checkpoint resume and evidence"
	if !selector.MatchString(combined(screenshot)) {
		return fmt.Errorf("release-media production grep excludes the combined screenshot title")
	}
	for _, title := range []string{
		"video: retries, lineage and lifecycle",
		"video: checkpoint resume",
		"video: evidence states in aggregates",
		screenshot + " extra",
		"near-miss " + screenshot,
		"prefix " + screenshot,
	} {
		if selector.MatchString(combined(title)) {
			return fmt.Errorf("release-media production grep includes non-screenshot title %q", title)
		}
	}
	return nil
}

func checkBrowserRuntimeStepOrder(job releaseJob, guard, execute, smoke, noLaunch releaseStep) error {
	guardAt, executeAt, smokeAt, noLaunchAt := -1, -1, -1, -1
	for index, step := range job.Steps {
		switch step.Name {
		case guard.Name:
			guardAt = index
		case execute.Name:
			executeAt = index
		case smoke.Name:
			smokeAt = index
		case noLaunch.Name:
			noLaunchAt = index
		}
	}
	if guardAt < 0 || guardAt >= executeAt || guardAt >= smokeAt || noLaunchAt <= executeAt || noLaunchAt <= smokeAt {
		return fmt.Errorf("dashboard guard initialization and no-launch assertion must surround all Playwright execution")
	}
	return nil
}

func checkBrowserReceipt(receipt releaseStep) error {
	const checkSteps = `node .github/scripts/pr-completeness.cjs check-steps \
  "$RUNNER_TEMP/pr-completeness-plan/plan.json" dashboard dashboard \
  "$receipt_dir/steps.json"`
	checkStepsAt := strings.Index(receipt.Run, checkSteps)
	reportAt := strings.Index(receipt.Run, `node - "$receipt_dir/browser.json"`)
	receiptAt := strings.Index(receipt.Run, `node .github/scripts/pr-completeness.cjs receipt`)
	if checkStepsAt < 0 || reportAt <= checkStepsAt || receiptAt <= reportAt ||
		!strings.Contains(receipt.Run, "release_media = JSON.parse") ||
		!strings.Contains(receipt.Run, `JSON.stringify({ browser, release_media })`) {
		return fmt.Errorf("dashboard receipt must check required outcomes before reports and retain release-media evidence")
	}
	return nil
}

func checkBrowserSourceSelection(source []byte) error {
	if strings.Count(string(source), "'"+".github/scripts/ci-evidence*"+"'") != 2 {
		return fmt.Errorf("collector changes must select push and PR browser coverage")
	}
	return checkBrowserSourceSelectionPaths(source)
}

func checkBrowserSourceSelectionPaths(source []byte) error {
	if strings.Count(string(source), "'internal/manifestaggregate/**'") != 2 {
		return fmt.Errorf("aggregate fixture producer changes must select push and PR dashboard coverage")
	}
	return nil
}

func checkOrdinaryEvidence(source []byte, name string) error {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	isRelease := name == "release-validation.yml"
	if len(workflow.Permissions) != 1 || workflow.Permissions["contents"] != "read" {
		return fmt.Errorf("%s: evidence must preserve existing read contents permissions", name)
	}
	jobs := []string{"validate"}
	if name == "go-ci.yml" {
		jobs = []string{"build-and-test-windows"}
		linuxSteps := releaseSteps(workflow.Jobs["build-and-test"])
		linuxExecute := linuxSteps["Execute Tests"]
		linuxUpload := linuxSteps["Retain sanitized Go execution evidence"]
		if linuxExecute.If != "matrix.os == 'windows-latest'" ||
			linuxUpload.If != "matrix.os == 'windows-latest' && always() && steps.ci_tests.outcome != 'skipped' && steps.ci_tests.outcome != ''" {
			return fmt.Errorf("Linux build job must leave test execution and its evidence to the dedicated Linux shards")
		}
	} else if isRelease {
		jobs = []string{"build-test", "windows-test"}
	}
	for _, id := range jobs {
		job := workflow.Jobs[id]
		steps := releaseSteps(job)
		execute, upload := steps["Execute Tests"], steps["Retain sanitized Go execution evidence"]
		if isRelease && id == "windows-test" {
			execute = steps["Execute complete Windows tests"]
		}
		executeIf := ""
		uploadIf := "always() && steps.ci_tests.outcome != 'skipped' && steps.ci_tests.outcome != ''"
		if name == "go-ci.yml" {
			executeIf = "matrix.os == 'windows-latest'"
			uploadIf = "matrix.os == 'windows-latest' && " + uploadIf
		}
		if job.TimeoutMinutes != 60 || execute.ID != "ci_tests" ||
			execute.If != executeIf ||
			execute.Env["GO_CACHE_HIT"] != "${{ steps.go.outputs.cache-hit }}" ||
			execute.Env["NODE_CACHE_HIT"] != "${{ steps.node.outputs.cache-hit }}" {
			return fmt.Errorf("%s: capture must bind actual execution and observed caches", id)
		}
		goSetup, nodeSetup := false, false
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, "actions/setup-go@") && step.ID == "go" {
				goSetup = true
			}
			if strings.HasPrefix(step.Uses, "actions/setup-node@") && step.ID == "node" {
				nodeSetup = true
			}
		}
		if !goSetup || !nodeSetup {
			return fmt.Errorf("%s: observed cache outputs must refer to setup steps", id)
		}
		if upload.If != uploadIf ||
			!strings.HasPrefix(upload.Uses, "actions/upload-artifact@") ||
			upload.With["name"] != "ci-evidence-go-run-${{ github.run_id }}-${{ github.run_attempt }}-${{ github.job }}" ||
			upload.With["path"] != "coverage.txt.evidence.json" || upload.With["retention-days"] != "14" ||
			upload.ContinueOnError {
			return fmt.Errorf("%s: retain sanitized attempt/job evidence after failures", id)
		}
	}
	return nil
}

func checkRemainingShardEvidence(source []byte) error {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	steps := releaseSteps(workflow.Jobs["remaining"])
	execute := steps["Execute exhaustive remaining-package test shard"]
	upload := steps["Retain remaining-shard coverage and selection evidence"]
	sources := steps["Retain Go coverage sources for merger"]
	observation := steps["Retain sanitized remaining-shard timing observation"]
	requiredPaths := []string{
		"coverage-remaining-${{ matrix.shard }}.txt",
		"coverage-remaining-${{ matrix.shard }}.txt.all",
		"coverage-remaining-${{ matrix.shard }}.txt.selected",
		"coverage-remaining-${{ matrix.shard }}.txt.packages.all",
		"coverage-remaining-${{ matrix.shard }}.txt.packages.selected",
		"coverage-remaining-${{ matrix.shard }}.txt.evidence.json",
	}
	if execute.ID != "remaining_tests" || !strings.Contains(execute.Run, "go_remaining_test_shard.sh") ||
		upload.If != "always() && steps.remaining_tests.outcome != 'skipped' && steps.remaining_tests.outcome != ''" ||
		!strings.HasPrefix(upload.Uses, "actions/upload-artifact@") ||
		upload.With["name"] != "go-remaining-shard-${{ matrix.shard }}-${{ github.run_id }}-${{ github.run_attempt }}" ||
		upload.With["retention-days"] != "14" || upload.With["if-no-files-found"] != "error" {
		return fmt.Errorf("Linux remaining shards must retain complete attempt-scoped test evidence after failures")
	}
	for _, path := range requiredPaths {
		if !strings.Contains(upload.With["path"], path) {
			return fmt.Errorf("Linux remaining-shard artifact is missing %s", path)
		}
	}
	if sources.ID != "coverage_sources" ||
		sources.If != "always() && steps.web_dependencies.outcome == 'success'" ||
		!strings.HasPrefix(sources.Uses, "actions/upload-artifact@") ||
		sources.With["name"] != "go-remaining-coverage-source-${{ github.run_id }}-${{ github.run_attempt }}-${{ matrix.shard }}" ||
		sources.With["path"] != "web/node_modules/flatted/golang/pkg/flatted/**/*.go" ||
		sources.With["retention-days"] != "14" || sources.With["if-no-files-found"] != "error" {
		return fmt.Errorf("every remaining shard must retain its run-bound Go coverage sources")
	}
	if observation.ID != "observation" ||
		observation.If != "always() && steps.remaining_tests.outcome != 'skipped' && steps.remaining_tests.outcome != ''" ||
		!strings.HasPrefix(observation.Uses, "actions/upload-artifact@") ||
		observation.With["name"] != "ci-evidence-go-remaining-${{ github.run_id }}-${{ github.run_attempt }}-${{ matrix.shard }}" ||
		observation.With["path"] != "coverage-remaining-${{ matrix.shard }}.txt.evidence.json" ||
		observation.With["retention-days"] != "14" || observation.With["if-no-files-found"] != "error" {
		return fmt.Errorf("every remaining shard must retain its source-bound timing observation")
	}
	return nil
}

func TestCIEvidenceWorkflowContracts(t *testing.T) {
	native, err := os.ReadFile(filepath.Join("..", "workflows", "go-native-shards.yml"))
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("go_test_shard.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkNativeEvidence(native, script); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go-ci.yml", "squad-preview.yml", "release-validation.yml"} {
		source, err := os.ReadFile(filepath.Join("..", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := checkOrdinaryEvidence(source, name); err != nil {
			t.Fatal(err)
		}
		job := "validate"
		switch name {
		case "go-ci.yml":
			job = "build-and-test"
		case "release-validation.yml":
			job = "build-test"
		}
		for _, variant := range evidenceWorkflowLineEndings(source) {
			for _, mutation := range [][2]string{
				{"        id: ci_tests\n", ""},
				{"        id: node\n", ""},
				{"GO_CACHE_HIT: ${{ steps.go.outputs.cache-hit }}", "GO_CACHE_HIT: false"},
				{"steps.ci_tests.outcome != 'skipped'", "steps.ci_tests.outcome == 'skipped'"},
				{"${{ github.run_attempt }}-${{ github.job }}", "1-${{ github.job }}"},
				{"${{ github.job }}", "fixed-job"},
				{"path: coverage.txt.evidence.json", "path: coverage.txt*"},
				{"retention-days: 14", "retention-days: 90"},
			} {
				changed := replaceEvidenceWorkflowJobText(t, variant.source, job, mutation[0], mutation[1])
				if checkOrdinaryEvidence(changed, name) == nil {
					t.Fatalf("%s %s: ordinary evidence mutation admitted: %s", name, variant.name, mutation[0])
				}
			}
		}
		if name == "release-validation.yml" {
			for _, variant := range evidenceWorkflowLineEndings(source) {
				for _, mutation := range [][2]string{
					{"        id: ci_tests\n", ""},
					{"        id: node\n", ""},
					{"GO_CACHE_HIT: ${{ steps.go.outputs.cache-hit }}", "GO_CACHE_HIT: false"},
					{"if: always() && steps.ci_tests.outcome", "if: success() && steps.ci_tests.outcome"},
					{"path: coverage.txt.evidence.json", "path: coverage.txt*"},
				} {
					changed := replaceEvidenceWorkflowJobText(
						t, variant.source, "windows-test", mutation[0], mutation[1])
					if checkOrdinaryEvidence(changed, name) == nil {
						t.Fatalf("Windows release evidence mutation admitted for %s: %s", variant.name, mutation[0])
					}
				}
			}
		}
	}
	remaining, err := os.ReadFile(filepath.Join("..", "workflows", "go-remaining-shards.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkRemainingShardEvidence(remaining); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range [][2]string{
		{"if: always() && steps.remaining_tests.outcome", "if: success() && steps.remaining_tests.outcome"},
		{"coverage-remaining-${{ matrix.shard }}.txt.evidence.json", "coverage-remaining-${{ matrix.shard }}.txt"},
		{"retention-days: 14", "retention-days: 90"},
		{"if-no-files-found: error", "if-no-files-found: warn"},
		{"go-remaining-coverage-source-${{ github.run_id }}", "go-remaining-coverage-${{ github.run_id }}"},
		{"ci-evidence-go-remaining-${{ github.run_id }}", "ci-evidence-go-shard-${{ github.run_id }}"},
	} {
		changed := replaceEvidenceWorkflowText(t, remaining, mutation[0], mutation[1])
		if checkRemainingShardEvidence(changed) == nil {
			t.Fatalf("remaining-shard evidence mutation admitted: %s", mutation[0])
		}
	}
	for _, mutation := range [][2]string{
		{"if: always() && steps.native_tests.outcome", "if: success() && steps.native_tests.outcome"},
		{"${{ github.run_attempt }}", "1"},
		{"retention-days: 14", "retention-days: 90"},
		{"node-version: '22'", "node-version: '20'"},
		{"contents: read", "contents: write"},
		{"            coverage-native-${{ matrix.shard }}.txt.selected\n", ""},
	} {
		changed := replaceEvidenceWorkflowText(t, native, mutation[0], mutation[1])
		if checkNativeEvidence(changed, script) == nil {
			t.Fatalf("native workflow mutation admitted: %s", mutation[0])
		}
	}
	for _, mutation := range [][2]string{
		{"-v=test2json", "-v"},
		{"-count=1 -json", "-json"},
		{"-count=1 -json", "-count=1"},
		{`-run "^($pattern)$"`, `-run "^TestOnly$"`},
		{`"$profile.evidence.json" "$profile.all" "$profile.selected"`, `"$profile.evidence.json" "$profile.selected" "$profile.selected"`},
	} {
		changed := strings.Replace(string(script), mutation[0], mutation[1], 1)
		if changed == string(script) || checkNativeEvidence(native, []byte(changed)) == nil {
			t.Fatalf("native script mutation admitted: %s", mutation[0])
		}
	}
}

func TestCIBrowserEvidenceWorkflowContract(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "web-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	mutations := [][2]string{
		{"--list --reporter=json", "--reporter=json"},
		{"--retries=0 --reporter=github,line,json", "--retries=1 --reporter=github,line,json"},
		{"if: always() && steps.discovery.outcome", "if: success() && steps.discovery.outcome"},
		{"if: always() && steps.discovery.outcome", "if: always() && steps.tests.outcome"},
		{"BROWSER_DISCOVERY_OUTCOME: ${{ steps.discovery.outcome }}", "BROWSER_DISCOVERY_OUTCOME: success"},
		{"BROWSER_EXECUTION_OUTCOME: ${{ steps.tests.outcome }}", "BROWSER_EXECUTION_OUTCOME: success"},
		{"ci-evidence-browser.json web/.ci-evidence-discovery.json", "ci-evidence-browser.json"},
		{"${{ github.run_attempt }}", "1"},
		{"          path: ci-evidence-browser.json", "          path: web/test-results/report.json"},
		{"PLAYWRIGHT_JSON_OUTPUT_NAME: .ci-evidence-report.json", "PLAYWRIGHT_JSON_OUTPUT_NAME: test-results/report.json"},
		{"            web/test-results/\n", "            web/\n"},
		{"            web/test-results/\n", "            web/test-results/\n            web/.ci-evidence-report.json\n"},
		{"            web/test-results/\n", "            web/test-results/\n            web/dist/\n"},
		{"          include-hidden-files: true\n", ""},
		{"include-hidden-files: true\n          if-no-files-found: error", "include-hidden-files: true\n          if-no-files-found: warn"},
		{"retention-days: 14", "retention-days: 90"},
		{"if: steps.tests.outcome == 'success'", "if: false"},
		{"ci-evidence-dashboard-budget.cjs web/.ci-evidence-report.json", "ci-evidence-dashboard-budget.cjs /dev/null"},
		{"id: release-media", "id: release_media"},
		{"id: guard", "id: runtime_guard"},
		{`      - name: Install and prove rejecting runtime guard
        id: guard
        if: steps.filter.outputs.web == 'true' || github.event_name != 'pull_request' || inputs.pr_completeness_plan != ''
        run: |
          offline_env="$(bash .github/scripts/go_offline_env.sh)"
          printf '%s\n' "$offline_env" >> "$GITHUB_ENV"
          copilot_cli_path="$(printf '%s\n' "$offline_env" | sed -n 's/^COPILOT_CLI_PATH=//p')"
          if [ -z "$copilot_cli_path" ]; then
            echo "Rejecting Copilot runtime guard path was unavailable." >&2
            exit 1
          fi
          printf 'WAZA_E2E_REJECTING_COPILOT_CLI_PATH=%s\n' "$copilot_cli_path" >> "$GITHUB_ENV"

`, ""},
		{`offline_env="$(bash .github/scripts/go_offline_env.sh)"`, `true`},
		{`printf 'WAZA_E2E_REJECTING_COPILOT_CLI_PATH=%s\n' "$copilot_cli_path" >> "$GITHUB_ENV"`, `printf 'COPILOT_CLI_PATH=%s\n' "$copilot_cli_path" >> "$GITHUB_ENV"`},
		{"      - name: Install and prove rejecting runtime guard\n", "      - name: Install and prove rejecting runtime guard\n        continue-on-error: true\n"},
		{"id: no_launch", "id: no_launch_after_smoke"},
		{"      - name: Reject dashboard Copilot runtime launches\n        id: no_launch\n        if: always() && steps.guard.outcome != 'skipped' && steps.guard.outcome != ''\n", ""},
		{"      - name: Reject dashboard Copilot runtime launches\n", "      - name: Reject dashboard Copilot runtime launches\n        continue-on-error: true\n"},
		{"      - name: Smoke release-media screenshot journey\n", "      - name: Smoke release-media screenshot journey\n        continue-on-error: true\n"},
		{"if: always() && steps.guard.outcome != 'skipped' && steps.guard.outcome != ''", "if: steps.release-media.outcome == 'success'"},
		{"if: always() && steps.guard.outcome != 'skipped' && steps.guard.outcome != ''", "if: always() && steps.release-media.outcome != 'skipped' && steps.release-media.outcome != ''"},
		{`"${COPILOT_CLI_PATH}.invoked"`, `"$RUNNER_TEMP/dashboard-no-launch"`},
		{"RUNTIME_GUARD_OUTCOME: ${{ steps.guard.outcome }}", "RUNTIME_GUARD_OUTCOME: success"},
		{`if [ "$RUNTIME_GUARD_OUTCOME" != success ]; then`, `if [ "$RUNTIME_GUARD_OUTCOME" = failure ]; then`},
		{`if [ ! -f "$COPILOT_CLI_PATH" ]; then`, `if [ -f "$COPILOT_CLI_PATH" ]; then`},
		{`if [ ! -x "$COPILOT_CLI_PATH" ]; then`, `if [ -x "$COPILOT_CLI_PATH" ]; then`},
		{"node .github/scripts/pr-completeness.cjs check-steps", "true # check-steps disabled"},
		{"--grep '(^| )release-media\\.spec\\.ts screenshots: Lab opt-in boundaries, lineage, lifecycle, checkpoint resume and evidence$'", "--grep '^screenshots:'"},
		{"--grep '(^| )release-media\\.spec\\.ts screenshots: Lab opt-in boundaries, lineage, lifecycle, checkpoint resume and evidence$'", "--grep 'release-media.* screenshots: Lab opt-in boundaries, lineage, lifecycle, checkpoint resume and evidence$'"},
		{`verify-browser dashboard release_media "$RUNNER_TEMP/dashboard-release-media-report.json"`, `verify-browser dashboard browser "$RUNNER_TEMP/dashboard-release-media-report.json"`},
		{"WAZA_RELEASE_MEDIA_DIR: ${{ runner.temp }}/dashboard-release-media", "WAZA_RELEASE_MEDIA_DIR: web/release-media"},
		{"internal/manifestaggregate/**", "internal/manifestaggregate-near-miss/**"},
	}
	for _, variant := range evidenceWorkflowLineEndings(source) {
		t.Run("line-endings="+variant.name, func(t *testing.T) {
			if err := checkBrowserEvidence(variant.source); err != nil {
				t.Fatal(err)
			}
			for _, mutation := range mutations {
				changed := replaceEvidenceWorkflowText(t, variant.source, mutation[0], mutation[1])
				if checkBrowserEvidence(changed) == nil {
					t.Fatalf("browser workflow mutation admitted: %s", mutation[0])
				}
			}
		})
	}
}

// checkDashboardRuntimeGuardInheritance is a lint-style guard against
// accidental misuse in our own Playwright specs (a child spawned without the
// rejecting runtime, or the startup rejector leaking beyond its dedicated
// server). It is not a TypeScript parser and does not defend against
// deliberately crafted evasions such as quoted accessor overrides separated by
// comments; the hosted no_launch tripwire remains the runtime backstop.
func checkDashboardRuntimeGuardInheritance(source map[string][]byte) error {
	if err := checkRejectingCopilotHelper(source["rejecting-copilot-cli.ts"]); err != nil {
		return err
	}
	execution := regexp.MustCompile(`\b(?:exec|execFile|fork|spawn)(?:Sync)?\s*\(\s*(?:dedicatedPath|rejectingCopilotCLIPath)\b`)
	ambientOverride := regexp.MustCompile(`(?:globalThis\.)?process\.env\.COPILOT_CLI_PATH`)
	if err := checkDashboardProductionGuard(
		"aggregate-production.spec.ts", source["aggregate-production.spec.ts"], "rejectingCopilotCLIPath",
		execution, ambientOverride); err != nil {
		return err
	}
	for _, file := range []string{"runner-negotiation.spec.ts", "release-media.spec.ts"} {
		if err := checkDashboardProductionGuard(
			file, source[file], "tripwireChildEnv", execution, ambientOverride); err != nil {
			return err
		}
	}
	if err := checkAggregateRuntimeGuard(source["aggregate-production.spec.ts"]); err != nil {
		return err
	}
	if err := checkReleaseMediaRuntimeGuard(source["release-media.spec.ts"]); err != nil {
		return err
	}
	return checkRunnerRuntimeGuards(source["runner-negotiation.spec.ts"])
}

func checkRejectingCopilotHelper(helper []byte) error {
	active := typescriptWithoutCommentsAndStrings(helper)
	required := [][]byte{
		[]byte("const dedicatedPath = process.env.WAZA_E2E_REJECTING_COPILOT_CLI_PATH;"),
		[]byte(`export const rejectingCopilotCLIPath = dedicatedPath ?? "/usr/bin/false";`),
		[]byte(`export const startupRejectingCopilotCLIPath = "/usr/bin/false";`),
		[]byte("export async function assertRejectingCopilotCLI(): Promise<void>"),
		[]byte("export async function assertStartupRejectingCopilotCLI(): Promise<void>"),
		[]byte("if (dedicatedPath !== undefined)"),
		[]byte(`const fallback = spawn("/usr/bin/false");`),
		[]byte("const startupRejector = spawn(startupRejectingCopilotCLIPath);"),
	}
	for _, declaration := range required {
		if typescriptActiveTextCount(helper, declaration) != 1 {
			return fmt.Errorf("rejecting Copilot helper must separate the never-run dedicated guard from the proven startup rejector")
		}
	}
	if bytes.Contains(active, []byte("process.env.COPILOT_CLI_PATH")) {
		return fmt.Errorf("rejecting Copilot helper must separate the never-run dedicated guard from the proven startup rejector")
	}
	execution := regexp.MustCompile(`\b(?:exec|execFile|fork|spawn)(?:Sync)?\s*\(\s*(?:dedicatedPath|rejectingCopilotCLIPath)\b`)
	if execution.Match(active) {
		return fmt.Errorf("rejecting Copilot helper must not execute the dedicated runtime guard")
	}
	if err := checkChildEnvHelper(active, "tripwireChildEnv", "rejectingCopilotCLIPath"); err != nil {
		return err
	}
	return checkChildEnvHelper(active, "startupRejectingChildEnv", "startupRejectingCopilotCLIPath")
}

func checkChildEnvHelper(active []byte, name, path string) error {
	marker := regexp.MustCompile(`export\s+function\s+` + regexp.QuoteMeta(name) +
		`\s*\(\s*extra\?\s*:\s*Record\s*<\s*string\s*,\s*string\s*>\s*\)\s*:\s*NodeJS\.ProcessEnv\s*\{`)
	body, err := typescriptCallBody(active, marker)
	if err != nil {
		return fmt.Errorf("%s helper: %w", name, err)
	}
	expected := regexp.MustCompile(`^\s*return\s*\{\s*\.\.\.process\.env\s*,\s*\.\.\.extra\s*,\s*` +
		`COPILOT_CLI_PATH\s*:\s*` + regexp.QuoteMeta(path) + `\s*,?\s*\}\s*;\s*$`)
	if !expected.Match(body) {
		return fmt.Errorf("%s helper must spread process.env and extra before its final COPILOT_CLI_PATH override", name)
	}
	return nil
}

func checkDashboardProductionGuard(file string, production []byte, helper string, execution, ambientOverride *regexp.Regexp) error {
	active := typescriptWithoutCommentsAndStrings(production)
	if ambientOverride.Match(active) {
		return fmt.Errorf("%s must not inherit an ambient COPILOT_CLI_PATH override", file)
	}
	if !bytes.Contains(active, []byte(helper)) ||
		typescriptActiveTextCount(production, []byte(`from "./rejecting-copilot-cli";`)) != 1 {
		return fmt.Errorf("%s must use the shared dedicated rejecting runtime helper", file)
	}
	if execution.Match(active) {
		return fmt.Errorf("%s must not execute the dedicated rejecting runtime guard", file)
	}
	return nil
}

func checkAggregateRuntimeGuard(aggregate []byte) error {
	active := typescriptWithoutCommentsAndStrings(aggregate)
	aggregateEnv := regexp.MustCompile(`(?s)\bconst\s+env\s*=\s*\{[^{}]*\bCOPILOT_CLI_PATH:\s*rejectingCopilotCLIPath\b[^{}]*\}`)
	aggregateServer := regexp.MustCompile(`(?s)\bspawn\([\s\S]*?\{\s*cwd:\s*directory,\s*env(?:,|\s*\})`)
	aggregateBeforeAll, err := typescriptCallBody(aggregate, regexp.MustCompile(`test\.beforeAll\s*\(\s*async\s*\([^)]*\)\s*=>\s*\{`))
	if err != nil {
		return fmt.Errorf("aggregate-production.spec.ts: %w", err)
	}
	aggregateBeforeAll = typescriptWithoutCommentsAndStrings(aggregateBeforeAll)
	if len(aggregateEnv.FindAll(active, -1)) != 1 ||
		!aggregateServer.Match(aggregateBeforeAll) ||
		bytes.Contains(active, []byte("startupRejectingCopilotCLIPath")) {
		return fmt.Errorf("aggregate production server must inherit its dedicated guard from the suite environment")
	}
	return nil
}

func checkReleaseMediaRuntimeGuard(releaseMedia []byte) error {
	active := typescriptWithoutCommentsAndStrings(releaseMedia)
	if err := checkChildLaunchEnvironments("release-media.spec.ts", active, "tripwireChildEnv", false); err != nil {
		return err
	}
	if bytes.Contains(active, []byte("startupRejectingChildEnv")) {
		return fmt.Errorf("release-media production setup must inherit the dedicated guard")
	}
	return nil
}

func checkRunnerRuntimeGuards(runner []byte) error {
	describeMarker := []byte(`test.describe("Runner negotiation through the real Go API"`)
	describeStart := bytes.Index(runner, describeMarker)
	if describeStart < 0 {
		return fmt.Errorf("runner negotiation suite declaration is missing")
	}
	runnerSuite := runner[describeStart:]
	active := typescriptWithoutCommentsAndStrings(runner)
	if err := checkChildLaunchEnvironments("runner-negotiation.spec.ts", active, "tripwireChildEnv", true); err != nil {
		return err
	}
	if err := checkRunnerStartServerPassThrough(runner); err != nil {
		return err
	}
	if err := checkRunnerServerCalls(runner); err != nil {
		return err
	}
	if bytes.Count(typescriptWithoutCommentsAndStrings(runnerSuite), []byte("startupRejectingChildEnv")) != 1 {
		return fmt.Errorf("startup rejector helper must be confined to the dedicated startup test")
	}
	return checkRunnerRuntimeAssertions(active)
}

func checkRunnerStartServerPassThrough(runner []byte) error {
	startServer, err := typescriptCallBody(runner, regexp.MustCompile(
		`async\s+function\s+startServer\s*\(\s*env\s*:\s*NodeJS\.ProcessEnv[^)]*\)\s*\{`,
	))
	if err != nil {
		return fmt.Errorf("runner-negotiation.spec.ts startServer: %w", err)
	}
	active := typescriptWithoutCommentsAndStrings(startServer)
	calls, err := typescriptChildLaunchCalls(active)
	if err != nil {
		return err
	}
	envUses := regexp.MustCompile(`\benv\b`).FindAllIndex(active, -1)
	if len(calls) != 1 || len(envUses) != 1 || !typescriptOptionsEnvPassedThrough(active, calls[0]) {
		return fmt.Errorf("startServer must pass its helper-provided env unchanged to its one child spawn")
	}
	return nil
}

func checkRunnerServerCalls(runner []byte) error {
	active := typescriptWithoutCommentsAndStrings(runner)
	calls, err := typescriptInvocationCalls(active, regexp.MustCompile(`\bstartServer\s*\(`))
	if err != nil || len(calls) != 2 {
		return fmt.Errorf("runner negotiation must retain exactly one shared and one startup server launch")
	}
	beforeAll, err := typescriptCallBody(runner, regexp.MustCompile(
		`test\.beforeAll\s*\(\s*async\s*\([^)]*\)\s*=>\s*\{`,
	))
	if err != nil {
		return err
	}
	startupTitle := "Copilot profile validates offline and reports guarded native startup without inference"
	startup, err := typescriptCallBody(runner, regexp.MustCompile(
		`test\(\s*"`+regexp.QuoteMeta(startupTitle)+`"\s*,\s*async\s*\([^)]*\)\s*=>\s*\{`,
	))
	if err != nil {
		return err
	}
	activeBeforeAll := typescriptWithoutCommentsAndStrings(beforeAll)
	activeStartup := typescriptWithoutCommentsAndStrings(startup)
	if !typescriptBodyFirstCallUsesHelper(
		activeBeforeAll, "startServer", "tripwireChildEnv") ||
		!typescriptBodyFirstCallUsesHelper(
			activeStartup, "startServer", "startupRejectingChildEnv") ||
		!bytes.Contains(activeStartup, []byte("await assertStartupRejectingCopilotCLI();")) ||
		!bytes.Contains(activeBeforeAll, []byte("await assertRejectingCopilotCLI();")) {
		return fmt.Errorf("startup rejector must be confined to the dedicated startup test server setup")
	}
	return nil
}

func checkRunnerRuntimeAssertions(runner []byte) error {
	if !bytes.Contains(runner, []byte("assertRejectingCopilotCLI,")) ||
		!bytes.Contains(runner, []byte("assertStartupRejectingCopilotCLI,")) ||
		!bytes.Contains(runner, []byte("startupRejectingChildEnv,")) ||
		!bytes.Contains(runner, []byte("tripwireChildEnv,")) ||
		bytes.Count(runner, []byte("await assertRejectingCopilotCLI();")) != 1 ||
		bytes.Count(runner, []byte("await assertStartupRejectingCopilotCLI();")) != 1 {
		return fmt.Errorf("runner negotiation rejection proofs must use the shared runtime assertions")
	}
	return nil
}

func typescriptCallBody(source []byte, marker *regexp.Regexp) ([]byte, error) {
	active := typescriptWithoutComments(source)
	matches := marker.FindAllIndex(active, -1)
	if len(matches) != 1 {
		return nil, fmt.Errorf("expected one structural marker; found %d", len(matches))
	}
	open := matches[0][1] - 1
	if open < 0 || active[open] != '{' {
		return nil, fmt.Errorf("structural marker must end with an opening brace")
	}
	close, err := typescriptMatchingBrace(active, open+1)
	if err != nil {
		return nil, err
	}
	return active[open+1 : close], nil
}

type typescriptCall struct {
	start int
	open  int
	close int
}

func checkChildLaunchEnvironments(file string, active []byte, helper string, allowPassedThrough bool) error {
	calls, err := typescriptChildLaunchCalls(active)
	if err != nil {
		return fmt.Errorf("%s: child launch inventory is unavailable: %w", file, err)
	}
	if len(calls) == 0 {
		return fmt.Errorf("%s: child launch inventory is unavailable: no child launches", file)
	}
	passedThrough := 0
	for _, call := range calls {
		if typescriptOptionsEnvUsesDirectHelper(active, call, helper) {
			continue
		}
		if allowPassedThrough && typescriptOptionsEnvPassedThrough(active, call) {
			passedThrough++
			continue
		}
		return fmt.Errorf("%s child launch must bind env directly to %s", file, helper)
	}
	if allowPassedThrough && passedThrough != 1 || !allowPassedThrough && passedThrough != 0 {
		return fmt.Errorf("%s child launch env pass-through inventory is invalid", file)
	}
	return nil
}

func typescriptChildLaunchCalls(source []byte) ([]typescriptCall, error) {
	return typescriptInvocationCalls(source,
		regexp.MustCompile(`\b(?:exec|execFile|fork|spawn)(?:Sync)?\s*\(`))
}

func typescriptInvocationCalls(source []byte, pattern *regexp.Regexp) ([]typescriptCall, error) {
	calls := []typescriptCall{}
	for _, match := range pattern.FindAllIndex(source, -1) {
		if typescriptIsFunctionDeclaration(source, match[0]) {
			continue
		}
		open := match[1] - 1
		close, err := typescriptMatchingDelimiter(source, open, '(', ')')
		if err != nil {
			return nil, err
		}
		calls = append(calls, typescriptCall{start: match[0], open: open, close: close})
	}
	return calls, nil
}

func typescriptIsFunctionDeclaration(source []byte, start int) bool {
	prefix := bytes.TrimSpace(source[:start])
	return bytes.HasSuffix(prefix, []byte("function"))
}

func typescriptOptionsEnvUsesDirectHelper(source []byte, call typescriptCall, helper string) bool {
	arguments := source[call.open+1 : call.close]
	options, ok := typescriptFinalOptionsObject(arguments)
	if !ok {
		return false
	}
	valueStarts := typescriptTopLevelPropertyValues(options, regexp.MustCompile(`\benv\s*:`))
	if len(valueStarts) != 1 {
		return false
	}
	callEnd, ok := typescriptDirectHelperCallEnd(options[valueStarts[0]:], helper)
	return ok && !typescriptHasLaterEnvironmentOverride(options, valueStarts[0]+callEnd)
}

func typescriptOptionsEnvPassedThrough(source []byte, call typescriptCall) bool {
	arguments := source[call.open+1 : call.close]
	options, ok := typescriptFinalOptionsObject(arguments)
	if !ok {
		return false
	}
	matches := regexp.MustCompile(`\benv\b`).FindAllIndex(options, -1)
	ends := []int{}
	for _, match := range matches {
		if typescriptBraceDepthAt(options, match[0]) != 1 {
			continue
		}
		tail := bytes.TrimSpace(options[match[1]:])
		if len(tail) > 0 && (tail[0] == ',' || tail[0] == '}') {
			ends = append(ends, match[1])
		}
	}
	return len(ends) == 1 && !typescriptHasLaterEnvironmentOverride(options, ends[0])
}

func typescriptFinalOptionsObject(arguments []byte) ([]byte, bool) {
	ranges := typescriptTopLevelArgumentRanges(arguments)
	for index := len(ranges) - 1; index >= 0; index-- {
		argument := bytes.TrimSpace(arguments[ranges[index][0]:ranges[index][1]])
		if len(argument) == 0 || argument[0] != '{' {
			continue
		}
		close, err := typescriptMatchingDelimiter(argument, 0, '{', '}')
		if err == nil && len(bytes.TrimSpace(argument[close+1:])) == 0 {
			return argument, true
		}
	}
	return nil, false
}

func typescriptTopLevelArgumentRanges(arguments []byte) [][2]int {
	ranges := [][2]int{}
	start, parentheses, brackets, braces := 0, 0, 0, 0
	for index, character := range arguments {
		switch character {
		case '(':
			parentheses++
		case ')':
			parentheses--
		case '[':
			brackets++
		case ']':
			brackets--
		case '{':
			braces++
		case '}':
			braces--
		case ',':
			if parentheses == 0 && brackets == 0 && braces == 0 {
				ranges = append(ranges, [2]int{start, index})
				start = index + 1
			}
		}
	}
	return append(ranges, [2]int{start, len(arguments)})
}

func typescriptTopLevelPropertyValues(source []byte, property *regexp.Regexp) []int {
	values := []int{}
	for _, match := range property.FindAllIndex(source, -1) {
		if typescriptBraceDepthAt(source, match[0]) == 1 {
			values = append(values, match[1])
		}
	}
	return values
}

func typescriptDirectHelperCallEnd(value []byte, helper string) (int, bool) {
	index := 0
	for index < len(value) && typescriptWhitespace(value[index]) {
		index++
	}
	name := []byte(helper)
	if !bytes.HasPrefix(value[index:], name) {
		return 0, false
	}
	index += len(name)
	for index < len(value) && typescriptWhitespace(value[index]) {
		index++
	}
	if index >= len(value) || value[index] != '(' {
		return 0, false
	}
	close, err := typescriptMatchingDelimiter(value[index:], 0, '(', ')')
	if err != nil {
		return 0, false
	}
	index += close + 1
	tail := bytes.TrimSpace(value[index:])
	if len(tail) == 0 || tail[0] != ',' && tail[0] != '}' {
		return 0, false
	}
	return index, true
}

func typescriptWhitespace(character byte) bool {
	return character == ' ' || character == '\t' || character == '\n' || character == '\r'
}

func typescriptValueIsDirectHelperCall(value []byte, helper string) bool {
	_, ok := typescriptDirectHelperCallEnd(value, helper)
	return ok
}

func typescriptHasLaterEnvironmentOverride(arguments []byte, start int) bool {
	for index := start; index < len(arguments); index++ {
		if typescriptBraceDepthAt(arguments, index) != 1 {
			continue
		}
		if bytes.HasPrefix(arguments[index:], []byte("...")) ||
			typescriptIdentifierAt(arguments, index, "env") {
			return true
		}
		if typescriptComputedPropertyAt(arguments, index) {
			return true
		}
	}
	return false
}

func typescriptIdentifierAt(source []byte, index int, identifier string) bool {
	end := index + len(identifier)
	if end > len(source) || !bytes.Equal(source[index:end], []byte(identifier)) {
		return false
	}
	return typescriptIdentifierBoundary(source, index-1) && typescriptIdentifierBoundary(source, end)
}

func typescriptIdentifierBoundary(source []byte, index int) bool {
	if index < 0 || index >= len(source) {
		return true
	}
	character := source[index]
	return character != '_' && character != '$' &&
		(character < 'a' || character > 'z') &&
		(character < 'A' || character > 'Z') &&
		(character < '0' || character > '9')
}

func typescriptComputedPropertyAt(source []byte, index int) bool {
	if source[index] != '[' {
		return false
	}
	close, err := typescriptMatchingDelimiter(source, index, '[', ']')
	if err != nil {
		return false
	}
	tail := bytes.TrimSpace(source[close+1:])
	return len(tail) > 0 && (tail[0] == ':' || tail[0] == '(')
}

func typescriptBodyFirstCallUsesHelper(body []byte, callName, helper string) bool {
	pattern := regexp.MustCompile(`\b` + regexp.QuoteMeta(callName) + `\s*\(`)
	calls, err := typescriptInvocationCalls(body, pattern)
	if err != nil || len(calls) != 1 {
		return false
	}
	arguments := body[calls[0].open+1 : calls[0].close]
	return typescriptValueIsDirectHelperCall(arguments, helper)
}

func typescriptBraceDepthAt(source []byte, end int) int {
	depth := 0
	for _, character := range source[:end] {
		switch character {
		case '{':
			depth++
		case '}':
			depth--
		}
	}
	return depth
}

func typescriptMatchingDelimiter(source []byte, open int, left, right byte) (int, error) {
	if open < 0 || open >= len(source) || source[open] != left {
		return 0, fmt.Errorf("structural marker must start with %c", left)
	}
	active := typescriptWithoutCommentsAndStrings(source)
	depth := 1
	for index := open + 1; index < len(source); index++ {
		switch active[index] {
		case left:
			depth++
		case right:
			depth--
			if depth == 0 {
				return index, nil
			}
		}
	}
	return 0, fmt.Errorf("structural marker has no matching %c", right)
}

func typescriptWithoutComments(source []byte) []byte {
	return typescriptStripLiteralsAndComments(source, false)
}

func typescriptWithoutCommentsAndStrings(source []byte) []byte {
	return typescriptStripLiteralsAndComments(source, true)
}

func typescriptStripLiteralsAndComments(source []byte, stripLiterals bool) []byte {
	cleaned := bytes.Clone(source)
	typescriptStripRange(source, cleaned, 0, len(source), stripLiterals)
	return cleaned
}

func typescriptStripRange(source, cleaned []byte, start, end int, stripLiterals bool) {
	for index := start; index < end; {
		if end, ok := typescriptCommentEnd(source, index); ok {
			typescriptMaskRange(cleaned, index, end)
			index = end
			continue
		}
		if regexEnd, ok := typescriptRegexLiteralEnd(source, index); ok {
			if stripLiterals {
				typescriptMaskRange(cleaned, index, regexEnd)
			}
			index = regexEnd
		} else if source[index] == '`' {
			index = typescriptStripTemplate(source, cleaned, index, stripLiterals)
		} else if source[index] != '\'' && source[index] != '"' {
			index++
			continue
		} else {
			literalEnd := typescriptLiteralEnd(source, index)
			if stripLiterals && !typescriptLiteralIsEnvPropertyName(source, index, literalEnd) {
				typescriptMaskRange(cleaned, index, literalEnd)
			}
			index = literalEnd
		}
	}
}

func typescriptLiteralIsEnvPropertyName(source []byte, start, end int) bool {
	if end != start+5 || source[start] != '\'' && source[start] != '"' ||
		!bytes.Equal(source[start+1:end-1], []byte("env")) {
		return false
	}
	next := end
	for next < len(source) && typescriptWhitespace(source[next]) {
		next++
	}
	return next < len(source) && (source[next] == ':' || source[next] == '(')
}

func typescriptStripTemplate(source, cleaned []byte, start int, stripLiterals bool) int {
	if stripLiterals {
		typescriptMaskRange(cleaned, start, start+1)
	}
	for index := start + 1; index < len(source); {
		switch {
		case source[index] == '\\':
			if stripLiterals {
				typescriptMaskRange(cleaned, index, index+2)
			}
			index += 2
		case source[index] == '`':
			if stripLiterals {
				typescriptMaskRange(cleaned, index, index+1)
			}
			return index + 1
		case source[index] == '$' && index+1 < len(source) && source[index+1] == '{':
			expressionEnd := typescriptTemplateExpressionEnd(source, index+2)
			typescriptStripRange(source, cleaned, index+2, expressionEnd-1, stripLiterals)
			if stripLiterals {
				typescriptMaskRange(cleaned, index, index+1)
			}
			index = expressionEnd
		default:
			if stripLiterals {
				typescriptMaskRange(cleaned, index, index+1)
			}
			index++
		}
	}
	return len(source)
}

func typescriptQuote(character byte) bool {
	return character == '\'' || character == '"' || character == '`'
}

func typescriptLiteralEnd(source []byte, start int) int {
	if source[start] == '`' {
		return typescriptTemplateLiteralEnd(source, start)
	}
	quote := source[start]
	for index := start + 1; index < len(source); index++ {
		switch source[index] {
		case '\\':
			index++
		case quote:
			return index + 1
		}
	}
	return len(source)
}

func typescriptTemplateLiteralEnd(source []byte, start int) int {
	for index := start + 1; index < len(source); {
		switch {
		case source[index] == '\\':
			index += 2
		case source[index] == '`':
			return index + 1
		case source[index] == '$' && index+1 < len(source) && source[index+1] == '{':
			index = typescriptTemplateExpressionEnd(source, index+2)
		default:
			index++
		}
	}
	return len(source)
}

func typescriptTemplateExpressionEnd(source []byte, start int) int {
	depth := 1
	for index := start; index < len(source); {
		if typescriptQuote(source[index]) {
			index = typescriptLiteralEnd(source, index)
			continue
		}
		if end, ok := typescriptCommentEnd(source, index); ok {
			index = end
			continue
		}
		if regexEnd, ok := typescriptRegexLiteralEnd(source, index); ok {
			index = regexEnd
			continue
		}
		switch source[index] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return index + 1
			}
		}
		index++
	}
	return len(source)
}

func typescriptRegexLiteralEnd(source []byte, start int) (int, bool) {
	if start >= len(source) || source[start] != '/' || !typescriptRegexMayStart(source, start) {
		return start, false
	}
	inCharacterClass := false
	for index := start + 1; index < len(source); index++ {
		switch source[index] {
		case '\\':
			index++
		case '\n', '\r':
			return start, false
		case '[':
			inCharacterClass = true
		case ']':
			inCharacterClass = false
		case '/':
			if !inCharacterClass {
				return typescriptRegexFlagsEnd(source, index+1), true
			}
		}
	}
	return start, false
}

func typescriptRegexFlagsEnd(source []byte, start int) int {
	for start < len(source) &&
		(source[start] >= 'a' && source[start] <= 'z' || source[start] >= 'A' && source[start] <= 'Z') {
		start++
	}
	return start
}

func typescriptRegexMayStart(source []byte, start int) bool {
	previous := typescriptPreviousCodeIndex(source, start-1)
	if previous < 0 {
		return true
	}
	if strings.ContainsRune("([{=,:;!?&|+-*%^~<>", rune(source[previous])) {
		return true
	}
	tokenStart := previous
	for tokenStart >= 0 && typescriptIdentifierCharacter(source[tokenStart]) {
		tokenStart--
	}
	switch string(source[tokenStart+1 : previous+1]) {
	case "await", "case", "delete", "do", "else", "in", "instanceof", "new", "of", "return", "throw", "typeof", "void", "yield":
		return true
	default:
		return false
	}
}

func typescriptPreviousCodeIndex(source []byte, previous int) int {
	for previous >= 0 {
		for previous >= 0 && typescriptWhitespace(source[previous]) {
			previous--
		}
		if previous >= 1 && source[previous] == '/' && source[previous-1] == '*' {
			open := bytes.LastIndex(source[:previous-1], []byte("/*"))
			if open < 0 {
				return previous
			}
			previous = open - 1
			continue
		}
		lineStart := bytes.LastIndexByte(source[:previous+1], '\n') + 1
		if comment := bytes.Index(source[lineStart:previous+1], []byte("//")); comment >= 0 {
			previous = lineStart + comment - 1
			continue
		}
		return previous
	}
	return -1
}

func typescriptIdentifierCharacter(character byte) bool {
	return character == '_' || character == '$' ||
		character >= 'a' && character <= 'z' ||
		character >= 'A' && character <= 'Z' ||
		character >= '0' && character <= '9'
}

func typescriptCommentEnd(source []byte, start int) (int, bool) {
	if start+1 >= len(source) || source[start] != '/' {
		return start, false
	}
	switch source[start+1] {
	case '/':
		end := bytes.IndexByte(source[start+2:], '\n')
		if end < 0 {
			return len(source), true
		}
		return start + 2 + end, true
	case '*':
		end := bytes.Index(source[start+2:], []byte("*/"))
		if end < 0 {
			return len(source), true
		}
		return start + 2 + end + 2, true
	default:
		return start, false
	}
}

func typescriptMaskRange(cleaned []byte, start, end int) {
	if end > len(cleaned) {
		end = len(cleaned)
	}
	for index := start; index < end; index++ {
		if cleaned[index] != '\n' && cleaned[index] != '\r' {
			cleaned[index] = ' '
		}
	}
}

func typescriptActiveTextCount(source, text []byte) int {
	active := typescriptWithoutCommentsAndStrings(source)
	activeText := typescriptWithoutCommentsAndStrings(text)
	return bytes.Count(active, activeText)
}

func typescriptMatchingBrace(source []byte, start int) (int, error) {
	depth := 1
	active := typescriptWithoutCommentsAndStrings(source)
	for index := start; index < len(source); index++ {
		switch active[index] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return index, nil
			}
		}
	}
	return 0, fmt.Errorf("structural marker has no matching closing brace")
}

func TestDashboardRuntimeGuardInheritance(t *testing.T) {
	files := map[string][]byte{}
	for _, name := range []string{
		"rejecting-copilot-cli.ts",
		"aggregate-production.spec.ts",
		"runner-negotiation.spec.ts",
		"release-media.spec.ts",
	} {
		source, err := os.ReadFile(filepath.Join("..", "..", "web", "e2e", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = source
	}
	if err := checkDashboardRuntimeGuardInheritance(files); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []struct{ file, old, replacement, name string }{
		{"rejecting-copilot-cli.ts", `process.env.WAZA_E2E_REJECTING_COPILOT_CLI_PATH`, `process.env.COPILOT_CLI_PATH`, "ambient-only-helper"},
		{"rejecting-copilot-cli.ts", `const fallback = spawn("/usr/bin/false");`, `const fallback = spawn(rejectingCopilotCLIPath);`, "dedicated-guard-execution"},
		{"aggregate-production.spec.ts", `COPILOT_CLI_PATH: rejectingCopilotCLIPath`, `COPILOT_CLI_PATH: process.env.COPILOT_CLI_PATH ?? "/usr/bin/false"`, "aggregate-ambient-override"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: process.env,`, "runner-ambient-override"},
		{"runner-negotiation.spec.ts", `sharedServer = await startServer(tripwireChildEnv({`, `sharedServer = await startServer(startupRejectingChildEnv({`, "shared-server-startup-rejector"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: startupRejectingChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, "startup-rejector-leak"},
		{"rejecting-copilot-cli.ts", `COPILOT_CLI_PATH: startupRejectingCopilotCLIPath,`, `COPILOT_CLI_PATH: process.env.COPILOT_CLI_PATH,`, "server-ambient-override"},
		{"runner-negotiation.spec.ts", `await assertRejectingCopilotCLI();`, `const guard = spawn(rejectingCopilotCLIPath);`, "dedicated-guard-execution"},
		{"release-media.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: process.env,`, "release-media-ambient-override"},
		{"runner-negotiation.spec.ts", `sharedServer = await startServer(tripwireChildEnv({`, `sharedServer = await startServer({`, "shared-server-missing-dedicated-binding"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: process.env,`, "dispatch-missing-dedicated-binding"},
		{"runner-negotiation.spec.ts", "env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: \"1\" }),\n            stdio:", "env: process.env,\n            stdio:", "identity-runner-missing-dedicated-binding"},
		{"runner-negotiation.spec.ts", "env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: \"1\" }),\n      timeout: 10_000,\n    });\n    expect(executed.error)", "env: process.env,\n      timeout: 10_000,\n    });\n    expect(executed.error)", "artifact-runner-missing-dedicated-binding"},
		{"runner-negotiation.spec.ts", `sharedServer = await startServer(tripwireChildEnv({`, `sharedServer = await startServer(/* tripwireChildEnv */ {`, "shared-server-commented-dedicated-binding"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: /* tripwireChildEnv() */ process.env,`, "dispatch-commented-dedicated-binding"},
		{"runner-negotiation.spec.ts", "env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: \"1\" }),\n            stdio:", "env: /* tripwireChildEnv() */ process.env,\n            stdio:", "identity-runner-commented-dedicated-binding"},
		{"runner-negotiation.spec.ts", "env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: \"1\" }),\n      timeout: 10_000,\n    });\n    expect(executed.error)", "env: /* tripwireChildEnv() */ process.env,\n      timeout: 10_000,\n    });\n    expect(executed.error)", "artifact-runner-commented-dedicated-binding"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: { ...process.env }, WAZA_REVIEW_PROBE: 'env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" })',`, "deceptive-string-literal-probe"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, "env: { ...process.env }, WAZA_REVIEW_PROBE: `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: \"1\" })`,", "deceptive-template-literal-probe"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }), ...(globalThis.process.env ? { env: globalThis.process.env } : {}),`, "later-spread-overwrite"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, "cwd: `outer ${`env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: \"1\" }),`}`,", "nested-template-binding-decoy"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }), get [String("env")]() { return globalThis.process.env; },`, "computed-accessor-override"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, "windowsHide: Boolean(`outer ${/[}]/.source + `env: tripwireChildEnv(),`}`),", "regex-interpolation-decoy"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }), get "env"() { return globalThis.process.env; },`, "quoted-accessor-override"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, "windowsHide: Boolean(`outer ${/* regex */ /[}]/.source + `env: tripwireChildEnv(),`}`),", "comment-prefixed-regex-interpolation-decoy"},
		{"runner-negotiation.spec.ts", `const process = spawnSync(binary, ["runner", "run"], {
          cwd: directory, input: JSON.stringify(request), encoding: "utf8",
          env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),
          timeout: 10_000,
        });`, `const process = spawnSync(binary, ["runner", { env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }) } as unknown as string], {
          cwd: directory, input: JSON.stringify(request), encoding: "utf8",
          timeout: 10_000,
        });`, "helper-in-argv-without-effective-env"},
		{"rejecting-copilot-cli.ts", `export const startupRejectingCopilotCLIPath = "/usr/bin/false";`, "export const startupRejectingCopilotCLIPath = rejectingCopilotCLIPath;\nconst requiredStartupDeclaration = 'export const startupRejectingCopilotCLIPath = \"/usr/bin/false\";';\nvoid requiredStartupDeclaration;", "startup-rejector-hidden-declaration"},
		{"runner-negotiation.spec.ts", `env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: "1" }),`, `env: { ...process.env },`, "literal-environment-object"},
		{"runner-negotiation.spec.ts", "env: tripwireChildEnv({ WAZA_NO_UPDATE_CHECK: \"1\" }),\n          timeout:", "env: startupRejectingChildEnv({ WAZA_NO_UPDATE_CHECK: \"1\" }),\n          timeout:", "startup-helper-in-other-test"},
		{"rejecting-copilot-cli.ts", `    ...process.env,
    ...extra,
    COPILOT_CLI_PATH: rejectingCopilotCLIPath,`, `    COPILOT_CLI_PATH: rejectingCopilotCLIPath,
    ...process.env,
    ...extra,`, "tripwire-path-before-spreads"},
		{"rejecting-copilot-cli.ts", `    ...process.env,
    ...extra,
    COPILOT_CLI_PATH: startupRejectingCopilotCLIPath,`, `    COPILOT_CLI_PATH: startupRejectingCopilotCLIPath,
    ...process.env,
    ...extra,`, "startup-path-before-spreads"},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			changed := replaceDashboardMutation(files[mutation.file], mutation.old, mutation.replacement)
			if bytes.Equal(changed, files[mutation.file]) {
				t.Fatalf("%s mutation did not alter production source: %s", mutation.file, mutation.old)
			}
			mutated := map[string][]byte{}
			for key, value := range files {
				mutated[key] = value
			}
			mutated[mutation.file] = changed
			err := checkDashboardRuntimeGuardInheritance(mutated)
			if err == nil {
				t.Fatalf("%s admitted forbidden runtime guard mutation: %s", mutation.file, mutation.name)
			}
			assertDashboardMutationPreservedCount(t, files[mutation.file], changed, mutation.name)
			t.Logf("gate rejected %s: %v", mutation.name, err)
		})
	}
	t.Run("binding-moved-to-comment-with-preserved-text-count", func(t *testing.T) {
		changed := replaceDashboardMutation(files["runner-negotiation.spec.ts"],
			`sharedServer = await startServer(tripwireChildEnv({`,
			`sharedServer = await startServer({`)
		changed = append([]byte("// tripwireChildEnv\n"), changed...)
		const binding = "tripwireChildEnv"
		if bytes.Count(changed, []byte(binding)) != bytes.Count(files["runner-negotiation.spec.ts"], []byte(binding)) {
			t.Fatal("count-preserving moved-to-comment mutation did not preserve textual binding count")
		}
		mutated := map[string][]byte{}
		for key, value := range files {
			mutated[key] = value
		}
		mutated["runner-negotiation.spec.ts"] = changed
		if checkDashboardRuntimeGuardInheritance(mutated) == nil {
			t.Fatal("runner negotiation admitted binding moved to a comment with preserved textual count")
		}
	})
}

func assertDashboardMutationPreservedCount(t *testing.T, original, changed []byte, name string) {
	t.Helper()
	preserved := map[string]string{
		"quoted-accessor-override":                   "tripwireChildEnv",
		"comment-prefixed-regex-interpolation-decoy": "tripwireChildEnv",
		"helper-in-argv-without-effective-env":       "tripwireChildEnv",
		"startup-rejector-hidden-declaration":        `export const startupRejectingCopilotCLIPath = "/usr/bin/false";`,
	}[name]
	if preserved == "" {
		return
	}
	if bytes.Count(changed, []byte(preserved)) != bytes.Count(original, []byte(preserved)) {
		t.Fatalf("%s did not preserve the %q text count", name, preserved)
	}
}

func replaceDashboardMutation(source []byte, old, replacement string) []byte {
	normalized := bytes.ReplaceAll(source, []byte("\r\n"), []byte("\n"))
	changed := bytes.Replace(normalized, []byte(old), []byte(replacement), 1)
	if bytes.Equal(changed, normalized) {
		return source
	}
	return changed
}

func TestDashboardNoLaunchGuardShell(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "web-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	command := releaseSteps(workflow.Jobs["build"])["Reject dashboard Copilot runtime launches"].Run
	dir, err := os.MkdirTemp(".", ".dashboard-no-launch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove guard control: %v", err)
		}
	})
	guard, err := filepath.Abs(filepath.Join(dir, "offline-copilot"))
	if err != nil {
		t.Fatal(err)
	}
	guard = filepath.ToSlash(guard)
	writeGuard := func(path string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/usr/bin/env bash\nexit 97\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	writeGuard(guard, 0o700)
	run := func(path, outcome string) (string, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", command)
		cmd.Env = append(os.Environ(), "COPILOT_CLI_PATH="+path, "RUNTIME_GUARD_OUTCOME="+outcome)
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	if output, err := run(guard, "success"); err != nil {
		t.Fatalf("valid rejecting guard failed: %v\n%s", err, output)
	}
	cases := []struct {
		name, path, outcome, diagnostic string
	}{
		{"guard-failed", guard, "failure", "did not complete successfully"},
		{"empty-path", "", "success", "was unavailable"},
		{"missing-path", guard + "-missing", "success", "path is missing"},
		{"invoked-marker", guard, "success", "attempted to launch"},
	}
	nonExecutable := guard + "-read-only"
	writeGuard(nonExecutable, 0o600)
	modeControl := exec.CommandContext(t.Context(), "bash", "-c", `test -x "$1"`, "bash", nonExecutable)
	if err := modeControl.Run(); err != nil {
		cases = append(cases, struct {
			name, path, outcome, diagnostic string
		}{"non-executable-path", nonExecutable, "success", "path is not executable"})
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if test.name == "invoked-marker" {
				if err := os.WriteFile(test.path+".invoked", []byte("invoked"), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Remove(test.path + ".invoked") })
			}
			output, err := run(test.path, test.outcome)
			if err == nil || !strings.Contains(output, test.diagnostic) {
				t.Fatalf("%s guard control error=%v, output=%q", test.name, err, output)
			}
		})
	}
}

func evidenceWorkflowLineEndings(source []byte) []struct {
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

func replaceEvidenceWorkflowText(t *testing.T, source []byte, old, replacement string) []byte {
	t.Helper()
	newline := "\n"
	if bytes.Contains(source, []byte("\r\n")) {
		newline = "\r\n"
	}
	old = strings.ReplaceAll(old, "\n", newline)
	replacement = strings.ReplaceAll(replacement, "\n", newline)
	changed := bytes.Replace(source, []byte(old), []byte(replacement), 1)
	if bytes.Equal(changed, source) {
		t.Fatal("mutation did not alter production evidence workflow")
	}
	return changed
}

func replaceEvidenceWorkflowJobText(t *testing.T, source []byte, job, old, replacement string) []byte {
	t.Helper()
	header := regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(job) + `:\r?\n`).FindIndex(source)
	if header == nil {
		t.Fatalf("production workflow job %q is missing", job)
	}
	end := len(source)
	if next := regexp.MustCompile(`(?m)^  [A-Za-z0-9_-]+:\r?\n`).FindIndex(source[header[1]:]); next != nil {
		end = header[1] + next[0]
	}
	block := replaceEvidenceWorkflowText(t, source[header[0]:end], old, replacement)
	mutated := append(append(append([]byte(nil), source[:header[0]]...), block...), source[end:]...)
	return mutated
}

func TestCIEvidenceCollectorProductionContracts(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "node", "--test", "ci-evidence.test.cjs", "ci-evidence-dashboard-budget.test.cjs")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("structured evidence production contracts: %v\n%s", err, output)
	}
	t.Logf("production Node contracts:\n%s", output)
}
