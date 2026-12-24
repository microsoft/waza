package usagetelemetry

// Taxonomy 1.3 waza spec verify codes, emitted on schema 1.5 (schemas/usage-error-taxonomy-1.3.json).
const (
	ErrorSpecInvalidOptions             ErrorCode = "spec_invalid_options"
	ErrorSpecJudgeModelMissing          ErrorCode = "spec_judge_model_missing"
	ErrorSpecSkillNotFound              ErrorCode = "spec_skill_not_found"
	ErrorSpecSkillAmbiguous             ErrorCode = "spec_skill_ambiguous"
	ErrorSpecEvalNotFound               ErrorCode = "spec_eval_not_found"
	ErrorSpecCopilotProviderFailed      ErrorCode = "spec_copilot_provider_failed"
	ErrorSpecCopilotStartFailed         ErrorCode = "spec_copilot_start_failed"
	ErrorSpecCopilotAuthFailed          ErrorCode = "spec_copilot_auth_failed"
	ErrorSpecCopilotSessionCreateFailed ErrorCode = "spec_copilot_session_create_failed"
	ErrorSpecOutputWriteFailed          ErrorCode = "spec_output_write_failed"
)

var _ = registerErrors(
	runSpec13(ErrorSpecInvalidOptions, "input", FaultUser,
		"Use `--format human`, `json` or `github-actions`, and a `--threshold` of at least 1."),
	runSpec13(ErrorSpecJudgeModelMissing, "input", FaultUser,
		"Pass `--judge-model`, or set `config.judge_model` or `config.model` in eval.yaml."),
	runSpec13(ErrorSpecSkillNotFound, "input", FaultUser,
		"Pass a SKILL.md file or a skill directory, or run from a skill directory."),
	runSpec13(ErrorSpecSkillAmbiguous, "input", FaultUser,
		"Pass `--skill` with one skill directory, or run from inside a skill directory."),
	runSpec13(ErrorSpecEvalNotFound, "input", FaultUser,
		"Pass `--eval` with the eval.yaml path, or add eval.yaml beside SKILL.md or under `evals/<skill>/`."),
	runSpec13(ErrorSpecCopilotProviderFailed, "initialize", FaultUser,
		"Check COPILOT_PROVIDER_BASE_URL and the related custom provider settings."),
	runSpec13(ErrorSpecCopilotStartFailed, "initialize", FaultExternal,
		"Retry, and if it keeps failing check that the Copilot runtime can start on this machine."),
	runSpec13(ErrorSpecCopilotAuthFailed, "initialize", FaultExternal,
		"Sign in with `copilot login`, or set GITHUB_TOKEN in CI, using an account with Copilot access."),
	runSpec13(ErrorSpecCopilotSessionCreateFailed, "execute", FaultExternal,
		"Retry later, and check the GitHub Copilot service status and your rate limits."),
	runSpec13(ErrorSpecOutputWriteFailed, "execute", FaultUser, hintOutputWrite),
)
