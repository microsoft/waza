package usagetelemetry

// Taxonomy 1.3 waza tokens codes, emitted on schema 1.5 (schemas/usage-error-taxonomy-1.3.json).
const (
	ErrorTokensInvalidOptions             ErrorCode = "tokens_invalid_options"
	ErrorTokensCompareNotGit              ErrorCode = "tokens_compare_not_git"
	ErrorTokensCopilotProviderFailed      ErrorCode = "tokens_copilot_provider_failed"
	ErrorTokensCopilotStartFailed         ErrorCode = "tokens_copilot_start_failed"
	ErrorTokensCopilotAuthFailed          ErrorCode = "tokens_copilot_auth_failed"
	ErrorTokensCopilotSessionCreateFailed ErrorCode = "tokens_copilot_session_create_failed"
	ErrorTokensOutputWriteFailed          ErrorCode = "tokens_output_write_failed"
	ErrorTokensConfigInvalid              ErrorCode = "tokens_config_invalid"
	ErrorTokensPathNotFound               ErrorCode = "tokens_path_not_found"
	ErrorTokensLimitsConfigInvalid        ErrorCode = "tokens_limits_config_invalid"
	ErrorTokensInputUnreadable            ErrorCode = "tokens_input_unreadable"
	ErrorTokensSkillNotFound              ErrorCode = "tokens_skill_not_found"
	ErrorTokensCwdUnavailable             ErrorCode = "tokens_cwd_unavailable"
)

var _ = registerErrors(
	runSpec13(ErrorTokensSkillNotFound, "input", FaultUser, "Pass a skill name from this workspace, or a path."),
	runSpec13(ErrorTokensCwdUnavailable, "input", FaultUser, hintCwdUnavailable),
	runSpec13(ErrorTokensInvalidOptions, "input", FaultUser, "Run the tokens command with `--help` to see the accepted flag values."),
	runSpec13(ErrorTokensCompareNotGit, "input", FaultUser, "Run inside a git repository, or use `waza tokens count` instead."),
	runSpec13(ErrorTokensCopilotProviderFailed, "initialize", FaultUser,
		"Check COPILOT_PROVIDER_BASE_URL and the related custom provider settings."),
	runSpec13(ErrorTokensCopilotStartFailed, "initialize", FaultExternal,
		"Retry, and if it keeps failing check that the Copilot runtime can start on this machine."),
	runSpec13(ErrorTokensCopilotAuthFailed, "initialize", FaultExternal,
		"Sign in with `copilot login`, or set GITHUB_TOKEN in CI, using an account with Copilot access."),
	runSpec13(ErrorTokensCopilotSessionCreateFailed, "execute", FaultExternal,
		"Retry later, and check the GitHub Copilot service status and your rate limits."),
	runSpec13(ErrorTokensOutputWriteFailed, "execute", FaultUser, hintOutputWrite),
	runSpec13(ErrorTokensConfigInvalid, "input", FaultUser, "Fix the `.waza.yaml` errors shown above."),
	runSpec13(ErrorTokensPathNotFound, "input", FaultUser, "Check the path, which resolves relative to the current directory."),
	runSpec13(ErrorTokensLimitsConfigInvalid, "input", FaultUser,
		"Fix the token limits in `.waza.yaml`, or migrate `.token-limits.json` into it."),
	runSpec13(ErrorTokensInputUnreadable, "input", FaultUser, "Check the read permissions of the skill files."),
)
