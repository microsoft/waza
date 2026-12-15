package scripts

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var goReceiptSteps = map[string][]string{
	"lint":                 {"checkout", "lint_controls", "workflow_controls", "lint"},
	"linux":                {"checkout", "verify_modules", "download", "node", "guard", "inventory", "shard_controls", "web_build", "format", "vet", "no_launch", "binary", "integration"},
	"windows":              {"checkout", "verify_modules", "download", "node", "guard", "web_build", "vet", "shell_controls", "no_launch", "binary", "integration"},
	"native":               {"checkout", "guard", "native_tests", "coverage"},
	"windows-shard":        {"checkout", "download", "guard", "web_build", "windows_tests", "no_launch", "coverage", "observation"},
	"windows-gate":         {"requirements", "checkout", "download", "inventory", "coverage"},
	"linux-remaining":      {"checkout", "verify_modules", "download", "guard", "web_dependencies", "remaining_tests", "coverage_sources", "no_launch", "coverage", "observation"},
	"linux-coverage-merge": {"requirements", "checkout", "setup_go", "node", "sources", "download", "merge", "coverage"},
	"linux-gate":           {"requirements", "checkout", "coverage", "inventory"},
	"affected":             {"checkout", "verify_modules", "download", "guard", "web_build", "select", "affected_tests", "no_launch"},
	"fast-gate":            {"requirements", "checkout"},
}

const goComplexityBase = "${{ github.event.pull_request.base.sha || github.event.merge_group.base_sha || github.event.before || 'refs/remotes/origin/main' }}"

func checkGoReceiptJob(job releaseJob, label, guard, unit string, contracts ...string) error {
	ids := map[string]releaseStep{}
	var receipt, upload *releaseStep
	sourceCheckout := false
	baselineHistory := false
	lintContext := false
	for i, step := range job.Steps {
		if step.ID != "" {
			if _, duplicate := ids[step.ID]; duplicate {
				return fmt.Errorf("%s repeats step id %s", label, step.ID)
			}
			ids[step.ID] = step
		}
		if step.Name == "Capture PR completeness receipt" {
			receipt = &job.Steps[i]
		}
		if step.Name == "Upload PR completeness receipt" {
			upload = &job.Steps[i]
		}
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			sourceCheckout = step.With["fetch-depth"] == receiptCheckoutDepth(label)
		}
		if step.Name == "Prepare complexity guard history" &&
			step.Env["WAZA_COMPLEXITY_BASE"] == goComplexityBase &&
			strings.Contains(step.Run, `test -n "$WAZA_COMPLEXITY_BASE"`) &&
			strings.Contains(step.Run, `git fetch --no-tags origin "main:refs/remotes/origin/main"`) &&
			strings.Contains(step.Run, `git fetch --no-tags origin "$WAZA_COMPLEXITY_BASE"`) {
			baselineHistory = true
		}
		if step.Name == "Verify configuration and run golangci-lint" &&
			step.Env["WAZA_COMPLEXITY_BASE"] == goComplexityBase {
			lintContext = true
		}
	}
	if label == "lint" {
		if !sourceCheckout || !baselineHistory || !lintContext {
			return fmt.Errorf("%s must fetch full history and pass the authoritative complexity guard base", label)
		}
	} else if !sourceCheckout {
		return fmt.Errorf("%s must fetch both merge parents", label)
	}
	for _, contract := range contracts {
		for _, id := range goReceiptSteps[contract] {
			step, ok := ids[id]
			if !ok {
				return fmt.Errorf("%s lacks receipt step %s", label, id)
			}
			if step.ContinueOnError {
				return fmt.Errorf("%s receipt step %s cannot mask failure", label, id)
			}
		}
	}
	record := ids["checkout"]
	if record.If != guard || record.Run != `echo "commit=$(git rev-parse HEAD)" >> "$GITHUB_OUTPUT"` {
		return fmt.Errorf("%s must record the tested checkout only for completeness callers", label)
	}
	if receipt == nil || upload == nil || job.Steps[len(job.Steps)-1].Name != upload.Name ||
		receipt.ID != "receipt" || receipt.If != "always() && "+guard || receipt.ContinueOnError ||
		receipt.Env["WAZA_COMPLETENESS_STEPS"] != "${{ toJSON(steps) }}" ||
		!strings.Contains(receipt.Run, `pr-completeness.cjs receipt \`+"\n"+`  "$receipt_dir/plan.json" go "`+unit+`"`) {
		return fmt.Errorf("%s must capture its go/%s receipt after every step", label, unit)
	}
	if upload.If != "always() && steps.receipt.outcome == 'success'" ||
		upload.With["name"] != "${{ steps.receipt.outputs.artifact_name }}" ||
		upload.With["if-no-files-found"] != "error" {
		return fmt.Errorf("%s must upload its exact receipt", label)
	}
	return checkGoReceiptStepInspection(receipt.Run, label, unit)
}

func checkGoReceiptStepInspection(run, label, unit string) error {
	check := `pr-completeness.cjs check-steps \` + "\n" + `  "$receipt_dir/plan.json" go "` + unit + `"`
	if !strings.Contains(run, check) ||
		strings.Index(run, "pr-completeness.cjs check-steps") >= strings.Index(run, "pr-completeness.cjs receipt") {
		return fmt.Errorf("%s must inspect required step outcomes before capturing its receipt", label)
	}
	return nil
}

func checkGoPlanCall(condition, uses, tier string) error {
	if condition != goCompletenessEvent+" && "+goValidationIf ||
		uses != "./.github/workflows/pr-completeness-plan.yml" ||
		tier != "${{ "+goFastTier+" && 'fast' || 'full' }}" {
		return fmt.Errorf("pull requests must determine a source-bound plan")
	}
	return nil
}

func checkGoCompletenessWiring(goCI, native, remaining, windows []byte) error {
	var workflow, shards, remainingShards, windowsShards releaseWorkflow
	for _, document := range []struct {
		source []byte
		target *releaseWorkflow
	}{{goCI, &workflow}, {native, &shards}, {remaining, &remainingShards}, {windows, &windowsShards}} {
		if err := yaml.Unmarshal(document.source, document.target); err != nil {
			return err
		}
	}
	pr := goCompletenessEvent
	matrixUnit := "${{ matrix.os == 'windows-latest' && 'windows' || 'linux' }}"
	jobs := workflow.Jobs
	for _, check := range []error{
		checkGoReceiptJob(jobs["lint"], "lint", pr, "lint", "lint"),
		checkGoReceiptJob(jobs["build-and-test"], "linux", pr, matrixUnit, "linux", "windows"),
		checkGoReceiptJob(jobs["build-and-test-windows"], "windows", pr, matrixUnit, "linux", "windows"),
		checkGoReceiptJob(jobs["linux-gate"], "linux-gate", pr, "linux-gate", "linux-gate"),
		checkGoReceiptJob(jobs["linux-coverage-merge"], "linux-coverage-merge", pr, "linux-coverage-merge", "linux-coverage-merge"),
		checkGoReceiptJob(shards.Jobs["native"], "native", "inputs.pr_completeness", "native-${{ matrix.shard }}", "native"),
		checkGoReceiptJob(remainingShards.Jobs["remaining"], "linux-remaining", "inputs.pr_completeness",
			"linux-remaining-${{ matrix.shard }}", "linux-remaining"),
		checkGoReceiptJob(windowsShards.Jobs["windows-shard"], "windows-shard", "inputs.pr_completeness",
			"windows-${{ matrix.shard }}", "windows-shard"),
		checkGoReceiptJob(jobs["windows-gate"], "windows-gate", pr, "windows-gate", "windows-gate"),
		checkGoReceiptJob(jobs["affected-tests"], "affected", pr, "affected-"+matrixUnit, "affected"),
		checkGoReceiptJob(jobs["linux-fast-gate"], "linux-fast-gate", pr, "linux-fast-gate", "fast-gate"),
		checkGoReceiptJob(jobs["windows-fast-gate"], "windows-fast-gate", pr, "windows-fast-gate", "fast-gate"),
	} {
		if check != nil {
			return check
		}
	}
	for _, caller := range []string{"native-test-shards", "linux-remaining-shards", "windows-test-shards"} {
		if jobs[caller].With["pr_completeness"] != "${{ "+goCompletenessEvent+" }}" {
			return fmt.Errorf("%s must capture receipts for pull requests", caller)
		}
	}
	if err := checkGoPlanCall(jobs["pr-scope"].If, jobs["pr-scope"].Uses, jobs["pr-scope"].With["tier"]); err != nil {
		return err
	}
	plan := "${{ needs.pr-scope.outputs.plan_artifact }}"
	callers := map[string]string{
		"dashboard": "web-ci.yml", "documentation": "site-ci.yml", "assurance": "grader-assurance-ci.yml",
		"container": "docker-ci.yml", "tools": "squad-tools-ci.yml", "runtime": "evidence-judge-ci.yml",
	}
	for job, file := range callers {
		caller := jobs[job]
		if caller.Uses != "./.github/workflows/"+file || !slices.Equal(caller.Needs, []string{"pr-scope"}) ||
			caller.With["pr_completeness_plan"] != plan || !strings.HasPrefix(caller.If, "needs.pr-scope.outputs.") {
			return fmt.Errorf("%s must run %s only when the plan selects it", job, file)
		}
	}
	completeness := jobs["completeness"]
	required := []string{"pr-scope", "lint", "build-and-test", "build-and-test-windows", "windows-test-shards", "windows-gate",
		"native-test-shards", "linux-remaining-shards", "linux-coverage-merge", "linux-gate",
		"affected-tests", "linux-fast-gate", "windows-fast-gate"}
	for job := range callers {
		required = append(required, job)
	}
	for _, job := range required {
		if !slices.Contains(completeness.Needs, job) {
			return fmt.Errorf("completeness must wait for %s", job)
		}
	}
	if completeness.If != "${{ always() && "+pr+" && "+goValidationIf+" }}" ||
		completeness.Uses != "./.github/workflows/pr-completeness-admission.yml" ||
		completeness.With["pr_completeness_plan"] != plan ||
		completeness.With["dependency_results"] != "${{ toJSON(needs) }}" {
		return fmt.Errorf("completeness must always admit every dependency result for pull requests")
	}
	return nil
}

func TestGoCompletenessReceiptWiring(t *testing.T) {
	read := func(file string) string {
		source, err := os.ReadFile(filepath.Join("..", "workflows", file))
		if err != nil {
			t.Fatal(err)
		}
		return string(normalizeWorkflowLineEndings(source))
	}
	goCI, native, remaining := read("go-ci.yml"), read("go-native-shards.yml"), read("go-remaining-shards.yml")
	windows := read("go-windows-shards.yml")
	if err := checkGoCompletenessWiring([]byte(goCI), []byte(native), []byte(remaining), []byte(windows)); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []struct {
		native, remaining, windows bool
		old, replacement           string
	}{
		{old: "        id: lint_controls\n"},
		{old: "          fetch-depth: 0\n\n      - name: Prepare complexity guard history", replacement: "          fetch-depth: 2\n\n      - name: Prepare complexity guard history"},
		{old: "      - name: Prepare complexity guard history\n"},
		{old: "          WAZA_COMPLEXITY_BASE: " + goComplexityBase, replacement: "          WAZA_COMPLEXITY_BASE: ${{ github.sha }}"},
		{old: "github.event.pull_request.base.sha || github.event.merge_group.base_sha ||", replacement: "github.event.pull_request.base.sha ||"},
		{old: "        id: affected_tests\n"},
		{old: "        id: select\n"},
		{old: "      affected-tests, linux-fast-gate, windows-fast-gate,", replacement: "      affected-tests,"},
		{old: "      tier: ${{ " + goFastTier + " && 'fast' || 'full' }}", replacement: "      tier: fast"},
		{old: `go "linux-fast-gate"`, replacement: `go "linux-gate"`},
		{old: `git fetch --no-tags origin "$WAZA_COMPLEXITY_BASE"`},
		{old: `git fetch --no-tags origin "main:refs/remotes/origin/main"`},
		{old: `test -n "$WAZA_COMPLEXITY_BASE"`},
		{old: "          fetch-depth: 2", replacement: "          fetch-depth: 0"},
		{old: "        id: integration\n"},
		{old: "        id: requirements\n"},
		{native: true, old: "        id: native_tests\n"},
		{windows: true, old: "        id: windows_tests\n"},
		{windows: true, old: "        id: receipt\n", replacement: "        id: receipt\n        continue-on-error: true\n"},
		{old: "        id: shard_controls\n"},
		{old: "      native-test-shards, linux-remaining-shards,", replacement: "      native-test-shards,"},
		{old: "build-and-test-windows, windows-test-shards, windows-gate,", replacement: "build-and-test-windows,"},
		{native: true, old: "        if: always() && inputs.pr_completeness\n", replacement: "        if: inputs.pr_completeness\n"},
		{old: "if: always() && " + goCompletenessEvent + "\n        id: receipt", replacement: "if: " + goCompletenessEvent + "\n        id: receipt"},
		{old: "      pr_completeness: ${{ " + goCompletenessEvent + " }}", replacement: "      pr_completeness: ${{ github.event_name == 'pull_request' }}"},
		{old: "      dependency_results: ${{ toJSON(needs) }}", replacement: "      dependency_results: '{}'"},
		{old: "      dashboard, documentation,", replacement: "      documentation,"},
		{old: "if: ${{ always() && " + goCompletenessEvent + " && " + goValidationIf + " }}", replacement: "if: ${{ always() && github.event_name == 'pull_request' && " + goValidationIf + " }}"},
		{old: "    if: " + goCompletenessEvent + " && " + goValidationIf + "\n", replacement: "    if: github.event_name == 'pull_request' && " + goValidationIf + "\n"},
		{old: "        id: receipt\n", replacement: "        id: receipt\n        continue-on-error: true\n"},
		{native: true, old: "        id: receipt\n", replacement: "        id: receipt\n        continue-on-error: true\n"},
		{remaining: true, old: "        id: receipt\n", replacement: "        id: receipt\n        continue-on-error: true\n"},
		{remaining: true, old: "        id: remaining_tests\n"},
		{old: "    uses: ./.github/workflows/docker-ci.yml\n    with:\n      pr_completeness_plan: ${{ needs.pr-scope.outputs.plan_artifact }}", replacement: "    uses: ./.github/workflows/docker-ci.yml"},
		{old: `"$receipt_dir/plan.json" go "lint"`, replacement: `"$receipt_dir/plan.json" go "linux"`},
		{old: "pr-completeness.cjs check-steps", replacement: "true # receipt step outcomes not inspected"},
	} {
		source := &goCI
		if mutation.native {
			source = &native
		} else if mutation.remaining {
			source = &remaining
		} else if mutation.windows {
			source = &windows
		}
		mutated := strings.Replace(*source, mutation.old, mutation.replacement, 1)
		if mutated == *source {
			t.Fatalf("mutation did not change workflow: %q", mutation.old)
		}
		g, n, r, w := goCI, native, remaining, windows
		if mutation.native {
			n = mutated
		} else if mutation.remaining {
			r = mutated
		} else if mutation.windows {
			w = mutated
		} else {
			g = mutated
		}
		if checkGoCompletenessWiring([]byte(g), []byte(n), []byte(r), []byte(w)) == nil {
			t.Fatalf("mutation was admitted: %q", mutation.old)
		}
	}
}
