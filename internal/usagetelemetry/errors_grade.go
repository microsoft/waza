package usagetelemetry

// Taxonomy 1.3 waza grade codes, emitted on schema 1.5
// (schemas/usage-error-taxonomy-1.3.json).
const (
	ErrorGradeSpecNotFound          ErrorCode = "grade_spec_not_found"
	ErrorGradeSpecInvalid           ErrorCode = "grade_spec_invalid"
	ErrorGradeTaskUnavailable       ErrorCode = "grade_task_unavailable"
	ErrorGradeUnsupportedMode       ErrorCode = "grade_unsupported_mode"
	ErrorGradeWorkspaceInvalid      ErrorCode = "grade_workspace_invalid"
	ErrorGradeResultsUnreadable     ErrorCode = "grade_results_unreadable"
	ErrorGradeResultsInvalid        ErrorCode = "grade_results_invalid"
	ErrorGradeResultsNoMatchingRuns ErrorCode = "grade_results_no_matching_runs"
	ErrorGradeEvidenceInvalid       ErrorCode = "grade_evidence_invalid"
)

var _ = registerErrors(
	runSpec13(ErrorGradeSpecNotFound, "input", FaultUser, "Check the eval spec path passed to `waza grade`."),
	runSpec13(ErrorGradeSpecInvalid, "input", FaultUser, "Fix the eval spec, and run `waza check` on it to see the problem."),
	runSpec13(ErrorGradeTaskUnavailable, "input", FaultUser, "Select an enabled task ID from the eval, or add an enabled task."),
	runSpec13(ErrorGradeUnsupportedMode, "input", FaultUser, "Rerun pairwise or continue_session graders with `waza run`, and judge evidence bundles without `--evidence-snapshot`."),
	runSpec13(ErrorGradeWorkspaceInvalid, "input", FaultUser, "Point `--workspace` at the preserved workspace directory from the original run."),
	runSpec13(ErrorGradeResultsUnreadable, "input", FaultUser, "Pass a readable results file written by `waza run --output`."),
	runSpec13(ErrorGradeResultsInvalid, "input", FaultUser, "Use an unmodified results file written by `waza run --output` for this eval."),
	runSpec13(ErrorGradeResultsNoMatchingRuns, "input", FaultUser, "Use results from the same eval that include a recorded run for each selected task."),
	runSpec13(ErrorGradeEvidenceInvalid, "input", FaultUser, "Pass a readable, valid `--evidence-snapshot` from the same run as the results file, or record a fresh run with `waza run`."),
)
