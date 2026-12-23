package usagetelemetry

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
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

// ErrorTaxonomy13Version is carried by schema 1.5 usage events
// (schemas/usage-error-taxonomy-1.3.json).
const ErrorTaxonomy13Version = "1.3"

// ErrorCode is one typed cause from the closed error taxonomy. Callers
// select a code only from an errors.Is sentinel or exact typed diagnostic;
// unknown causes use NoErrorCode and keep the unchanged 1.0 event.
type ErrorCode string

// NoErrorCode marks an unclassified failure. It counts as FaultWaza.
const NoErrorCode ErrorCode = ""

// Fault says whose problem a failure is. It is published per code in
// schemas/usage-error-taxonomy-1.2.json and is never an event field.
type Fault string

// Fault classes. Unclassified failures count as FaultWaza.
const (
	FaultUser     Fault = "user"
	FaultExternal Fault = "external"
	FaultWaza     Fault = "waza"
)

// ErrorSpec registers one code. Hint is one static sentence and never
// carries runtime values. Service names the outside service of an external
// fault and is empty otherwise.
type ErrorSpec struct {
	Code     ErrorCode
	Stage    string
	Taxonomy string
	Schema   string
	Fault    Fault
	Service  string
	Hint     string
}

var errorRegistry = map[ErrorCode]ErrorSpec{}

// registerErrors adds codes to the registry. Each area registers its codes
// from its own file with `var _ = registerErrors(...)`, so adding codes never
// edits a shared table. It panics on a duplicate or incomplete entry.
func registerErrors(specs ...ErrorSpec) struct{} {
	for _, spec := range specs {
		if err := validateErrorSpec(spec); err != nil {
			panic(err)
		}
		if _, dup := errorRegistry[spec.Code]; dup {
			panic(fmt.Sprintf("usagetelemetry: error code %q registered twice", spec.Code))
		}
		errorRegistry[spec.Code] = spec
	}
	return struct{}{}
}

func validateErrorSpec(spec ErrorSpec) error {
	switch {
	case spec.Code == NoErrorCode || spec.Stage == "" || spec.Taxonomy == "" || spec.Schema == "":
		return fmt.Errorf("usagetelemetry: error code %q has no code, stage, taxonomy or schema", spec.Code)
	case spec.Fault != FaultUser && spec.Fault != FaultExternal && spec.Fault != FaultWaza:
		return fmt.Errorf("usagetelemetry: error code %q has invalid fault %q", spec.Code, spec.Fault)
	case (spec.Fault == FaultExternal) != (spec.Service != ""):
		return fmt.Errorf("usagetelemetry: error code %q must name a service only for an external fault", spec.Code)
	case !strings.HasSuffix(spec.Hint, ".") || strings.ContainsAny(spec.Hint, "\r\n") ||
		strings.Contains(spec.Hint, ". ") || strings.Contains(spec.Hint, "? ") || strings.Contains(spec.Hint, "! "):
		return fmt.Errorf("usagetelemetry: error code %q needs a one-sentence hint", spec.Code)
	}
	return nil
}

// LookupError returns the registered entry for a code.
func LookupError(code ErrorCode) (ErrorSpec, bool) {
	spec, ok := errorRegistry[code]
	return spec, ok
}

// RegisteredErrors returns every registered entry sorted by code.
func RegisteredErrors() []ErrorSpec {
	specs := slices.Collect(maps.Values(errorRegistry))
	slices.SortFunc(specs, func(a, b ErrorSpec) int { return strings.Compare(string(a.Code), string(b.Code)) })
	return specs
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

// errorTaxonomy11On gates schema 1.3 emission. The collector validates and
// stores schema 1.3 (#1256). With it off, taxonomy 1.1 causes keep the
// unchanged 1.0 event.
var errorTaxonomy11On = true

// errorTaxonomy12On gates schema 1.4 emission. It stays off until the
// collector validates and stores schema 1.4 (#1256); until then taxonomy 1.2
// causes keep the unchanged 1.0 event.
var errorTaxonomy12On = false

// errorTaxonomy13On gates schema 1.5 emission. It stays off until the
// collector validates and stores schema 1.5 (#1636); until then taxonomy 1.3
// causes keep the unchanged 1.0 event.
var errorTaxonomy13On = false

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
	entry, ok := errorRegistry[code]
	if !ok || (entry.Taxonomy == ErrorTaxonomy11Version && !errorTaxonomy11On) ||
		(entry.Taxonomy == ErrorTaxonomy12Version && !errorTaxonomy12On) ||
		(entry.Taxonomy == ErrorTaxonomy13Version && !errorTaxonomy13On) {
		return nil
	}
	extra := map[string]any{"schema_version": entry.Schema, "taxonomy_version": entry.Taxonomy,
		"error_code": string(code), "error_stage": entry.Stage}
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
