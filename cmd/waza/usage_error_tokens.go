package main

import (
	"strings"

	"github.com/microsoft/waza/cmd/waza/tokens"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

// classifyTokensError applies the single-cause rule of classifyRunError to
// the waza tokens subcommands. Only tokens suggest reaches Copilot.
func classifyTokensError(command string, err error) usagetelemetry.ErrorCode {
	return classifySingleCause(err, func(err error) (usagetelemetry.ErrorCode, bool) {
		switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifySingleCause.
		case *tokens.CodedError:
			if !strings.HasPrefix(string(node.Code), "tokens_") {
				return usagetelemetry.NoErrorCode, true
			}
			return node.Code, true
		case *execution.CopilotFailure:
			if command != "tokens suggest" {
				return usagetelemetry.NoErrorCode, true
			}
			return tokensCopilotFailureCodes[node.Code], true
		}
		return usagetelemetry.NoErrorCode, false
	})
}

// tokensCopilotFailureCodes admits only these typed Copilot failures; any
// other code stays unclassified.
var tokensCopilotFailureCodes = map[execution.DiagnosticCode]usagetelemetry.ErrorCode{
	execution.CodeProvider: usagetelemetry.ErrorTokensCopilotProviderFailed,
	execution.CodeStart:    usagetelemetry.ErrorTokensCopilotStartFailed,
	execution.CodeAuth:     usagetelemetry.ErrorTokensCopilotAuthFailed,
	execution.CodeCreate:   usagetelemetry.ErrorTokensCopilotSessionCreateFailed,
}
