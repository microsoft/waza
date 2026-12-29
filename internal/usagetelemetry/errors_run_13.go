package usagetelemetry

// Taxonomy 1.3 waza run codes, emitted on schema 1.5 (schemas/usage-error-taxonomy-1.3.json).
const (
	ErrorRunCopilotSendFailed        ErrorCode = "run_copilot_send_failed"
	ErrorRunCopilotResumeFailed      ErrorCode = "run_copilot_resume_failed"
	ErrorRunCopilotFirstEventTimeout ErrorCode = "run_copilot_first_event_timeout"
	ErrorRunTaskTimedOut             ErrorCode = "run_task_timed_out"
	ErrorRunToolPolicyDenied         ErrorCode = "run_tool_policy_denied"
	ErrorRunDuplicateModel           ErrorCode = "run_duplicate_model"
	ErrorRunInvalidOptions           ErrorCode = "run_invalid_options"
	ErrorRunDiscoveryEmpty           ErrorCode = "run_discovery_empty"
	ErrorRunDiscoveryIncomplete      ErrorCode = "run_discovery_incomplete"
	ErrorRunWorkspaceNoEval          ErrorCode = "run_workspace_no_eval"
	ErrorRunOutputWriteFailed        ErrorCode = "run_output_write_failed"
	ErrorRunSkillNotFound            ErrorCode = "run_skill_not_found"
	ErrorRunCwdUnavailable           ErrorCode = "run_cwd_unavailable"
)

func runSpec13(code ErrorCode, stage string, fault Fault, hint string) ErrorSpec {
	spec := ErrorSpec{Code: code, Stage: stage, Taxonomy: ErrorTaxonomy13Version, Schema: "1.5", Fault: fault, Hint: hint}
	if fault == FaultExternal {
		spec.Service = serviceCopilot
	}
	return spec
}

var _ = registerErrors(
	runSpec13(ErrorRunCopilotSendFailed, "execute", FaultExternal,
		"The Copilot service rejected or dropped the request; check its status and retry."),
	runSpec13(ErrorRunCopilotResumeFailed, "execute", FaultExternal,
		"Copilot could not resume the session; rerun the evaluation."),
	runSpec13(ErrorRunCopilotFirstEventTimeout, "execute", FaultExternal,
		"Copilot did not start the turn in time; check its status, or raise the first-event timeout."),
	runSpec13(ErrorRunTaskTimedOut, "execute", FaultUser,
		"Raise `timeout_seconds` in the eval config, or shorten the task."),
	runSpec13(ErrorRunToolPolicyDenied, "execute", FaultUser,
		"Add the tool to the agent's `tools:` allow-list, or change the task so it does not need it."),
	runSpec13(ErrorRunDuplicateModel, "input", FaultUser, "Pass each `--model` value only once."),
	runSpec13(ErrorRunInvalidOptions, "input", FaultUser, "Fix the conflicting or invalid `waza run` options shown above."),
	runSpec13(ErrorRunDiscoveryEmpty, "input", FaultUser,
		"Add an `eval.yaml` beside each skill, or pass an eval spec to `waza run`."),
	runSpec13(ErrorRunDiscoveryIncomplete, "input", FaultUser,
		"Add an eval file for each skill that `--strict` listed as missing one, or run without `--strict` to skip those skills."),
	runSpec13(ErrorRunWorkspaceNoEval, "input", FaultUser, "Run from a skill workspace, or pass the eval spec path."),
	runSpec13(ErrorRunOutputWriteFailed, "execute", FaultUser, "Make the output directory writable and rerun."),
	runSpec13(ErrorRunSkillNotFound, "input", FaultUser, "Check the skill name, or pass the path to its eval spec."),
	runSpec13(ErrorRunCwdUnavailable, "input", FaultUser, hintCwdUnavailable),
)
