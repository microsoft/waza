package usagetelemetry

// Taxonomy 1.2 waza run codes, emitted on schema 1.4 (schemas/usage-error-taxonomy-1.2.json).
const (
	ErrorRunCopilotProviderFailed      ErrorCode = "run_copilot_provider_failed"
	ErrorRunCopilotStartFailed         ErrorCode = "run_copilot_start_failed"
	ErrorRunCopilotAuthFailed          ErrorCode = "run_copilot_auth_failed"
	ErrorRunCopilotSessionCreateFailed ErrorCode = "run_copilot_session_create_failed"
	ErrorRunSetupHookFailed            ErrorCode = "run_setup_hook_failed"
	ErrorRunNoTasksSelected            ErrorCode = "run_no_tasks_selected"
)

var _ = registerErrors(
	ErrorSpec{Code: ErrorRunCopilotProviderFailed, Stage: "initialize", Taxonomy: ErrorTaxonomy12Version, Schema: "1.4", Fault: FaultUser,
		Hint: hintCopilotProvider},
	ErrorSpec{Code: ErrorRunCopilotStartFailed, Stage: "initialize", Taxonomy: ErrorTaxonomy12Version, Schema: "1.4", Fault: FaultExternal,
		Service: serviceCopilot, Hint: hintCopilotStart},
	ErrorSpec{Code: ErrorRunCopilotAuthFailed, Stage: "initialize", Taxonomy: ErrorTaxonomy12Version, Schema: "1.4", Fault: FaultExternal,
		Service: serviceCopilot, Hint: hintCopilotAuth},
	ErrorSpec{Code: ErrorRunCopilotSessionCreateFailed, Stage: "execute", Taxonomy: ErrorTaxonomy12Version, Schema: "1.4", Fault: FaultExternal,
		Service: serviceCopilot, Hint: hintCopilotService},
	ErrorSpec{Code: ErrorRunSetupHookFailed, Stage: "initialize", Taxonomy: ErrorTaxonomy12Version, Schema: "1.4", Fault: FaultUser,
		Hint: "Fix the before_run hook in the eval spec; run its command by hand to see the error."},
	ErrorSpec{Code: ErrorRunNoTasksSelected, Stage: "input", Taxonomy: ErrorTaxonomy12Version, Schema: "1.4", Fault: FaultUser,
		Hint: "Check the task files and any task or tag filters, because none were selected."},
)
