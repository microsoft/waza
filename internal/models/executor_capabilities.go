package models

// ExecutorCapabilities declares the static feature set supported by an eval
// executor so spec validation, task validation, and offline preflight share
// one source of truth.
type ExecutorCapabilities struct {
	ReasoningEffort          bool
	EvidenceContext          bool
	ContinueSessionGrading   bool
	EvalMCPMocks             bool
	TaskMCPMocks             bool
	MCPServers               bool
	CommandMocks             bool
	RuntimeToolBoundary      bool
	NativeUserInput          bool
	WorkspaceCapturePrecheck bool
	FirstEventTimeout        bool
}

// CapabilitiesForExecutor returns the static capabilities for the named
// executor. Unknown executors report all capabilities false.
func CapabilitiesForExecutor(executor string) ExecutorCapabilities {
	switch executor {
	case "copilot-sdk":
		return ExecutorCapabilities{
			ReasoningEffort:          true,
			EvidenceContext:          true,
			ContinueSessionGrading:   true,
			EvalMCPMocks:             true,
			TaskMCPMocks:             true,
			MCPServers:               true,
			CommandMocks:             true,
			RuntimeToolBoundary:      true,
			NativeUserInput:          true,
			WorkspaceCapturePrecheck: true,
			FirstEventTimeout:        true,
		}
	case "process":
		return ExecutorCapabilities{
			ReasoningEffort: true,
			EvidenceContext: true,
			NativeUserInput: true,
		}
	case "mock", "harbor", "":
		return ExecutorCapabilities{
			// Preserved for legacy harness fixtures, omitted-executor specs,
			// and existing mock/harbor behavior.
			ContinueSessionGrading: true,
			EvalMCPMocks:           true,
			FirstEventTimeout:      true,
		}
	default:
		return ExecutorCapabilities{}
	}
}
