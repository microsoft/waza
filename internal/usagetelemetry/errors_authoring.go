package usagetelemetry

// Taxonomy 1.3 waza new eval codes, emitted on schema
// 1.5 (schemas/usage-error-taxonomy-1.3.json).
const (
	ErrorNewEvalInvalidOptions    ErrorCode = "new_eval_invalid_options"
	ErrorNewEvalSkillUnavailable  ErrorCode = "new_eval_skill_unavailable"
	ErrorNewEvalSkillInvalid      ErrorCode = "new_eval_skill_invalid"
	ErrorNewEvalOutputExists      ErrorCode = "new_eval_output_exists"
	ErrorNewEvalOutputWriteFailed ErrorCode = "new_eval_output_write_failed"
)

const hintSkillFrontmatter = "Fix the SKILL.md frontmatter so it has a valid name and description."

var _ = registerErrors(
	runSpec13(ErrorNewEvalInvalidOptions, "input", FaultUser, "Choose a valid eval name and template; `--template` needs `--scenario`."),
	runSpec13(ErrorNewEvalSkillUnavailable, "input", FaultUser, "Run from the skill's workspace, or create its SKILL.md first."),
	runSpec13(ErrorNewEvalSkillInvalid, "input", FaultUser, hintSkillFrontmatter),
	runSpec13(ErrorNewEvalOutputExists, "input", FaultUser, "Pick an unused eval name, or move the existing eval directory first."),
	runSpec13(ErrorNewEvalOutputWriteFailed, "execute", FaultUser, "Check that the output directory exists and is writable."),
)
