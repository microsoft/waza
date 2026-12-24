package usagetelemetry

// Taxonomy 1.3 waza grade and waza quality codes, emitted on schema 1.5
// (schemas/usage-error-taxonomy-1.3.json).
const (
	ErrorGradeSpecNotFound             ErrorCode = "grade_spec_not_found"
	ErrorGradeSpecInvalid              ErrorCode = "grade_spec_invalid"
	ErrorGradeTaskUnavailable          ErrorCode = "grade_task_unavailable"
	ErrorGradeUnsupportedMode          ErrorCode = "grade_unsupported_mode"
	ErrorGradeWorkspaceInvalid         ErrorCode = "grade_workspace_invalid"
	ErrorGradeResultsUnreadable        ErrorCode = "grade_results_unreadable"
	ErrorGradeResultsInvalid           ErrorCode = "grade_results_invalid"
	ErrorGradeResultsNoMatchingRuns    ErrorCode = "grade_results_no_matching_runs"
	ErrorGradeEvidenceInvalid          ErrorCode = "grade_evidence_invalid"
	ErrorGradeJudgeProviderFailed      ErrorCode = "grade_judge_provider_failed"
	ErrorGradeJudgeStartFailed         ErrorCode = "grade_judge_start_failed"
	ErrorGradeJudgeSessionCreateFailed ErrorCode = "grade_judge_session_create_failed"
	ErrorGradeJudgeSessionSendFailed   ErrorCode = "grade_judge_session_send_failed"
)

const (
	ErrorQualityInvalidOptions           ErrorCode = "quality_invalid_options"
	ErrorQualitySkillUnavailable         ErrorCode = "quality_skill_unavailable"
	ErrorQualitySkillInvalid             ErrorCode = "quality_skill_invalid"
	ErrorQualityJudgeProviderFailed      ErrorCode = "quality_judge_provider_failed"
	ErrorQualityJudgeStartFailed         ErrorCode = "quality_judge_start_failed"
	ErrorQualityJudgeAuthFailed          ErrorCode = "quality_judge_auth_failed"
	ErrorQualityJudgeSessionCreateFailed ErrorCode = "quality_judge_session_create_failed"
	ErrorQualityJudgeResponseInvalid     ErrorCode = "quality_judge_response_invalid"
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
	runSpec13(ErrorGradeJudgeProviderFailed, "initialize", FaultUser, hintCopilotProvider),
	runSpec13(ErrorGradeJudgeStartFailed, "initialize", FaultExternal, hintCopilotStart),
	runSpec13(ErrorGradeJudgeSessionCreateFailed, "execute", FaultExternal, hintCopilotService),
	runSpec13(ErrorGradeJudgeSessionSendFailed, "execute", FaultExternal, hintCopilotService),
	runSpec13(ErrorQualityInvalidOptions, "input", FaultUser, "Use `--format table` or `--format json`, and omit `--rubric`, which is reserved."),
	runSpec13(ErrorQualitySkillUnavailable, "input", FaultUser, "Pass an existing SKILL.md, or a skill directory that contains one."),
	runSpec13(ErrorQualitySkillInvalid, "input", FaultUser, hintSkillFrontmatter),
	runSpec13(ErrorQualityJudgeProviderFailed, "initialize", FaultUser, hintCopilotProvider),
	runSpec13(ErrorQualityJudgeStartFailed, "initialize", FaultExternal, hintCopilotStart),
	runSpec13(ErrorQualityJudgeAuthFailed, "initialize", FaultExternal, hintCopilotAuth),
	runSpec13(ErrorQualityJudgeSessionCreateFailed, "execute", FaultExternal, hintCopilotService),
	runSpec13(ErrorQualityJudgeResponseInvalid, "execute", FaultExternal, "Retry, or choose another judge model with `--model`."),
)
