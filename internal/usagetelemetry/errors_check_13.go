package usagetelemetry

// Taxonomy 1.3 waza check codes, emitted on schema 1.5 (schemas/usage-error-taxonomy-1.3.json).
const (
	ErrorCheckInvalidOptions    ErrorCode = "check_invalid_options"
	ErrorCheckSkillInvalid      ErrorCode = "check_skill_invalid"
	ErrorCheckInputUnreadable   ErrorCode = "check_input_unreadable"
	ErrorCheckOutputWriteFailed ErrorCode = "check_output_write_failed"
)

var _ = registerErrors(
	runSpec13(ErrorCheckInvalidOptions, "input", FaultUser, "Use `--format text` or `--format json`."),
	runSpec13(ErrorCheckSkillInvalid, "input", FaultUser,
		"Fix SKILL.md so it starts with a `---`-delimited block of valid YAML frontmatter."),
	runSpec13(ErrorCheckInputUnreadable, "input", FaultUser, "Check the read permissions of SKILL.md and its eval files."),
	runSpec13(ErrorCheckOutputWriteFailed, "execute", FaultUser, hintOutputWrite),
)

const hintOutputWrite = "Check that the output pipe or redirect target is still open and writable."
