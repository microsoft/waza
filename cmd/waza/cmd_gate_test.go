package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/models"
)

// makeOutcome builds a minimal EvaluationOutcome with the given per-task
// statuses and an explicit success rate, suitable for gate-level tests.
func makeOutcome(successRate float64, tasks []models.TestOutcome) *models.EvaluationOutcome {
	o := &models.EvaluationOutcome{
		TestOutcomes: tasks,
	}
	o.Digest.SuccessRate = successRate
	o.Digest.TotalTests = len(tasks)
	for _, t := range tasks {
		switch t.Status {
		case models.StatusPassed:
			o.Digest.Succeeded++
		case models.StatusFailed:
			o.Digest.Failed++
		}
	}
	return o
}

func writeOutcomeFile(t *testing.T, dir, name string, o *models.EvaluationOutcome) string {
	t.Helper()
	p := filepath.Join(dir, name)
	data, err := json.Marshal(o)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(p, data, 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return p
}

func defaultOpts(baseline, current string) *gateOptions {
	return &gateOptions{
		baselinePath:     baseline,
		currentPath:      current,
		maxRegressionPct: 0,
		goldenMustPass:   true,
		onNewTasks:       gatePolicyAllow,
		onRemovedTasks:   gatePolicyWarn,
		onTaskRegression: gatePolicyAllow,
		onIncomparable:   gatePolicyWarn,
		format:           gateFormatJSON,
	}
}

func TestGate_PassWhenNoRegression(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "t1", Status: models.StatusPassed},
		{TestID: "t2", Status: models.StatusPassed},
	})
	curr := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "t1", Status: models.StatusPassed},
		{TestID: "t2", Status: models.StatusPassed},
	})
	bp := writeOutcomeFile(t, dir, "baseline.json", base)
	cp := writeOutcomeFile(t, dir, "current.json", curr)

	var buf bytes.Buffer
	err := runGate(&buf, defaultOpts(bp, cp))
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	var r GateReport
	if err := json.Unmarshal(buf.Bytes(), &r); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if r.ExitCode != GateExitPass {
		t.Errorf("expected exit %d, got %d (outcome=%s)", GateExitPass, r.ExitCode, r.Outcome)
	}
}

func TestGate_RegressionExceedsThreshold(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.95, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}})
	curr := makeOutcome(0.80, []models.TestOutcome{{TestID: "t1", Status: models.StatusFailed}})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	var buf bytes.Buffer
	err := runGate(&buf, defaultOpts(bp, cp))
	if err == nil {
		t.Fatalf("expected non-nil error")
	}
	var ec *ExitCodeError
	if !errors.As(err, &ec) {
		t.Fatalf("expected ExitCodeError, got %T", err)
	}
	if ec.Code != GateExitRegression {
		t.Errorf("expected exit %d, got %d", GateExitRegression, ec.Code)
	}
}

func TestGate_RegressionWithinThresholdPasses(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.95, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}})
	curr := makeOutcome(0.92, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	// Default --max-regression-pct is 0, so we must explicitly allow the 3pp drop.
	opts := defaultOpts(bp, cp)
	opts.maxRegressionPct = 5.0

	var buf bytes.Buffer
	if err := runGate(&buf, opts); err != nil {
		t.Fatalf("expected pass, got %v", err)
	}
}

func TestGate_DefaultZeroThresholdFailsAnyRegression(t *testing.T) {
	// With the default --max-regression-pct=0, even a 3pp drop in pass rate
	// must trigger a regression exit (code 1).
	dir := t.TempDir()
	base := makeOutcome(0.95, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}})
	curr := makeOutcome(0.92, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	var buf bytes.Buffer
	err := runGate(&buf, defaultOpts(bp, cp))
	var ec *ExitCodeError
	if !errors.As(err, &ec) {
		t.Fatalf("expected ExitCodeError for regression, got %v", err)
	}
	if ec.Code != GateExitRegression {
		t.Errorf("expected exit %d, got %d", GateExitRegression, ec.Code)
	}
}

func TestGate_GoldenFailureTakesPrecedenceOverRegression(t *testing.T) {
	dir := t.TempDir()
	// Big regression AND a golden failure. Golden must win (exit 2).
	base := makeOutcome(0.95, []models.TestOutcome{
		{TestID: "g1", Golden: true, Status: models.StatusPassed},
	})
	curr := makeOutcome(0.50, []models.TestOutcome{
		{TestID: "g1", Golden: true, Status: models.StatusFailed},
	})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	var buf bytes.Buffer
	err := runGate(&buf, defaultOpts(bp, cp))
	var ec *ExitCodeError
	if !errors.As(err, &ec) {
		t.Fatalf("expected ExitCodeError, got %v", err)
	}
	if ec.Code != GateExitGoldenFailure {
		t.Errorf("expected exit %d (golden), got %d", GateExitGoldenFailure, ec.Code)
	}
}

func TestGate_GoldenMustPassFalseAllowsGoldenFailure(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "g1", Golden: true, Status: models.StatusPassed},
	})
	curr := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "g1", Golden: true, Status: models.StatusFailed},
	})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	opts := defaultOpts(bp, cp)
	opts.goldenMustPass = false
	var buf bytes.Buffer
	if err := runGate(&buf, opts); err != nil {
		t.Fatalf("expected pass (golden disabled), got %v", err)
	}
}

func TestGate_GoldenDetectedFromBaselineEvenIfMissingInCurrent(t *testing.T) {
	// If the baseline declares a task golden but the current results.json
	// was produced from an older YAML missing the flag, the gate should
	// still enforce it. This is the "conservative once-golden-always-golden"
	// behavior documented in cmd_gate.go.
	dir := t.TempDir()
	base := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "g1", Golden: true, Status: models.StatusPassed},
	})
	curr := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "g1", Golden: false, Status: models.StatusFailed},
	})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	var buf bytes.Buffer
	err := runGate(&buf, defaultOpts(bp, cp))
	var ec *ExitCodeError
	if !errors.As(err, &ec) || ec.Code != GateExitGoldenFailure {
		t.Fatalf("expected golden failure exit %d, got %v", GateExitGoldenFailure, err)
	}
}

func TestGate_NewTasksPolicyFailFails(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.90, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}})
	curr := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "t1", Status: models.StatusPassed},
		{TestID: "t2", Status: models.StatusPassed},
	})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	opts := defaultOpts(bp, cp)
	opts.onNewTasks = gatePolicyFail
	var buf bytes.Buffer
	err := runGate(&buf, opts)
	var ec *ExitCodeError
	if !errors.As(err, &ec) || ec.Code != GateExitRegression {
		t.Fatalf("expected regression exit %d for new-task fail policy, got %v", GateExitRegression, err)
	}

	var r GateReport
	_ = json.Unmarshal(buf.Bytes(), &r)
	if len(r.NewTasks) != 1 || r.NewTasks[0] != "t2" {
		t.Errorf("expected new task t2, got %v", r.NewTasks)
	}
}

func TestGate_NewTasksPolicyWarn(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.90, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}})
	curr := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "t1", Status: models.StatusPassed},
		{TestID: "t2", Status: models.StatusPassed},
	})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	opts := defaultOpts(bp, cp)
	opts.onNewTasks = gatePolicyWarn
	var buf bytes.Buffer
	if err := runGate(&buf, opts); err != nil {
		t.Fatalf("expected pass with warn, got %v", err)
	}
	var r GateReport
	_ = json.Unmarshal(buf.Bytes(), &r)
	if len(r.Warnings) == 0 {
		t.Errorf("expected at least one warning, got none")
	}
}

func TestGate_RemovedTasksPolicyFail(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "t1", Status: models.StatusPassed},
		{TestID: "t2", Status: models.StatusPassed},
	})
	curr := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "t1", Status: models.StatusPassed},
	})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	opts := defaultOpts(bp, cp)
	opts.onRemovedTasks = gatePolicyFail
	var buf bytes.Buffer
	err := runGate(&buf, opts)
	var ec *ExitCodeError
	if !errors.As(err, &ec) || ec.Code != GateExitRegression {
		t.Fatalf("expected regression exit, got %v", err)
	}
}

func TestGate_ConfigErrors(t *testing.T) {
	valid := func(mutate func(*gateOptions)) *gateOptions {
		opts := defaultOpts("a", "b")
		opts.format = gateFormatHuman
		mutate(opts)
		return opts
	}
	cases := map[string]*gateOptions{
		"missing baseline":           valid(func(o *gateOptions) { o.baselinePath = "" }),
		"missing current":            valid(func(o *gateOptions) { o.currentPath = "" }),
		"bad new policy":             valid(func(o *gateOptions) { o.onNewTasks = "bogus" }),
		"bad remove policy":          valid(func(o *gateOptions) { o.onRemovedTasks = "bogus" }),
		"bad task-regression policy": valid(func(o *gateOptions) { o.onTaskRegression = "bogus" }),
		"bad incomparable policy":    valid(func(o *gateOptions) { o.onIncomparable = "bogus" }),
		"bad format":                 valid(func(o *gateOptions) { o.format = "xml" }),
		"negative pct":               valid(func(o *gateOptions) { o.maxRegressionPct = -1 }),
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			err := runGate(&buf, opts)
			var ec *ExitCodeError
			if !errors.As(err, &ec) || ec.Code != GateExitConfigError {
				t.Fatalf("expected config error exit %d, got %v", GateExitConfigError, err)
			}
			if !strings.Contains(err.Error(), map[string]string{
				"bad task-regression policy": "--on-task-regression",
				"bad incomparable policy":    "--on-incomparable",
			}[name]) {
				t.Fatalf("error %q does not name the invalid flag", err)
			}
		})
	}
}

func TestGate_ConfigErrorOnUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	bp := filepath.Join(dir, "does-not-exist.json")
	cp := filepath.Join(dir, "also-missing.json")
	var buf bytes.Buffer
	err := runGate(&buf, defaultOpts(bp, cp))
	var ec *ExitCodeError
	if !errors.As(err, &ec) || ec.Code != GateExitConfigError {
		t.Fatalf("expected config error exit %d, got %v", GateExitConfigError, err)
	}
}

func TestGate_FormatGitHubActionsEmitsAnnotations(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.95, []models.TestOutcome{
		{TestID: "g1", Golden: true, Status: models.StatusPassed},
	})
	curr := makeOutcome(0.50, []models.TestOutcome{
		{TestID: "g1", Golden: true, Status: models.StatusFailed},
	})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	summaryFile := filepath.Join(dir, "step-summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summaryFile)

	opts := defaultOpts(bp, cp)
	opts.format = gateFormatGitHubActions
	var buf bytes.Buffer
	_ = runGate(&buf, opts) // error is expected; we want the output side-effects

	got := buf.String()
	if !strings.Contains(got, "::error title=Waza regression::") {
		t.Errorf("expected regression annotation, got:\n%s", got)
	}
	if !strings.Contains(got, "::error title=Golden task failed::") {
		t.Errorf("expected golden annotation, got:\n%s", got)
	}

	sum, err := os.ReadFile(summaryFile)
	if err != nil {
		t.Fatalf("step summary file not written: %v", err)
	}
	if !strings.Contains(string(sum), "Waza regression gate") {
		t.Errorf("expected markdown summary in step summary file, got:\n%s", sum)
	}
}

func TestGate_FormatMarkdownAndHuman(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.90, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}})
	curr := makeOutcome(0.90, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	t.Run("markdown", func(t *testing.T) {
		opts := defaultOpts(bp, cp)
		opts.format = gateFormatMarkdown
		var buf bytes.Buffer
		if err := runGate(&buf, opts); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !strings.Contains(buf.String(), "Waza regression gate") {
			t.Errorf("missing markdown header: %s", buf.String())
		}
	})

	t.Run("human", func(t *testing.T) {
		opts := defaultOpts(bp, cp)
		opts.format = gateFormatHuman
		var buf bytes.Buffer
		if err := runGate(&buf, opts); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !strings.Contains(buf.String(), "REGRESSION GATE") {
			t.Errorf("missing human header: %s", buf.String())
		}
	})
}

func TestGate_ReportFieldsForJSON(t *testing.T) {
	dir := t.TempDir()
	base := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "t1", Status: models.StatusPassed},
		{TestID: "drop", Status: models.StatusPassed},
	})
	curr := makeOutcome(0.85, []models.TestOutcome{
		{TestID: "t1", Status: models.StatusPassed},
		{TestID: "new", Status: models.StatusPassed},
	})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	opts := defaultOpts(bp, cp)
	opts.onNewTasks = gatePolicyWarn
	opts.onRemovedTasks = gatePolicyWarn
	var buf bytes.Buffer
	_ = runGate(&buf, opts)

	var r GateReport
	if err := json.Unmarshal(buf.Bytes(), &r); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(r.NewTasks) != 1 || r.NewTasks[0] != "new" {
		t.Errorf("expected new=[new], got %v", r.NewTasks)
	}
	if len(r.RemovedTasks) != 1 || r.RemovedTasks[0] != "drop" {
		t.Errorf("expected removed=[drop], got %v", r.RemovedTasks)
	}
	if r.PassRateDelta >= 0 {
		t.Errorf("expected negative pass-rate delta, got %v", r.PassRateDelta)
	}
	if r.RegressionPct <= 0 {
		t.Errorf("expected positive regression pct, got %v", r.RegressionPct)
	}
}

func TestGate_FormatGitHubActionsDemotesGoldenWhenPolicyRelaxed(t *testing.T) {
	// With --golden-must-pass=false, a golden task failure is non-blocking,
	// so the GitHub Actions formatter must emit ::warning:: rather than
	// ::error:: for it — otherwise CI would surface a misleading error.
	dir := t.TempDir()
	base := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "g1", Golden: true, Status: models.StatusPassed},
	})
	curr := makeOutcome(0.90, []models.TestOutcome{
		{TestID: "g1", Golden: true, Status: models.StatusFailed},
	})
	bp := writeOutcomeFile(t, dir, "b.json", base)
	cp := writeOutcomeFile(t, dir, "c.json", curr)

	opts := defaultOpts(bp, cp)
	opts.format = gateFormatGitHubActions
	opts.goldenMustPass = false

	var buf bytes.Buffer
	if err := runGate(&buf, opts); err != nil {
		t.Fatalf("expected pass when golden policy relaxed, got %v", err)
	}
	got := buf.String()
	if !strings.Contains(got, "::warning title=Golden task failed (non-blocking)") {
		t.Errorf("expected warning-level golden annotation, got:\n%s", got)
	}
	if strings.Contains(got, "::error title=Golden task failed::") {
		t.Errorf("did not expect error-level golden annotation when policy relaxed, got:\n%s", got)
	}
}

func TestGoldenYAMLFieldRoundtrip(t *testing.T) {
	// Sanity check that the YAML/JSON tags are wired correctly so a TestCase
	// with `golden: true` is detected and a TestOutcome carries `golden: true`.
	tc := models.TestCase{TestID: "t", Golden: true}
	if !tc.Golden || tc.TestID != "t" {
		t.Fatalf("TestCase fields not set: %+v", tc)
	}
	out, err := json.Marshal(models.TestOutcome{TestID: "t", Golden: true, Status: models.StatusPassed})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(out), `"golden":true`) {
		t.Errorf("expected golden in JSON, got %s", out)
	}
}

// ----- Per-task regressions (#1308) and comparability (#1309) -----

// Frozen output of the gate before per-task regressions and comparability
// existed, for a no-flip input. Used to prove unchanged behavior.
const (
	frozenGateHuman = `======================================================================
 REGRESSION GATE
======================================================================
  baseline: base.json
  current:  cur.json

  pass rate: 50.0% -> 50.0%  (delta +0.0pp, max regression 0.0pp)
  ✓ regression within threshold

  golden tasks: 0 total, all passing


----------------------------------------------------------------------
  outcome: PASS  (exit 0)
======================================================================
`
	frozenGateJSON = `{
  "baseline_file": "base.json",
  "current_file": "cur.json",
  "baseline_pass_rate": 0.5,
  "current_pass_rate": 0.5,
  "pass_rate_delta": 0,
  "max_regression_pct": 0,
  "regression_pct": 0,
  "regression_exceeds_threshold": false,
  "golden_total": 0,
  "golden_must_pass": true,
  "on_new_tasks": "allow",
  "on_removed_tasks": "warn",
  "exit_code": 0,
  "outcome": "pass"
}
`
	frozenGateMarkdown = "## ✅ Waza regression gate — `PASS`\n\n" +
		"| Metric | Baseline | Current | Delta |\n" +
		"|---|---:|---:|---:|\n" +
		"| Pass rate | 50.0% | 50.0% | +0.0pp |\n\n" +
		"- Max tolerated regression: **0.0pp**\n" +
		"- Observed regression: **0.00pp** ✅\n" +
		"- Golden tasks: **0** total, **0** failed ✅\n\n" +
		"_Exit code: 0_\n"
	frozenGateGitHubActions = "::notice title=Waza regression gate::Pass rate 50.0% -> 50.0% (delta +0.00pp)\n"
)

var allGateFormats = []string{gateFormatHuman, gateFormatJSON, gateFormatMarkdown, gateFormatGitHubActions}

// identifiedOutcome builds an outcome with every comparability field recorded.
func identifiedOutcome(rate float64, tasks ...models.TestOutcome) *models.EvaluationOutcome {
	o := makeOutcome(rate, tasks)
	o.BenchName = "mock-eval"
	o.SkillTested = "demo"
	o.Setup.ModelID = "gpt-4o"
	o.Setup.RunsPerTest = 1
	return o
}

func gateTask(id string, status models.Status) models.TestOutcome {
	return models.TestOutcome{TestID: id, DisplayName: strings.ToUpper(id[:1]) + id[1:], Status: status}
}

// renderGateFiles runs the full load/build/render path with stable display
// paths so output can be compared byte-for-byte.
func renderGateFiles(t *testing.T, opts *gateOptions, basePath, curPath, format string) (string, *GateReport) {
	t.Helper()
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	base, err := loadOutcomeFile(basePath)
	if err != nil {
		t.Fatalf("load baseline: %v", err)
	}
	cur, err := loadOutcomeFile(curPath)
	if err != nil {
		t.Fatalf("load current: %v", err)
	}
	o := *opts
	o.baselinePath, o.currentPath, o.format = "base.json", "cur.json", format
	report := buildGateReport(&o, base, cur)
	var buf bytes.Buffer
	if err := renderGateReport(&buf, report, format); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String(), report
}

func writeGatePair(t *testing.T, base, cur *models.EvaluationOutcome) (string, string) {
	t.Helper()
	dir := t.TempDir()
	return writeOutcomeFile(t, dir, "base.json", base), writeOutcomeFile(t, dir, "cur.json", cur)
}

// maskedFlipPair is the #1308 repro: task-a passed->failed while task-b
// failed->passed, so the aggregate pass rate does not move.
func maskedFlipPair(t *testing.T) (string, string) {
	return writeGatePair(t,
		identifiedOutcome(0.5, gateTask("task-a", models.StatusPassed), gateTask("task-b", models.StatusFailed)),
		identifiedOutcome(0.5, gateTask("task-a", models.StatusFailed), gateTask("task-b", models.StatusPassed)))
}

func gateExitCode(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return GateExitPass
	}
	var ec *ExitCodeError
	if !errors.As(err, &ec) {
		t.Fatalf("expected ExitCodeError, got %T: %v", err, err)
	}
	return ec.Code
}

func TestGate_MaskedTaskFlipReportedInEveryFormatByDefault(t *testing.T) {
	bp, cp := maskedFlipPair(t)
	want := map[string]string{
		gateFormatHuman:         "  task regressions (allow): 1\n    ✗ task-a (Task-a): passed -> failed\n",
		gateFormatMarkdown:      "### Task regressions (policy `allow`)\n\n| Task | Baseline | Current |\n|---|---|---|\n| `task-a` — Task-a | `passed` | `failed` |\n",
		gateFormatGitHubActions: "::notice title=Waza task regression::task-a (Task-a) regressed: passed -> failed\n",
		gateFormatJSON:          `"task_regressions": [`,
	}
	for _, format := range allGateFormats {
		t.Run(format, func(t *testing.T) {
			got, report := renderGateFiles(t, defaultOpts(bp, cp), bp, cp, format)
			if report.ExitCode != GateExitPass || report.Outcome != gateOutcomePass {
				t.Fatalf("default policy must keep exit 0/pass, got %d/%s", report.ExitCode, report.Outcome)
			}
			if !strings.Contains(got, want[format]) {
				t.Fatalf("missing %q in %s output:\n%s", want[format], format, got)
			}
			if strings.Contains(got, "task-b (") || strings.Contains(got, "`task-b`") {
				t.Fatalf("task-b improved and must not be reported:\n%s", got)
			}
		})
	}

	got, _ := renderGateFiles(t, defaultOpts(bp, cp), bp, cp, gateFormatJSON)
	var wire map[string]json.RawMessage
	if err := json.Unmarshal([]byte(got), &wire); err != nil {
		t.Fatal(err)
	}
	if _, ok := wire["on_task_regression"]; ok {
		t.Fatalf("default task-regression policy must be omitted from JSON: %s", got)
	}
	var regressions []TaskRegression
	if err := json.Unmarshal(wire["task_regressions"], &regressions); err != nil {
		t.Fatal(err)
	}
	wantRegression := []TaskRegression{{TestID: "task-a", DisplayName: "Task-a", BaselineStatus: models.StatusPassed, CurrentStatus: models.StatusFailed}}
	if !reflect.DeepEqual(regressions, wantRegression) {
		t.Fatalf("task_regressions = %+v, want %+v", regressions, wantRegression)
	}
}

func TestGate_MarkdownCellsEscapeTaskAndIdentityValues(t *testing.T) {
	piped := func(id string, status models.Status) models.TestOutcome {
		task := gateTask(id, status)
		task.DisplayName = "Read | Write\nnext"
		return task
	}
	base := identifiedOutcome(1, piped("task-a", models.StatusPassed))
	cur := identifiedOutcome(0, piped("task-a", models.StatusFailed))
	cur.BenchName = "eval|renamed"
	bp, cp := writeGatePair(t, base, cur)
	got, _ := renderGateFiles(t, defaultOpts(bp, cp), bp, cp, gateFormatMarkdown)

	wantRows := []string{
		"| `task-a` — Read \\| Write next | `passed` | `failed` |\n",
		"| `eval_name` | \"mock-eval\" | \"eval\\|renamed\" | `mismatch` |\n",
	}
	for _, want := range wantRows {
		if !strings.Contains(got, want) {
			t.Fatalf("missing escaped row %q:\n%s", want, got)
		}
	}
}

func TestGate_GitHubActionsSanitizesRegressionStatus(t *testing.T) {
	injected := models.Status("failed\n::error::injected")
	bp, cp := writeGatePair(t,
		identifiedOutcome(1, gateTask("task-a", models.StatusPassed)),
		identifiedOutcome(0, gateTask("task-a", injected)))
	got, report := renderGateFiles(t, defaultOpts(bp, cp), bp, cp, gateFormatGitHubActions)
	if len(report.TaskRegressions) != 1 {
		t.Fatalf("setup must produce one regression, got %+v", report.TaskRegressions)
	}
	want := "::notice title=Waza task regression::task-a (Task-a) regressed: passed -> failed ::error::injected\n"
	if !strings.Contains(got, want) {
		t.Fatalf("missing sanitized annotation %q:\n%s", want, got)
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "::error::injected") {
			t.Fatalf("status injected a workflow command:\n%s", got)
		}
	}
}

func TestGate_TaskRegressionPolicies(t *testing.T) {
	bp, cp := maskedFlipPair(t)
	for _, c := range []struct {
		policy, outcome, annotation string
		code                        int
	}{
		{gatePolicyWarn, gateOutcomePass, "::warning title=Waza task regression::task-a", GateExitPass},
		{gatePolicyFail, gateOutcomeTaskRegression, "::error title=Waza task regression::task-a", GateExitRegression},
	} {
		t.Run(c.policy, func(t *testing.T) {
			opts := defaultOpts(bp, cp)
			opts.onTaskRegression = c.policy
			var buf bytes.Buffer
			if code := gateExitCode(t, runGate(&buf, opts)); code != c.code {
				t.Fatalf("exit = %d, want %d", code, c.code)
			}
			var r GateReport
			if err := json.Unmarshal(buf.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if r.Outcome != c.outcome || r.ExitCode != c.code || r.OnTaskRegression != c.policy {
				t.Fatalf("report = %s/%d/%q, want %s/%d/%q", r.Outcome, r.ExitCode, r.OnTaskRegression, c.outcome, c.code, c.policy)
			}
			gha, _ := renderGateFiles(t, opts, bp, cp, gateFormatGitHubActions)
			if !strings.Contains(gha, c.annotation) {
				t.Fatalf("missing %q:\n%s", c.annotation, gha)
			}
		})
	}
}

func TestGate_AggregateDropWithTaskRegressionStaysRegression(t *testing.T) {
	bp, cp := writeGatePair(t,
		identifiedOutcome(1, gateTask("task-a", models.StatusPassed), gateTask("task-b", models.StatusPassed)),
		identifiedOutcome(0.5, gateTask("task-a", models.StatusFailed), gateTask("task-b", models.StatusPassed)))
	opts := defaultOpts(bp, cp)
	opts.onTaskRegression = gatePolicyFail
	_, r := renderGateFiles(t, opts, bp, cp, gateFormatJSON)
	if r.ExitCode != GateExitRegression || r.Outcome != gateOutcomeRegression || len(r.TaskRegressions) != 1 {
		t.Fatalf("got %d/%s with %d regressions, want aggregate regression with task-a listed", r.ExitCode, r.Outcome, len(r.TaskRegressions))
	}
}

func TestGate_TaskRegressionStatusesAndTaskSets(t *testing.T) {
	bp, cp := writeGatePair(t,
		identifiedOutcome(0.5,
			gateTask("to-error", models.StatusPassed),
			gateTask("to-skipped", models.StatusPassed),
			gateTask("still-passed", models.StatusPassed),
			gateTask("was-failed", models.StatusFailed),
			gateTask("was-error", models.StatusError),
			gateTask("removed", models.StatusPassed)),
		identifiedOutcome(0.5,
			gateTask("to-error", models.StatusError),
			gateTask("to-skipped", models.StatusSkipped),
			gateTask("still-passed", models.StatusPassed),
			gateTask("was-failed", models.StatusFailed),
			gateTask("was-error", models.StatusFailed),
			gateTask("added", models.StatusFailed)))
	opts := defaultOpts(bp, cp)
	opts.onNewTasks = gatePolicyWarn
	_, r := renderGateFiles(t, opts, bp, cp, gateFormatJSON)
	var ids []string
	for _, reg := range r.TaskRegressions {
		ids = append(ids, reg.TestID+":"+string(reg.CurrentStatus))
	}
	if want := []string{"to-error:error", "to-skipped:skipped"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("regressions = %v, want %v", ids, want)
	}
	if !reflect.DeepEqual(r.NewTasks, []string{"added"}) || !reflect.DeepEqual(r.RemovedTasks, []string{"removed"}) {
		t.Fatalf("task sets = %v/%v", r.NewTasks, r.RemovedTasks)
	}
}

func TestGate_NoTaskRegressionsLeavesOutputUnchanged(t *testing.T) {
	same := func() *models.EvaluationOutcome {
		return identifiedOutcome(0.5, gateTask("task-a", models.StatusPassed), gateTask("task-b", models.StatusFailed))
	}
	bp, cp := writeGatePair(t, same(), same())
	frozen := map[string]string{
		gateFormatHuman:         frozenGateHuman,
		gateFormatMarkdown:      frozenGateMarkdown,
		gateFormatGitHubActions: frozenGateGitHubActions,
	}
	for format, want := range frozen {
		t.Run(format, func(t *testing.T) {
			if got, _ := renderGateFiles(t, defaultOpts(bp, cp), bp, cp, format); got != want {
				t.Fatalf("comparable no-flip output changed:\n got: %q\nwant: %q", got, want)
			}
		})
	}
	t.Run(gateFormatJSON, func(t *testing.T) {
		got, r := renderGateFiles(t, defaultOpts(bp, cp), bp, cp, gateFormatJSON)
		var gotWire, wantWire map[string]any
		if err := json.Unmarshal([]byte(got), &gotWire); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(frozenGateJSON), &wantWire); err != nil {
			t.Fatal(err)
		}
		if r.Comparability == nil || r.Comparability.Status != gateComparable || gotWire["on_incomparable"] != gatePolicyWarn {
			t.Fatalf("expected additive comparable section, got %s", got)
		}
		delete(gotWire, "comparability")
		delete(gotWire, "on_incomparable")
		if !reflect.DeepEqual(gotWire, wantWire) {
			t.Fatalf("existing JSON fields changed:\n got: %v\nwant: %v", gotWire, wantWire)
		}
	})
}

func TestGate_OnIncomparableAllowIsByteIdentical(t *testing.T) {
	cur := identifiedOutcome(0.5, gateTask("task-a", models.StatusPassed), gateTask("task-b", models.StatusFailed))
	cur.BenchName, cur.SkillTested = "totally-different-eval", "other"
	bp, cp := writeGatePair(t,
		identifiedOutcome(0.5, gateTask("task-a", models.StatusPassed), gateTask("task-b", models.StatusFailed)), cur)
	opts := defaultOpts(bp, cp)
	opts.onIncomparable = gatePolicyAllow
	frozen := map[string]string{
		gateFormatHuman:         frozenGateHuman,
		gateFormatJSON:          frozenGateJSON,
		gateFormatMarkdown:      frozenGateMarkdown,
		gateFormatGitHubActions: frozenGateGitHubActions,
	}
	for format, want := range frozen {
		t.Run(format, func(t *testing.T) {
			if got, _ := renderGateFiles(t, opts, bp, cp, format); got != want {
				t.Fatalf("--on-incomparable allow output changed:\n got: %q\nwant: %q", got, want)
			}
		})
	}
}

func TestGate_ComparabilityMismatchEachField(t *testing.T) {
	cases := []struct {
		field  string
		mutate func(*models.EvaluationOutcome)
		values string
	}{
		{"eval_name", func(o *models.EvaluationOutcome) { o.BenchName = "totally-different-eval" }, `"mock-eval" vs "totally-different-eval"`},
		{"skill", func(o *models.EvaluationOutcome) { o.SkillTested = "other" }, `"demo" vs "other"`},
		{"model_id", func(o *models.EvaluationOutcome) { o.Setup.ModelID = "claude-sonnet-4" }, `"gpt-4o" vs "claude-sonnet-4"`},
		{"runs_per_test", func(o *models.EvaluationOutcome) { o.Setup.RunsPerTest = 3 }, `1 vs 3`},
	}
	for _, c := range cases {
		t.Run(c.field, func(t *testing.T) {
			cur := identifiedOutcome(1, gateTask("task-a", models.StatusPassed))
			c.mutate(cur)
			bp, cp := writeGatePair(t, identifiedOutcome(1, gateTask("task-a", models.StatusPassed)), cur)
			msg := "baseline and current are not comparable: " + c.field + " differs (" + c.values + ")"

			opts := defaultOpts(bp, cp)
			want := map[string]string{
				gateFormatHuman:         "    ✗ " + c.field + ": ",
				gateFormatMarkdown:      "| `" + c.field + "` | ",
				gateFormatGitHubActions: "::warning title=Waza gate::" + msg + "\n",
				gateFormatJSON:          `"status": "mismatch"`,
			}
			for _, format := range allGateFormats {
				got, r := renderGateFiles(t, opts, bp, cp, format)
				if r.ExitCode != GateExitPass || !strings.Contains(got, want[format]) {
					t.Fatalf("%s: exit %d, missing %q in:\n%s", format, r.ExitCode, want[format], got)
				}
			}
			_, r := renderGateFiles(t, opts, bp, cp, gateFormatJSON)
			if r.Comparability.Status != gateIncomparable || !reflect.DeepEqual(r.Warnings, []string{msg}) {
				t.Fatalf("comparability = %+v warnings = %v", r.Comparability, r.Warnings)
			}
			for _, f := range r.Comparability.Fields {
				wantStatus := gateFieldMatch
				if f.Field == c.field {
					wantStatus = gateFieldMismatch
				}
				if f.Status != wantStatus {
					t.Fatalf("field %s status = %s, want %s", f.Field, f.Status, wantStatus)
				}
			}

			opts.onIncomparable = gatePolicyFail
			var buf bytes.Buffer
			if code := gateExitCode(t, runGate(&buf, opts)); code != GateExitRegression {
				t.Fatalf("fail policy exit = %d", code)
			}
			_, r = renderGateFiles(t, opts, bp, cp, gateFormatJSON)
			if r.Outcome != gateOutcomeIncomparable || !reflect.DeepEqual(r.Errors, []string{msg}) {
				t.Fatalf("fail policy report = %s errors=%v", r.Outcome, r.Errors)
			}
			gha, _ := renderGateFiles(t, opts, bp, cp, gateFormatGitHubActions)
			if !strings.Contains(gha, "::error title=Waza gate::"+msg) {
				t.Fatalf("missing error annotation:\n%s", gha)
			}
		})
	}
}

func TestGate_IncomparableFailTakesPrecedenceOverAggregateRegression(t *testing.T) {
	cur := identifiedOutcome(0, gateTask("task-a", models.StatusFailed))
	cur.Setup.ModelID = "other-model"
	bp, cp := writeGatePair(t, identifiedOutcome(1, gateTask("task-a", models.StatusPassed)), cur)
	opts := defaultOpts(bp, cp)
	opts.onIncomparable = gatePolicyFail
	opts.onTaskRegression = gatePolicyFail
	_, r := renderGateFiles(t, opts, bp, cp, gateFormatJSON)
	if r.ExitCode != GateExitRegression || r.Outcome != gateOutcomeIncomparable {
		t.Fatalf("got %d/%s, want 1/incomparable", r.ExitCode, r.Outcome)
	}
}

func TestGate_GoldenFailureTakesPrecedenceOverNewPolicies(t *testing.T) {
	base := identifiedOutcome(1, models.TestOutcome{TestID: "g1", DisplayName: "G1", Golden: true, Status: models.StatusPassed})
	cur := identifiedOutcome(0, models.TestOutcome{TestID: "g1", DisplayName: "G1", Golden: true, Status: models.StatusFailed})
	cur.BenchName = "renamed"
	bp, cp := writeGatePair(t, base, cur)
	opts := defaultOpts(bp, cp)
	opts.onIncomparable = gatePolicyFail
	opts.onTaskRegression = gatePolicyFail
	var buf bytes.Buffer
	if code := gateExitCode(t, runGate(&buf, opts)); code != GateExitGoldenFailure {
		t.Fatalf("exit = %d, want golden failure", code)
	}
	var r GateReport
	if err := json.Unmarshal(buf.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Outcome != gateOutcomeGoldenFailure || len(r.TaskRegressions) != 1 || !r.TaskRegressions[0].Golden {
		t.Fatalf("report = %s %+v", r.Outcome, r.TaskRegressions)
	}
}

// writeRawGateFile writes an identified outcome after editing its wire JSON,
// so tests can model legacy files with absent, null, empty or zero fields.
func writeRawGateFile(t *testing.T, dir, name string, edit func(wire map[string]any)) string {
	t.Helper()
	data, err := json.Marshal(identifiedOutcome(1, gateTask("task-a", models.StatusPassed)))
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	edit(wire)
	if data, err = json.Marshal(wire); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGate_ComparabilityFieldPresence(t *testing.T) {
	config := gateFixtureConfig
	cases := []struct {
		name, field, status string
		edit                func(map[string]any)
	}{
		{"eval_name absent", "eval_name", gateFieldUnavailable, func(w map[string]any) { delete(w, "eval_name") }},
		{"eval_name null", "eval_name", gateFieldUnavailable, func(w map[string]any) { w["eval_name"] = nil }},
		{"eval_name empty", "eval_name", gateFieldUnavailable, func(w map[string]any) { w["eval_name"] = "" }},
		{"skill absent", "skill", gateFieldUnavailable, func(w map[string]any) { delete(w, "skill") }},
		{"skill null", "skill", gateFieldUnavailable, func(w map[string]any) { w["skill"] = nil }},
		{"skill recorded blank", "skill", gateFieldMismatch, func(w map[string]any) { w["skill"] = "" }},
		{"model_id absent", "model_id", gateFieldUnavailable, func(w map[string]any) { delete(config(w), "model_id") }},
		{"model_id empty", "model_id", gateFieldUnavailable, func(w map[string]any) { config(w)["model_id"] = "" }},
		{"runs_per_test absent", "runs_per_test", gateFieldUnavailable, func(w map[string]any) { delete(config(w), "runs_per_test") }},
		{"runs_per_test null", "runs_per_test", gateFieldUnavailable, func(w map[string]any) { config(w)["runs_per_test"] = nil }},
		{"runs_per_test zero", "runs_per_test", gateFieldUnavailable, func(w map[string]any) { config(w)["runs_per_test"] = 0 }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			bp := writeRawGateFile(t, dir, "base.json", c.edit)
			cp := writeRawGateFile(t, dir, "cur.json", func(map[string]any) {})
			assertBaselineFieldPresence(t, bp, cp, c.field, c.status)
		})
	}
}

// assertBaselineFieldPresence checks that only field differs from "match" and,
// when the baseline value is unavailable, that it is reported without
// warning or failing in any format.
func assertBaselineFieldPresence(t *testing.T, bp, cp, field, status string) {
	t.Helper()
	got, r := renderGateFiles(t, defaultOpts(bp, cp), bp, cp, gateFormatGitHubActions)
	var compared ComparabilityField
	for _, f := range r.Comparability.Fields {
		if f.Field == field {
			compared = f
		} else if f.Status != gateFieldMatch {
			t.Fatalf("unrelated field %s = %s", f.Field, f.Status)
		}
	}
	if compared.Status != status {
		t.Fatalf("%s status = %s, want %s", field, compared.Status, status)
	}
	if status == gateFieldMismatch {
		return
	}
	if compared.Baseline != nil || compared.Current == nil {
		t.Fatalf("unavailable side must be omitted and the recorded side kept: %+v", compared)
	}
	if r.Comparability.Status != gateUnverified || len(r.Warnings) != 0 || r.ExitCode != GateExitPass {
		t.Fatalf("unavailable field must not warn or fail: status=%s warnings=%v exit=%d", r.Comparability.Status, r.Warnings, r.ExitCode)
	}
	if want := "::notice title=Waza gate comparability::" + field + " unavailable (baseline unavailable, current "; !strings.Contains(got, want) {
		t.Fatalf("missing %q:\n%s", want, got)
	}
	human, _ := renderGateFiles(t, defaultOpts(bp, cp), bp, cp, gateFormatHuman)
	if want := "    ? " + field + ": unavailable -> "; !strings.Contains(human, want) {
		t.Fatalf("missing %q:\n%s", want, human)
	}
}

func TestGate_ComparabilityUnavailableOnBothSidesAndWrongType(t *testing.T) {
	config := gateFixtureConfig
	t.Run("both sides unavailable", func(t *testing.T) {
		dir := t.TempDir()
		drop := func(w map[string]any) { delete(config(w), "model_id") }
		bp := writeRawGateFile(t, dir, "base.json", drop)
		cp := writeRawGateFile(t, dir, "cur.json", drop)
		opts := defaultOpts(bp, cp)
		opts.onIncomparable = gatePolicyFail
		_, r := renderGateFiles(t, opts, bp, cp, gateFormatJSON)
		if r.Comparability.Status != gateUnverified || r.ExitCode != GateExitPass {
			t.Fatalf("missing values are neither a match nor a mismatch: %+v exit=%d", r.Comparability, r.ExitCode)
		}
	})

	t.Run("wrong type is a configuration error", func(t *testing.T) {
		dir := t.TempDir()
		bp := writeRawGateFile(t, dir, "base.json", func(w map[string]any) { config(w)["runs_per_test"] = "3" })
		cp := writeRawGateFile(t, dir, "cur.json", func(map[string]any) {})
		var buf bytes.Buffer
		if code := gateExitCode(t, runGate(&buf, defaultOpts(bp, cp))); code != GateExitConfigError {
			t.Fatalf("exit = %d, want config error", code)
		}
	})
}

func TestGate_CommandFlagsForNewPolicies(t *testing.T) {
	bp, cp := maskedFlipPair(t)
	run := func(args ...string) (string, error) {
		cmd := newGateCommand()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		return out.String(), cmd.Execute()
	}
	if _, err := run("--baseline", bp, "--current", cp, "--on-task-regression", "bogus"); gateExitCode(t, err) != GateExitConfigError {
		t.Fatalf("bad --on-task-regression: %v", err)
	}
	if _, err := run("--baseline", bp, "--current", cp, "--on-incomparable", "bogus"); gateExitCode(t, err) != GateExitConfigError {
		t.Fatalf("bad --on-incomparable: %v", err)
	}
	if _, err := run("--baseline", bp, "--current", cp, "--on-task-regression", "fail", "-f", "json"); gateExitCode(t, err) != GateExitRegression {
		t.Fatalf("--on-task-regression fail: %v", err)
	}
	for _, flag := range []string{"--on-task-regression", "--on-incomparable"} {
		_, err := run("--release-policy", "policy.json", flag, "warn")
		if err == nil || !strings.Contains(err.Error(), "cannot be combined with legacy "+flag) {
			t.Fatalf("%s with --release-policy: %v", flag, err)
		}
	}
}

func gateFixtureConfig(w map[string]any) map[string]any {
	c, ok := w["config"].(map[string]any)
	if !ok {
		panic(fmt.Sprintf("gate fixture config is %T, want object", w["config"]))
	}
	return c
}
