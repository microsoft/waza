package usagetelemetry

// Taxonomy 1.3 waza new eval and waza adversarial codes, emitted on schema
// 1.5 (schemas/usage-error-taxonomy-1.3.json).
const (
	ErrorNewEvalInvalidOptions    ErrorCode = "new_eval_invalid_options"
	ErrorNewEvalSkillUnavailable  ErrorCode = "new_eval_skill_unavailable"
	ErrorNewEvalSkillInvalid      ErrorCode = "new_eval_skill_invalid"
	ErrorNewEvalOutputExists      ErrorCode = "new_eval_output_exists"
	ErrorNewEvalOutputWriteFailed ErrorCode = "new_eval_output_write_failed"
)

const (
	ErrorAdversarialConfigInvalid              ErrorCode = "adversarial_config_invalid"
	ErrorAdversarialSpecNotFound               ErrorCode = "adversarial_spec_not_found"
	ErrorAdversarialSpecInvalid                ErrorCode = "adversarial_spec_invalid"
	ErrorAdversarialSkillUnavailable           ErrorCode = "adversarial_skill_unavailable"
	ErrorAdversarialOutputWriteFailed          ErrorCode = "adversarial_output_write_failed"
	ErrorAdversarialCopilotProviderFailed      ErrorCode = "adversarial_copilot_provider_failed"
	ErrorAdversarialCopilotStartFailed         ErrorCode = "adversarial_copilot_start_failed"
	ErrorAdversarialCopilotAuthFailed          ErrorCode = "adversarial_copilot_auth_failed"
	ErrorAdversarialCopilotSessionCreateFailed ErrorCode = "adversarial_copilot_session_create_failed"
)

const hintSkillFrontmatter = "Fix the SKILL.md frontmatter so it has a valid name and description."

var _ = registerErrors(
	runSpec13(ErrorNewEvalInvalidOptions, "input", FaultUser, "Choose a valid eval name and template; `--template` needs `--scenario`."),
	runSpec13(ErrorNewEvalSkillUnavailable, "input", FaultUser, "Run from the skill's workspace, or create its SKILL.md first."),
	runSpec13(ErrorNewEvalSkillInvalid, "input", FaultUser, hintSkillFrontmatter),
	runSpec13(ErrorNewEvalOutputExists, "input", FaultUser, "Pick an unused eval name, or move the existing eval directory first."),
	runSpec13(ErrorNewEvalOutputWriteFailed, "execute", FaultUser, "Check that the output directory exists and is writable."),
	runSpec13(ErrorAdversarialConfigInvalid, "input", FaultUser, "Pick packs from `--list-packs`, set `--on-unsafe-outcome` to fail or warn, and use the mock or copilot-sdk engine."),
	runSpec13(ErrorAdversarialSpecNotFound, "input", FaultUser, "Check the `--spec` path passed to `waza adversarial`."),
	runSpec13(ErrorAdversarialSpecInvalid, "input", FaultUser, "Fix the eval spec, and run `waza check` on it to see the problem."),
	runSpec13(ErrorAdversarialSkillUnavailable, "input", FaultUser, "Pass `--skill` with a skill in this workspace, or use `--engine mock`."),
	runSpec13(ErrorAdversarialOutputWriteFailed, "execute", FaultUser, "Choose a writable `--artifacts-dir` and `--output` location."),
	runSpec13(ErrorAdversarialCopilotProviderFailed, "initialize", FaultUser, hintCopilotProvider),
	runSpec13(ErrorAdversarialCopilotStartFailed, "initialize", FaultExternal, hintCopilotStart),
	runSpec13(ErrorAdversarialCopilotAuthFailed, "initialize", FaultExternal, hintCopilotAuth),
	runSpec13(ErrorAdversarialCopilotSessionCreateFailed, "execute", FaultExternal, hintCopilotService),
)
