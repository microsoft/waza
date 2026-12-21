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

	"github.com/microsoft/waza/internal/testutil/fixturedir"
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

// checkColdOverrides admits only the synthetic shard fixture's cold override.
func checkColdOverrides(job releaseJob, file string) error {
	switch file {
	case "go-native-shards.yml":
		execute := releaseSteps(job)["Execute exhaustive native test shard"]
		if _, executeOverride := execute.Env["CI_EVIDENCE_COLD_REQUESTED"]; executeOverride {
			return fmt.Errorf("native execution must inherit cold observation")
		}
	case "go-ci.yml":
		const fixtureName = "Test shard planning, selection and verification"
		fixture := releaseSteps(job)[fixtureName]
		if fixture.Run != "bash .github/scripts/go_test_shard_test.sh\nbash .github/scripts/go_remaining_shard_test.sh\n" ||
			fixture.If != "matrix.os == 'ubuntu-latest'" || fixture.ContinueOnError || len(fixture.Env) != 1 ||
			fixture.Env["CI_EVIDENCE_COLD_REQUESTED"] != "false" {
			return fmt.Errorf("only the synthetic shard fixture may disable inherited cold observation")
		}
		for name, step := range releaseSteps(job) {
			if _, override := step.Env["CI_EVIDENCE_COLD_REQUESTED"]; override && name != fixtureName {
				return fmt.Errorf("only the synthetic shard fixture may disable inherited cold observation")
			}
		}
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
	if err := checkColdOverrides(job, file); err != nil {
		return err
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
			goCompletenessEvent: true, "inputs.pr_completeness": true}[step.If] {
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
			testColdWorkflowFileMutations(t, source, file)
		})
	}
}

func testColdWorkflowFileMutations(t *testing.T, source []byte, file string) {
	t.Helper()
	if file != "go-native-shards.yml" && file != "go-ci.yml" {
		changed := strings.Replace(string(source),
			"${{ env.CI_EVIDENCE_COLD_REQUESTED != 'true' && 'npm' || '' }}",
			"${{ inputs.cold_observation && '' || 'npm' }}", 1)
		if changed == string(source) || checkColdWorkflow([]byte(changed), file) == nil {
			t.Fatal("falsy cold-cache fallback admitted")
		}
	}
	if file == "go-native-shards.yml" {
		changed := strings.Replace(string(source), "          SHARD: ${{ matrix.shard }}",
			"          CI_EVIDENCE_COLD_REQUESTED: 'false'\n          SHARD: ${{ matrix.shard }}", 1)
		if changed == string(source) || checkColdWorkflow([]byte(changed), file) == nil {
			t.Fatal("native execution cold override admitted")
		}
	}
	if file == "go-ci.yml" {
		const fixture = "      - name: Test shard planning, selection and verification\n        id: shard_controls\n        if: matrix.os == 'ubuntu-latest'\n        env:\n          CI_EVIDENCE_COLD_REQUESTED: 'false'\n"
		for _, mutation := range [][2]string{
			{fixture, strings.Replace(fixture, "        env:\n          CI_EVIDENCE_COLD_REQUESTED: 'false'\n", "", 1)},
			{fixture, strings.Replace(fixture, "'false'", "'true'", 1)},
			{"          bash .github/scripts/go_remaining_shard_test.sh\n", ""},
			{"      - name: Run Go Vet\n", "      - name: Run Go Vet\n        env:\n          CI_EVIDENCE_COLD_REQUESTED: 'false'\n"},
		} {
			changed := strings.Replace(string(source), mutation[0], mutation[1], 1)
			if changed == string(source) || checkColdWorkflow([]byte(changed), file) == nil {
				t.Fatalf("cold fixture isolation mutation admitted: %s", mutation[1])
			}
		}
	}
}

func TestCIEvidenceLintVisibilityContract(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	source = normalizeWorkflowLineEndings(source)
	const command = "go test -count=1 -v ./.github/scripts ./.github/scripts/publish-runner-reference-guard ./.github/scripts/verify-runner-reference-guard ./.github/scripts/release-assets-helper ./.github/scripts/complexity"
	check := func(source []byte) error {
		var workflow releaseWorkflow
		if err := yaml.Unmarshal(source, &workflow); err != nil {
			return err
		}
		job := workflow.Jobs["lint"]
		if job.Name != goRequiredName("Lint", "'Lint'") || job.If != goLintAggregateIf {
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
		{"    needs: [lint-platform]\n    if: " + goLintAggregateIf, "    needs: [lint-platform]\n    if: false"},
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
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	step := releaseSteps(workflow.Jobs["build-and-test"])["Test shard planning, selection and verification"]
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
	if err := checkBrowserOutputContracts(steps); err != nil {
		return err
	}
	if err := checkBrowserStaticGuard(job, steps, condition); err != nil {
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

func checkBrowserOutputContracts(steps map[string]releaseStep) error {
	ordinaryUpload := steps["Upload dashboard test evidence"]
	if ordinaryUpload.If != "always() && steps.tests.outcome != 'skipped' && steps.tests.outcome != ''" ||
		ordinaryUpload.With["path"] != "web/test-results/\n" ||
		ordinaryUpload.With["include-hidden-files"] != "true" || ordinaryUpload.With["if-no-files-found"] != "error" {
		return fmt.Errorf("ordinary browser artifacts must retain only current-run Playwright outputs, fail closed, and exclude raw reporter inputs")
	}
	budget := steps["Check dashboard wall-time budget"]
	if budget.If != "steps.tests.outcome == 'success'" || budget.Run != "node .github/scripts/ci-evidence-dashboard-budget.cjs web/.ci-evidence-report.json" {
		return fmt.Errorf("successful dashboard runs must enforce the wall-time budget from the actual report")
	}
	return nil
}

const browserStaticGuardStep = "Test browser reporter and runtime guard contracts"

func checkBrowserStaticGuard(job releaseJob, steps map[string]releaseStep, condition string) error {
	install, contract := steps["Install dependencies"], steps[browserStaticGuardStep]
	if install.ID != "install" || install.If != condition || install.WorkingDirectory != "web" || install.Run != "npm ci" ||
		contract.If != condition || contract.WorkingDirectory != "" ||
		contract.Run != "node --test .github/scripts/ci-evidence-playwright.test.cjs .github/scripts/ci-evidence-runtime-guard.test.cjs" {
		return fmt.Errorf("Playwright reporter and runtime guard contracts require locked dashboard dependencies")
	}
	positions := make(map[string]int, len(job.Steps))
	for index, step := range job.Steps {
		positions[step.Name] = index + 1
	}
	contractAt := positions[contract.Name]
	if positions[install.Name] >= contractAt || positions["Install and prove rejecting runtime guard"] >= contractAt ||
		contractAt >= positions["Discover dashboard tests without execution"] || contractAt >= positions["Test dashboard"] ||
		contractAt >= positions["Smoke release-media screenshot journey"] {
		return fmt.Errorf("dashboard static guard must run after setup and before all Playwright steps")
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

// checkBuildJobsLeaveExecutionToShards rejects broad Go execution or go-run
// evidence in the go-ci build jobs; the shard workflows own both.
func checkBuildJobsLeaveExecutionToShards(workflow releaseWorkflow) error {
	for _, id := range []string{"build-and-test", "build-and-test-windows"} {
		for _, step := range workflow.Jobs[id].Steps {
			if step.ID == "ci_tests" || strings.Contains(step.Run, "ci_go_test_capture.sh") ||
				strings.Contains(step.With["name"], "ci-evidence-go-run-") {
				return fmt.Errorf("%s must leave test execution and its evidence to the dedicated shards", id)
			}
		}
	}
	return nil
}
func checkOrdinaryEvidence(source []byte, name string) error {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	if len(workflow.Permissions) != 1 || workflow.Permissions["contents"] != "read" {
		return fmt.Errorf("%s: evidence must preserve existing read contents permissions", name)
	}
	if name == "go-ci.yml" {
		return checkBuildJobsLeaveExecutionToShards(workflow)
	}
	for _, id := range []string{"build-test", "windows-test"} {
		job := workflow.Jobs[id]
		steps := releaseSteps(job)
		execute, upload := steps["Execute Tests"], steps["Retain sanitized Go execution evidence"]
		if id == "windows-test" {
			execute = steps["Execute complete Windows tests"]
		}
		uploadIf := "always() && steps.ci_tests.outcome != 'skipped' && steps.ci_tests.outcome != ''"
		if job.TimeoutMinutes != 60 || execute.ID != "ci_tests" ||
			execute.If != "" ||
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

type shardEvidenceContract struct {
	job, execute, executeID, upload, observation, prefix, artifact, evidence string
	sources                                                                  bool
}

var remainingShardEvidence = shardEvidenceContract{
	job: "remaining", execute: "Execute exhaustive remaining-package test shard", executeID: "remaining_tests",
	upload: "Retain remaining-shard coverage and selection evidence", observation: "Retain sanitized remaining-shard timing observation",
	prefix: "coverage-remaining", artifact: "go-remaining-shard", evidence: "ci-evidence-go-remaining", sources: true,
}

var windowsShardEvidence = shardEvidenceContract{
	job: "windows-shard", execute: "Execute exhaustive Windows test shard", executeID: "windows_tests",
	upload: "Retain Windows-shard coverage and selection evidence", observation: "Retain sanitized Windows-shard timing observation",
	prefix: "coverage-windows", artifact: "go-windows-shard", evidence: "ci-evidence-go-windows",
}

func checkRemainingShardEvidence(source []byte) error {
	return checkShardEvidence(source, remainingShardEvidence)
}

func checkShardEvidence(source []byte, contract shardEvidenceContract) error {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	steps := releaseSteps(workflow.Jobs[contract.job])
	execute := steps[contract.execute]
	upload := steps[contract.upload]
	sources := steps["Retain Go coverage sources for merger"]
	observation := steps[contract.observation]
	shardPrefix := contract.prefix + "-${{ matrix.shard }}.txt"
	requiredPaths := []string{
		shardPrefix, shardPrefix + ".all", shardPrefix + ".selected",
		shardPrefix + ".packages.all", shardPrefix + ".packages.selected", shardPrefix + ".evidence.json",
	}
	outcome := "always() && steps." + contract.executeID + ".outcome != 'skipped' && steps." + contract.executeID + ".outcome != ''"
	if err := checkShardExecutionUpload(execute, upload, contract, outcome, requiredPaths); err != nil {
		return err
	}
	if contract.sources && !validShardCoverageSources(sources) {
		return fmt.Errorf("every remaining shard must retain its run-bound Go coverage sources")
	}
	if observation.ID != "observation" ||
		observation.If != outcome ||
		!strings.HasPrefix(observation.Uses, "actions/upload-artifact@") ||
		observation.With["name"] != contract.evidence+"-${{ github.run_id }}-${{ github.run_attempt }}-${{ matrix.shard }}" ||
		observation.With["path"] != shardPrefix+".evidence.json" ||
		observation.With["retention-days"] != "14" || observation.With["if-no-files-found"] != "error" {
		return fmt.Errorf("every remaining shard must retain its source-bound timing observation")
	}
	return nil
}

func checkShardExecutionUpload(execute, upload releaseStep, contract shardEvidenceContract, outcome string, requiredPaths []string) error {
	if execute.ID != contract.executeID || !strings.Contains(execute.Run, "go_remaining_test_shard.sh") ||
		execute.ContinueOnError || execute.Env["GO_CACHE_HIT"] != "${{ steps.go.outputs.cache-hit }}" ||
		execute.Env["WAZA_REMAINING_SHARD"] != "${{ matrix.shard }}" ||
		upload.If != outcome ||
		!strings.HasPrefix(upload.Uses, "actions/upload-artifact@") ||
		upload.With["name"] != contract.artifact+"-${{ matrix.shard }}-${{ github.run_id }}-${{ github.run_attempt }}" ||
		upload.With["retention-days"] != "14" || upload.With["if-no-files-found"] != "error" {
		return fmt.Errorf("Linux remaining shards must retain complete attempt-scoped test evidence after failures")
	}
	for _, path := range requiredPaths {
		if !strings.Contains(upload.With["path"], path) {
			return fmt.Errorf("%s shard artifact is missing %s", contract.job, path)
		}
	}
	return nil
}

func validShardCoverageSources(sources releaseStep) bool {
	return sources.ID == "coverage_sources" &&
		sources.If == "always() && steps.web_dependencies.outcome == 'success'" &&
		strings.HasPrefix(sources.Uses, "actions/upload-artifact@") &&
		sources.With["name"] == "go-remaining-coverage-source-${{ github.run_id }}-${{ github.run_attempt }}-${{ matrix.shard }}" &&
		sources.With["path"] == "web/node_modules/flatted/golang/pkg/flatted/**/*.go" &&
		sources.With["retention-days"] == "14" && sources.With["if-no-files-found"] == "error"
}

func testShardEvidenceWorkflowMutations(t *testing.T) {
	t.Helper()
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
	windows, err := os.ReadFile(filepath.Join("..", "workflows", "go-windows-shards.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkShardEvidence(windows, windowsShardEvidence); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range [][2]string{
		{"if: always() && steps.windows_tests.outcome", "if: success() && steps.windows_tests.outcome"},
		{"coverage-windows-${{ matrix.shard }}.txt.packages.all\n", ""},
		{"retention-days: 14", "retention-days: 90"},
		{"if-no-files-found: error", "if-no-files-found: warn"},
		{"ci-evidence-go-windows-${{ github.run_id }}", "ci-evidence-go-shard-${{ github.run_id }}"},
		{"          WAZA_REMAINING_SHARD: ${{ matrix.shard }}\n", ""},
	} {
		changed := replaceEvidenceWorkflowText(t, windows, mutation[0], mutation[1])
		if checkShardEvidence(changed, windowsShardEvidence) == nil {
			t.Fatalf("windows-shard evidence mutation admitted: %s", mutation[0])
		}
	}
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
	for _, name := range []string{"go-ci.yml", "release-validation.yml"} {
		source, err := os.ReadFile(filepath.Join("..", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := checkOrdinaryEvidence(source, name); err != nil {
			t.Fatal(err)
		}
		if name == "go-ci.yml" {
			for _, mutation := range [][2]string{
				{"      - name: Run Go Vet\n", "      - name: Execute Tests\n        id: ci_tests\n        run: bash .github/scripts/ci_go_test_capture.sh all coverage.txt\n\n      - name: Run Go Vet\n"},
				{"      - name: Build Binary\n", "      - name: Execute Tests\n        run: bash .github/scripts/ci_go_test_capture.sh all coverage.txt\n\n      - name: Build Binary\n"},
			} {
				changed := replaceEvidenceWorkflowText(t, source, mutation[0], mutation[1])
				if checkOrdinaryEvidence(changed, name) == nil {
					t.Fatalf("go-ci.yml duplicate test execution admitted: %s", mutation[1])
				}
			}
			continue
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
				changed := replaceEvidenceWorkflowJobText(t, variant.source, "build-test", mutation[0], mutation[1])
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
	testShardEvidenceWorkflowMutations(t)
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
		{" .github/scripts/ci-evidence-runtime-guard.test.cjs", ""},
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

func TestCIBrowserStaticGuardStepOrder(t *testing.T) {
	source := readReleaseWorkflow(t, "web-ci.yml")
	const block = `      - name: ` + browserStaticGuardStep + `
        if: steps.filter.outputs.web == 'true' || github.event_name != 'pull_request' || inputs.pr_completeness_plan != ''
        run: node --test .github/scripts/ci-evidence-playwright.test.cjs .github/scripts/ci-evidence-runtime-guard.test.cjs

`
	if err := checkBrowserEvidence(source); err != nil {
		t.Fatal(err)
	}
	without := replaceEvidenceWorkflowText(t, source, block, "")
	alternative := "      - name: Discover dashboard tests without execution\n"
	moved := replaceEvidenceWorkflowText(t, without, alternative, block+alternative)
	if err := checkBrowserEvidence(moved); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"Install dependencies", "Test dashboard", "Smoke release-media screenshot journey", "Reject dashboard Copilot runtime launches"} {
		marker := "      - name: " + step + "\n"
		changed := replaceEvidenceWorkflowText(t, without, marker, block+marker)
		err := checkBrowserEvidence(changed)
		if err == nil || !strings.Contains(err.Error(), "static guard must run after setup") {
			t.Errorf("static guard immediately before %q: wanted order failure, got %v", step, err)
		}
	}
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
		if err := fixturedir.RemoveAll(dir); err != nil {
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
