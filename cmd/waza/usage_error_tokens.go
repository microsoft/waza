package main

import (
	"slices"

	"github.com/microsoft/waza/cmd/waza/tokens"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/internal/workspace"
)

// classifyTokensError admits a tokens code only for the subcommands the
// contract lists for it. Only tokens suggest reaches Copilot.
func classifyTokensError(command string, err error) usagetelemetry.ErrorCode {
	code := classifyErrorTree(err, func(err error) (usagetelemetry.ErrorCode, bool) {
		if command == "tokens suggest" {
			if code, terminal := copilotFailureNode(err, tokensCopilotFailureCodes); terminal {
				return code, true
			}
		}
		if code, terminal := tokens.ErrorNodeCode(err); terminal {
			return code, true
		}
		return workspaceNodeCode(err, tokensWorkspaceCodes)
	})
	if !slices.Contains(tokensCodeCommands[code], command) {
		return usagetelemetry.NoErrorCode
	}
	return code
}

// tokensCopilotFailureCodes admits only these typed Copilot failures; any
// other code stays unclassified.
var tokensCopilotFailureCodes = map[execution.DiagnosticCode]usagetelemetry.ErrorCode{
	execution.CodeProvider: usagetelemetry.ErrorTokensCopilotProviderFailed,
	execution.CodeStart:    usagetelemetry.ErrorTokensCopilotStartFailed,
	execution.CodeAuth:     usagetelemetry.ErrorTokensCopilotAuthFailed,
	execution.CodeCreate:   usagetelemetry.ErrorTokensCopilotSessionCreateFailed,
}

var tokensWorkspaceCodes = map[error]usagetelemetry.ErrorCode{
	workspace.ErrSkillNotFound:  usagetelemetry.ErrorTokensSkillNotFound,
	workspace.ErrCwdUnavailable: usagetelemetry.ErrorTokensCwdUnavailable,
}

// tokensCodeCommands lists the subcommands the taxonomy 1.3 contract admits
// for each tokens code, so a code never classifies another subcommand.
var tokensCodeCommands = map[usagetelemetry.ErrorCode][]string{
	usagetelemetry.ErrorTokensInvalidOptions:             {"tokens count", "tokens check", "tokens compare", "tokens profile", "tokens suggest"},
	usagetelemetry.ErrorTokensCompareNotGit:              {"tokens compare"},
	usagetelemetry.ErrorTokensOutputWriteFailed:          {"tokens count", "tokens check", "tokens compare", "tokens profile"},
	usagetelemetry.ErrorTokensCopilotProviderFailed:      {"tokens suggest"},
	usagetelemetry.ErrorTokensCopilotStartFailed:         {"tokens suggest"},
	usagetelemetry.ErrorTokensCopilotAuthFailed:          {"tokens suggest"},
	usagetelemetry.ErrorTokensCopilotSessionCreateFailed: {"tokens suggest"},
	usagetelemetry.ErrorTokensSkillNotFound:              {"tokens count", "tokens check", "tokens profile", "tokens suggest"},
	usagetelemetry.ErrorTokensCwdUnavailable:             {"tokens count", "tokens check", "tokens compare", "tokens profile", "tokens suggest"},
	usagetelemetry.ErrorTokensConfigInvalid:              {"tokens check", "tokens profile", "tokens suggest", "tokens compare"},
	usagetelemetry.ErrorTokensPathNotFound:               {"tokens count", "tokens check", "tokens profile"},
	usagetelemetry.ErrorTokensLimitsConfigInvalid:        {"tokens check"},
	usagetelemetry.ErrorTokensInputUnreadable:            {"tokens count", "tokens check", "tokens profile", "tokens suggest"},
}
