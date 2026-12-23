package usagetelemetry

import (
	"context"
	"maps"
	"time"
)

// ErrorTaxonomyVersion is the closed error taxonomy carried by schema 1.2
// usage events (schemas/usage-error-taxonomy-1.0.json).
const ErrorTaxonomyVersion = "1.0"

// ErrorTaxonomy11Version is carried by schema 1.3 usage events
// (schemas/usage-error-taxonomy-1.1.json).
const ErrorTaxonomy11Version = "1.1"

// ErrorTaxonomy12Version is carried by schema 1.4 usage events
// (schemas/usage-error-taxonomy-1.2.json).
const ErrorTaxonomy12Version = "1.2"

// ErrorCode is one typed cause from the closed 1.0 error taxonomy. Callers
// select a code only from an errors.Is sentinel or exact typed diagnostic;
// unknown causes use NoErrorCode and keep the unchanged 1.0 event.
type ErrorCode string

// Approved error codes. Their stages are fixed by the taxonomy.
const (
	NoErrorCode                     ErrorCode = ""
	ErrorAggregateInvalidInput      ErrorCode = "aggregate_invalid_input"
	ErrorIsolationInvalidInput      ErrorCode = "isolation_invalid_input"
	ErrorCopilotProviderFailed      ErrorCode = "copilot_provider_failed"
	ErrorCopilotStartFailed         ErrorCode = "copilot_start_failed"
	ErrorCopilotAuthFailed          ErrorCode = "copilot_auth_failed"
	ErrorCopilotSessionCreateFailed ErrorCode = "copilot_session_create_failed"
	ErrorCopilotSessionSendFailed   ErrorCode = "copilot_session_send_failed"

	ErrorRunSpecNotFound           ErrorCode = "run_spec_not_found"
	ErrorRunSpecInvalid            ErrorCode = "run_spec_invalid"
	ErrorRunModuleOfflineMissing   ErrorCode = "run_module_offline_unavailable"
	ErrorRunProgramGraderUntrusted ErrorCode = "run_program_grader_untrusted"

	ErrorRunCopilotProviderFailed      ErrorCode = "run_copilot_provider_failed"
	ErrorRunCopilotStartFailed         ErrorCode = "run_copilot_start_failed"
	ErrorRunCopilotAuthFailed          ErrorCode = "run_copilot_auth_failed"
	ErrorRunCopilotSessionCreateFailed ErrorCode = "run_copilot_session_create_failed"
	ErrorRunSetupHookFailed            ErrorCode = "run_setup_hook_failed"
	ErrorRunNoTasksSelected            ErrorCode = "run_no_tasks_selected"
)

type errorEntry struct{ stage, taxonomy, schema string }

var errorStages = map[ErrorCode]errorEntry{
	ErrorAggregateInvalidInput:      {"input", ErrorTaxonomyVersion, "1.2"},
	ErrorIsolationInvalidInput:      {"input", ErrorTaxonomyVersion, "1.2"},
	ErrorCopilotProviderFailed:      {"initialize", ErrorTaxonomyVersion, "1.2"},
	ErrorCopilotStartFailed:         {"initialize", ErrorTaxonomyVersion, "1.2"},
	ErrorCopilotAuthFailed:          {"initialize", ErrorTaxonomyVersion, "1.2"},
	ErrorCopilotSessionCreateFailed: {"execute", ErrorTaxonomyVersion, "1.2"},
	ErrorCopilotSessionSendFailed:   {"execute", ErrorTaxonomyVersion, "1.2"},
	ErrorRunSpecNotFound:            {"input", ErrorTaxonomy11Version, "1.3"},
	ErrorRunSpecInvalid:             {"input", ErrorTaxonomy11Version, "1.3"},
	ErrorRunModuleOfflineMissing:    {"input", ErrorTaxonomy11Version, "1.3"},
	ErrorRunProgramGraderUntrusted:  {"input", ErrorTaxonomy11Version, "1.3"},

	ErrorRunCopilotProviderFailed:      {"initialize", ErrorTaxonomy12Version, "1.4"},
	ErrorRunCopilotStartFailed:         {"initialize", ErrorTaxonomy12Version, "1.4"},
	ErrorRunCopilotAuthFailed:          {"initialize", ErrorTaxonomy12Version, "1.4"},
	ErrorRunCopilotSessionCreateFailed: {"execute", ErrorTaxonomy12Version, "1.4"},
	ErrorRunSetupHookFailed:            {"initialize", ErrorTaxonomy12Version, "1.4"},
	ErrorRunNoTasksSelected:            {"input", ErrorTaxonomy12Version, "1.4"},
}

// ErrorSource is the typed CLI provenance of an execution. Only explicit CLI
// boundaries attach it; shared services never infer it from caller data.
type ErrorSource string

// SourceRunnerRun marks executions started by `waza runner run`.
const SourceRunnerRun ErrorSource = "runner run"

// errorCollectionOn gates schema 1.2 emission. The collector accepts and
// validates schema 1.2 (#1256). Consent, opt-out, offline and CI policy
// still decide whether any event is sent; this only adds the typed fields.
var errorCollectionOn = true

// errorTaxonomy11On gates schema 1.3 emission. It stays off until the
// collector validates and stores schema 1.3 (#1256); until then taxonomy 1.1
// causes keep the unchanged 1.0 event.
var errorTaxonomy11On = false

// errorTaxonomy12On gates schema 1.4 emission. It stays off until the
// collector validates and stores schema 1.4 (#1256); until then taxonomy 1.2
// causes keep the unchanged 1.0 event.
var errorTaxonomy12On = false

type errorSourceKey struct{}

// WithErrorSource attaches typed CLI provenance to an execution context.
func WithErrorSource(ctx context.Context, source ErrorSource) context.Context {
	return context.WithValue(ctx, errorSourceKey{}, source)
}

// ErrorSourceFrom returns the typed CLI provenance, if any.
func ErrorSourceFrom(ctx context.Context) ErrorSource {
	source, _ := ctx.Value(errorSourceKey{}).(ErrorSource)
	return source
}

// RecordCommandError records one outer CLI invocation like RecordCommand,
// adding a typed error classification when error collection is enabled.
func RecordCommandError(command, outcome string, elapsed time.Duration, code ErrorCode) {
	c := current()
	if c == nil || c.policy.Nested {
		return
	}
	fields := map[string]any{"event": "command_completed", "command": canonicalCommand(command),
		"outcome": outcome, "duration_bucket": DurationBucket(elapsed)}
	c.enqueueClassified(fields, errorFields(code, ""))
}

// RecordExecutionError records one logical execution like RecordExecution,
// adding a typed error classification and its CLI provenance when error
// collection is enabled. Without a source no classification is sent.
func RecordExecutionError(surface, mode, outcome string, tasks int, elapsed time.Duration, source ErrorSource, code ErrorCode) {
	c := current()
	if c == nil {
		return
	}
	fields := map[string]any{"event": "execution_completed", "surface": surface, "execution_mode": mode,
		"outcome": outcome, "task_count_bucket": CountBucket(tasks), "duration_bucket": DurationBucket(elapsed)}
	var extra map[string]any
	if source != "" {
		extra = errorFields(code, source)
	}
	c.enqueueClassified(fields, extra)
}

func errorFields(code ErrorCode, source ErrorSource) map[string]any {
	entry, ok := errorStages[code]
	if !ok || (entry.taxonomy == ErrorTaxonomy11Version && !errorTaxonomy11On) ||
		(entry.taxonomy == ErrorTaxonomy12Version && !errorTaxonomy12On) {
		return nil
	}
	extra := map[string]any{"schema_version": entry.schema, "taxonomy_version": entry.taxonomy,
		"error_code": string(code), "error_stage": entry.stage}
	if source != "" {
		extra["command"] = string(source)
	}
	return extra
}

// enqueueClassified enqueues the schema 1.2 or 1.3 event when a typed classification
// is permitted and satisfies the contract. Otherwise, including any contract
// rejection, it enqueues the unchanged 1.0 event so usage evidence is kept.
func (c *client) enqueueClassified(fields, extra map[string]any) {
	observedAt := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if extra != nil && errorCollectionOn && !c.policy.CI {
		classified := maps.Clone(fields)
		maps.Copy(classified, extra)
		if c.enqueueLocked(classified, observedAt) {
			return
		}
	}
	c.enqueueLocked(fields, observedAt)
}
