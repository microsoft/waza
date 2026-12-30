package telemetry

import "go.opentelemetry.io/otel/attribute"

// GenAI and waza-specific attribute keys. These follow the OpenTelemetry
// GenAI semantic conventions v0.1.0 where applicable
// (https://github.com/open-telemetry/semantic-conventions-genai/tree/d0e74ba6c48bcc4ded473b1828a8212f06b23753).
// Waza-specific keys live under the waza.* namespace.
const (
	SemConvServiceName    = attribute.Key("service.name")
	SemConvServiceVersion = attribute.Key("service.version")

	// GenAI standard keys.
	AttrGenAIOperationName        = attribute.Key("gen_ai.operation.name")
	AttrGenAIRequestModel         = attribute.Key("gen_ai.request.model")
	AttrGenAIResponseModel        = attribute.Key("gen_ai.response.model")
	AttrGenAIUsageInputTokens     = attribute.Key("gen_ai.usage.input_tokens")
	AttrGenAIUsageOutputTokens    = attribute.Key("gen_ai.usage.output_tokens")
	AttrGenAIUsageCacheReadTokens = attribute.Key("gen_ai.usage.cache_read.input_tokens")
	AttrGenAIToolName             = attribute.Key("gen_ai.tool.name")
	AttrGenAIToolCallID           = attribute.Key("gen_ai.tool.call.id")

	// Waza-specific keys for shape that GenAI semconv does not yet cover.
	AttrWazaEvalName     = attribute.Key("waza.eval.name")
	AttrWazaEvalSkill    = attribute.Key("waza.eval.skill")
	AttrWazaEvalEngine   = attribute.Key("waza.eval.engine")
	AttrWazaEvalRunID    = attribute.Key("waza.eval.run_id")
	AttrWazaTaskID       = attribute.Key("waza.task.id")
	AttrWazaTaskName     = attribute.Key("waza.task.name")
	AttrWazaTurnNumber   = attribute.Key("waza.turn.number")
	AttrWazaTurnTrial    = attribute.Key("waza.turn.trial")
	AttrWazaTurnKind     = attribute.Key("waza.turn.kind")
	AttrWazaSessionID    = attribute.Key("waza.session.id")
	AttrWazaWorkspaceDir = attribute.Key("waza.workspace.dir")
	AttrWazaToolSuccess  = attribute.Key("waza.tool.success")
	AttrWazaPremiumReqs  = attribute.Key("waza.usage.premium_requests")
	AttrWazaTiming       = attribute.Key("waza.observation.timing")
	AttrWazaUsageState   = attribute.Key("waza.usage.state")
	AttrWazaUsageScope   = attribute.Key("waza.usage.scope")
	AttrWazaProvider     = attribute.Key("waza.usage.provider")
	AttrWazaRequests     = attribute.Key("waza.usage.request_count")
	AttrWazaRequestCost  = attribute.Key("waza.usage.premium_request_cost")
	AttrWazaCallID       = attribute.Key("waza.model.call.id")

	AttrWazaPromptText     = attribute.Key("waza.prompt")
	AttrWazaCompletionText = attribute.Key("waza.completion")
	AttrWazaToolArguments  = attribute.Key("waza.tool.arguments")
	AttrWazaToolResult     = attribute.Key("waza.tool.result")

	// Payload-redaction surrogate keys. When --otel-include-payloads is
	// off, payloadAttr emits a sha256 + length pair instead of the raw
	// payload. Keys are namespaced per payload slot so multiple redacted
	// payloads on the same span (prompt + completion, or tool args +
	// result) do not collide.
	AttrWazaPromptHash       = attribute.Key("waza.prompt.sha256")
	AttrWazaPromptLength     = attribute.Key("waza.prompt.length")
	AttrWazaCompletionHash   = attribute.Key("waza.completion.sha256")
	AttrWazaCompletionLength = attribute.Key("waza.completion.length")
	AttrWazaToolArgsHash     = attribute.Key("waza.tool.arguments.sha256")
	AttrWazaToolArgsLength   = attribute.Key("waza.tool.arguments.length")
	AttrWazaToolResultHash   = attribute.Key("waza.tool.result.sha256")
	AttrWazaToolResultLength = attribute.Key("waza.tool.result.length")
)

// GenAI system value identifying waza-driven runs through the GitHub Copilot
// engine. Engine identity alone does not establish a model's provider route.
const GenAISystemCopilot = "github_copilot"

const GenAIOperationTool = "execute_tool"
