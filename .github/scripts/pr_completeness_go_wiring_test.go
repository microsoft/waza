package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var goReceiptSteps = map[string][]string{
	"lint":                 {"checkout", "lint_controls", "workflow_controls", "deck", "lint"},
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

func checkGoReceiptJob(job releaseJob, label, guard, unit string, contracts ...string) error {
	ids := map[string]releaseStep{}
	var receipt, upload *releaseStep
	sourceCheckout := false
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
			sourceCheckout = step.With["fetch-depth"] == "2"
		}
	}
	if !sourceCheckout {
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

func checkLintPlatform(job releaseJob) error {
	var shallowCheckout, base, invocation bool
	for _, step := range job.Steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			shallowCheckout = step.With["fetch-depth"] == "2"
		}
		base = base || complexityBaseHistory(step)
		if step.Name == "Verify configuration and run golangci-lint" {
			invocation = lintPlatformInvocation(step)
		}
	}
	if !shallowCheckout || !base || !invocation {
		return fmt.Errorf("lint workers must use a shallow checkout and lint their target against the authoritative complexity base")
	}
	return nil
}

func lintPlatformInvocation(step releaseStep) bool {
	return step.ID == "lint" && step.If == "" && !step.ContinueOnError &&
		step.Env["WAZA_COMPLEXITY_BASE"] == "${{ steps.complexity_base.outputs.base }}" &&
		step.Env["LINT_TARGET"] == "${{ matrix.target }}" &&
		step.Run == `bash .github/scripts/lint.sh "$LINT_TARGET"
echo "$LINT_TARGET=$GITHUB_RUN_ATTEMPT" >> "$GITHUB_OUTPUT"
`
}

// complexityBaseHistory requires the lint guard base to be fetched and, for
// pull requests, replaced by the first parent of the tested merge.
func complexityBaseHistory(step releaseStep) bool {
	if step.Name != "Prepare complexity guard history" || step.ID != "complexity_base" || step.TimeoutMinutes != 2 ||
		step.If != "" || step.ContinueOnError ||
		step.Env["WAZA_COMPLEXITY_BASE"] != "${{ github.event.pull_request.base.sha || github.event.merge_group.base_sha || github.event.before || 'refs/remotes/origin/main' }}" {
		return false
	}
	for _, required := range []string{
		`test -n "$WAZA_COMPLEXITY_BASE"`,
		`timeout --kill-after=5s 45s git fetch --no-tags --no-recurse-submodules "$@"`,
		`fetch_base --unshallow --filter=blob:none origin "$tested_base"`,
		`fetch_base --depth=1 origin "main:refs/remotes/origin/main"`,
		`fetch_base --depth=1 origin "$WAZA_COMPLEXITY_BASE"`,
		`tested_base="$(git rev-parse HEAD^1)"`,
		"\n  " + `git merge-base --is-ancestor "$WAZA_COMPLEXITY_BASE" "$tested_base"` + "\n",
		`echo "base=$WAZA_COMPLEXITY_BASE" >> "$GITHUB_OUTPUT"`,
	} {
		if !strings.Contains(step.Run, required) {
			return false
		}
	}
	return true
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
		return fmt.Errorf("pull requests and merge groups must determine a source-bound plan")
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
		checkLintPlatform(jobs["lint-platform"]),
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
		checkGoReceiptJob(jobs["fast-gate"], "fast-gate", pr, matrixUnit+"-fast-gate", "fast-gate"),
	} {
		if check != nil {
			return check
		}
	}
	for _, caller := range []string{"native-test-shards", "linux-remaining-shards", "windows-test-shards"} {
		if jobs[caller].With["pr_completeness"] != "${{ "+goCompletenessEvent+" }}" {
			return fmt.Errorf("%s must capture receipts for pull requests and merge groups", caller)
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
		"affected-tests", "fast-gate"}
	for job := range callers {
		required = append(required, job)
	}
	for _, job := range required {
		if !slices.Contains(completeness.Needs, job) {
			return fmt.Errorf("completeness must wait for %s", job)
		}
	}
	if err := checkFastGate(goCI); err != nil {
		return err
	}
	return checkGoCompletenessCall(completeness, pr, plan)
}

func checkGoCompletenessCall(completeness releaseJob, pr, plan string) error {
	if completeness.If != "${{ "+goNotCancelled+" && "+pr+" && "+goValidationIf+" }}" ||
		completeness.Uses != "./.github/workflows/pr-completeness-admission.yml" ||
		completeness.With["pr_completeness_plan"] != plan ||
		completeness.With["dependency_results"] != "${{ toJSON(needs) }}" ||
		completeness.With["check_name"] != "${{ "+goFastTier+" && 'PR completeness (fast)' || 'PR completeness' }}" {
		return fmt.Errorf("completeness must always admit every dependency result for pull requests and merge groups under a tier-specific name")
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
	for _, mutation := range []struct{ job, next, old, replacement string }{
		{"affected-tests", "fast-gate", "        id: affected_tests\n", ""},
		{"affected-tests", "fast-gate", "if: always() && " + goCompletenessEvent + "\n        id: receipt", "if: " + goCompletenessEvent + "\n        id: receipt"},
		{"fast-gate", "lint", "        id: requirements\n", ""},
		{"fast-gate", "lint", "if: always() && " + goCompletenessEvent + "\n        id: receipt", "if: " + goCompletenessEvent + "\n        id: receipt"},
		{"affected-tests", "fast-gate", "    needs: [pr-scope, fixture-eol]", "    needs: []"},
		{"affected-tests", "fast-gate", "    if: " + goFastTier + " && " + goValidationIf, "    if: " + goValidationIf},
		{"affected-tests", "fast-gate", "        os: [ubuntu-latest, windows-latest]", "        os: [ubuntu-latest]"},
	} {
		mutated := mutateGoJob(t, goCI, mutation.job, mutation.next, mutation.old, mutation.replacement)
		if err := checkGoCompletenessWiring([]byte(mutated), []byte(native), []byte(remaining), []byte(windows)); err == nil {
			t.Fatalf("%s mutation was admitted: %q", mutation.job, mutation.old)
		}
	}
	for _, mutation := range []struct {
		native, remaining, windows bool
		old, replacement           string
	}{
		{old: "        id: lint_controls\n"},
		{old: "          fetch-depth: 2\n\n      - name: Prepare complexity guard history", replacement: "          fetch-depth: 0\n\n      - name: Prepare complexity guard history"},
		{old: "      - name: Prepare complexity guard history\n"},
		{old: "          WAZA_COMPLEXITY_BASE: ${{ github.event.pull_request.base.sha || github.event.merge_group.base_sha || github.event.before || 'refs/remotes/origin/main' }}", replacement: "          WAZA_COMPLEXITY_BASE: ${{ github.sha }}"},
		{old: " || github.event.merge_group.base_sha"},
		{old: "      affected-tests, fast-gate,", replacement: "      affected-tests,"},
		{old: "      tier: ${{ " + goFastTier + " && 'fast' || 'full' }}", replacement: "      tier: fast"},
		{old: `fetch_base --depth=1 origin "$WAZA_COMPLEXITY_BASE"`},
		{old: `fetch_base --depth=1 origin "main:refs/remotes/origin/main"`},
		{old: `test -n "$WAZA_COMPLEXITY_BASE"`},
		{old: "        id: complexity_base\n"},
		{old: `tested_base="$(git rev-parse HEAD^1)"`, replacement: `tested_base="$WAZA_COMPLEXITY_BASE"`},
		{old: `    git merge-base --is-ancestor "$WAZA_COMPLEXITY_BASE" "$tested_base"`},
		{old: "          WAZA_COMPLEXITY_BASE: ${{ steps.complexity_base.outputs.base }}", replacement: "          WAZA_COMPLEXITY_BASE: ${{ github.event.pull_request.base.sha || github.event.merge_group.base_sha || github.event.before || 'refs/remotes/origin/main' }}"},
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
		{old: "if: always() && " + goCompletenessEvent + "\n        id: receipt", replacement: "if: always() && github.event_name == 'pull_request'\n        id: receipt"},
		{old: "        if: " + goCompletenessEvent + "\n        id: checkout", replacement: "        if: github.event_name == 'pull_request'\n        id: checkout"},
		{old: "      pr_completeness: ${{ " + goCompletenessEvent + " }}", replacement: "      pr_completeness: false"},
		{old: "      pr_completeness: ${{ " + goCompletenessEvent + " }}", replacement: "      pr_completeness: ${{ github.event_name == 'pull_request' }}"},
		{old: "      dependency_results: ${{ toJSON(needs) }}", replacement: "      dependency_results: '{}'"},
		{old: "&& 'PR completeness (fast)' ||", replacement: "&& 'PR completeness' ||"},
		{old: "      dashboard, documentation,", replacement: "      documentation,"},
		{old: "if: ${{ " + goNotCancelled + " && " + goCompletenessEvent + " && " + goValidationIf + " }}", replacement: "if: ${{ " + goNotCancelled + " && " + goCompletenessEvent + " }}"},
		{old: "if: ${{ " + goNotCancelled + " && " + goCompletenessEvent + " && " + goValidationIf + " }}", replacement: "if: ${{ " + goNotCancelled + " && github.event_name == 'pull_request' && " + goValidationIf + " }}"},
		{old: "    if: " + goCompletenessEvent + " && " + goValidationIf + "\n", replacement: "    if: " + goCompletenessEvent + "\n"},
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

func mutateGoJob(t *testing.T, source, job, next, old, replacement string) string {
	t.Helper()
	start := strings.Index(source, "  "+job+":\n")
	end := strings.Index(source, "  "+next+":\n")
	if start < 0 || end <= start || !strings.Contains(source[start:end], old) {
		t.Fatalf("%s mutation anchor missing: %q", job, old)
	}
	return source[:start] + strings.Replace(source[start:end], old, replacement, 1) + source[end:]
}

// TestGoLintComplexityBaseUsesTestedMerge runs the production base step on a
// merge GitHub built on a newer base than the payload: the guard must compare
// against the tested base, never the lagging payload base.
func TestGoLintComplexityBaseUsesTestedMerge(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(normalizeWorkflowLineEndings(source), &workflow); err != nil {
		t.Fatal(err)
	}
	script := ""
	for _, step := range workflow.Jobs["lint-platform"].Steps {
		if step.ID == "complexity_base" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("lint must resolve its complexity base in a complexity_base step")
	}
	origin := t.TempDir()
	git := lintFixtureGit(t, origin)
	git("init", "-q")
	git("config", "core.autocrlf", "false")
	git("config", "uploadpack.allowAnySHA1InWant", "true")
	git("config", "uploadpack.allowFilter", "true")
	if err := os.WriteFile(filepath.Join(origin, "baseline"), []byte("payload bytes\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "baseline")
	git("commit", "-qm", "payload base")
	payload := git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(origin, "baseline"), []byte("tested bytes\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("commit", "-qam", "tested base")
	tested := git("rev-parse", "HEAD")
	head := git("commit-tree", "-p", payload, "-m", "head", payload+"^{tree}")
	git("update-ref", "refs/heads/main", tested)
	merge := git("commit-tree", "-p", tested, "-p", head, "-m", "merge", tested+"^{tree}")
	git("update-ref", "refs/pull/1/merge", merge)
	for _, control := range []struct {
		name, event, base, commit, blob string
		failures, fetches               int
	}{
		{"lagged PR", "pull_request", payload, tested, "tested bytes", 0, 1},
		{"current PR", "pull_request", tested, tested, "tested bytes", 0, 0},
		{"wrong PR base", "pull_request", head, "", "", 0, 1},
		{"push with retry", "push", payload, payload, "payload bytes", 1, 2},
		{"retry exhausted", "push", payload, "", "", 2, 2},
		{"merge group", "merge_group", payload, payload, "payload bytes", 0, 1},
		{"fallback main", "push", "refs/remotes/origin/main", "refs/remotes/origin/main", "tested bytes", 0, 1},
	} {
		t.Run(control.name, func(t *testing.T) {
			repo := t.TempDir()
			git := lintFixtureGit(t, repo)
			git("init", "-q")
			git("remote", "add", "origin", filepath.ToSlash(origin))
			git("fetch", "--no-tags", "--depth=2", "origin", "refs/pull/1/merge")
			git("checkout", "-q", "--detach", "FETCH_HEAD")
			if git("rev-parse", "--is-shallow-repository") != "true" || git("rev-parse", "HEAD^1") != tested {
				t.Fatal("fixture must start at the shallow tested merge with its first parent")
			}
			got, fetches := runLintBaseStep(t, repo, script, control.event, control.base, control.failures)
			if got != control.commit || fetches != control.fetches {
				t.Fatalf("resolved %q with %d attempts; want %q with %d attempts", got, fetches, control.commit, control.fetches)
			}
			if got != "" && git("show", got+":baseline") != control.blob {
				t.Fatalf("resolved base %q did not contain the expected snapshot", got)
			}
		})
	}
}

func lintFixtureGit(t *testing.T, repo string) func(...string) string {
	t.Helper()
	return func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
}

func runLintBaseStep(t *testing.T, repo, script, event, base string, failures int) (string, int) {
	t.Helper()
	const observe = `
attempts=0
timeout() {
  attempts=$((attempts + 1))
  echo fetch >> "$GITHUB_OUTPUT.attempts"
  if [ "$attempts" -le "$FAILURES" ]; then return 124; fi
  command timeout "$@"
}
`
	output := filepath.Join(t.TempDir(), "output")
	cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", observe+script)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "BASH_ENV=", "GITHUB_EVENT_NAME="+event, "WAZA_COMPLEXITY_BASE="+base,
		"GITHUB_OUTPUT="+output, fmt.Sprintf("FAILURES=%d", failures))
	combined, runErr := cmd.CombinedOutput()
	attempts, err := os.ReadFile(output + ".attempts")
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	recorded, err := os.ReadFile(output)
	if runErr != nil && os.IsNotExist(err) {
		t.Logf("base step failed: %v: %s", runErr, combined)
		return "", strings.Count(string(attempts), "fetch")
	}
	if runErr != nil || err != nil || !strings.HasPrefix(string(recorded), "base=") {
		t.Fatalf("invalid base step result %q: %v / %v: %s", recorded, runErr, err, combined)
	}
	return strings.TrimSpace(strings.TrimPrefix(string(recorded), "base=")), strings.Count(string(attempts), "fetch")
}
