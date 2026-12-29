package usagetelemetry

// Taxonomy 1.3 waza coverage codes, emitted on schema 1.5 (schemas/usage-error-taxonomy-1.3.json).
const (
	ErrorCoverageInvalidOptions    ErrorCode = "coverage_invalid_options"
	ErrorCoverageRootInvalid       ErrorCode = "coverage_root_invalid"
	ErrorCoverageNoSkills          ErrorCode = "coverage_no_skills"
	ErrorCoverageInputUnreadable   ErrorCode = "coverage_input_unreadable"
	ErrorCoverageOutputWriteFailed ErrorCode = "coverage_output_write_failed"
	ErrorCoverageCwdUnavailable    ErrorCode = "coverage_cwd_unavailable"
	ErrorCoverageConfigInvalid     ErrorCode = "coverage_config_invalid"
)

var _ = registerErrors(
	runSpec13(ErrorCoverageInvalidOptions, "input", FaultUser, "Use `--format text`, `markdown` or `json`."),
	runSpec13(ErrorCoverageRootInvalid, "input", FaultUser, "Pass a directory path, or run from the project root."),
	runSpec13(ErrorCoverageNoSkills, "input", FaultUser,
		"Run from the project root, or pass `--path` with the directory that holds your skills."),
	runSpec13(ErrorCoverageInputUnreadable, "input", FaultUser, "Check the read permissions of the skill and eval directories."),
	runSpec13(ErrorCoverageOutputWriteFailed, "execute", FaultUser, hintOutputWrite),
	runSpec13(ErrorCoverageCwdUnavailable, "input", FaultUser, hintCwdUnavailable),
	runSpec13(ErrorCoverageConfigInvalid, "input", FaultUser, "Fix the `.waza.yaml` errors shown above."),
)
