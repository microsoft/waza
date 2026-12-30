package usagetelemetry

// Taxonomy 1.0 codes, emitted on schema 1.2 (schemas/usage-error-taxonomy-1.0.json).
const (
	ErrorAggregateInvalidInput      ErrorCode = "aggregate_invalid_input"
	ErrorIsolationInvalidInput      ErrorCode = "isolation_invalid_input"
	ErrorCopilotProviderFailed      ErrorCode = "copilot_provider_failed"
	ErrorCopilotStartFailed         ErrorCode = "copilot_start_failed"
	ErrorCopilotAuthFailed          ErrorCode = "copilot_auth_failed"
	ErrorCopilotSessionCreateFailed ErrorCode = "copilot_session_create_failed"
	ErrorCopilotSessionSendFailed   ErrorCode = "copilot_session_send_failed"
)

const serviceCopilot = "GitHub Copilot"

const (
	hintCopilotProvider = "Check COPILOT_PROVIDER_BASE_URL and the related custom provider settings."
	hintCopilotStart    = "Retry, and if it keeps failing check that the Copilot runtime can start on this machine."
	hintCopilotAuth     = "Sign in with `copilot login`, or set GITHUB_TOKEN in CI, using an account with Copilot access."
	hintCopilotService  = "Retry later, and check the GitHub Copilot service status and your rate limits."
)

var _ = registerErrors(
	ErrorSpec{Code: ErrorAggregateInvalidInput, Stage: "input", Taxonomy: ErrorTaxonomyVersion, Schema: "1.2", Fault: FaultUser,
		Hint: "Check the aggregate inputs against the manifest-aggregate-1.0 schema."},
	ErrorSpec{Code: ErrorIsolationInvalidInput, Stage: "input", Taxonomy: ErrorTaxonomyVersion, Schema: "1.2", Fault: FaultUser,
		Hint: "Check the isolation request and host declaration against the execution-isolation-1.0 schema."},
	ErrorSpec{Code: ErrorCopilotProviderFailed, Stage: "initialize", Taxonomy: ErrorTaxonomyVersion, Schema: "1.2", Fault: FaultUser,
		Hint: hintCopilotProvider},
	ErrorSpec{Code: ErrorCopilotStartFailed, Stage: "initialize", Taxonomy: ErrorTaxonomyVersion, Schema: "1.2", Fault: FaultExternal,
		Service: serviceCopilot, Hint: hintCopilotStart},
	ErrorSpec{Code: ErrorCopilotAuthFailed, Stage: "initialize", Taxonomy: ErrorTaxonomyVersion, Schema: "1.2", Fault: FaultExternal,
		Service: serviceCopilot, Hint: hintCopilotAuth},
	ErrorSpec{Code: ErrorCopilotSessionCreateFailed, Stage: "execute", Taxonomy: ErrorTaxonomyVersion, Schema: "1.2", Fault: FaultExternal,
		Service: serviceCopilot, Hint: hintCopilotService},
	ErrorSpec{Code: ErrorCopilotSessionSendFailed, Stage: "execute", Taxonomy: ErrorTaxonomyVersion, Schema: "1.2", Fault: FaultExternal,
		Service: serviceCopilot, Hint: hintCopilotService},
)
