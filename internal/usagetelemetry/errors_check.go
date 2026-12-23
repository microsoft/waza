package usagetelemetry

// Taxonomy 1.2 waza check codes, emitted on schema 1.4 (schemas/usage-error-taxonomy-1.2.json).
const (
	ErrorCheckSkillNotFound ErrorCode = "check_skill_not_found"
	ErrorCheckSkillInvalid  ErrorCode = "check_skill_invalid"
)

var _ = registerErrors(
	ErrorSpec{Code: ErrorCheckSkillNotFound, Stage: "input", Taxonomy: ErrorTaxonomy12Version, Schema: "1.4", Fault: FaultUser,
		Hint: "Pass a directory that contains SKILL.md, or a skill name listed by `waza check` with no argument."},
	ErrorSpec{Code: ErrorCheckSkillInvalid, Stage: "input", Taxonomy: ErrorTaxonomy12Version, Schema: "1.4", Fault: FaultUser,
		Hint: "Fix SKILL.md so it starts with a `---`-delimited block of valid YAML frontmatter."},
)
