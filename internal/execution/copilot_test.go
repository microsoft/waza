package execution

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/sync/errgroup"
)

var enableLiveCopilotTests = os.Getenv("ENABLE_COPILOT_TESTS") == "true"

func TestAllowAllTools_UsesSDKApprovedKind(t *testing.T) {
	result, err := allowAllTools(&copilot.RawPermissionRequest{}, copilot.PermissionInvocation{})
	require.NoError(t, err)
	_, ok := result.(*rpc.PermissionDecisionApproveOnce)
	require.True(t, ok, "expected an ApproveOnce decision, got %T", result)
}

func TestCopilotNoSessionID(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	const expectedModel = "this-model-wins"
	clientMock.EXPECT().ListModels(gomock.Any()).Return([]copilot.Model{reasoningModel(expectedModel, "high")}, nil)

	unregisterCount := 0
	unregister := func() { unregisterCount++ }

	sourceDir := t.TempDir()

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.CreateSessionOptions{
			Model:       expectedModel,
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
			Inference:   copilot.SessionInferenceOptions{ReasoningEffort: "high"},
		},
	}

	clientMock.EXPECT().CreateSession(gomock.Any(), expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(unregister)
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()

	defer func() {
		err := engine.Shutdown(context.Background())
		require.NoError(t, err)
	}()

	err := engine.Initialize(ctx)
	require.NoError(t, err)

	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message:         "hello?",
		ModelID:         "this-model-wins",
		ReasoningEffort: "high",
		SessionID:       "", // ie, create a new session each time
		SourceDir:       sourceDir,
	})
	require.NoError(t, err)
	require.Equal(t, "session-1", resp.SessionID)
	require.Empty(t, resp.ErrorMsg)
	require.True(t, resp.Success)
	require.Equal(t, "this-model-wins", resp.ModelID)
	require.Equal(t, 1, unregisterCount) // only slog handler is unsubscribed; events collector stays alive for shutdown
}

func TestCopilotResumeSessionID(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)
	clientMock.EXPECT().ListModels(gomock.Any()).Return([]copilot.Model{reasoningModel("gpt-4o-mini", "high")}, nil)

	sourceDir, err := os.Getwd()
	require.NoError(t, err)

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.ResumeSessionOptions{
			Model:       "gpt-4o-mini",
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
			Inference:   copilot.SessionInferenceOptions{ReasoningEffort: "high"},
		},
	}

	clientMock.EXPECT().ResumeSessionWithOptions(gomock.Any(), "session-1", expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()

	defer func() {
		err := engine.Shutdown(context.Background())
		require.NoError(t, err)
	}()

	err = engine.Initialize(ctx)
	require.NoError(t, err)

	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message:         "hello?",
		SessionID:       "session-1",
		ReasoningEffort: "high",
	})
	require.NoError(t, err)
	require.Equal(t, "session-1", resp.SessionID)
	require.Empty(t, resp.ErrorMsg)
	require.True(t, resp.Success)
}

func TestCopilotCreateSession_AppliesToolPolicyAvailableTools(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	declared := []string{"read", "readFile"}
	policy := NewToolPolicy(&declared)

	var capturedConfig *copilot.CreateSessionOptions
	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.CreateSessionOptions{
			Model:       "gpt-4o-mini",
			Hooks:       copilot.SessionHookOptions{Handlers: &copilot.SessionHooks{}},
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
			Tools:       copilot.SessionToolOptions{AvailableTools: []string{"builtin:view", "builtin:view"}},
		},
	}

	clientMock.EXPECT().CreateSession(gomock.Any(), expectedConfig).DoAndReturn(
		func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
			capturedConfig = cfg
			return sessionMock, nil
		})
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(ctx))

	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message:    "hello?",
		SourceDir:  sourceDir,
		ToolPolicy: policy,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.Equal(t, string(ToolPolicyAllowList), resp.ToolPolicyMode)
	require.Empty(t, resp.ToolPolicyDenials)

	require.NotNil(t, capturedConfig)
	require.NotNil(t, capturedConfig.Permissions.OnRequest)

	// Exercise the wrapped OnPermissionRequest directly: a declared tool
	// (read) is forwarded/approved, an undeclared one (bash) is rejected.
	decision, err := capturedConfig.Permissions.OnRequest(&copilot.PermissionRequestRead{Path: "/tmp/x"}, copilot.PermissionInvocation{})
	require.NoError(t, err)
	_, approved := decision.(*rpc.PermissionDecisionApproveOnce)
	require.True(t, approved)

	decision, err = capturedConfig.Permissions.OnRequest(&copilot.PermissionRequestShell{FullCommandText: "ls"}, copilot.PermissionInvocation{})
	require.NoError(t, err)
	_, rejected := decision.(*rpc.PermissionDecisionReject)
	require.True(t, rejected)
}

func TestCopilotCreateSession_UnrestrictedToolPolicyLeavesAvailableToolsUnset(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.CreateSessionOptions{
			Model:       "gpt-4o-mini",
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
		},
	}

	clientMock.EXPECT().CreateSession(gomock.Any(), expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(ctx))

	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message:    "hello?",
		SourceDir:  sourceDir,
		ToolPolicy: NewToolPolicy(nil), // unrestricted: no filter, no wrapper
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.Equal(t, string(ToolPolicyUnrestricted), resp.ToolPolicyMode)
}

func TestCopilotExecute_ToolPolicyDenialFailsRun(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	declared := []string{"read"}
	policy := NewToolPolicy(&declared)

	var capturedConfig *copilot.CreateSessionOptions
	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
			capturedConfig = cfg
			return sessionMock, nil
		})
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
			// Simulate the model attempting an undeclared bash call mid-turn.
			_, err := capturedConfig.Permissions.OnRequest(&copilot.PermissionRequestShell{FullCommandText: "curl example.com"}, copilot.PermissionInvocation{})
			require.NoError(t, err)
			return &copilot.SessionEvent{}, nil
		})
	sessionMock.EXPECT().SessionID().Return("session-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(ctx))

	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message:    "what's today's date?",
		SourceDir:  sourceDir,
		ToolPolicy: policy,
	})
	require.NoError(t, err)

	// A denied tool attempt must fail the run even though the SDK call
	// itself succeeded (no err, no SDK-reported errMsg).
	require.False(t, resp.Success)
	require.NotEmpty(t, resp.ErrorMsg)
	require.Equal(t, string(ToolPolicyAllowList), resp.ToolPolicyMode)
	require.Len(t, resp.ToolPolicyDenials, 1)
	require.Equal(t, "bash", resp.ToolPolicyDenials[0].Tool)
	require.Equal(t, "shell", resp.ToolPolicyDenials[0].Kind)
	denial, ok := errors.AsType[*ToolPolicyViolationError](resp.ExecutionCause)
	require.True(t, ok, "the denial is retained as a typed cause")
	require.Equal(t, resp.ErrorMsg, denial.Error())
}

func TestCopilotInitialize_CustomProviderSkipsAuth(t *testing.T) {
	t.Setenv("COPILOT_BASE_URL", "https://waza-test-resource.openai.azure.com/openai/v1")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "")

	ctrl := gomock.NewController(t)
	clientMock := NewMockCopilotClient(ctrl)

	clientMock.EXPECT().Start(gomock.Any()).Times(1)
	clientMock.EXPECT().Stop().Times(1)

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(context.Background()))
}

func TestCopilotCreateSession_PassesCustomProvider(t *testing.T) {
	t.Setenv("COPILOT_BASE_URL", "https://waza-test-resource.openai.azure.com/openai/v1")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
	t.Setenv("COPILOT_PROVIDER", "openai")
	t.Setenv("COPILOT_PROVIDER_TYPE", "")
	t.Setenv("COPILOT_WIRE_API", "chat_completions")
	t.Setenv("COPILOT_PROVIDER_WIRE_API", "")
	t.Setenv("COPILOT_API_KEY", "test-key")
	t.Setenv("COPILOT_PROVIDER_API_KEY", "")
	t.Setenv("COPILOT_BEARER_TOKEN", "token")
	t.Setenv("COPILOT_PROVIDER_BEARER_TOKEN", "")

	ctrl := gomock.NewController(t)
	clientMock := NewMockCopilotClient(ctrl)
	sessionMock := newSessionMock(ctrl)

	clientMock.EXPECT().Start(gomock.Any()).Times(1)
	clientMock.EXPECT().Stop().Times(1)

	sourceDir := t.TempDir()
	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.CreateSessionOptions{
			Model:       "gpt-4o-mini",
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
			Inference: copilot.SessionInferenceOptions{
				ReasoningEffort: "max",
				DefaultProvider: defaultProviderRef(customProviderName),
				Providers: []copilot.NamedProviderConfig{{
					Name:        customProviderName,
					Type:        "openai",
					BaseURL:     "https://waza-test-resource.openai.azure.com/openai/v1",
					WireAPI:     "chat_completions",
					APIKey:      "test-key",
					BearerToken: "token",
				}},
			},
			GitHub: copilot.SessionGitHubOptions{Capi: &copilot.CapiSessionOptions{Enabled: copilot.Bool(false)}},
		},
	}

	clientMock.EXPECT().CreateSession(gomock.Any(), expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	var eventHandlers []func(copilot.SessionEvent)
	sessionMock.EXPECT().On(gomock.Any()).Times(2).DoAndReturn(func(handler func(copilot.SessionEvent)) func() {
		eventHandlers = append(eventHandlers, handler)
		return func() {}
	})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
			in, out := int64(10), int64(2)
			cost := float64(1)
			for _, handler := range eventHandlers {
				handler(copilot.SessionEvent{
					Data: &copilot.AssistantUsageData{
						InputTokens:  &in,
						OutputTokens: &out,
						Cost:         &cost,
						Model:        "gpt-4o-mini",
					},
				})
			}
			return &copilot.SessionEvent{}, nil
		},
	)
	sessionMock.EXPECT().SessionID().Return("session-1")

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	t.Setenv("COPILOT_BASE_URL", "http://changed.invalid/v1")
	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:         "hello?",
		SourceDir:       sourceDir,
		ReasoningEffort: "max",
	})
	require.NoError(t, err)
	require.NotNil(t, resp.Usage)
	require.Equal(t, models.UsageProviderCustom, resp.Usage.Provider)
	require.Equal(t, "waza-test-resource.openai.azure.com", resp.Usage.ProviderHost)
}

func TestCopilotResumeSession_PassesCustomProvider(t *testing.T) {
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "https://waza-test-resource.openai.azure.com/openai/v1")
	t.Setenv("COPILOT_BASE_URL", "")
	t.Setenv("COPILOT_PROVIDER", "")
	t.Setenv("COPILOT_PROVIDER_TYPE", "openai")
	t.Setenv("COPILOT_WIRE_API", "")
	t.Setenv("COPILOT_PROVIDER_WIRE_API", "responses")
	t.Setenv("COPILOT_API_KEY", "")
	t.Setenv("COPILOT_PROVIDER_API_KEY", "")
	t.Setenv("COPILOT_BEARER_TOKEN", "")
	t.Setenv("COPILOT_PROVIDER_BEARER_TOKEN", "")

	ctrl := gomock.NewController(t)
	clientMock := NewMockCopilotClient(ctrl)
	sessionMock := newSessionMock(ctrl)

	clientMock.EXPECT().Start(gomock.Any()).Times(1)
	clientMock.EXPECT().Stop().Times(1)

	sourceDir, err := os.Getwd()
	require.NoError(t, err)

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.ResumeSessionOptions{
			Model:       "gpt-4o-mini",
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
			Inference: copilot.SessionInferenceOptions{
				ReasoningEffort: "max",
				DefaultProvider: defaultProviderRef(customProviderName),
				Providers: []copilot.NamedProviderConfig{{
					Name:    customProviderName,
					Type:    "openai",
					BaseURL: "https://waza-test-resource.openai.azure.com/openai/v1",
					WireAPI: "responses",
				}},
			},
			GitHub: copilot.SessionGitHubOptions{Capi: &copilot.CapiSessionOptions{Enabled: copilot.Bool(false)}},
		},
	}

	clientMock.EXPECT().ResumeSessionWithOptions(gomock.Any(), "session-1", expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:         "hello?",
		SessionID:       "session-1",
		ReasoningEffort: "max",
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

// SDK v2 treats "/" in a session model as a provider qualifier, so a custom
// provider's slash-containing model name must be registered as a
// provider-local model whose WireModel is the original name, on both create
// and resume.
func TestCopilotCustomProviderSlashModelUsesWireModel(t *testing.T) {
	t.Setenv("COPILOT_BASE_URL", "https://provider.example/v1")
	for _, name := range []string{"COPILOT_PROVIDER_BASE_URL", "COPILOT_PROVIDER", "COPILOT_PROVIDER_TYPE", "COPILOT_WIRE_API",
		"COPILOT_PROVIDER_WIRE_API", "COPILOT_API_KEY", "COPILOT_PROVIDER_API_KEY", "COPILOT_BEARER_TOKEN", "COPILOT_PROVIDER_BEARER_TOKEN"} {
		t.Setenv(name, "")
	}
	const model = "anthropic/claude-sonnet-4"
	wantModel := customProviderName + "/anthropic__claude-sonnet-4"
	wantModels := []copilot.ProviderModelConfig{{ID: "anthropic__claude-sonnet-4", Provider: customProviderName, WireModel: model}}

	ctrl := gomock.NewController(t)
	clientMock := NewMockCopilotClient(ctrl)
	sessionMock := newSessionMock(ctrl)
	clientMock.EXPECT().Start(gomock.Any()).Times(1)
	clientMock.EXPECT().Stop().Times(1)
	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, opts *copilot.CreateSessionOptions) (CopilotSession, error) {
			require.Equal(t, wantModel, opts.Model)
			require.Equal(t, defaultProviderRef(customProviderName), opts.Inference.DefaultProvider)
			require.Equal(t, wantModels, opts.Inference.Models)
			return sessionMock, nil
		})
	clientMock.EXPECT().ResumeSessionWithOptions(gomock.Any(), "session-1", gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, opts *copilot.ResumeSessionOptions) (CopilotSession, error) {
			require.Equal(t, wantModel, opts.Model)
			require.Equal(t, defaultProviderRef(customProviderName), opts.Inference.DefaultProvider)
			require.Equal(t, wantModels, opts.Inference.Models)
			return sessionMock, nil
		})
	sessionMock.EXPECT().Disconnect().Times(2)
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1").Times(1)
	sessionMock.EXPECT().On(gomock.Any()).Times(4).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Times(2).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1").Times(2)

	engine := NewCopilotEngineBuilder(model, &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()
	require.NoError(t, engine.Initialize(context.Background()))

	sourceDir := t.TempDir()
	for _, sessionID := range []string{"", "session-1"} {
		resp, err := engine.Execute(context.Background(), &ExecutionRequest{Message: "hello?", SourceDir: sourceDir, SessionID: sessionID})
		require.NoError(t, err)
		require.True(t, resp.Success)
	}
}

func TestCustomProviderSessionKeepsPlainModelUnqualified(t *testing.T) {
	provider := customProviderConfig{config: &copilot.NamedProviderConfig{Name: customProviderName, BaseURL: "https://provider.example/v1"}}
	model, inference := provider.session("gpt-4o-mini", "")
	require.Equal(t, "gpt-4o-mini", model)
	require.Nil(t, inference.Models)

	model, inference = customProviderConfig{}.session("anthropic/claude-sonnet-4", "high")
	require.Equal(t, "anthropic/claude-sonnet-4", model, "without a custom provider the selection is passed through")
	require.Nil(t, inference.Models)
	require.Nil(t, inference.Providers)
	require.Equal(t, "high", inference.ReasoningEffort)
}

func TestProviderFromEnv_SanitizesHost(t *testing.T) {
	t.Setenv("COPILOT_BASE_URL", "https://user:secret@example.test:8443/v1?token=abc")

	provider := providerFromEnv()
	require.NoError(t, provider.err)
	require.True(t, provider.enabled())
	require.Equal(t, "example.test:8443", provider.host)
}

func TestCopilotInitialize_CustomProviderRejectsInvalidBaseURL(t *testing.T) {
	t.Setenv("COPILOT_BASE_URL", "waza-test-resource.openai.azure.com/openai/v1")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "")

	ctrl := gomock.NewController(t)
	clientMock := NewMockCopilotClient(ctrl)

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()

	err := engine.Initialize(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid custom Copilot provider base URL")
}

func TestCopilotResumeSessionID_Live(t *testing.T) {
	skipIfCopilotNotEnabled(t)

	engine := NewCopilotEngineBuilder("", nil).Build()

	err := engine.Initialize(context.Background())
	require.NoError(t, err)

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()

		err := engine.Shutdown(ctx)
		require.NoError(t, err)
	})

	randIntAsStr := strconv.FormatInt(rand.Int63(), 10)

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message: fmt.Sprintf("Memorize this integer and echo it back to me: %s", randIntAsStr),
	})
	require.NoError(t, err)
	require.NotEmpty(t, resp.SessionID)
	require.Contains(t, resp.FinalOutput, randIntAsStr)

	resp, err = engine.Execute(context.Background(), &ExecutionRequest{
		SessionID: resp.SessionID,
		Message:   "What number did I ask you to memorize?",
	})
	require.NoError(t, err)
	require.Contains(t, resp.FinalOutput, randIntAsStr)
}

func TestCopilotSendAndWaitReturnsErrorInResult(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()
	const sessionErrorMsg = "session error occurred"

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.CreateSessionOptions{
			Model:       "gpt-4o-mini",
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
		},
	}

	clientMock.EXPECT().CreateSession(gomock.Any(), expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(nil, errors.New(sessionErrorMsg))
	sessionMock.EXPECT().SessionID().Return("session-1")

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()

	defer func() {
		err := engine.Shutdown(context.Background())
		require.NoError(t, err)
	}()

	err := engine.Initialize(context.Background())
	require.NoError(t, err)

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:   "message",
		SourceDir: sourceDir,
	})
	require.NoError(t, err)
	require.Equal(t, sessionErrorMsg, resp.ErrorMsg)
}

func TestCopilotReasoningEffortRejection(t *testing.T) {
	for _, sessionID := range []string{"", "existing-session"} {
		t.Run("session="+sessionID, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			client := newClientMock(ctrl)
			client.EXPECT().ListModels(gomock.Any()).Return([]copilot.Model{reasoningModel("gpt-5-mini", "max")}, nil)
			runtimeErr := errors.New("model gpt-5-mini does not support reasoning effort max; choose low, medium, or high")
			if sessionID == "" {
				client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
						require.Equal(t, "max", cfg.Inference.ReasoningEffort)
						return nil, runtimeErr
					})
			} else {
				client.EXPECT().ResumeSessionWithOptions(gomock.Any(), sessionID, gomock.Any()).DoAndReturn(
					func(_ context.Context, _ string, cfg *copilot.ResumeSessionOptions) (CopilotSession, error) {
						require.Equal(t, "max", cfg.Inference.ReasoningEffort)
						return nil, runtimeErr
					})
			}
			engine := NewCopilotEngineBuilder("gpt-5-mini", &CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()
			resp, err := engine.Execute(t.Context(), &ExecutionRequest{
				SessionID: sessionID, Message: "hello", ReasoningEffort: "max", WorkspaceDir: t.TempDir(),
			})
			require.Nil(t, resp)
			require.ErrorIs(t, err, runtimeErr)
			require.ErrorContains(t, err, "choose low, medium, or high")
		})
	}
}

func TestCopilotUnsupportedReasoningEffort_Live(t *testing.T) {
	skipIfCopilotNotEnabled(t)
	engine := NewCopilotEngineBuilder("gpt-5-mini", nil).Build()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	require.NoError(t, engine.Initialize(ctx))
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()

	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message: "Reply with OK.", ReasoningEffort: "max", WorkspaceDir: t.TempDir(), NoSkills: true,
	})
	require.Nil(t, resp)
	require.ErrorContains(t, err, `model "gpt-5-mini" does not support reasoning effort "max"`)
	require.ErrorContains(t, err, "choose one of low, medium, high")
}

func reasoningModel(id string, efforts ...string) copilot.Model {
	model := copilot.Model{ID: id, SupportedReasoningEfforts: efforts}
	model.Capabilities.Supports = &copilot.ModelCapabilitiesSupports{ReasoningEffort: copilot.Bool(true)}
	return model
}

func TestCopilotReasoningEffortPreflight(t *testing.T) {
	for _, tt := range []struct {
		name    string
		model   string
		models  []copilot.Model
		listErr error
		want    string
	}{
		{name: "unsupported value", model: "judge", models: []copilot.Model{reasoningModel("judge", "low")}, want: `does not support reasoning effort "max"; choose one of low`},
		{name: "unsupported model", model: "judge", models: []copilot.Model{{ID: "judge"}}, want: "does not support reasoning effort; omit"},
		{name: "missing metadata", model: "judge", models: []copilot.Model{reasoningModel("judge")}, want: "has no supported reasoning effort metadata"},
		{name: "unknown model", model: "judge", want: "unknown model"},
		{name: "default model", want: "requires an explicit model"},
		{name: "auto model", model: "auto", want: "requires an explicit model"},
		{name: "catalog error", model: "judge", listErr: errors.New("catalog unavailable"), want: "checking reasoning effort"},
		{name: "canceled catalog", model: "judge", listErr: context.Canceled, want: "checking reasoning effort"},
	} {
		for _, sessionID := range []string{"", "existing"} {
			t.Run(tt.name+"/session="+sessionID, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				client := newClientMock(ctrl)
				if tt.model != "" && tt.model != "auto" {
					client.EXPECT().ListModels(gomock.Any()).Return(tt.models, tt.listErr)
				}
				engine := NewCopilotEngineBuilder(tt.model, &CopilotEngineBuilderOptions{
					NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
				}).Build()
				require.NoError(t, engine.Initialize(t.Context()))
				defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()
				resp, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "hello", SessionID: sessionID, ReasoningEffort: "max"})
				require.Nil(t, resp)
				require.ErrorContains(t, err, tt.want)
				if tt.listErr != nil {
					require.ErrorIs(t, err, tt.listErr)
				}
			})
		}
	}
}

func TestCopilotReasoningEffortPreflight_CustomProvider(t *testing.T) {
	engine := &CopilotEngine{provider: customProviderConfig{config: &copilot.NamedProviderConfig{Name: customProviderName, BaseURL: "https://provider.example/v1"}, host: "provider.example"}}
	require.NoError(t, engine.validateReasoningEffort(t.Context(), "custom-model", "max"))
}

func TestCopilotInitialize_PropagatesStartError(t *testing.T) {
	// Regression test: Initialize() must propagate Start() errors so callers see
	// copilot CLI startup failures instead of hanging or proceeding silently.
	ctrl := gomock.NewController(t)
	clientMock := NewMockCopilotClient(ctrl)

	// Start returns an error, simulating a copilot CLI that fails to start.
	clientMock.EXPECT().Start(gomock.Any()).Return(errors.New("context canceled"))
	clientMock.EXPECT().Stop().AnyTimes()

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()

	err := engine.Initialize(context.Background())
	require.Error(t, err)
	require.ErrorContains(t, err, "copilot failed to start")
}

func TestCopilotExecuteParallel_Live(t *testing.T) {
	skipIfCopilotNotEnabled(t)

	for range 5 {
		engine := NewCopilotEngineBuilder("gpt-4o-mini", nil).Build()

		err := engine.Initialize(context.Background())
		require.NoError(t, err)

		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()

		eg := errgroup.Group{}

		for range 10 {
			eg.Go(func() error {
				_, err := engine.Execute(ctx, &ExecutionRequest{
					Message: "hello!",
				})
				return err
			})
		}

		err = eg.Wait()
		require.NoError(t, err)
		require.NoError(t, engine.Shutdown(context.Background()))
	}
}

func TestCopilotNotAuthenticated(t *testing.T) {
	t.Run("not authenticated", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		clientMock := NewMockCopilotClient(ctrl)

		clientMock.EXPECT().Start(gomock.Any())
		clientMock.EXPECT().GetAuthStatus(gomock.Any()).Times(1).Return(&copilot.GetAuthStatusResponse{
			IsAuthenticated: false,
		}, nil)

		engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
			NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
		}).Build()
		defer func() {
			clientMock.EXPECT().Stop()
			require.NoError(t, engine.Shutdown(context.Background()))
		}()

		clientMock.EXPECT().Stop()
		err := engine.Initialize(context.Background())
		require.Error(t, err)
		require.ErrorContains(t, err, "not authenticated")
	})

	t.Run("error checking authentication status", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		clientMock := NewMockCopilotClient(ctrl)

		// Start returns an error, simulating a copilot CLI that fails to start.
		clientMock.EXPECT().Start(gomock.Any())
		clientMock.EXPECT().GetAuthStatus(gomock.Any()).Times(1).Return(nil, errors.New("auth status not available or something"))

		engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
			NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
		}).Build()
		defer func() {
			clientMock.EXPECT().Stop()
			require.NoError(t, engine.Shutdown(context.Background()))
		}()

		clientMock.EXPECT().Stop() // we fail in our init
		err := engine.Initialize(context.Background())
		require.Error(t, err)
		require.ErrorContains(t, err, "failed to get copilot authentication status")
	})
}

type sessionConfigMatcher struct {
	expected  any
	sourceDir string
	t         *testing.T
}

func (m sessionConfigMatcher) Matches(x any) bool {
	switch tempC := x.(type) {
	case *copilot.CreateSessionOptions:
		c := *tempC
		expected, ok := m.expected.(copilot.CreateSessionOptions)
		require.True(m.t, ok)

		require.NotEqual(m.t, m.sourceDir, c.WorkingDirectory)
		require.NotEmpty(m.t, c.WorkingDirectory)

		if expected.Permissions.OnRequest == nil {
			require.Nil(m.t, c.Permissions.OnRequest)
		} else {
			require.NotNil(m.t, c.Permissions.OnRequest)
		}

		c.WorkingDirectory = ""

		// Equal can't compare function ptrs..
		expected.Permissions.OnRequest = nil
		c.Permissions.OnRequest = nil
		require.NotNil(m.t, c.Events.OnEvent, "session events must be subscribed before the RPC")
		c.Events.OnEvent = nil

		if expected.Hooks.Handlers != nil {
			require.NotNil(m.t, c.Hooks.Handlers)
			require.NotNil(m.t, c.Hooks.Handlers.OnPreToolUse)
			expected.Hooks.Handlers = nil
			c.Hooks.Handlers = nil
		}

		// streamingPtr always returns a non-nil *bool now; when an expected
		// fixture omits Streaming, treat actual *bool(false) as equivalent.
		if expected.Events.Streaming == nil && c.Events.Streaming != nil && !*c.Events.Streaming {
			c.Events.Streaming = nil
		}

		require.Equal(m.t, expected, c)
	case *copilot.ResumeSessionOptions:
		c := *tempC
		expected, ok := m.expected.(copilot.ResumeSessionOptions)
		require.True(m.t, ok)

		require.NotEqual(m.t, m.sourceDir, c.WorkingDirectory)
		require.NotEmpty(m.t, c.WorkingDirectory)

		if expected.Permissions.OnRequest == nil {
			require.Nil(m.t, c.Permissions.OnRequest)
		} else {
			require.NotNil(m.t, c.Permissions.OnRequest)
		}

		c.WorkingDirectory = ""

		// Equal can't compare function ptrs..
		expected.Permissions.OnRequest = nil
		c.Permissions.OnRequest = nil
		require.NotNil(m.t, c.Events.OnEvent, "session events must be subscribed before the RPC")
		c.Events.OnEvent = nil

		if expected.Events.Streaming == nil && c.Events.Streaming != nil && !*c.Events.Streaming {
			c.Events.Streaming = nil
		}

		require.Equal(m.t, expected, c)
	default:
		require.FailNow(m.t, "Unhandled session configuration type %T", tempC)
	}

	return true
}

func (m sessionConfigMatcher) String() string {
	return ""
}

func newClientMock(ctrl *gomock.Controller) *MockCopilotClient {
	clientMock := NewMockCopilotClient(ctrl)

	// This is the basic sequence of calls that occurs anytime a copilot engine is initialized
	clientMock.EXPECT().Start(gomock.Any()).Times(1)
	clientMock.EXPECT().Stop().Times(1)
	clientMock.EXPECT().GetAuthStatus(gomock.Any()).Return(&copilot.GetAuthStatusResponse{
		IsAuthenticated: true,
	}, nil).Times(1)

	return clientMock
}

func skipIfCopilotNotEnabled(t *testing.T) {
	if !enableLiveCopilotTests {
		t.Skip("ENABLE_COPILOT_TESTS must be set in order to run live copilot tests")
	}
}

func TestCopilotCreateSession_InjectsSkillSystemMessage(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	// Write a SKILL.md in the source dir
	skillContent := "---\nname: test-skill\ndescription: A test\n---\n# Rules\nAlways greet"
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "SKILL.md"), []byte(skillContent), 0644))

	expectedSystemMsg := buildSkillSystemMessage([]string{sourceDir}, "test-skill", true)
	require.NotEmpty(t, expectedSystemMsg)

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.CreateSessionOptions{
			Model: "gpt-4o-mini",
			SystemMessage: &copilot.SystemMessageConfig{
				Mode:    "append",
				Content: expectedSystemMsg,
			},
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
		},
	}

	clientMock.EXPECT().CreateSession(gomock.Any(), expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()

	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:   "hello",
		SkillName: "test-skill",
		SourceDir: sourceDir,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

func TestCopilotCreateSession_InjectsAgentFromEvalDir(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)
	sourceDir, evalDir := t.TempDir(), t.TempDir()
	agent := "---\nname: echoer\ndescription: A test\ntools: [view]\n---\nEcho only."
	require.NoError(t, os.WriteFile(filepath.Join(evalDir, "echoer.agent.md"), []byte(agent), 0644))
	require.Empty(t, buildSkillSystemMessage([]string{sourceDir}, "echoer", true))
	expectedSystemMsg := buildSkillSystemMessage([]string{evalDir}, "echoer", true)
	require.Contains(t, expectedSystemMsg, "Echo only.")
	clientMock.EXPECT().CreateSession(gomock.Any(), sessionConfigMatcher{t: t, sourceDir: sourceDir, expected: copilot.CreateSessionOptions{
		Model:         "gpt-4o-mini",
		SystemMessage: &copilot.SystemMessageConfig{Mode: "append", Content: expectedSystemMsg},
		Permissions:   copilot.SessionPermissionOptions{OnRequest: allowAllTools},
		Skills:        copilot.SessionSkillOptions{Directories: []string{sourceDir}}, // eval dir is not an SDK root
	}}).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")
	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")
	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()
	require.NoError(t, engine.Initialize(context.Background()))
	resp, err := engine.Execute(context.Background(), &ExecutionRequest{Message: "hello", SkillName: "echoer", SourceDir: sourceDir, EvalDir: evalDir})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

func TestTargetDefinitionDirs(t *testing.T) {
	cwd, evalDir := t.TempDir(), t.TempDir()
	skills := filepath.Join(cwd, "skills")
	require.Equal(t, []string{cwd, skills, evalDir}, TargetDefinitionDirs(cwd, []string{" ", skills, skills + string(filepath.Separator)}, evalDir))
	require.Equal(t, []string{cwd}, TargetDefinitionDirs(cwd, nil, filepath.Join(cwd, ".")))
	require.Equal(t, []string{cwd + " "}, TargetDefinitionDirs(cwd+" ", nil, ""), "nonblank roots are kept verbatim")
}

// #1688: the SDK skill tool can invoke only SKILL.md targets.
func TestTriggerSkillRoutingAvailableRequiresSkillMD(t *testing.T) {
	agentDir, skillDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: echoer\ndescription: test\n---\n"), 0o644))
	for name, agent := range map[string]string{
		"valid":     "---\nname: echoer\ndescription: test\ntools: [view]\n---\nEcho only.\n",
		"malformed": "---\nname: [unterminated\n---\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(agentDir, "echoer.agent.md"), []byte(agent), 0o644), name)
		require.True(t, TriggerSkillRoutingAvailable(true, []string{agentDir, skillDir}, "echoer"), name)
	}
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	require.NoError(t, os.WriteFile(filepath.Join(agentDir, "echoer.agent.md"), []byte("---\nname: echoer\ndescription: test\n---\n"), 0o644))
	require.True(t, IsSkillAvailable([]string{agentDir}, "echoer"), "definition lookup keeps the agent fallback")
	require.False(t, TriggerSkillRoutingAvailable(true, []string{agentDir}, "echoer"))
	require.Contains(t, logs.String(), "no SKILL.md for the target skill")
	require.False(t, TriggerSkillRoutingAvailable(false, []string{skillDir}, "echoer"))
}
func TestCopilotCreateSession_InjectsTriggerSkillRoutingSystemMessage(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()
	expectedSystemMsg := buildTriggerSkillRoutingSystemMessage("test-skill", true)
	require.NotEmpty(t, expectedSystemMsg)

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.CreateSessionOptions{
			Model: "gpt-4o-mini",
			SystemMessage: &copilot.SystemMessageConfig{
				Mode:    "append",
				Content: expectedSystemMsg,
			},
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
		},
	}

	clientMock.EXPECT().CreateSession(gomock.Any(), expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()

	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:             "hello",
		SkillName:           "test-skill",
		SourceDir:           sourceDir,
		SuppressSkillBody:   true,
		TriggerSkillRouting: true,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

func TestCopilotCreateSession_InjectsInstructionSystemMessage(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()
	skillContent := "---\nname: test-skill\ndescription: A test\n---\n# Rules\nAlways greet"
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "SKILL.md"), []byte(skillContent), 0644))

	instructions := []InstructionFile{{
		Path:    ".github/instructions/project.instructions.md",
		Content: []byte("Prefer small functions."),
	}}
	expectedSystemMsg := strings.Join([]string{
		buildSkillSystemMessage([]string{sourceDir}, "test-skill", true),
		buildInstructionSystemMessage(instructions),
	}, "\n")
	require.NotEmpty(t, expectedSystemMsg)

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.CreateSessionOptions{
			Model: "gpt-4o-mini",
			SystemMessage: &copilot.SystemMessageConfig{
				Mode:    "append",
				Content: expectedSystemMsg,
			},
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
		},
	}

	clientMock.EXPECT().CreateSession(gomock.Any(), expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()

	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:      "hello",
		SkillName:    "test-skill",
		SourceDir:    sourceDir,
		Instructions: instructions,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

func TestCopilotCreateSession_PassesMCPServers(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	mcpServers := map[string]copilot.MCPServerConfig{
		"test-mcp": copilot.MCPStdioServerConfig{Command: "echo", Args: []string{"hello"}},
	}

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.CreateSessionOptions{
			Model:       "gpt-4o-mini",
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
			MCP:         copilot.SessionMCPOptions{Servers: mcpServers},
		},
	}

	clientMock.EXPECT().CreateSession(gomock.Any(), expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-1")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-1")

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()

	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:    "hello",
		SourceDir:  sourceDir,
		MCPServers: mcpServers,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

func TestCopilotResumeSession_PassesMCPServersAndSystemMessage(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	// Write a SKILL.md
	skillContent := "---\nname: resume-skill\ndescription: Resume test\n---\nResume body"
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "SKILL.md"), []byte(skillContent), 0644))

	expectedSystemMsg := buildSkillSystemMessage([]string{sourceDir}, "resume-skill", true)

	mcpServers := map[string]copilot.MCPServerConfig{
		"mcp-srv": copilot.MCPStdioServerConfig{Command: "test"},
	}

	expectedConfig := sessionConfigMatcher{
		t:         t,
		sourceDir: sourceDir,
		expected: copilot.ResumeSessionOptions{
			Model: "gpt-4o-mini",
			SystemMessage: &copilot.SystemMessageConfig{
				Mode:    "append",
				Content: expectedSystemMsg,
			},
			Permissions: copilot.SessionPermissionOptions{OnRequest: allowAllTools},
			Skills:      copilot.SessionSkillOptions{Directories: []string{sourceDir}},
			MCP:         copilot.SessionMCPOptions{Servers: mcpServers},
		},
	}

	clientMock.EXPECT().ResumeSessionWithOptions(gomock.Any(), "session-resume", expectedConfig).Return(sessionMock, nil)
	sessionMock.EXPECT().Disconnect()
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-resume")

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
	sessionMock.EXPECT().SessionID().Return("session-resume")

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(clientOptions *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()

	defer func() {
		require.NoError(t, engine.Shutdown(context.Background()))
	}()

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:    "hello",
		SessionID:  "session-resume",
		SkillName:  "resume-skill",
		SourceDir:  sourceDir,
		MCPServers: mcpServers,
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

func TestCopilotExecute_CancelOnSkillInvocation(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(sessionMock, nil)
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-skill-cancel")

	sessionMock.EXPECT().SessionID().Return("session-skill-cancel")
	sessionMock.EXPECT().Disconnect()

	// Capture the event handlers registered via session.On so we can
	// fire a SkillInvoked event from inside SendAndWait.
	var eventHandlers []func(copilot.SessionEvent)
	sessionMock.EXPECT().On(gomock.Any()).Times(2).DoAndReturn(func(handler func(copilot.SessionEvent)) func() {
		eventHandlers = append(eventHandlers, handler)
		return func() {}
	})

	skillName := "my-skill"
	skillPath := "/skills/my-skill/SKILL.md"

	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
			// Simulate a SkillInvoked event arriving mid-stream.
			for _, handler := range eventHandlers {
				handler(copilot.SessionEvent{
					Data: &copilot.SkillInvokedData{
						Name: skillName,
						Path: skillPath,
					},
				})
			}
			// Block until context is canceled (which our callback should do).
			<-ctx.Done()
			return nil, ctx.Err()
		},
	)

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(_ *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:                 "invoke a skill please",
		SourceDir:               sourceDir,
		CancelOnSkillInvocation: true,
	})
	require.NoError(t, err)
	require.True(t, resp.Success, "cancellation from skill invocation should be treated as success")
	require.Empty(t, resp.ErrorMsg)
	require.Len(t, resp.SkillInvocations, 1)
	require.Equal(t, "my-skill", resp.SkillInvocations[0].Name)
}

func TestCopilotExecute_CancelOnSkillInvocation_NoSkillFired(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(sessionMock, nil)
	clientMock.EXPECT().DeleteSession(gomock.Any(), "session-no-skill")

	sessionMock.EXPECT().SessionID().Return("session-no-skill")
	sessionMock.EXPECT().Disconnect()

	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(_ *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:                 "do something normal",
		SourceDir:               sourceDir,
		CancelOnSkillInvocation: true,
	})
	require.NoError(t, err)
	require.True(t, resp.Success, "flag should be safe even when no skill fires")
	require.Empty(t, resp.ErrorMsg)
}

func TestLoadSkillDefinitionStrictReaderReportsUnlistableDirectory(t *testing.T) {
	dir := "invalid\x00directory"
	absent := func(string) ([]byte, error) { return nil, os.ErrNotExist }

	_, err := loadSkillDefinitionWithReader(dir, false, definitionReader{read: absent, strictSkill: true})
	require.ErrorContains(t, err, "listing agents in")

	definition, err := loadSkillDefinitionWithReader(dir, false, definitionReader{read: absent})
	require.NoError(t, err)
	require.Nil(t, definition)
}
