package main

import (
	"slices"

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
			if !slices.Contains(tokensCodeCommands[node.Code], command) {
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

// tokensCodeCommands lists the subcommands the taxonomy 1.3 contract admits
// for each tokens code, so a code never classifies another subcommand.
var tokensCodeCommands = map[usagetelemetry.ErrorCode][]string{
	usagetelemetry.ErrorTokensInvalidOptions:    {"tokens count", "tokens check", "tokens compare", "tokens profile", "tokens suggest"},
	usagetelemetry.ErrorTokensCompareNotGit:     {"tokens compare"},
	usagetelemetry.ErrorTokensOutputWriteFailed: {"tokens count", "tokens check", "tokens compare", "tokens profile"},
}
