package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/executionisolation"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/testutil"
	"github.com/stretchr/testify/require"
)

func writeIsolationFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	return path
}

func TestIsolationPreflightProbesUnderExistingAncestorWithoutCreatingWorkspaceRoot(t *testing.T) {
	ancestor := t.TempDir()
	root := filepath.Join(ancestor, "missing", "custom")
	previousProviders := isolationProviders
	var probe string
	isolationProviders = func(_ *executionisolation.HostDeclaration, workspace string) []executionisolation.Provider {
		probe = workspace
		require.DirExists(t, probe)
		rel, err := filepath.Rel(ancestor, probe)
		require.NoError(t, err)
		require.NotEqual(t, ".", rel)
		require.False(t, strings.HasPrefix(rel, ".."+string(filepath.Separator)))
		return nil
	}
	t.Cleanup(func() { isolationProviders = previousProviders })

	_, err := isolationPreflight(t.Context(), "", "", "", root)
	require.NoError(t, err)
	require.NotEmpty(t, probe)
	require.NoDirExists(t, root)
	require.NoDirExists(t, filepath.Join(ancestor, "missing"))
	entries, err := os.ReadDir(root)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Nil(t, entries)
	require.NoDirExists(t, probe)
}

func TestIsolationPreflightReportsProbeCleanupFailureAndRetainsReplacement(t *testing.T) {
	parent := t.TempDir()
	previousProviders := isolationProviders
	var probe string
	isolationProviders = func(_ *executionisolation.HostDeclaration, workspace string) []executionisolation.Provider {
		probe = workspace
		require.NoError(t, os.Remove(workspace))
		require.NoError(t, os.WriteFile(workspace, []byte("replacement"), 0o600))
		return nil
	}
	t.Cleanup(func() { isolationProviders = previousProviders })

	_, err := isolationPreflight(t.Context(), "", "", "", parent)
	require.ErrorContains(t, err, probe)
	require.ErrorContains(t, err, "cleaning isolation probe workspace")
	content, err := os.ReadFile(probe)
	require.NoError(t, err)
	require.Equal(t, []byte("replacement"), content)
}

func TestIsolationPreflightCommandReportsDiscoveryAndRejection(t *testing.T) {
	dir := t.TempDir()
	request := writeIsolationFile(t, dir, "request.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{"subprocess":"restricted"}}`)
	host := writeIsolationFile(t, dir, "host.json",
		`{"kind":"waza.execution-isolation-host","schema_version":"1.0","enforced_by":"fixture host claim","dimensions":{"subprocess":{}}}`)

	discover := newRootCommand()
	var discovered bytes.Buffer
	discover.SetOut(&discovered)
	discover.SetArgs([]string{"isolation", "preflight"})
	require.NoError(t, discover.Execute())
	report, err := executionisolation.ParseReport(discovered.Bytes())
	require.NoError(t, err)
	require.Equal(t, executionisolation.Admitted, report.Decision)

	// The host claims a subprocess boundary but the real probe starts a child,
	// so the claim is disproved and the request is rejected.
	output := filepath.Join(dir, "report.json")
	reject := newRootCommand()
	var rejected bytes.Buffer
	reject.SetOut(&rejected)
	reject.SetArgs([]string{"isolation", "preflight", "--request", request, "--host", host, "-o", output})
	err = reject.Execute()
	exitErr, ok := errors.AsType[*ExitCodeError](err)
	require.True(t, ok, "expected exit code error, got %v", err)
	require.Equal(t, ExitTestFailed, exitErr.Code)
	saved, err := os.ReadFile(output)
	require.NoError(t, err)
	require.Equal(t, rejected.String(), string(saved))
	var doc map[string]any
	require.NoError(t, json.Unmarshal(saved, &doc))
	require.Equal(t, "rejected", doc["decision"])

	invalid := newRootCommand()
	invalid.SetOut(&bytes.Buffer{})
	invalid.SetArgs([]string{"isolation", "preflight", "--request", host})
	err = invalid.Execute()
	exitErr, ok = errors.AsType[*ExitCodeError](err)
	require.True(t, ok)
	require.Equal(t, ExitError, exitErr.Code)
	require.ErrorIs(t, err, executionisolation.ErrInvalid)
}

func TestRunRejectsUnavailableIsolationBeforeExecution(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	dir := t.TempDir()
	request := writeIsolationFile(t, dir, "request.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{"network":"restricted"}}`)
	reportPath := filepath.Join(dir, "isolation.json")
	workspaceRoot := filepath.Join(dir, "workspaces")
	executed := false
	newBenchmarkRunner = func(cfg *config.EvalConfig, engine execution.AgentEngine, opts ...orchestration.RunnerOption) benchmarkRunner {
		executed = true
		return orchestration.NewEvalRunner(cfg, engine, opts...)
	}

	cmd := newRootCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"run", createTestSpec(t, "mock"), "--isolation-request", request, "--isolation-report", reportPath, "--output", filepath.Join(dir, "results.json"), "--workspace-root", workspaceRoot})
	err := cmd.Execute()
	require.True(t, executionisolation.IsRejected(err), "expected rejection, got %v", err)
	require.False(t, executed, "no benchmark may start when a requested boundary is unavailable")
	_, statErr := os.Stat(filepath.Join(dir, "results.json"))
	require.True(t, os.IsNotExist(statErr))
	require.NoDirExists(t, workspaceRoot)
	data, err := os.ReadFile(reportPath)
	require.NoError(t, err)
	report, err := executionisolation.ParseReport(data)
	require.NoError(t, err)
	require.Equal(t, executionisolation.Rejected, report.Decision)

	resetRunGlobals()
	cmd = newRootCommand()
	cmd.SetArgs([]string{"run", createTestSpec(t, "mock"), "--isolation-report", reportPath})
	require.ErrorContains(t, cmd.Execute(), "--isolation-report requires")
}

func TestRunWorkspaceAdmissionDefersSpecGraderLoading(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createTestSpec(t, "mock")
	spec, err := os.ReadFile(specPath)
	require.NoError(t, err)
	spec = append(spec, []byte(`
graders:
  - name: external
    type: tool_constraint
    config:
      expect_tools:
        - tool: read
          args:
            value:
              json_schema: {$ref: 'https://never-contact.invalid/schema'}
`)...)
	require.NoError(t, os.WriteFile(specPath, spec, 0o644))
	probed := false
	previousProviders := isolationProviders
	isolationProviders = func(*executionisolation.HostDeclaration, string) []executionisolation.Provider {
		probed = true
		return nil
	}
	t.Cleanup(func() { isolationProviders = previousProviders })
	root := filepath.Join(t.TempDir(), "not-created")

	cmd := newRootCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"run", specPath, "--workspace-root", root})
	err = cmd.Execute()
	require.Error(t, err)
	require.NotContains(t, err.Error(), "external schema references are unavailable offline")
	require.False(t, probed)
	require.NoDirExists(t, root)
}

func TestRunIsolationRejectsEngineOverrideWithCommandMocksBeforeProbe(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createTestSpec(t, "copilot-sdk")
	spec, err := os.ReadFile(specPath)
	require.NoError(t, err)
	spec = append([]byte("schemaVersion: \"1.3\"\n"), spec...)
	spec = append(spec, []byte(`
command_mocks:
  - name: az
    responses:
      - args: []
        stdout: "{}"
`)...)
	require.NoError(t, os.WriteFile(specPath, spec, 0o644))
	request := writeIsolationFile(t, filepath.Dir(specPath), "request.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`)
	probed := false
	previousProviders := isolationProviders
	isolationProviders = func(*executionisolation.HostDeclaration, string) []executionisolation.Provider {
		probed = true
		return nil
	}
	t.Cleanup(func() { isolationProviders = previousProviders })

	cmd := newRootCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{
		"run", specPath, "--engine", "mock", "--isolation-request", request,
		"--output", filepath.Join(filepath.Dir(specPath), "results.json"),
		"--isolation-report", filepath.Join(filepath.Dir(specPath), "isolation.json"),
	})
	err = cmd.Execute()
	require.ErrorContains(t, err, "command_mocks requires executor copilot-sdk")
	require.False(t, probed)
	require.NoFileExists(t, filepath.Join(filepath.Dir(specPath), "results.json"))
	require.NoFileExists(t, filepath.Join(filepath.Dir(specPath), "isolation.json"))
}

func TestRunIsolationRejectsPromptGraderReasoningEffortBeforeProbeOrReport(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createTestSpec(t, "copilot-sdk")
	spec, err := os.ReadFile(specPath)
	require.NoError(t, err)
	spec = append(spec, []byte(`
graders:
  - name: judge
    type: prompt
    config:
      prompt: grade
      reasoning_effort: medium
`)...)
	require.NoError(t, os.WriteFile(specPath, spec, 0o644))
	dir := filepath.Dir(specPath)
	request := writeIsolationFile(t, dir, "request.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`)
	probed := false
	previousProviders := isolationProviders
	isolationProviders = func(*executionisolation.HostDeclaration, string) []executionisolation.Provider {
		probed = true
		return nil
	}
	t.Cleanup(func() { isolationProviders = previousProviders })

	cmd := newRootCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{
		"run", specPath, "--engine", "mock", "--isolation-request", request,
		"--output", filepath.Join(dir, "results.json"),
		"--isolation-report", filepath.Join(dir, "isolation.json"),
	})
	err = cmd.Execute()
	require.ErrorContains(t, err, "prompt grader \"judge\": reasoning_effort requires executor copilot-sdk")
	require.False(t, probed)
	require.NoFileExists(t, filepath.Join(dir, "results.json"))
	require.NoFileExists(t, filepath.Join(dir, "isolation.json"))
}

func TestRunIsolationDeferredGraderErrorReportsJUnitAbortAndModels(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createTestSpec(t, "mock")
	spec, err := os.ReadFile(specPath)
	require.NoError(t, err)
	spec = append(spec, []byte(`
graders:
  - name: invalid
    type: tool_constraint
    config:
      allow_only: not-a-list
`)...)
	require.NoError(t, os.WriteFile(specPath, spec, 0o644))
	dir := filepath.Dir(specPath)
	request := writeIsolationFile(t, dir, "request.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`)
	junitPath := filepath.Join(dir, "results.xml")
	var stderr bytes.Buffer

	cmd := newRootCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		"run", specPath, "--isolation-request", request,
		"--model", "model-a", "--model", "model-b",
		"--reporter", "junit:" + junitPath,
	})
	err = cmd.Execute()
	require.Error(t, err)
	require.Contains(t, stderr.String(), "JUnit XML is incomplete because test-eval aborted")
	require.Contains(t, stderr.String(), "unstarted selections: test-eval / model=model-a, test-eval / model=model-b")
	require.NoFileExists(t, junitPath)
}

func TestRunIsolationRequestDefersLocalGraderSchemaValidationUntilAdmission(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createTestSpec(t, "mock")
	dir := filepath.Dir(specPath)
	schemaPath := filepath.Join(dir, "arguments.schema.json")
	require.NoError(t, os.WriteFile(schemaPath, []byte(`{"type":"object"}`), 0o600))
	spec, err := os.ReadFile(specPath)
	require.NoError(t, err)
	spec = append(spec, []byte(`
graders:
  - name: arguments
    type: tool_constraint
    config:
      allow_only:
        - tool: read
          args:
            value:
              json_schema: {$ref: '`+testutil.FileURL(schemaPath)+`'}
`)...)
	require.NoError(t, os.WriteFile(specPath, spec, 0o600))
	request := writeIsolationFile(t, dir, "request.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`)
	output := filepath.Join(dir, "results.json")

	cmd := newRootCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"run", specPath, "--isolation-request", request, "--output", output})
	err = cmd.Execute()
	require.NoError(t, err)
	require.FileExists(t, output)
}

func TestRunWorkspaceAdmissionDefersTaskLoading(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createTestSpec(t, "mock")
	taskPath := filepath.Join(filepath.Dir(specPath), "tasks", "task.yaml")
	task := `id: test-task-001
name: Test Task
inputs: {prompt: inspect}
graders:
  - name: external
    type: tool_constraint
    config:
      expect_tools:
        - tool: read
          args:
            value:
              json_schema: {$ref: 'https://never-contact.invalid/schema'}
`
	require.NoError(t, os.WriteFile(taskPath, []byte(task), 0o644))
	probed := false
	previousProviders := isolationProviders
	isolationProviders = func(*executionisolation.HostDeclaration, string) []executionisolation.Provider {
		probed = true
		return nil
	}
	t.Cleanup(func() { isolationProviders = previousProviders })
	root := filepath.Join(t.TempDir(), "not-created")

	cmd := newRootCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"run", specPath, "--workspace-root", root})
	err := cmd.Execute()
	require.Error(t, err)
	require.NotContains(t, err.Error(), "external schema references are unavailable offline")
	require.False(t, probed)
	require.NoDirExists(t, root)
}

func TestRunWorkspaceAdmissionResetsPriorIsolationReport(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createTestSpec(t, "mock")
	spec, err := os.ReadFile(specPath)
	require.NoError(t, err)
	spec = bytes.Replace(spec, []byte("  model: test-model\n"), []byte(`  model: test-model
  mcp_servers:
    tools:
      command: srv
      env: {TOKEN: stale}
`), 1)
	require.NoError(t, os.WriteFile(specPath, spec, 0o644))
	admittedIsolation = &executionisolation.Report{
		Dimensions: []executionisolation.Capability{{
			Dimension: executionisolation.Environment,
			Effective: executionisolation.EffectiveRestricted,
		}},
	}
	resolvedWorkspaceRoot = t.TempDir()
	cmd := newRunCommand()

	require.NoError(t, admitRunSelection(cmd, nil, []string{specPath}))
	require.Nil(t, admittedIsolation)
}

func TestRunTelemetryFileCannotTruncateIsolationRequestBeforeAdmission(t *testing.T) {
	const requestJSON = `{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`
	const hostJSON = `{"kind":"waza.execution-isolation-host","schema_version":"1.0","enforced_by":"fixture host claim","dimensions":{}}`

	run := func(t *testing.T, flag, input, span string) error {
		t.Helper()
		resetRunGlobals()
		t.Cleanup(resetRunGlobals)
		cmd := newRootCommand()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{
			"run", createTestSpec(t, "mock"),
			flag, input,
			"--otel-exporter", "file",
			"--otel-file", span,
		})
		return cmd.Execute()
	}
	requireCollision := func(t *testing.T, flag, input string, alias bool) {
		t.Helper()
		span := input
		if alias {
			span = filepath.Join(t.TempDir(), "telemetry-alias.jsonl")
			if err := os.Symlink(input, span); err != nil {
				t.Skipf("file symlinks are unavailable: %v", err)
			}
		}
		before, err := os.ReadFile(input)
		require.NoError(t, err)
		err = run(t, flag, input, span)
		var exitErr *ExitCodeError
		require.ErrorAs(t, err, &exitErr)
		require.Equal(t, ExitError, exitErr.Code)
		require.ErrorContains(t, err, "must not be the same file")
		after, err := os.ReadFile(input)
		require.NoError(t, err)
		require.Equal(t, before, after)
	}

	t.Run("request direct", func(t *testing.T) {
		request := writeIsolationFile(t, t.TempDir(), "request.json", requestJSON)
		requireCollision(t, "--isolation-request", request, false)
	})
	t.Run("request symlink", func(t *testing.T) {
		request := writeIsolationFile(t, t.TempDir(), "request.json", requestJSON)
		requireCollision(t, "--isolation-request", request, true)
	})
	t.Run("request hardlink", func(t *testing.T) {
		dir := t.TempDir()
		request := writeIsolationFile(t, dir, "request.json", requestJSON)
		span := filepath.Join(dir, "telemetry.jsonl")
		if err := os.Link(request, span); err != nil {
			t.Skipf("hardlinks are unavailable: %v", err)
		}
		before, err := os.ReadFile(request)
		require.NoError(t, err)
		require.ErrorContains(t, run(t, "--isolation-request", request, span), "must not be the same file")
		after, err := os.ReadFile(request)
		require.NoError(t, err)
		require.Equal(t, before, after)
	})
	t.Run("request symlink parent traversal", func(t *testing.T) {
		dir := t.TempDir()
		request := writeIsolationFile(t, dir, "request.json", requestJSON)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "dir"), 0o755))
		if err := os.Symlink(filepath.Join(dir, "dir"), filepath.Join(dir, "sub", "link")); err != nil {
			t.Skipf("directory symlinks are unavailable: %v", err)
		}
		span := filepath.Join(dir, "sub", "link") +
			string(filepath.Separator) + ".." + string(filepath.Separator) + "request.json"
		before, err := os.ReadFile(request)
		require.NoError(t, err)
		require.ErrorContains(t, run(t, "--isolation-request", request, span), "must not be the same file")
		after, err := os.ReadFile(request)
		require.NoError(t, err)
		require.Equal(t, before, after)
	})
	t.Run("host direct", func(t *testing.T) {
		host := writeIsolationFile(t, t.TempDir(), "host.json", hostJSON)
		requireCollision(t, "--isolation-host", host, false)
	})
	t.Run("host symlink", func(t *testing.T) {
		host := writeIsolationFile(t, t.TempDir(), "host.json", hostJSON)
		requireCollision(t, "--isolation-host", host, true)
	})
	t.Run("non-colliding", func(t *testing.T) {
		dir := t.TempDir()
		request := writeIsolationFile(t, dir, "request.json", requestJSON)
		before, err := os.ReadFile(request)
		require.NoError(t, err)
		span := filepath.Join(dir, "spans.jsonl")
		require.NoError(t, run(t, "--isolation-request", request, span))
		after, err := os.ReadFile(request)
		require.NoError(t, err)
		require.Equal(t, before, after)
		require.FileExists(t, span)
	})
}

func TestRunTelemetryFileCannotTruncateIsolationReportAfterAdmission(t *testing.T) {
	const requestJSON = `{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	request := writeIsolationFile(t, t.TempDir(), "request.json", requestJSON)
	spec := createTestSpec(t, "mock")
	caseProbeRoot := t.TempDir()
	caseProbe := filepath.Join(caseProbeRoot, "probe.txt")
	require.NoError(t, os.WriteFile(caseProbe, []byte("probe"), 0o600))
	probeInfo, err := os.Stat(caseProbe)
	require.NoError(t, err)
	alternateInfo, alternateErr := os.Stat(filepath.Join(caseProbeRoot, "PROBE.TXT"))
	caseInsensitive := alternateErr == nil && os.SameFile(probeInfo, alternateInfo)

	destination := t.TempDir()
	reportPath := filepath.Join(destination, "Report.json")
	spanPath := filepath.Join(destination, "report.json")
	output := filepath.Join(t.TempDir(), "results.json")

	run := func(report, span string) error {
		resetRunGlobals()
		cmd := newRootCommand()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{
			"run", spec,
			"--isolation-request", request,
			"--isolation-report", report,
			"--output", output,
			"--otel-exporter", "file",
			"--otel-file", span,
		})
		return cmd.Execute()
	}

	err = run(reportPath, spanPath)
	if caseInsensitive {
		require.ErrorContains(t, err, "must not be the same file")
	} else {
		require.NoError(t, err)
		require.FileExists(t, spanPath)
		reportInfo, reportErr := os.Stat(reportPath)
		require.NoError(t, reportErr)
		spanInfo, spanErr := os.Stat(spanPath)
		require.NoError(t, spanErr)
		require.False(t, os.SameFile(reportInfo, spanInfo))
	}
	reportData, readErr := os.ReadFile(reportPath)
	require.NoError(t, readErr)
	var report map[string]any
	require.NoError(t, json.Unmarshal(reportData, &report))
	require.Equal(t, "waza.execution-isolation-preflight", report["kind"])
	require.Equal(t, "1.0", report["schema_version"])
}

func TestRunOutputCannotReplaceIsolationReportAfterAdmission(t *testing.T) {
	const requestJSON = `{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)

	caseProbeRoot := t.TempDir()
	probe := filepath.Join(caseProbeRoot, "Probe.json")
	require.NoError(t, os.WriteFile(probe, []byte("probe"), 0o600))
	probeInfo, err := os.Stat(probe)
	require.NoError(t, err)
	alternateInfo, err := os.Stat(filepath.Join(caseProbeRoot, "pROBE.JSON"))
	if err != nil || !os.SameFile(probeInfo, alternateInfo) {
		t.Skip("filesystem is case-sensitive")
	}

	request := writeIsolationFile(t, t.TempDir(), "request.json", requestJSON)
	destination := t.TempDir()
	reportPath := filepath.Join(destination, "Report.json")
	outputPath := filepath.Join(destination, "report.json")
	cmd := newRootCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{
		"run", createTestSpec(t, "mock"),
		"--isolation-request", request,
		"--isolation-report", reportPath,
		"--output", outputPath,
	})

	require.ErrorContains(t, cmd.Execute(), "must not be the same file")
	reportData, err := os.ReadFile(reportPath)
	require.NoError(t, err)
	var report map[string]any
	require.NoError(t, json.Unmarshal(reportData, &report))
	require.Equal(t, "waza.execution-isolation-preflight", report["kind"])
	require.Equal(t, "1.0", report["schema_version"])
	require.Nil(t, publishedIsolationReport)
}

func TestRunTelemetryFileAliasesIsolationReport(t *testing.T) {
	const requestJSON = `{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`
	request := writeIsolationFile(t, t.TempDir(), "request.json", requestJSON)
	spec := createTestSpec(t, "mock")

	run := func(t *testing.T, reportPath, spanPath string) error {
		t.Helper()
		resetRunGlobals()
		t.Cleanup(resetRunGlobals)
		cmd := newRootCommand()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{
			"run", spec,
			"--isolation-request", request,
			"--isolation-report", reportPath,
			"--output", filepath.Join(t.TempDir(), "results.json"),
			"--otel-exporter", "file",
			"--otel-file", spanPath,
		})
		return cmd.Execute()
	}
	requireValidReport := func(t *testing.T, path string) {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var report map[string]any
		require.NoError(t, json.Unmarshal(data, &report))
		require.Equal(t, "waza.execution-isolation-preflight", report["kind"])
	}

	t.Run("direct", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "report.json")
		require.ErrorContains(t, run(t, path, path), "must not be the same file")
		require.NoFileExists(t, path)
	})
	t.Run("symlink", func(t *testing.T) {
		dir := t.TempDir()
		reportPath := filepath.Join(dir, "report.json")
		spanPath := filepath.Join(dir, "spans.jsonl")
		if err := os.Symlink(reportPath, spanPath); err != nil {
			t.Skipf("file symlinks are unavailable: %v", err)
		}
		require.ErrorContains(t, run(t, reportPath, spanPath), "must not be the same file")
		requireValidReport(t, reportPath)
	})
}

func TestDistinctDestinationPathUsesFilesystemCaseSensitivity(t *testing.T) {
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe.txt")
	require.NoError(t, os.WriteFile(probe, []byte("probe"), 0o600))
	first := filepath.Join(dir, "Missing.json")
	second := filepath.Join(dir, "missing.json")

	probeInfo, err := os.Stat(probe)
	require.NoError(t, err)
	alternateProbeInfo, probeErr := os.Stat(filepath.Join(dir, "PROBE.TXT"))
	err = distinctDestinationPath("--otel-file", first, second)
	if probeErr == nil && os.SameFile(probeInfo, alternateProbeInfo) {
		require.ErrorContains(t, err, "must not be the same file")
		return
	}
	require.NoError(t, err)
}

func TestDistinctDestinationPathResolvesSymlinkTraversalBeforeMissingLeaf(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "target", "nested"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
	if err := os.Symlink(filepath.Join(dir, "target", "nested"), filepath.Join(dir, "sub", "link")); err != nil {
		t.Skipf("directory symlinks are unavailable: %v", err)
	}
	throughSymlink := filepath.Join(dir, "sub", "link") +
		string(filepath.Separator) + ".." + string(filepath.Separator) + "output.json"
	other := filepath.Join(dir, "target", "output.json")

	require.ErrorContains(t, distinctDestinationPath("--otel-file", throughSymlink, other),
		"must not be the same file")
}

func TestIsolationReportMustNotReplaceRunFiles(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	dir := t.TempDir()
	request := writeIsolationFile(t, dir, "request.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{"network":"restricted"}}`)
	spec := createTestSpec(t, "mock")
	before, err := os.ReadFile(spec)
	require.NoError(t, err)

	cmd := newRootCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"run", spec, "--isolation-request", request, "--isolation-report", spec})
	err = cmd.Execute()
	require.ErrorContains(t, err, "must not be the same file")
	after, err := os.ReadFile(spec)
	require.NoError(t, err)
	require.Equal(t, before, after)

	resetRunGlobals()
	cmd = newRootCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"isolation", "preflight", "--request", request, "-o", request})
	require.ErrorContains(t, cmd.Execute(), "must not be the same file")
}

func TestIsolationReportNeverReplacesSelectedEvalsOrOutputs(t *testing.T) {
	t.Cleanup(resetRunGlobals)
	dir := t.TempDir()
	rejectedRequest := writeIsolationFile(t, dir, "rejected.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{"network":"restricted"}}`)
	admittedRequest := writeIsolationFile(t, dir, "admitted.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`)
	root := t.TempDir()
	skillDir := filepath.Join(root, "skill")
	require.NoError(t, os.MkdirAll(filepath.Join(skillDir, "tasks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: skill\ndescription: test\n---\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "tasks", "task.yaml"), []byte("id: task\nname: Task\ninputs:\n  prompt: hi\n"), 0o600))
	evalPath := filepath.Join(skillDir, "eval.yaml")
	evalBody := []byte("name: skill\nskill: skill\nversion: \"1.0\"\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\n  model: test-model\ntasks:\n  - \"tasks/*.yaml\"\n")
	require.NoError(t, os.WriteFile(evalPath, evalBody, 0o600))

	run := func(args ...string) error {
		resetRunGlobals()
		cmd := newRootCommand()
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(append([]string{"run"}, args...))
		return cmd.Execute()
	}

	for _, request := range []string{rejectedRequest, admittedRequest} {
		err := run("--discover", root, "--isolation-request", request, "--isolation-report", evalPath)
		require.ErrorContains(t, err, "already exists")
		after, readErr := os.ReadFile(evalPath)
		require.NoError(t, readErr)
		require.Equal(t, evalBody, after, "a selected eval must never be replaced by the report")
	}

	spec := createTestSpec(t, "mock")
	results := filepath.Join(dir, "results.json")
	for name, tc := range map[string]struct {
		report string
		args   []string
		want   string
	}{
		"junit reporter": {filepath.Join(dir, "junit.xml"), []string{"--reporter", "junit:" + filepath.Join(dir, "junit.xml")}, "must not be the same file"},
		"derived output": {filepath.Join(dir, "results_summary.json"), []string{"--output", results}, "derived from --output"},
		"output dir":     {filepath.Join(dir, "out", "isolation.json"), []string{"--output-dir", filepath.Join(dir, "out")}, "outside --output-dir"},
		"snapshot dir":   {filepath.Join(dir, "snaps", "task-run1.json"), []string{"--snapshot", filepath.Join(dir, "snaps")}, "outside --snapshot"},
		"transcript dir": {filepath.Join(dir, "transcripts", "isolation.json"), []string{"--transcript-dir", filepath.Join(dir, "transcripts")}, "outside --transcript-dir"},
	} {
		t.Run(name, func(t *testing.T) {
			err := run(append([]string{spec, "--isolation-request", admittedRequest, "--isolation-report", tc.report}, tc.args...)...)
			require.ErrorContains(t, err, tc.want)
			_, statErr := os.Stat(tc.report)
			require.True(t, os.IsNotExist(statErr), "the report must not be written when an output would replace it")
			if parent := filepath.Dir(tc.report); parent != dir {
				_, statErr = os.Stat(parent)
				require.True(t, os.IsNotExist(statErr), "no runner may start and create the output directory")
			}
		})
	}

	previous := filepath.Join(dir, "previous.json")
	previousBody := []byte(`{"kind":"waza.execution-isolation-preflight","schema_version":"1.0"}`)
	require.NoError(t, os.WriteFile(previous, previousBody, 0o644))
	err := run(spec, "--isolation-request", admittedRequest, "--isolation-report", previous, "--otel-exporter", "file", "--otel-file", previous)
	require.ErrorContains(t, err, "must not be the same file")
	after, err := os.ReadFile(previous)
	require.NoError(t, err)
	require.Equal(t, previousBody, after, "the telemetry exporter must not truncate the previous report")

	compatReport := filepath.Join(dir, "compat.json")
	err = run(spec, "--runner-compat", "--isolation-request", admittedRequest, "--isolation-report", compatReport)
	require.ErrorContains(t, err, "runner compatibility cannot preserve")
	_, statErr := os.Stat(compatReport)
	require.True(t, os.IsNotExist(statErr), "runner compatibility must not publish an isolation report")

	report := filepath.Join(dir, "published.json")
	require.NoError(t, os.WriteFile(report, []byte("replaced"), 0o644))
	publishedIsolationReport = &struct {
		path string
		data []byte
	}{report, []byte("original")}
	require.ErrorContains(t, verifyPublishedIsolationReport(), "was replaced or removed during the run")

	runFailure := &ExitCodeError{Code: ExitTestFailed, Err: errors.New("grader failed")}
	publishedIsolationReport = &struct {
		path string
		data []byte
	}{report, []byte("original")}
	err = withIsolationEvidence(runFailure)
	var exitErr *ExitCodeError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, ExitError, exitErr.Code, "lost isolation evidence is an operational error even when the run failed")
	require.ErrorContains(t, err, "was replaced or removed during the run")
	require.ErrorContains(t, err, "grader failed")
	require.Equal(t, runFailure, withIsolationEvidence(runFailure), "without a published report the run error is unchanged")
}

type stubIsolationProvider struct{ dimension executionisolation.Dimension }

func (stubIsolationProvider) Name() string { return "stub-sandbox" }

func (p stubIsolationProvider) Discover(context.Context) executionisolation.Discovery {
	return executionisolation.Discovery{Status: executionisolation.ProviderAvailable, EnforcedBy: "stub", Claims: []executionisolation.Claim{{
		Dimension: p.dimension,
		Probe: func(context.Context) executionisolation.ProbeResult {
			return executionisolation.ProbeResult{Outcome: executionisolation.Enforced, Detail: "stub enforcement"}
		},
	}}}
}

func TestCheckSpecIsolationRejectsMCPServerEnv(t *testing.T) {
	t.Cleanup(func() { admittedIsolation = nil })
	spec := &models.EvalSpec{}
	spec.Config.ServerConfigs = map[string]any{
		"tools":  map[string]any{"command": "srv", "env": map[string]any{"TOKEN": "x"}},
		"cased":  map[string]any{"command": "srv", "Env": map[string]any{"API_KEY": "x"}},
		"plain":  map[string]any{"command": "srv"},
		"remote": map[string]any{"type": "http", "url": "https://example.test/mcp", "env": map[string]any{"IGNORED": "x"}},
	}
	admittedIsolation = nil
	require.NoError(t, checkSpecIsolation(spec))

	admittedIsolation = &executionisolation.Report{Dimensions: []executionisolation.Capability{
		{Dimension: executionisolation.Network, Effective: executionisolation.EffectiveRestricted},
	}}
	require.NoError(t, checkSpecIsolation(spec), "env injection only matters when environment is restricted")

	admittedIsolation.Dimensions = append(admittedIsolation.Dimensions, executionisolation.Capability{
		Dimension: executionisolation.Environment, Effective: executionisolation.EffectiveRestricted,
	})
	err := checkSpecIsolation(spec)
	require.ErrorContains(t, err, "mcp_servers cased, tools set environment variables")
	exitErr, ok := errors.AsType[*ExitCodeError](err)
	require.True(t, ok)
	require.Equal(t, ExitError, exitErr.Code)
}

func TestRunChecksEverySpecIsolationBeforeExecution(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	isolationProviders = func(*executionisolation.HostDeclaration, string) []executionisolation.Provider {
		return []executionisolation.Provider{stubIsolationProvider{executionisolation.Environment}}
	}
	dir := t.TempDir()
	request := writeIsolationFile(t, dir, "request.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{"environment":"restricted"}}`)
	root := t.TempDir()
	writeSkill := func(name, extraConfig string) {
		skillDir := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Join(skillDir, "tasks"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: test\n---\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "tasks", "task.yaml"), []byte("id: task\nname: Task\ninputs:\n  prompt: hi\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "eval.yaml"), []byte("name: "+name+"\nskill: "+name+"\nversion: \"1.0\"\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\n  model: test-model\n"+extraConfig+"tasks:\n  - \"tasks/*.yaml\"\n"), 0o600))
	}
	writeSkill("a-clean", "")
	writeSkill("b-tools", "  mcp_servers:\n    tools:\n      command: srv\n      Env:\n        API_KEY: x\n")
	spec, err := models.LoadEvalSpec(filepath.Join(root, "b-tools", "eval.yaml"))
	require.NoError(t, err)
	require.Contains(t, spec.Config.ServerConfigs, "tools", "fixture must place mcp_servers under config")

	executed := false
	newBenchmarkRunner = func(cfg *config.EvalConfig, engine execution.AgentEngine, opts ...orchestration.RunnerOption) benchmarkRunner {
		executed = true
		return orchestration.NewEvalRunner(cfg, engine, opts...)
	}
	reportPath := filepath.Join(dir, "isolation.json")
	cmd := newRootCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"run", "--discover", root, "--isolation-request", request, "--isolation-report", reportPath})
	err = cmd.Execute()
	require.ErrorContains(t, err, "mcp_servers tools set environment variables")
	require.False(t, executed, "an earlier spec must not run when a later spec breaks the admitted isolation")
	_, statErr := os.Stat(reportPath)
	require.True(t, os.IsNotExist(statErr), "an admission withdrawn by a spec check must not be published")
}

func TestWriteIsolationReportNeverWritesThroughForeignFiles(t *testing.T) {
	dir := t.TempDir()
	report := []byte(`{"kind":"waza.execution-isolation-preflight","schema_version":"1.0","decision":"admitted"}`)

	fresh := filepath.Join(dir, "fresh.json")
	require.NoError(t, writeIsolationReport(fresh, report))
	data, err := os.ReadFile(fresh)
	require.NoError(t, err)
	require.Equal(t, report, data)

	// A destination that exists when the report is published, whether a
	// previous report or a file created concurrently, is never replaced.
	require.ErrorContains(t, writeIsolationReport(fresh, []byte("{}")), "already exists")
	data, err = os.ReadFile(fresh)
	require.NoError(t, err)
	require.Equal(t, report, data)

	foreign := filepath.Join(dir, "eval.yaml")
	foreignBody := []byte("name: keep\n")
	require.NoError(t, os.WriteFile(foreign, foreignBody, 0o644))
	require.ErrorContains(t, writeIsolationReport(foreign, report), "already exists")
	data, err = os.ReadFile(foreign)
	require.NoError(t, err)
	require.Equal(t, foreignBody, data)

	link := filepath.Join(dir, "link.json")
	target := filepath.Join(dir, "target.json")
	if err := os.Symlink(target, link); err == nil {
		require.ErrorContains(t, writeIsolationReport(link, report), "already exists")
		_, statErr := os.Stat(target)
		require.True(t, os.IsNotExist(statErr), "a dangling symlink must not be followed")
	}
}

func TestIsolationReportAliasesAreRejectedBeforeExecution(t *testing.T) {
	t.Cleanup(resetRunGlobals)
	dir := t.TempDir()
	request := writeIsolationFile(t, dir, "admitted.json",
		`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`)
	spec := createTestSpec(t, "mock")
	run := func(args ...string) error {
		resetRunGlobals()
		cmd := newRootCommand()
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(append([]string{"run", spec, "--isolation-request", request}, args...))
		return cmd.Execute()
	}

	real := filepath.Join(dir, "real")
	require.NoError(t, os.Mkdir(real, 0o755))
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(real, alias); err == nil {
		err := run("--output", filepath.Join(real, "results.json"), "--isolation-report", filepath.Join(alias, "results.json"))
		require.ErrorContains(t, err, "must not be the same file")
		err = run("--output-dir", filepath.Join(real, "out"), "--isolation-report", filepath.Join(alias, "out", "isolation.json"))
		require.ErrorContains(t, err, "outside --output-dir")
		entries, readErr := os.ReadDir(real)
		require.NoError(t, readErr)
		require.Empty(t, entries, "no runner may start for an aliased destination")
	}

	work := t.TempDir()
	t.Chdir(work)
	err := run("--session-log", "--isolation-report", "20260101T000000Z-session.jsonl")
	require.ErrorContains(t, err, "replaced by the session log")
	entries, readErr := os.ReadDir(work)
	require.NoError(t, readErr)
	require.Empty(t, entries, "no session log or report may be written")
}
