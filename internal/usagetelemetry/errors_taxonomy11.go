package usagetelemetry

// Taxonomy 1.1 codes, emitted on schema 1.3 (schemas/usage-error-taxonomy-1.1.json).
const (
	ErrorRunSpecNotFound           ErrorCode = "run_spec_not_found"
	ErrorRunSpecInvalid            ErrorCode = "run_spec_invalid"
	ErrorRunModuleOfflineMissing   ErrorCode = "run_module_offline_unavailable"
	ErrorRunProgramGraderUntrusted ErrorCode = "run_program_grader_untrusted"
)

var _ = registerErrors(
	ErrorSpec{Code: ErrorRunSpecNotFound, Stage: "input", Taxonomy: ErrorTaxonomy11Version, Schema: "1.3", Fault: FaultUser,
		Hint: "Check the eval spec path, or run from the directory that contains it."},
	ErrorSpec{Code: ErrorRunSpecInvalid, Stage: "input", Taxonomy: ErrorTaxonomy11Version, Schema: "1.3", Fault: FaultUser,
		Hint: "Fix the eval spec errors shown above; the eval YAML reference lists every field."},
	ErrorSpec{Code: ErrorRunModuleOfflineMissing, Stage: "input", Taxonomy: ErrorTaxonomy11Version, Schema: "1.3", Fault: FaultUser,
		Hint: "Run `waza get` while online to cache the module, then retry offline."},
	ErrorSpec{Code: ErrorRunProgramGraderUntrusted, Stage: "input", Taxonomy: ErrorTaxonomy11Version, Schema: "1.3", Fault: FaultUser,
		Hint: "Trust the remote program grader with `waza add --allow-exec`, or remove it from the spec."},
)
