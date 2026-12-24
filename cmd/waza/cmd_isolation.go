package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/copilotconfig"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/executionisolation"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/telemetry"
	"github.com/spf13/cobra"
)

// isolationPreflightNow is the preflight clock; tests may replace it.
var isolationPreflightNow = time.Now

func newIsolationCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "isolation",
		Short: "Discover and preflight portable execution isolation capabilities",
		Long: `Discover which isolation boundaries a host or runtime provider can prove,
and reject requested boundaries that cannot be shown to hold before execution.

Waza enforces no boundary itself. Enforcement belongs to an outer host or
runtime declared with --host, or to the Copilot-native sandbox (#544) when
that integration is present (absent in this build).`,
	}
	cmd.AddCommand(newIsolationPreflightCommand())
	return cmd
}

func newIsolationPreflightCommand() *cobra.Command {
	var requestPath, hostPath, workspace, output string
	cmd := &cobra.Command{
		Use:   "preflight",
		Short: "Probe host isolation capabilities and match them against a request",
		Long: `Probe every isolation boundary a provider claims by attempting the violation,
then match the results against an optional request. Prints the
waza.execution-isolation-preflight 1.0 report as JSON.

Without --request every dimension is unrestricted, which reports host
discovery only. Exit code 1 means a requested boundary is unavailable; exit
code 2 means invalid input.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			report, err := isolationPreflight(cmd.Context(), requestPath, hostPath, workspace, "")
			if err != nil {
				return &ExitCodeError{Code: ExitError, Err: err}
			}
			data, err := report.Encode()
			if err != nil {
				return &ExitCodeError{Code: ExitError, Err: err}
			}
			if output != "" {
				if err := distinctReportPath(output, requestPath, hostPath); err != nil {
					return &ExitCodeError{Code: ExitError, Err: err}
				}
				if err := writeIsolationReport(output, data); err != nil {
					return &ExitCodeError{Code: ExitError, Err: err}
				}
			}
			if _, err := cmd.OutOrStdout().Write(data); err != nil {
				return err
			}
			if err := report.Admit(); err != nil {
				return &ExitCodeError{Code: ExitTestFailed, Err: err, Verdict: true}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&requestPath, "request", "", "Isolation request JSON (waza.execution-isolation-request 1.0)")
	cmd.Flags().StringVar(&hostPath, "host", "", "Host isolation declaration JSON (waza.execution-isolation-host 1.0)")
	cmd.Flags().StringVar(&workspace, "workspace", "", "Workspace the execution will use (default: a fresh temporary directory)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Also write the report to this file")
	return cmd
}

func readIsolationDocument(path, label string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading isolation %s: %w", label, err)
	}
	return data, nil
}

// isolationPreflight loads the request and host declaration and runs the
// preflight against the default providers. An empty workspace is replaced by
// a fresh temporary directory, matching how task workspaces are created.
func isolationPreflight(ctx context.Context, requestPath, hostPath, workspace, workspaceRoot string) (result *executionisolation.Report, resultErr error) {
	request := executionisolation.Request{Kind: executionisolation.RequestKind, SchemaVersion: executionisolation.Version}
	if requestPath != "" {
		data, err := readIsolationDocument(requestPath, "request")
		if err != nil {
			return nil, err
		}
		if request, err = executionisolation.ParseRequest(data); err != nil {
			return nil, err
		}
	}
	var host *executionisolation.HostDeclaration
	if hostPath != "" {
		data, err := readIsolationDocument(hostPath, "host declaration")
		if err != nil {
			return nil, err
		}
		if host, err = executionisolation.ParseHostDeclaration(data); err != nil {
			return nil, err
		}
	}
	if workspace == "" {
		dir, cleanup, err := allocateIsolationProbeWorkspace(workspaceRoot)
		if err != nil {
			return nil, err
		}
		defer func() {
			if cleanupErr := cleanup(); cleanupErr != nil {
				resultErr = errors.Join(
					resultErr,
					fmt.Errorf("cleaning isolation probe workspace %q: %w", dir, cleanupErr),
				)
			}
		}()
		workspace = dir
	}
	if ctx == nil {
		ctx = context.Background()
	}
	providers := isolationProviders(host, workspace)
	return executionisolation.Preflight(ctx, request, providers, isolationPreflightNow()), nil
}

// allocateIsolationProbeWorkspace creates only the temporary probe. A missing
// custom root remains absent until execution passes admission and lazily
// creates it.
func allocateIsolationProbeWorkspace(workspaceRoot string) (string, func() error, error) {
	parentDir, err := isolationProbeParent(workspaceRoot)
	if err != nil {
		return "", nil, fmt.Errorf("locating isolation workspace root: %w", err)
	}
	dir, cleanup, err := execution.AllocateOwnedTempDir(parentDir, "waza-isolation-")
	if err != nil {
		return "", nil, fmt.Errorf("creating isolation probe workspace: %w", err)
	}
	return dir, cleanup, nil
}

// isolationProbeParent finds the deepest existing directory on the requested
// workspace-root path without creating any missing ancestors. Admission probes
// therefore never mutate the execution layout they are intended to validate.
func isolationProbeParent(workspaceRoot string) (string, error) {
	if workspaceRoot == "" {
		return "", nil
	}
	current := workspaceRoot
	for {
		info, err := os.Stat(current)
		if err == nil {
			if !info.IsDir() {
				return "", fmt.Errorf("%q is not a directory", current)
			}
			return current, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		current = parent
	}
}

// distinctDestinationPath refuses a destination that aliases another run path.
func distinctDestinationPath(destLabel, destPath string, others ...string) error {
	destInfo, destStatErr := os.Stat(destPath)
	for _, other := range others {
		if other == "" {
			continue
		}
		otherInfo, otherStatErr := os.Stat(other)
		if destStatErr == nil && otherStatErr == nil && os.SameFile(destInfo, otherInfo) {
			return fmt.Errorf("%s %s must not be the same file as %s", destLabel, destPath, other)
		}
	}

	dest, err := canonicalPath(destPath)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", destLabel, err)
	}
	for _, other := range others {
		if other == "" {
			continue
		}
		abs, err := canonicalPath(other)
		if err != nil {
			return fmt.Errorf("resolving path %s compared with %s: %w", other, destLabel, err)
		}
		same := abs == dest
		if !same &&
			filepath.Dir(abs) == filepath.Dir(dest) &&
			strings.EqualFold(filepath.Base(abs), filepath.Base(dest)) &&
			existingAncestorCaseInsensitive(filepath.Dir(dest)) {
			same = true
		}
		if same {
			return fmt.Errorf("%s %s must not be the same file as %s", destLabel, destPath, other)
		}
	}
	return nil
}

// existingAncestorCaseInsensitive reports whether the directory resolves an
// alternate-case child spelling to the same existing child entry.
func existingAncestorCaseInsensitive(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		alternate := swapASCIICase(entry.Name())
		if alternate == entry.Name() {
			continue
		}
		originalInfo, originalErr := os.Stat(filepath.Join(dir, entry.Name()))
		alternateInfo, alternateErr := os.Stat(filepath.Join(dir, alternate))
		return originalErr == nil && alternateErr == nil && os.SameFile(originalInfo, alternateInfo)
	}
	return false
}

// swapASCIICase provides an alternate spelling without creating an entry.
func swapASCIICase(path string) string {
	bytes := []byte(path)
	for index, value := range bytes {
		switch {
		case value >= 'a' && value <= 'z':
			bytes[index] = value - ('a' - 'A')
		case value >= 'A' && value <= 'Z':
			bytes[index] = value + ('a' - 'A')
		}
	}
	return string(bytes)
}

// distinctReportPath protects an isolation report from colliding with a run
// input or output.
func distinctReportPath(reportPath string, others ...string) error {
	return distinctDestinationPath("isolation report path", reportPath, others...)
}

// canonicalPath returns the absolute path with symlinks resolved in its
// longest existing ancestor; the missing remainder is appended unchanged.
func canonicalPath(path string) (string, error) {
	abs := path
	if !filepath.IsAbs(abs) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		abs = appendRawPath(cwd, abs)
	}
	existing, rest := abs, ""
	for {
		if resolved, err := filepath.EvalSymlinks(existing); err == nil {
			return appendRawPath(resolved, rest), nil
		}
		parent, base := splitRawPath(existing)
		if parent == existing {
			return abs, nil
		}
		rest = appendRawPath(base, rest)
		existing = parent
	}
}

// appendRawPath joins path components without cleaning dot segments whose
// meaning can change after an earlier symlink is resolved.
func appendRawPath(parent, child string) string {
	if child == "" {
		return parent
	}
	if parent == "" {
		return child
	}
	if os.IsPathSeparator(parent[len(parent)-1]) {
		return parent + child
	}
	return parent + string(filepath.Separator) + child
}

// splitRawPath removes one final component without cleaning earlier dot
// segments. canonicalPath uses it to preserve symlink traversal semantics.
func splitRawPath(path string) (string, string) {
	volumeEnd := len(filepath.VolumeName(path))
	end := len(path)
	for end > volumeEnd+1 && os.IsPathSeparator(path[end-1]) {
		end--
	}
	for index := end - 1; index >= volumeEnd; index-- {
		if !os.IsPathSeparator(path[index]) {
			continue
		}
		parentEnd := index
		if index == volumeEnd {
			parentEnd++
		}
		return path[:parentEnd], path[index+1 : end]
	}
	return path[:end], ""
}

// isolationProviders discovers the capability providers; tests replace it.
var isolationProviders = executionisolation.DefaultProviders

// telemetryFilePath is the span file the OpenTelemetry file exporter will
// truncate, or empty when no file exporter is configured.
func telemetryFilePath() string {
	if otelExporter == string(telemetry.ExporterFile) {
		return otelFile
	}
	return ""
}

// validateTelemetryFileDestination prevents the telemetry exporter from
// truncating an isolation request or host declaration.
func validateTelemetryFileDestination() error {
	spanFile := telemetryFilePath()
	if spanFile == "" {
		return nil
	}
	return distinctDestinationPath("--otel-file", spanFile, isolationRequestPath, isolationHostPath, isolationReportPath)
}

// writeIsolationReport publishes a report by exclusive creation only. An
// existing destination of any kind (a previous report, an input, a symlink or
// a FIFO) is refused without being opened or read, and a file or symlink that
// appears concurrently makes the create fail instead of being overwritten.
func writeIsolationReport(path string, data []byte) error {
	if err := reportAbsent(path); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("writing isolation report: %w", err)
	}
	_, writeErr := file.Write(data)
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return fmt.Errorf("writing isolation report: %w", writeErr)
	}
	return nil
}

// reportAbsent refuses an existing destination before any probe or run, so
// the report is never written over an existing file.
func reportAbsent(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("refusing to write isolation report %s: the path already exists; remove it or choose a new path", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("checking isolation report path: %w", err)
	}
	return nil
}

// reportClearOfRunOutputs refuses a report path that a run output writer
// would replace: --output and the files derived from it, JUnit reporters,
// the telemetry span file, and anything inside a directory a run writer owns.
func reportClearOfRunOutputs(reportPath string) error {
	destinations := []string{outputPath, telemetryFilePath()}
	for _, reporter := range reporters {
		if path, ok := strings.CutPrefix(reporter, "junit:"); ok {
			destinations = append(destinations, path)
		}
	}
	if err := distinctReportPath(reportPath, destinations...); err != nil {
		return err
	}
	report, err := canonicalPath(reportPath)
	if err != nil {
		return fmt.Errorf("resolving isolation report path: %w", err)
	}
	if outputPath != "" {
		output, err := canonicalPath(outputPath)
		if err == nil {
			ext := filepath.Ext(output)
			derivedPrefix := strings.TrimSuffix(output, ext) + "_"
			if strings.HasPrefix(strings.ToLower(report), strings.ToLower(derivedPrefix)) && strings.EqualFold(filepath.Ext(report), ext) {
				return fmt.Errorf("isolation report path %s may be replaced by a file derived from --output %s", reportPath, outputPath)
			}
		}
	}
	ownedDirs := []struct{ flag, dir string }{
		{"--output-dir", outputDir},
		{"--snapshot", snapshotDir},
		{"--transcript-dir", transcriptDir},
	}
	if enableCache {
		ownedDirs = append(ownedDirs, struct{ flag, dir string }{"--cache-dir", runCacheDir})
	}
	if sessionLog && sessionDir != "" {
		ownedDirs = append(ownedDirs, struct{ flag, dir string }{"--session-dir", sessionDir})
	}
	// Without --session-dir the session log goes to the current directory as
	// <UTC timestamp>-session.jsonl; only that name pattern is reserved there.
	if sessionLog && sessionDir == "" && strings.HasSuffix(strings.ToLower(filepath.Base(report)), "-session.jsonl") {
		if cwd, err := canonicalPath("."); err == nil && strings.EqualFold(filepath.Dir(report), cwd) {
			return fmt.Errorf("isolation report path %s may be replaced by the session log in the current directory", reportPath)
		}
	}
	for _, owned := range ownedDirs {
		if owned.dir == "" {
			continue
		}
		dir, err := canonicalPath(owned.dir)
		if err != nil {
			continue
		}
		if rel, err := filepath.Rel(dir, report); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("isolation report path %s must be outside %s %s", reportPath, owned.flag, owned.dir)
		}
	}
	return nil
}

// publishedIsolationReport records the report bytes written for an admitted
// run so the run can confirm no later writer replaced them.
var publishedIsolationReport *struct {
	path string
	data []byte
}

// verifyPublishedIsolationReport fails the run when the admitted report was
// replaced after it was written.
func verifyPublishedIsolationReport() error {
	published := publishedIsolationReport
	if published == nil {
		return nil
	}
	publishedIsolationReport = nil
	data, err := os.ReadFile(published.path)
	if err != nil || !bytes.Equal(data, published.data) {
		return &ExitCodeError{Code: ExitError, Err: fmt.Errorf("isolation report %s was replaced or removed during the run; choose a report path no other output uses", published.path)}
	}
	return nil
}

// withIsolationEvidence verifies the published report after a run. Lost
// isolation evidence always surfaces as an operational error; an earlier run
// error is kept as context rather than masking it.
func withIsolationEvidence(runErr error) error {
	err := verifyPublishedIsolationReport()
	if err == nil {
		return runErr
	}
	if runErr == nil {
		return err
	}
	return &ExitCodeError{Code: ExitError, Err: fmt.Errorf("%w; the run also failed: %w", err, runErr)}
}

// admittedIsolation is the report admitted by the run gate, consulted once
// each eval spec is loaded.
var admittedIsolation *executionisolation.Report

// pendingIsolationReport holds an admitted report until every selected eval
// spec has passed checkSpecIsolation, so the artifact never records an
// admission that the run later withdraws.
var pendingIsolationReport *struct {
	path string
	data []byte
}

// validateIsolationReportDestinationBeforeSetup prevents earlier writers such
// as the telemetry file exporter from truncating a requested report path.
func validateIsolationReportDestinationBeforeSetup(args []string) error {
	if isolationReportPath == "" {
		return nil
	}
	if isolationRequestPath == "" && isolationHostPath == "" {
		return &ExitCodeError{Code: ExitError, Err: errors.New("--isolation-report requires --isolation-request or --isolation-host")}
	}
	protected := append(slices.Clone(args), outputPath, telemetryFilePath(), isolationRequestPath, isolationHostPath)
	if err := distinctReportPath(isolationReportPath, protected...); err != nil {
		return &ExitCodeError{Code: ExitError, Err: err}
	}
	if err := reportAbsent(isolationReportPath); err != nil {
		return &ExitCodeError{Code: ExitError, Err: err}
	}
	return nil
}

// runIsolationGate runs the preflight for `waza run` before any execution.
// It writes the report when requested and refuses to continue on rejection.
// protected lists the run's inputs and outputs the report must not replace.
func runIsolationGate(ctx context.Context, requestPath, hostPath, reportPath string, stderr io.Writer, workspaceRoot string, protected ...string) error {
	if requestPath == "" && hostPath == "" {
		if reportPath != "" {
			return &ExitCodeError{Code: ExitError, Err: errors.New("--isolation-report requires --isolation-request or --isolation-host")}
		}
		return nil
	}
	if reportPath != "" {
		if err := distinctReportPath(reportPath, append(protected, requestPath, hostPath)...); err != nil {
			return &ExitCodeError{Code: ExitError, Err: err}
		}
		if err := reportAbsent(reportPath); err != nil {
			return &ExitCodeError{Code: ExitError, Err: err}
		}
	}
	report, err := isolationPreflight(ctx, requestPath, hostPath, "", workspaceRoot)
	if err != nil {
		return &ExitCodeError{Code: ExitError, Err: err}
	}
	var data []byte
	if reportPath != "" {
		if data, err = report.Encode(); err != nil {
			return err
		}
	}
	if err := report.Admit(); err != nil {
		if data != nil {
			if writeErr := writeIsolationReport(reportPath, data); writeErr != nil {
				return &ExitCodeError{Code: ExitError, Err: writeErr}
			}
		}
		return &ExitCodeError{Code: ExitError, Err: err}
	}
	admittedIsolation = report
	if data != nil {
		pendingIsolationReport = &struct {
			path string
			data []byte
		}{reportPath, data}
	}
	for _, capability := range report.Dimensions {
		if capability.Effective == executionisolation.EffectiveRestricted {
			_, _ = fmt.Fprintf(stderr, "isolation: %s restricted (enforced by %s)\n", capability.Dimension, capability.EnforcementSource)
		}
	}
	return nil
}

// admitRunSelection validates engine and fixture placement before isolation
// probing can allocate a workspace, then admits every selected spec as one run.
func admitRunSelection(cmd *cobra.Command, args, specPaths []string) error {
	resetIsolationState()
	if err := validateTelemetryFileDestination(); err != nil {
		return &ExitCodeError{Code: ExitError, Err: err}
	}
	if err := validateRunWorkspacePlacements(cmd, specPaths); err != nil {
		return err
	}
	protected := append(slices.Clone(args), outputPath, telemetryFilePath())
	if err := runIsolationGate(cmd.Context(), isolationRequestPath, isolationHostPath, isolationReportPath, cmd.ErrOrStderr(), resolvedWorkspaceRoot, protected...); err != nil {
		return err
	}
	return admitIsolationSpecs(specPaths)
}

// resetIsolationState prevents an earlier invocation's admission from
// influencing the current read-only placement pass.
func resetIsolationState() {
	admittedIsolation = nil
	pendingIsolationReport = nil
	publishedIsolationReport = nil
}

// admitIsolationSpecs checks every selected eval spec against the admitted
// isolation before the first one runs, then writes the pending report. It is
// a no-op without an isolation request.
func admitIsolationSpecs(specPaths []string) error {
	if admittedIsolation == nil {
		return nil
	}
	for _, path := range specPaths {
		inspectedSpec, inspectErr := models.InspectEvalSpecForAdmission(path)
		if inspectErr != nil {
			return recordPreModelRunAbort(
				&runSpecLoadError{path: path, err: fmt.Errorf("failed to inspect spec: %w", inspectErr)},
				skillSpecPath{evalSpecPath: path},
				inspectedSpec,
			)
		}
		spec, err := models.LoadEvalSpec(path)
		if err != nil {
			return recordPreModelRunAbort(
				&runSpecLoadError{path: path, err: fmt.Errorf("failed to load spec: %w", err)},
				skillSpecPath{evalSpecPath: path},
				inspectedSpec,
			)
		}
		if err := checkSpecIsolation(spec); err != nil {
			return recordPreModelRunAbort(err, skillSpecPath{evalSpecPath: path}, inspectedSpec)
		}
	}
	if pending := pendingIsolationReport; pending != nil {
		pendingIsolationReport = nil
		if err := distinctReportPath(pending.path, specPaths...); err != nil {
			return &ExitCodeError{Code: ExitError, Err: err}
		}
		if err := reportClearOfRunOutputs(pending.path); err != nil {
			return &ExitCodeError{Code: ExitError, Err: err}
		}
		if err := writeIsolationReport(pending.path, pending.data); err != nil {
			return &ExitCodeError{Code: ExitError, Err: err}
		}
		if err := reportClearOfRunOutputs(pending.path); err != nil {
			return &ExitCodeError{Code: ExitError, Err: err}
		}
		publishedIsolationReport = pending
	}
	return nil
}

// checkSpecIsolation rejects an eval whose configuration injects environment
// variables into MCP server processes while the environment boundary is
// restricted: those variables are set after the preflight and never probed.
func checkSpecIsolation(spec *models.EvalSpec) error {
	if admittedIsolation == nil || spec == nil {
		return nil
	}
	restricted := slices.ContainsFunc(admittedIsolation.Dimensions, func(c executionisolation.Capability) bool {
		return c.Dimension == executionisolation.Environment && c.Effective == executionisolation.EffectiveRestricted
	})
	if !restricted {
		return nil
	}
	var injecting []string
	for name, config := range spec.Config.ServerConfigs {
		server, ok := config.(map[string]any)
		if !ok {
			continue
		}
		// Mirror the runtime's transport selection and decoding so every key
		// spelling it accepts for env is also seen here.
		if serverType, _ := server["type"].(string); serverType != "" && !strings.EqualFold(serverType, "stdio") {
			continue
		}
		stdio, err := copilotconfig.DecodeMCPStdioServer(server)
		if err == nil && len(stdio.Env) > 0 {
			injecting = append(injecting, name)
		}
	}
	if len(injecting) == 0 {
		return nil
	}
	slices.Sort(injecting)
	return &ExitCodeError{Code: ExitError, Err: fmt.Errorf("environment isolation is restricted, but mcp_servers %s set environment variables the isolation preflight cannot verify; remove their env entries or do not request environment isolation", strings.Join(injecting, ", "))}
}
