package execution

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
	"gopkg.in/yaml.v3"

	"github.com/microsoft/waza/internal/commandmock"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/utils"
	"github.com/microsoft/waza/internal/workspace"
)

// errFirstEventTimeout is the cancellation cause used when a session produces no
// first event within ExecutionRequest.FirstEventTimeout — i.e. the embedded
// engine launched but never started the agent's first turn. It is distinct from
// the overall turn deadline (context.DeadlineExceeded) so callers can tell a
// session-start hang apart from a genuinely long-running turn that timed out.
var errFirstEventTimeout = errors.New("no first turn event within first-event timeout")

var sendCancellationGrace = 2 * time.Second

type sendAndWaitResult struct {
	event *copilot.SessionEvent
	err   error
}

func sendAndWaitBounded(
	ctx context.Context,
	session CopilotSession,
	options copilot.MessageOptions,
	forceStop func(),
) (*copilot.SessionEvent, func() error, bool, error) {
	done := make(chan sendAndWaitResult, 1)
	go func() {
		event, err := session.SendAndWait(ctx, options)
		done <- sendAndWaitResult{event: event, err: err}
	}()

	select {
	case result := <-done:
		return result.event, nil, false, errors.Join(ctx.Err(), result.err)
	case <-ctx.Done():
	}

	timer := time.NewTimer(sendCancellationGrace)
	defer timer.Stop()
	select {
	case result := <-done:
		return result.event, nil, false, errors.Join(ctx.Err(), result.err)
	case <-timer.C:
	}

	forceDone := make(chan struct{})
	go func() {
		defer close(forceDone)
		forceStop()
	}()
	timer.Reset(sendCancellationGrace)
	select {
	case result := <-done:
		select {
		case <-forceDone:
			return result.event, nil, false, errors.Join(ctx.Err(), result.err)
		case <-timer.C:
			return result.event, nil, true, errors.Join(ctx.Err(), result.err)
		}
	case <-timer.C:
		return nil, func() error { return (<-done).err }, true, ctx.Err()
	}
}

func disconnectBounded(ctx context.Context, session CopilotSession, forceStop func()) (func() error, bool, error) {
	done := make(chan error, 1)
	go func() {
		done <- session.Disconnect()
	}()

	select {
	case err := <-done:
		return nil, false, errors.Join(callerCancellation(ctx), err)
	case <-ctx.Done():
	}

	timer := time.NewTimer(sendCancellationGrace)
	defer timer.Stop()
	select {
	case err := <-done:
		return nil, false, errors.Join(callerCancellation(ctx), err)
	case <-timer.C:
	}

	forceDone := make(chan struct{})
	go func() {
		defer close(forceDone)
		forceStop()
	}()
	timer.Reset(sendCancellationGrace)
	select {
	case err := <-done:
		select {
		case <-forceDone:
			return nil, false, errors.Join(callerCancellation(ctx), err)
		case <-timer.C:
			return nil, true, errors.Join(callerCancellation(ctx), err)
		}
	case <-timer.C:
		return func() error { return <-done }, true, callerCancellation(ctx)
	}
}

// CopilotEngine integrates with GitHub Copilot SDK
type CopilotEngine struct {
	defaultModelID string

	clientMu sync.RWMutex
	// Replacement startup is serialized, but waiting requests can cancel.
	// Retirement uses clientMu only and never waits on replacement I/O.
	clientRefreshMu  initializationMutex
	client           CopilotClient
	sharedClientOpts *SharedClientOptions

	// ownsClient is true when this engine constructed its own copilot client
	// and is therefore responsible for stopping it during Shutdown. When
	// false (the default — the engine is built on top of [SharedClient]),
	// Shutdown deletes only this engine's sessions and leaves the underlying
	// SDK process running for other engines / graders. The top-level
	// command must call [ShutdownSharedClient] to actually stop it.
	ownsClient bool

	startMu      initializationMutex
	startErr     error
	authComplete atomic.Bool

	workspacesMu       sync.Mutex
	workspaces         []*ownedWorkspace
	gitResources       []GitResource // git resources to clean up before workspace removal
	stagingWorkspaces  map[string]*ownedWorkspace
	shuttingDown       bool
	requestCancels     map[*actorRequestContext]context.CancelCauseFunc
	cleanupLeases      int
	deferredCleanupErr error
	requestsDrained    chan struct{}
	keepWorkspace      bool // when true, skip workspace cleanup on shutdown
	workspaceRoot      string
	workspaceParents   workspaceParentPool
	cloneGitResources  func(context.Context, []models.GitResource, string) ([]GitResource, error)
	checkWorkspace     func(context.Context, string, []string) error

	// Persistent sessions stay bound to the client generation that created
	// them, even if later new sessions refresh to a replacement shared client.
	sessions       map[string]CopilotSession
	sessionClients map[string]CopilotClient
	sessionsMu     sync.Mutex
	// Active disconnects exclude shutdown-usage fallback. Abandoned ones retain
	// their count because this engine no longer joins their completion.
	unfinishedDisconnects map[string]int

	// collectors tracks usage collectors by session ID so we can read
	// shutdown-event usage after client.Stop() fires session.shutdown events.
	usageCollectors     map[string]*SessionUsageCollector
	usageCollectorsMu   sync.RWMutex
	usageMetricsTimeout time.Duration

	commandMocksMu          sync.Mutex
	commandMockSessions     map[string]*commandmock.Session
	disableCommandMocks     bool
	disableAmbientDiscovery bool

	shutdownOnce sync.Once
	shutdownErr  error

	retired atomic.Bool // current client generation cannot admit new sessions

	provider    customProviderConfig
	diagnostics *diagnosticState
}

// customProviderName names the single BYOK connection built from the
// COPILOT_* provider environment. SDK v2 resolves unqualified model IDs
// through Inference.DefaultProvider, so session models stay unqualified.
const customProviderName = "waza-custom"

type customProviderConfig struct {
	config *copilot.NamedProviderConfig
	host   string
	err    error
}

func (p customProviderConfig) enabled() bool {
	return p.config != nil && p.err == nil
}

// session returns the session model selection and inference options. Without
// a custom provider it carries only the reasoning effort, leaving the session
// on the default Copilot API path.
//
// SDK v2 parses a "/" in a model selection as a provider qualifier, so a
// custom-provider model name such as "anthropic/claude-sonnet-4" would name
// an unknown provider. Such names are registered as a provider-local model
// definition whose WireModel is the original name, and the session selects
// it by its qualified ID; the provider still receives the configured name.
func (p customProviderConfig) session(model, reasoningEffort string) (string, copilot.SessionInferenceOptions) {
	inference := copilot.SessionInferenceOptions{ReasoningEffort: reasoningEffort}
	if p.config == nil {
		return model, inference
	}
	clone := *p.config
	defaultProvider := copilot.String(clone.Name)
	inference.DefaultProvider = &defaultProvider
	inference.Providers = []copilot.NamedProviderConfig{clone}
	if !strings.Contains(model, "/") {
		return model, inference
	}
	localID := strings.ReplaceAll(model, "/", customProviderModelSeparator)
	inference.Models = []copilot.ProviderModelConfig{{ID: localID, Provider: clone.Name, WireModel: model}}
	return clone.Name + "/" + localID, inference
}

// customProviderModelSeparator replaces "/" in provider-local model IDs,
// which the SDK reserves for provider qualification.
const customProviderModelSeparator = "__"

// github returns the session GitHub options. A custom provider disables the
// Copilot API catalog so inference cannot silently fall back to it.
func (p customProviderConfig) github() copilot.SessionGitHubOptions {
	if p.config == nil {
		return copilot.SessionGitHubOptions{}
	}
	return copilot.SessionGitHubOptions{Capi: &copilot.CapiSessionOptions{Enabled: copilot.Bool(false)}}
}

func (p customProviderConfig) applyToUsage(usage *models.UsageStats) {
	if usage == nil || !p.enabled() {
		return
	}
	usage.Provider = models.UsageProviderCustom
	usage.ProviderHost = p.host
}

// providerFromEnv assembles a BYOK ProviderConfig from environment variables.
// Returns an empty config when no custom provider base URL is set, leaving sessions on the
// default Copilot MaaS path. When set, fields are populated only when the
// matching env var is non-empty; the SDK supplies its own documented defaults
// for unset fields, so the executor does not hardcode provider-specific
// values.
//
// Each field accepts a short canonical name and a longer COPILOT_PROVIDER_*
// alias for backward compatibility. The short name wins when both are set.
//
//	COPILOT_BASE_URL      or COPILOT_PROVIDER_BASE_URL        - endpoint URL.
//	COPILOT_PROVIDER      or COPILOT_PROVIDER_TYPE            - provider type.
//	COPILOT_WIRE_API      or COPILOT_PROVIDER_WIRE_API        - wire format.
//	COPILOT_API_KEY       or COPILOT_PROVIDER_API_KEY         - API key.
//	COPILOT_BEARER_TOKEN  or COPILOT_PROVIDER_BEARER_TOKEN    - bearer token.
func providerFromEnv() customProviderConfig {
	base := envFirst("COPILOT_BASE_URL", "COPILOT_PROVIDER_BASE_URL")
	if base == "" {
		return customProviderConfig{}
	}
	host, err := providerHost(base)
	if err != nil {
		return customProviderConfig{err: err}
	}
	p := &copilot.NamedProviderConfig{Name: customProviderName, BaseURL: base}
	if v := envFirst("COPILOT_PROVIDER", "COPILOT_PROVIDER_TYPE"); v != "" {
		p.Type = v
	}
	if v := envFirst("COPILOT_WIRE_API", "COPILOT_PROVIDER_WIRE_API"); v != "" {
		p.WireAPI = v
	}
	if v := envFirst("COPILOT_API_KEY", "COPILOT_PROVIDER_API_KEY"); v != "" {
		p.APIKey = v
	}
	if v := envFirst("COPILOT_BEARER_TOKEN", "COPILOT_PROVIDER_BEARER_TOKEN"); v != "" {
		p.BearerToken = v
	}
	return customProviderConfig{
		config: p,
		host:   host,
	}
}

func providerHost(base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("invalid custom Copilot provider base URL: could not parse URL")
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid custom Copilot provider base URL: must include scheme and host")
	}
	return u.Host, nil
}

// envFirst returns the value of the first non-empty environment variable
// among the provided names, or "" when none are set.
func envFirst(names ...string) string {
	for _, name := range names {
		if v := os.Getenv(name); v != "" {
			return v
		}
	}
	return ""
}

// CopilotEngineBuilder builds a CopilotEngine with options
type CopilotEngineBuilder struct {
	engine *CopilotEngine
}

type CopilotEngineBuilderOptions struct {
	// WorkspaceRoot is the parent directory for private task workspaces.
	WorkspaceRoot string
	// Custom clients must unblock Start on lifetime-context cancellation or
	// implement ForceStop(). A healthy client's context outlives Initialize.
	NewCopilotClient func(clientOptions *copilot.ClientOptions) CopilotClient
	// OwnClient selects a fresh production client instead of SharedClient.
	OwnClient bool
	// DisableCommandMocks omits the shim registry and rejects command mocks.
	// Requires OwnClient or a supplied NewCopilotClient factory.
	DisableCommandMocks bool
	// DisableAmbientDiscovery disables ambient instructions/configuration,
	// file hooks, shared retrieval/memory and host git context for these sessions.
	DisableAmbientDiscovery bool
	// DiagnosticObserver enables sanitized, failure-retaining lifecycle diagnostics.
	// Calls are serialized outside engine state locks. Observers must not reenter
	// engine lifecycle methods (including Execute, Initialize, DeleteSession, Shutdown).
	DiagnosticObserver func(ExecutionDiagnostic) error
}

// NewCopilotEngineBuilder creates a builder for CopilotEngine
//   - defaultModelID - used if no model ID is specified in session creation. Can be blank, which means the copilot
//     CLI will choose its own fallback model.
//
// Unless OwnClient is selected, when `options.NewCopilotClient` is nil the engine is
// wired to the process-wide shared client returned by [SharedClient]. The
// caller MUST invoke [ShutdownSharedClient] once at the top level after every
// engine has been Shutdown — engines built on top of the shared client will
// not stop it themselves. See docs/design/135-improve-concurrency.md (R2).
//
// OwnClient resolves the same explicit/embedded CLI options for a fresh
// production client. A supplied NewCopilotClient factory also selects ownership.
// Both owned paths stop their client during Shutdown.
func NewCopilotEngineBuilder(defaultModelID string, options *CopilotEngineBuilderOptions) *CopilotEngineBuilder {
	var client CopilotClient
	var sharedOpts *SharedClientOptions
	ownsClient := false
	provider := providerFromEnv()
	cliArgs := modelCLIArgs()

	disableCommandMocks, workspaceRoot := copilotBuilderWorkspaceOptions(options)
	if disableCommandMocks && !options.OwnClient && options.NewCopilotClient == nil {
		client = &startupErrorClient{err: fmt.Errorf("disabling command mocks requires an owned Copilot client")}
	} else if options != nil && options.OwnClient && options.NewCopilotClient == nil {
		resolveOptions := sharedClientOptions
		if disableCommandMocks {
			resolveOptions = clientOptions
		}
		clientOptions, err := resolveOptions("error", cliArgs)
		if err != nil {
			client = &startupErrorClient{err: err}
		} else {
			client = newCopilotClient(clientOptions)
		}
		ownsClient = true
	} else if options == nil || options.NewCopilotClient == nil {
		// Production: share one SDK process across all engines + graders.
		opts := SharedClientOptions{CLIArgs: cliArgs}
		client = SharedClient(opts)
		sharedOpts = &opts
	} else {
		copilotOptions := &copilot.ClientOptions{
			// workspace is set at the session level, instead of at the client.
			Observability: copilot.ClientObservabilityOptions{LogLevel: "error"},
			Mode:          copilot.ModeCodingAgent,

			// SDK v2 defaults to in-process hosting; keep the spawned stdio
			// runtime. We still call client.Start() explicitly in Initialize().
			Runtime: copilot.SpawnedStdioConnection{Args: cliArgs},
		}
		client = options.NewCopilotClient(copilotOptions)
		ownsClient = true
	}

	builder := &CopilotEngineBuilder{
		engine: &CopilotEngine{
			defaultModelID:          defaultModelID,
			ownsClient:              ownsClient,
			sharedClientOpts:        sharedOpts,
			provider:                provider,
			commandMockSessions:     make(map[string]*commandmock.Session),
			disableCommandMocks:     disableCommandMocks,
			disableAmbientDiscovery: options != nil && options.DisableAmbientDiscovery,
			workspaceRoot:           workspaceRoot,
		},
	}

	if ownsClient {
		client = manageStartup(client)
	}
	builder.engine.client = client
	if options != nil && options.DiagnosticObserver != nil {
		builder.engine.diagnostics = &diagnosticState{
			observer: options.DiagnosticObserver, busy: make(map[string]bool), pending: make(map[string]bool),
		}
	}
	return builder
}

// copilotBuilderWorkspaceOptions extracts optional settings without coupling
// the client-selection branches to the builder's nil-option convention.
func copilotBuilderWorkspaceOptions(options *CopilotEngineBuilderOptions) (bool, string) {
	if options == nil {
		return false, ""
	}
	return options.DisableCommandMocks, options.WorkspaceRoot
}

// modelCLIArgs returns the extra CLI startup arguments prepended to the
// SDK-managed runtime args when spawning the embedded Copilot CLI.
//
// Historically (see #262 / PR #263) we injected "--model <defaultModelID>"
// here to override the user's local Copilot settings.json / experiment
// flights at CLI startup. Starting with the runtime bundled by
// copilot-sdk/go v1.0.14 (copilot-runtime 1.0.85+), the runtime rejects
// --model with:
//
//	copilot-runtime: unsupported argument '--model'
//
// causing every waza run to fail at startup with `failed to initialize
// agent: copilot failed to start` (see #630). SessionConfig.Model is still
// passed on every CreateSession / ResumeSession call in Execute (see the
// e.client.CreateSession call below), so the eval-configured model
// continues to win over any local user default at the session layer.
//
// Returning an empty slice keeps this seam in place for future SDK / runtime
// flags without re-introducing --model.
func modelCLIArgs() []string {
	return nil
}

func (b *CopilotEngineBuilder) Build() *CopilotEngine {
	return b.engine
}

// CopilotClient returns the underlying Copilot SDK client backing this
// engine. Graders that need to spin up their own grading session (e.g.
// prompt graders) can use this to avoid spawning a fresh SDK process per
// invocation. Callers must NOT call Stop() on the returned client.
func (e *CopilotEngine) CopilotClient() CopilotClient {
	return e.currentClient()
}

// SetKeepWorkspace enables or disables workspace preservation on shutdown.
func (e *CopilotEngine) SetKeepWorkspace(keep bool) {
	e.keepWorkspace = keep
}

// SetWorkspaceRoot configures the parent for newly allocated task workspaces.
func (e *CopilotEngine) SetWorkspaceRoot(root string) {
	e.workspaceRoot = root
}

// Initialize sets up the Copilot client
func (e *CopilotEngine) Initialize(ctx context.Context) error {
	if e.diagnostics != nil {
		return e.initializeDiagnostic(ctx)
	}
	if e.provider.err != nil {
		return copilotFailure(ctx, CodeProvider, fmt.Errorf("copilot failed to start: %w", e.provider.err))
	}
	authenticated := e.authComplete.Load()
	if authenticated && e.startErr != nil {
		return fmt.Errorf("copilot failed to start: %w", e.startErr)
	}
	client := e.currentClient()
	if err := client.Start(ctx); err != nil {
		return copilotStartFailure(ctx, err)
	}

	if err := e.startMu.lock(ctx); err != nil {
		if authenticated {
			return nil
		}
		return fmt.Errorf("copilot failed to start: %w", err)
	}
	defer e.startMu.unlock()
	if !e.authComplete.Load() {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("copilot failed to start: %w", err)
		}
		// BYOK mode: a custom provider redirects model traffic away from
		// GitHub Copilot MaaS, so the Copilot auth check is irrelevant.
		if e.provider.enabled() {
			e.authComplete.Store(true)
			return nil
		}

		authStatusResp, err := client.GetAuthStatus(ctx)
		if ctx.Err() != nil {
			return fmt.Errorf("copilot failed to start: %w", ctx.Err())
		}
		if err != nil {
			e.startErr = copilotFailure(ctx, CodeAuth, fmt.Errorf("failed to get copilot authentication status. Use any installed instance of copilot CLI and run \"copilot login\" before using this command: %w", err))
		} else if authStatusResp == nil || !authStatusResp.IsAuthenticated {
			e.startErr = copilotFailure(ctx, CodeAuth, fmt.Errorf("copilot is not authenticated. Use any installed instance of copilot CLI and run \"copilot login\" before using this command"))
		}
		if e.startErr != nil && e.ownsClient {
			if err := client.Stop(); err != nil {
				e.startErr = errors.Join(e.startErr, fmt.Errorf("failed to stop unauthenticated Copilot client: %w", err))
			}
		}
		e.authComplete.Store(true)
	}

	if e.startErr != nil {
		return fmt.Errorf("copilot failed to start: %w", e.startErr)
	}

	return nil
}

// ListModels returns the available models from the Copilot backend.
func (e *CopilotEngine) ListModels(ctx context.Context) ([]copilot.Model, error) {
	return e.currentClient().ListModels(ctx)
}

func (e *CopilotEngine) validateReasoningEffort(ctx context.Context, modelID, effort string) error {
	return validateReasoningEffort(ctx, e.currentClient(), modelID, effort, e.provider.enabled())
}

func (e *CopilotEngine) currentClient() CopilotClient {
	e.clientMu.RLock()
	defer e.clientMu.RUnlock()
	return e.client
}

func (e *CopilotEngine) clientForRequest(ctx context.Context, sessionID string) (CopilotClient, error) {
	if sessionID != "" {
		e.sessionsMu.Lock()
		client := e.sessionClients[sessionID]
		e.sessionsMu.Unlock()
		if client != nil {
			return client, nil
		}
	}

	if err := e.clientRefreshMu.lock(ctx); err != nil {
		return nil, err
	}
	defer e.clientRefreshMu.unlock()
	if !e.retired.Load() {
		return e.currentClient(), nil
	}
	if e.ownsClient || e.sharedClientOpts == nil {
		return nil, errors.New("copilot client retired after unresponsive cleanup")
	}
	oldClient := e.currentClient()
	client := SharedClient(*e.sharedClientOpts)
	if client == oldClient {
		return nil, errors.New("copilot shared client retirement did not produce a replacement")
	}
	if err := e.initializeReplacementClient(ctx, client); err != nil {
		return nil, err
	}
	e.clientMu.Lock()
	e.client = client
	e.retired.Store(false)
	e.clientMu.Unlock()
	return client, nil
}

func (e *CopilotEngine) initializeReplacementClient(ctx context.Context, client CopilotClient) error {
	if e.provider.err != nil {
		return fmt.Errorf("copilot failed to start replacement client: %w", e.provider.err)
	}
	if err := client.Start(ctx); err != nil {
		return fmt.Errorf("copilot failed to start replacement client: %w", err)
	}
	if e.provider.enabled() {
		return nil
	}
	auth, err := client.GetAuthStatus(ctx)
	if ctx.Err() != nil {
		return fmt.Errorf("copilot failed to start replacement client: %w", ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("copilot failed to authenticate replacement client: %w", err)
	}
	if auth == nil || !auth.IsAuthenticated {
		return errors.New("copilot replacement client is not authenticated")
	}
	return nil
}

func validateReasoningEffort(ctx context.Context, client CopilotClient, modelID, effort string, customProvider bool) error {
	if effort == "" || customProvider {
		return nil
	}
	if modelID == "" || modelID == "auto" {
		return fmt.Errorf("reasoning effort %q requires an explicit model; select one with waza models", effort)
	}
	models, err := client.ListModels(ctx)
	if err != nil {
		return fmt.Errorf("checking reasoning effort %q for model %q: %w", effort, modelID, err)
	}
	for _, model := range models {
		if model.ID != modelID {
			continue
		}
		if supports := model.Capabilities.Supports; supports == nil || supports.ReasoningEffort == nil || !*supports.ReasoningEffort {
			return fmt.Errorf("model %q does not support reasoning effort; omit reasoning_effort or select a supporting model with waza models", modelID)
		}
		if len(model.SupportedReasoningEfforts) == 0 {
			return fmt.Errorf("model %q has no supported reasoning effort metadata; omit reasoning_effort or update the Copilot runtime", modelID)
		}
		for _, supported := range model.SupportedReasoningEfforts {
			if supported == effort {
				return nil
			}
		}
		return fmt.Errorf("model %q does not support reasoning effort %q; choose one of %s", modelID, effort, strings.Join(model.SupportedReasoningEfforts, ", "))
	}
	return fmt.Errorf("cannot verify reasoning effort for unknown model %q; select a model with waza models or omit reasoning_effort", modelID)
}

// Execute runs a test with Copilot SDK
func (e *CopilotEngine) Execute(ctx context.Context, req *ExecutionRequest) (*ExecutionResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("nil req was passed to CopilotEngine.Execute")
	}
	if e.diagnostics != nil {
		if e.retired.Load() {
			return nil, errors.New("copilot client retired after unresponsive cleanup")
		}
		return e.executeDiagnostic(ctx, req)
	}
	ctx, release, err := e.admitRequest(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	client, err := e.clientForRequest(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	return e.execute(ctx, req, client)
}

func (e *CopilotEngine) execute(ctx context.Context, req *ExecutionRequest, client CopilotClient) (*ExecutionResponse, error) {
	if e.disableCommandMocks && len(req.CommandMocks) != 0 {
		return nil, fmt.Errorf("command mocks are disabled for this Copilot engine")
	}

	modelID, sourceDir, agentDirs, err := e.extractSessionParams(req)
	if err != nil {
		return nil, err
	}
	if err := e.validateActorRequest(ctx, client, modelID, req.ReasoningEffort); err != nil {
		return nil, err
	}

	start := time.Now()

	// Reuse an existing workspace when WorkspaceDir is provided (follow-up prompts),
	// otherwise create a fresh one from the request resources.
	workspaceDir, workspaceGitResources, err := e.workspaceForRequest(ctx, req)
	if err != nil {
		return nil, err
	}

	workingDir, err := ResolveWorkDir(workspaceDir, req.WorkDir)
	if err != nil {
		return nil, err
	}
	if response := e.precheckInitialWorkspace(ctx, req, workspaceDir, workspaceGitResources, modelID, start); response != nil {
		return response, nil
	}
	commandMockSession, err := e.commandMockSession(workspaceDir, req)
	if err != nil {
		return nil, err
	}

	// Build skill directories list and system message, unless skills are disabled
	var skillDirs []string
	var enableSkills *bool
	if req.NoSkills {
		enableSkills = copilot.Bool(false)
	}
	var systemMessage *copilot.SystemMessageConfig
	var systemMessageParts []string
	if !req.NoSkills {
		skillDirs = e.getSkillDirs(sourceDir, req)
		definitionDirs := TargetDefinitionDirs("", skillDirs, req.EvalDir)
		var msg string
		if e.diagnostics != nil {
			msg, err = buildSkillSystemMessageChecked(definitionDirs, req.SkillName, !req.SuppressSkillBody, false)
			if err != nil {
				op := operationFrom(ctx)
				op.report(StageExecute, CodeExecute, "")
				return nil, op.err()
			}
		} else {
			msg = buildSkillSystemMessage(definitionDirs, req.SkillName, !req.SuppressSkillBody)
		}
		if msg != "" {
			systemMessageParts = append(systemMessageParts, msg)
		}
		if msg := buildTriggerSkillRoutingSystemMessage(req.SkillName, req.TriggerSkillRouting && req.SuppressSkillBody); msg != "" {
			systemMessageParts = append(systemMessageParts, msg)
		}
	}
	if msg := buildInstructionSystemMessage(req.Instructions); msg != "" {
		systemMessageParts = append(systemMessageParts, msg)
	}
	if len(systemMessageParts) > 0 {
		systemMessage = &copilot.SystemMessageConfig{
			Mode:    "append",
			Content: strings.Join(systemMessageParts, "\n"),
		}
	}

	var session CopilotSession

	permRequestCallback := allowAllTools
	if req.PermissionHandler != nil {
		permRequestCallback = req.PermissionHandler
	}

	// Apply the .agent.md tool policy, if any, before creating/resuming the
	// session: (1) restrict the SDK's own AvailableTools filter, and (2)
	// wrap the permission handler with fail-closed enforcement as defense in
	// depth. This applies uniformly to initial sessions, resumed sessions,
	// and (via each subsequent Execute call for follow-ups/responder turns)
	// every later turn in the same session.
	var policyRecorder *toolPolicyRecorder
	var availableTools []string
	var preToolUseHook copilot.PreToolUseHandler
	if req.ToolPolicy.Active() {
		policyRecorder = newToolPolicyRecorder()
		permRequestCallback = enforceToolPolicy(req.ToolPolicy, policyRecorder, permRequestCallback)
		availableTools = req.ToolPolicy.SessionToolFilter()
		preToolUseHook = enforceToolCall(req.ToolPolicy, policyRecorder)
	}
	preToolUseHook = combinePreToolUseHandlers(preToolUseHook, commandMockToolHook(commandMockSession))
	var sessionHooks *copilot.SessionHooks
	if preToolUseHook != nil {
		sessionHooks = &copilot.SessionHooks{OnPreToolUse: preToolUseHook}
	}
	userInputRejectionMark := req.UserInput.rejectionCount()
	var enableAmbientDiscovery *bool
	var skipAmbientRetrieval *bool
	var memory *copilot.MemoryConfiguration
	if e.disableAmbientDiscovery {
		enableAmbientDiscovery = copilot.Bool(false)
		skipAmbientRetrieval = copilot.Bool(true)
		memory = &copilot.MemoryConfiguration{Enabled: false}
	}
	sessionModel, inference := e.provider.session(modelID, req.ReasoningEffort)
	eventRelay := &sessionEventRelay{}

	if err := e.checkActorAdmission(ctx, req, workspaceDir, workspaceGitResources); err != nil {
		return nil, err
	}
	if req.SessionID == "" {
		// Create session with updated API
		session, err = client.CreateSession(ctx, &copilot.CreateSessionOptions{
			Model:     sessionModel,
			Inference: inference,
			GitHub:    e.provider.github(),
			Tools: copilot.SessionToolOptions{
				Definitions:    req.Tools,
				AvailableTools: availableTools,
			},
			Permissions: copilot.SessionPermissionOptions{OnRequest: permRequestCallback},
			Interaction: copilot.SessionInteractionOptions{OnUserInputRequest: req.UserInput.Handler()},
			Hooks: copilot.SessionHookOptions{
				Handlers:              sessionHooks,
				EnableRepositoryHooks: enableAmbientDiscovery,
			},
			Skills:                copilot.SessionSkillOptions{Directories: skillDirs, Enabled: enableSkills},
			Agents:                copilot.SessionAgentOptions{Directories: agentDirs},
			WorkingDirectory:      workingDir,
			SystemMessage:         systemMessage,
			Events:                copilot.SessionEventOptions{Streaming: streamingPtr(req.Streaming), OnEvent: eventRelay.onOption},
			MCP:                   copilot.SessionMCPOptions{Servers: req.MCPServers},
			EnableConfigDiscovery: enableAmbientDiscovery,
			Instructions: copilot.CreateSessionInstructionOptions{
				OnDemandDiscovery:      enableAmbientDiscovery,
				SkipCustomInstructions: skipAmbientRetrieval,
			},
			State: copilot.SessionStateOptions{
				SkipEmbeddingRetrieval:  skipAmbientRetrieval,
				EnableCrossSessionStore: enableAmbientDiscovery,
				Memory:                  memory,
			},
			Git: copilot.SessionGitOptions{EnableHostGitOperations: enableAmbientDiscovery},
		})

		if err != nil {
			if op := operationFrom(ctx); op != nil {
				op.recordModelFailure(err, "", modelID, sessionModel, e.provider.enabled())
				op.report(StageExecute, shutdownCode(ctx, err, CodeCreate), "")
				return nil, op.err()
			}
			return nil, copilotFailure(ctx, CodeCreate, fmt.Errorf("failed to create session: %w",
				addModelUnavailableHint(err, "", modelID, sessionModel, e.provider.enabled())))
		}
	} else {
		session, err = client.ResumeSessionWithOptions(ctx, req.SessionID, &copilot.ResumeSessionOptions{
			Model:     sessionModel,
			Inference: inference,
			GitHub:    e.provider.github(),
			Tools: copilot.SessionToolOptions{
				Definitions:    req.Tools,
				AvailableTools: availableTools,
			},
			Permissions: copilot.SessionPermissionOptions{OnRequest: permRequestCallback},
			Interaction: copilot.SessionInteractionOptions{OnUserInputRequest: req.UserInput.Handler()},
			Hooks: copilot.SessionHookOptions{
				Handlers:              sessionHooks,
				EnableRepositoryHooks: enableAmbientDiscovery,
			},
			// these are the directory for the skill itself.
			Skills:                copilot.SessionSkillOptions{Directories: skillDirs, Enabled: enableSkills},
			Agents:                copilot.SessionAgentOptions{Directories: agentDirs},
			WorkingDirectory:      workingDir,
			SystemMessage:         systemMessage,
			Events:                copilot.SessionEventOptions{Streaming: streamingPtr(req.Streaming), OnEvent: eventRelay.onOption},
			MCP:                   copilot.SessionMCPOptions{Servers: req.MCPServers},
			EnableConfigDiscovery: enableAmbientDiscovery,
			Instructions: copilot.SessionInstructionOptions{
				OnDemandDiscovery:      enableAmbientDiscovery,
				SkipCustomInstructions: skipAmbientRetrieval,
			},
			State: copilot.SessionStateOptions{
				SkipEmbeddingRetrieval:  skipAmbientRetrieval,
				EnableCrossSessionStore: enableAmbientDiscovery,
				Memory:                  memory,
			},
			Git: copilot.SessionGitOptions{EnableHostGitOperations: enableAmbientDiscovery},
		})

		if err != nil {
			if op := operationFrom(ctx); op != nil {
				op.recordModelFailure(err, "", modelID, sessionModel, e.provider.enabled())
				op.report(StageExecute, shutdownCode(ctx, err, CodeResume), req.SessionID)
				return nil, op.err()
			}
			return nil, e.resumeFailure(ctx, req.SessionID, err, modelID, sessionModel)
		}
	}

	sessionID := session.SessionID()
	if e.diagnostics != nil && sessionID == "" {
		op := operationFrom(ctx)
		op.report(StageExecute, CodeExecute, "")
		if err := session.Disconnect(); err != nil {
			op.report(StageDisconnect, CodeCleanup, "")
		}
		return nil, op.err()
	}
	if e.diagnostics != nil && req.SessionID == "" {
		e.diagnostics.mu.Lock()
		busy := e.diagnostics.busy[sessionID]
		if !busy {
			e.diagnostics.busy[sessionID] = true
		}
		e.diagnostics.mu.Unlock()
		if busy {
			op := operationFrom(ctx)
			op.report(StageExecute, CodeSessionBusy, sessionID)
			if err := session.Disconnect(); err != nil {
				op.report(StageDisconnect, CodeCleanup, sessionID)
			}
			return nil, op.err()
		}
		defer func() {
			e.diagnostics.mu.Lock()
			delete(e.diagnostics.busy, sessionID)
			e.diagnostics.mu.Unlock()
		}()
	}
	var joinSend func() error
	ownedEphemeral := req.EphemeralSession && req.SessionID == ""
	var resp *ExecutionResponse
	cleanupBaseCtx := ctx
	sendCtx := ctx
	cancelSendCtx := func(error) {}
	cancelSkillCtx := func() {}
	var canceledForSkill atomic.Bool
	turn := req.turnLedger()
	// Registered before the teardown defer so it runs after it on every path.
	defer func() { turn.settle(resp, e.exposedExecutionCause) }()
	defer func() {
		defer cancelSkillCtx()
		defer cancelSendCtx(nil)
		defer func() {
			if resp != nil && cleanupBaseCtx.Err() != nil {
				resp.ExecutionSucceeded = false
			}
			if resp != nil && resp.Success && cleanupBaseCtx.Err() != nil {
				resp.Success = false
				resp.ErrorMsg = fmt.Sprintf("%s: %v", cleanupCancellation(cleanupBaseCtx), cleanupBaseCtx.Err())
				if op := operationFrom(cleanupBaseCtx); op != nil {
					op.report(StageDisconnect, CodeCleanup, sessionID)
				}
			}
		}()
		if joinSend != nil {
			e.deferEphemeralCleanup(ownedEphemeral, client, sessionID, func() error {
				_ = joinSend() // Execute already recorded the send failure.
				return session.Disconnect()
			})
			turn.note(errors.New("abandoned unresponsive Copilot session after force stop"))
			slog.Warn("abandoned unresponsive Copilot session after force stop", "sessionID", sessionID)
			return
		}
		// Close the session, release its resources, and trigger any session end events. The destroy
		// operation doesn't remove data and isn't final in that the caller can resume the session by
		// calling Execute again with [ExecutionRequest.SessionID] set
		cleanupParent := sendCtx
		if canceledForSkill.Load() {
			cleanupParent = cleanupBaseCtx
		}
		e.sessionsMu.Lock()
		if e.unfinishedDisconnects == nil {
			e.unfinishedDisconnects = make(map[string]int)
		}
		e.unfinishedDisconnects[sessionID]++
		e.sessionsMu.Unlock()
		joinDisconnect, retireClient, err := disconnectBounded(cleanupParent, session, func() {
			e.forceStopClient(client)
		})
		abandoned := joinDisconnect != nil
		if !abandoned {
			e.sessionsMu.Lock()
			e.unfinishedDisconnects[sessionID]--
			if e.unfinishedDisconnects[sessionID] == 0 {
				delete(e.unfinishedDisconnects, sessionID)
			}
			e.sessionsMu.Unlock()
		}
		if retireClient {
			e.retireClient(client)
		}
		if abandoned {
			slog.Warn("abandoned Copilot session after disconnect exceeded cancellation grace", "sessionID", sessionID)
		}
		if err != nil {
			if op := operationFrom(ctx); op != nil {
				op.report(StageDisconnect, CodeCleanup, sessionID)
			} else {
				slog.Info("failed to destroy session", "sessionID", sessionID, "error", err)
			}
		}
		if resp != nil && (err != nil || abandoned) && !canceledForSkill.Load() {
			cleanupErr := err
			if cleanupErr == nil {
				cleanupErr = errors.New("session cleanup abandoned after cancellation grace")
			}
			resp.Success = false
			turn.observeTeardown(err, abandoned)
			cleanupMsg := fmt.Sprintf("session teardown failed: %v", cleanupErr)
			if resp.ErrorMsg == "" {
				resp.ErrorMsg = cleanupMsg
			} else {
				resp.ErrorMsg += "\n" + cleanupMsg
			}
		}
		if abandoned {
			e.deferEphemeralCleanup(ownedEphemeral, client, sessionID, joinDisconnect)
			return
		}
		if ownedEphemeral {
			deleteCtx, cancelDelete := cleanupContext(cleanupParent, 30*time.Second)
			defer cancelDelete()
			if err := client.DeleteSession(deleteCtx, sessionID); err != nil {
				if op := operationFrom(ctx); op != nil {
					e.diagnostics.mu.Lock()
					e.diagnostics.pending[sessionID] = true
					e.diagnostics.mu.Unlock()
					op.report(StageEphemeralDelete, CodeCleanup, sessionID)
				} else {
					slog.Warn("failed to delete ephemeral session", "sessionID", sessionID, "error", err)
				}
			}
		}
	}()

	eventsCollector := NewSessionEventsCollector()
	e.usageCollectorsMu.Lock()
	if e.usageCollectors == nil {
		e.usageCollectors = make(map[string]*SessionUsageCollector)
	}
	usageCollector := e.usageCollectors[sessionID]
	if usageCollector == nil {
		usageCollector = NewSessionUsageCollector()
		e.usageCollectors[sessionID] = usageCollector
	} else {
		usageCollector.beginTurn()
	}
	e.usageCollectorsMu.Unlock()
	usageRevision := usageCollector.revision()

	// When CancelOnSkillInvocation is set, derive a cancellable context so we
	// can abort SendAndWait as soon as a skill invocation event arrives. This
	// lets trigger tests terminate early once the skill fires, rather than
	// waiting for the agent to finish its full turn. CancelOnSkillName limits
	// this to the target skill so an unrelated invocation cannot truncate it.
	if req.CancelOnSkillInvocation {
		var cancelSkill context.CancelFunc
		ctx, cancelSkill = context.WithCancel(ctx)
		cancelSkillCtx = cancelSkill
		cancelOnName := req.CancelOnSkillName
		eventsCollector.SetOnSkillInvoked(func(si SkillInvocation) {
			if cancelOnName != "" && !si.MatchesName(cancelOnName) {
				return
			}
			canceledForSkill.Store(true)
			cancelSkill()
		})
	}

	// Event handler — NOT deferred for unsubscribe because we need to receive
	// session.shutdown events later during client.Stop(). The usage handler is
	// stored in e.collectors so we can read final usage after shutdown.
	var eventsMu sync.Mutex
	var diagnosticEventMessage string
	var responseEventID string
	var responseEventSeen bool
	turnEventsDrained := make(chan struct{})
	var turnEventsDrainOnce sync.Once
	isTurnTerminalEvent := func(event copilot.SessionEvent) bool {
		switch event.Type() {
		case copilot.SessionEventTypeSessionIdle, copilot.SessionEventTypeSessionAutopilotStopped, copilot.SessionEventTypeSessionError:
			return true
		default:
			return false
		}
	}
	activity := ActivityObserverFrom(ctx)
	actorStart := actorStartObserverFrom(ctx)
	modelEventsActive := true
	defer func() {
		eventsMu.Lock()
		modelEventsActive = false
		eventsMu.Unlock()
	}()
	turnStart := &turnStartSignal{started: make(chan struct{}), marker: make(chan struct{}), resuming: req.SessionID != ""}
	collectEvent := func(event copilot.SessionEvent) {
		if activity != nil {
			switch event.Type() {
			case copilot.SessionEventTypeAssistantTurnStart:
				activity.ModelTurnStarted()
			case copilot.SessionEventTypeToolExecutionStart:
				activity.ToolCallStarted()
			}
		}
		eventsMu.Lock()
		defer eventsMu.Unlock()
		turnStart.observe(event)
		if modelEventsActive {
			recordObservedModel(ctx, event)
		}
		if actorStart != nil && event.Type() == copilot.SessionEventTypeAssistantTurnStart {
			actorStart()
		}
		eventsCollector.On(event)
		if responseEventID != "" && event.ID == responseEventID {
			responseEventSeen = true
		}
		if responseEventSeen && isTurnTerminalEvent(event) {
			turnEventsDrainOnce.Do(func() { close(turnEventsDrained) })
		}
	}
	var sendDiagnostic atomic.Bool
	finishEvents := func() {}
	eventHandler := collectEvent
	if e.diagnostics != nil {
		var callbackGate sync.Mutex
		var callbackActive sync.WaitGroup
		callbackClosed := false
		eventHandler = func(event copilot.SessionEvent) {
			callbackGate.Lock()
			if callbackClosed {
				callbackGate.Unlock()
				return
			}
			callbackActive.Add(1)
			callbackGate.Unlock()
			defer callbackActive.Done()
			if event.Type() == copilot.SessionEventTypeSkillInvoked {
				data, ok := copilotevents.SkillInvoked(event)
				if !ok || (data.Name == "" && data.Path == "") {
					operationFrom(ctx).report(StageExecute, CodeExecute, sessionID)
					return
				}
			}
			if event.Type() == copilot.SessionEventTypeSessionError {
				eventsMu.Lock()
				diagnosticEventMessage, _ = copilotevents.Message(event)
				eventsMu.Unlock()
				operationFrom(ctx).report(StageExecute, CodeSend, sessionID)
				sendDiagnostic.Store(true)
				event.Data = &copilot.SessionErrorData{Message: (&DiagnosticError{Diagnostic: ExecutionDiagnostic{Stage: StageExecute, Code: CodeSend}}).Error()}
			}
			collectEvent(event)
		}
		var finishOnce sync.Once
		finishEvents = func() {
			finishOnce.Do(func() {
				// Close callback admission before waiting, just as shutdown
				// closes execution admission before draining deferred cleanup.
				callbackGate.Lock()
				callbackClosed = true
				callbackGate.Unlock()
				callbackActive.Wait()
			})
		}
		defer finishEvents()
	}
	session.On(func(event copilot.SessionEvent) { eventRelay.receive(event, false) })
	eventRelay.attach(eventHandler, usageCollector.On)

	if !req.EphemeralSession {
		e.sessionsMu.Lock()
		if e.sessions == nil {
			e.sessions = make(map[string]CopilotSession)
		}
		if e.sessionClients == nil {
			e.sessionClients = make(map[string]CopilotClient)
		}
		if e.diagnostics == nil || req.SessionID == "" || e.sessions[sessionID] != nil {
			e.sessions[sessionID] = session
			e.sessionClients[sessionID] = client
		}
		e.sessionsMu.Unlock()
	}

	if e.diagnostics == nil {
		unsubscribe := session.On(utils.NewSessionToSlog())
		defer unsubscribe()
	}

	// First-event watchdog. SendAndWait blocks until the session reaches a
	// terminal state (session.idle / session.error) or sendCtx is canceled. A
	// session-start hang emits NO events, so without this it would block until
	// the overall turn deadline — which must be large to allow legitimate long
	// turns — turning a fast failure into a multi-minute (or multi-hour) stall.
	// We arm a short timer that cancels sendCtx with a distinct cause if no
	// event arrives in time, and disarm it the moment the first event lands (the
	// turn has started; the overall deadline governs the rest) or SendAndWait
	// returns for any other reason.
	sendCtx = ctx
	stopFirstEventWatchdog := func() {}
	if req.FirstEventTimeout > 0 {
		var cancelFirst context.CancelCauseFunc
		sendCtx, cancelFirst = context.WithCancelCause(ctx)
		cancelSendCtx = func(err error) { cancelFirst(err) }
		turn.ownFirstEventWatchdog(sendCtx, req.FirstEventTimeout)
		timer := time.AfterFunc(req.FirstEventTimeout, func() {
			cancelFirst(errFirstEventTimeout)
		})

		watchdogDone := make(chan struct{})
		var stopWatchdog sync.Once
		stopFirstEventWatchdog = func() {
			stopWatchdog.Do(func() {
				timer.Stop()
				close(watchdogDone)
			})
		}
		defer stopFirstEventWatchdog()

		go func() {
			select {
			case <-turnStart.started:
				stopFirstEventWatchdog()
			case <-sendCtx.Done():
				stopFirstEventWatchdog()
			case <-watchdogDone:
			}
		}()
	}

	// Send prompt with updated API
	userInputCtx, cancelUserInput := context.WithCancel(sendCtx)
	releaseUserInput := req.UserInput.BindTurn(userInputCtx)
	var retireClient bool
	turnStart.dispatched.Store(true)
	NotifyActorDispatch(ctx)
	sendAndWaitEvent, joinSend, retireClient, err := sendAndWaitBounded(sendCtx, session, copilot.MessageOptions{
		Prompt: req.Message,
		Mode:   string(req.MessageMode),
	}, func() {
		e.forceStopClient(client)
	})
	var turnEventsDrainFailed bool
	if err == nil && joinSend == nil && sendAndWaitEvent != nil &&
		sendAndWaitEvent.Type() == copilot.SessionEventTypeAssistantMessage && sendAndWaitEvent.ID != "" {
		eventsMu.Lock()
		responseEventID = sendAndWaitEvent.ID
		for _, event := range eventsCollector.SessionEvents() {
			if event.ID == responseEventID {
				responseEventSeen = true
			}
			if responseEventSeen && isTurnTerminalEvent(event) {
				turnEventsDrainOnce.Do(func() { close(turnEventsDrained) })
				break
			}
		}
		eventsMu.Unlock()

		select {
		case <-turnEventsDrained:
		default:
			drainCtx, cancelDrain := context.WithTimeout(sendCtx, sendCancellationGrace)
			select {
			case <-turnEventsDrained:
			case <-drainCtx.Done():
				select {
				case <-turnEventsDrained:
				default:
					turnEventsDrainFailed = true
					err = eventDrainFailure(drainCtx, drainCtx.Err())
				}
			}
			cancelDrain()
		}
	}
	cancelUserInput()
	releaseUserInput()
	if retireClient {
		e.retireClient(client)
	}
	stopFirstEventWatchdog()
	sendErr, sendCause := sendCtx.Err(), context.Cause(sendCtx)
	turnStart.waitForMarker(ctx, err, sendAndWaitEvent)
	finishEvents()

	var errMsg string

	if err != nil {
		// If the context was canceled because we detected a skill invocation
		// (CancelOnSkillInvocation), that's not an error — it's expected early
		// termination. We clear the error so the response reports success.
		if canceledForSkill.Load() && ctx.Err() == context.Canceled && cleanupBaseCtx.Err() == nil {
			if op := operationFrom(ctx); op != nil {
				op.report(StageExecute, CodeExpectedSkillCancellation, sessionID)
			}
			err = nil
		} else if errors.Is(sendCause, errFirstEventTimeout) {
			// Session-start hang: no turn event arrived within the budget.
			// Surface a distinct, actionable error rather than the opaque
			// context-canceled / deadline message SendAndWait returns.
			raw := err
			err = fmt.Errorf("session start timeout: no first turn within %s (no turn event arrived): %w", req.FirstEventTimeout, errFirstEventTimeout)
			errMsg = err.Error()
			turn.Observe(raw, err, nil)
		} else if turnEventsDrainFailed {
			errMsg = err.Error()
			turn.Observe(err, err, nil)
		} else if errors.Is(sendErr, context.DeadlineExceeded) {
			raw := err
			err = fmt.Errorf("trial timed out: %w", context.DeadlineExceeded)
			errMsg = err.Error()
			turn.Observe(raw, err, nil)
		} else {
			// errors that are returned inline, as part of the conversation, also come back
			// in the returned error. Rather than having one of those fun functions that returns
			// both an error and a result, I'll just put the error message in the ExecutionResponse.
			eventsMu.Lock()
			eventMessage := eventsCollector.ErrorMessage()
			diagnosticMessage := diagnosticEventMessage
			eventsMu.Unlock()
			var sendCoded error
			sendCoded, err = e.sendFailure(ctx, sendCtx, err, eventMessage, diagnosticMessage, modelID, sessionModel)
			errMsg = err.Error()
			turn.Observe(err, err, sendCoded)
		}
		if err != nil && e.diagnostics != nil {
			op := operationFrom(ctx)
			if !sendDiagnostic.Load() {
				op.report(StageExecute, CodeSend, sessionID)
			}
			errMsg = (&DiagnosticError{Diagnostic: ExecutionDiagnostic{Stage: StageExecute, Code: CodeSend}}).Error()
		}
	}

	duration := time.Since(start)

	// Capture workspace files while they are still in post-execution state.
	// The deferred session.Disconnect() may modify or restore workspace files,
	// so we snapshot them now to guarantee graders see the agent's changes.
	var workspaceFiles map[string][]byte
	var workspaceCaptureErr error
	var workspaceCaptureError string
	if !req.SkipWorkspaceCapture {
		workspaceFiles, workspaceCaptureErr = captureWorkspaceFiles(workspaceDir, req.WorkspaceCapturePaths)
		if workspaceCaptureErr != nil {
			workspaceCaptureError = workspaceCaptureErr.Error()
			if errMsg == "" {
				errMsg = workspaceCaptureError
			} else {
				errMsg += "; " + workspaceCaptureError
			}
		}
	}
	var judgeFiles *models.JudgeFileCapture
	if req.CaptureJudgeFiles != nil {
		judgeFiles = req.CaptureJudgeFiles(workspaceDir)
	}

	// Build response
	e.captureExecutionUsage(sendCtx, sessionID, session, usageCollector, ownedEphemeral, joinSend != nil)
	if err == nil && sendCtx.Err() != nil && (!canceledForSkill.Load() || cleanupBaseCtx.Err() != nil) {
		if errors.Is(sendCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("trial timed out during cleanup: %w", context.DeadlineExceeded)
		} else {
			err = fmt.Errorf("%s: %w", cleanupCancellation(sendCtx), sendCtx.Err())
		}
		errMsg = err.Error()
		turn.Observe(sendCtx.Err(), err, nil)
	}
	usage := usageCollector.UsageStats()
	e.provider.applyToUsage(usage)
	var finalOutput string
	var collectedEvents []copilot.SessionEvent
	var skillInvocations []SkillInvocation
	var toolCalls []models.ToolCall
	func() {
		// Wait for the terminal callback so all events in the turn are captured.
		eventsMu.Lock()
		defer eventsMu.Unlock()
		finalOutput = joinStrings(eventsCollector.OutputParts())
		collectedEvents = append([]copilot.SessionEvent(nil), eventsCollector.SessionEvents()...)
		skillInvocations = append([]SkillInvocation(nil), eventsCollector.SkillInvocations...)
		toolCalls = eventsCollector.ToolCalls()
	}()
	resp = &ExecutionResponse{
		FinalOutput:           finalOutput,
		Events:                copilotevents.FromSDK(collectedEvents),
		ModelID:               modelID,
		SkillInvocations:      skillInvocations,
		DurationMs:            duration.Milliseconds(),
		ToolCalls:             toolCalls,
		ErrorMsg:              errMsg,
		ExecutionCause:        e.exposedExecutionCause(turn.Cause()),
		Success:               err == nil && workspaceCaptureErr == nil,
		ExecutionSucceeded:    err == nil,
		WorkspaceDir:          workspaceDir,
		WorkspaceFiles:        workspaceFiles,
		WorkspaceCaptureError: workspaceCaptureError,
		WorkspaceCaptureCause: workspaceCaptureErr,
		JudgeFiles:            judgeFiles,
		CommandInvocations:    commandMockSession.Invocations(), // Checkpoint graders run before task finalization.
		UserInputRequests:     req.UserInput.Records(),
		SessionID:             sessionID,
		Usage:                 usage,
		UsageIsCumulative:     true,
		UsageRevision:         usageRevision,
	}

	if rejected := req.UserInput.rejectionsSince(userInputRejectionMark); rejected != nil {
		resp.ExecutionSucceeded = false
		turn.note(rejected)
		if resp.Success {
			resp.Success = false
			resp.ErrorMsg = rejected.Error()
		}
	}

	if req.ToolPolicy != nil {
		resp.ToolPolicyMode = string(req.ToolPolicy.Mode)
	}
	if denials := policyRecorder.snapshot(); len(denials) > 0 {
		resp.ExecutionSucceeded = false
		turn.record(errors.New(ToolPolicyViolationMessage(len(denials))), &ToolPolicyViolationError{Count: len(denials)})
		resp.ToolPolicyDenials = denials
		for _, d := range denials {
			if e.diagnostics != nil {
				continue
			}
			slog.Warn("tool denied by .agent.md tool policy",
				"session_id", sessionID, "tool", d.Tool, "kind", d.Kind, "reason", d.Reason)
		}
		if resp.Success {
			resp.Success = false
			resp.ErrorMsg = ToolPolicyViolationMessage(len(denials))
		}
	}

	return resp, nil
}

// Shutdown cleans up resources, deleting session and workspace data. It is safe to call
// multiple times; subsequent calls after the first are no-ops that return the original
// error.
func (e *CopilotEngine) Shutdown(ctx context.Context) error {
	e.shutdownOnce.Do(func() {
		ctx, cancel, err := e.drainRequests(ctx)
		if err != nil {
			e.shutdownErr = err
			return
		}
		defer cancel()
		e.shutdownErr = e.teardown(ctx)
	})
	return e.shutdownErr
}

// ForceStop interrupts the SDK transport when bounded cleanup cannot make
// progress after cancellation.
func (e *CopilotEngine) ForceStop() {
	e.forceStopTransport()
}

func (e *CopilotEngine) forceStopTransport() {
	e.forceStopClient(e.currentClient())
}

func (e *CopilotEngine) forceStopClient(client CopilotClient) {
	if !e.ownsClient {
		return
	}
	if _, err := forceStopClient(client); err != nil {
		slog.Warn("copilot force stop failed")
	}
}

func (e *CopilotEngine) retireClient(client CopilotClient) {
	e.clientMu.Lock()
	defer e.clientMu.Unlock()
	current := e.client == client
	if current {
		e.retired.Store(true)
	}
	if !e.ownsClient {
		retireSharedClient(client)
	}
}

func (e *CopilotEngine) doShutdown(ctx context.Context) (result error) {
	defer func() {
		result = errors.Join(result, e.workspaceParents.Close())
	}()
	sessions, sessionClients := func() (map[string]CopilotSession, map[string]CopilotClient) {
		e.sessionsMu.Lock()
		defer e.sessionsMu.Unlock()
		s := e.sessions
		c := e.sessionClients
		e.sessions = nil
		e.sessionClients = nil
		return s, c
	}()
	currentClient := e.currentClient()

	for id, session := range sessions {
		e.usageCollectorsMu.RLock()
		collector := e.usageCollectors[id]
		e.usageCollectorsMu.RUnlock()
		if !collector.hasMetrics() {
			e.captureShutdownUsage(ctx, id, session, collector)
		}
		client := sessionClients[id]
		if client == nil {
			client = currentClient
		}
		if err := client.DeleteSession(ctx, id); err != nil {
			slog.Debug("failed to delete session", "sessionID", id, "error", err)
		}
	}

	// Only stop the underlying SDK client when this engine owns it.
	// Engines built on the process-wide shared client (the production path)
	// must leave the client running so other engines / graders can use it;
	// the top-level command stops it via [ShutdownSharedClient]. See
	// docs/design/135-improve-concurrency.md (R2).
	var stopErr error
	if e.ownsClient {
		stopErr = stopClientBounded(ctx, currentClient) // still release workspaces below
	}
	e.commandMocksMu.Lock()
	commandMockSessions := e.commandMockSessions
	e.commandMockSessions = make(map[string]*commandmock.Session)
	e.commandMocksMu.Unlock()
	for _, commandSession := range commandMockSessions {
		if _, err := commandSession.Close(); err != nil {
			slog.Warn("failed to close command-mock task session", "error", err)
		}
	}

	// remove the workspace folders - should be safe now that all the copilot sessions are shut down
	// and the tests are complete.
	workspaces, gitResources := func() ([]*ownedWorkspace, []GitResource) {
		e.workspacesMu.Lock()
		defer e.workspacesMu.Unlock()
		workspaces := e.workspaces
		gitRes := e.gitResources
		e.workspaces = nil
		e.gitResources = nil
		return workspaces, gitRes
	}()

	// Clean up git resources first — `git worktree remove` needs the
	// workspace directory to still exist so it can record the removal in
	// the source repo's .git/worktrees/ bookkeeping.
	return errors.Join(stopErr, e.cleanupShutdownResources(ctx, workspaces, gitResources))
}

// cleanupShutdownResources removes git resources, then workspaces. A failed git
// cleanup keeps every workspace and failed resource registered, since removing
// the workspace would strand the source repository's worktree bookkeeping.
func (e *CopilotEngine) cleanupShutdownResources(ctx context.Context, workspaces []*ownedWorkspace, gitResources []GitResource) error {
	// An expired teardown context (e.g. after a timed-out Stop) must not cut git bookkeeping short.
	gitCtx, cancelGit := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancelGit()
	var gitErr error
	var failed []GitResource
	for _, resource := range gitResources {
		if !e.keepWorkspace {
			if _, deferred := resource.(gitResourceAfterWorkspaceRemoval); deferred {
				continue
			}
		}
		if err := cleanupGitResourceForWorkspace(gitCtx, resource, workspaceForGitResource(workspaces, resource)); err != nil {
			gitErr = errors.Join(gitErr, err)
			failed = append(failed, resource)
		}
	}
	if gitErr != nil {
		e.workspacesMu.Lock()
		e.gitResources = append(e.gitResources, failed...)
		e.workspaces = append(e.workspaces, workspaces...)
		e.workspacesMu.Unlock()
		return fmt.Errorf("git resource cleanup failed; workspaces retained: %w", gitErr)
	}

	for _, workspace := range workspaces {
		if e.keepWorkspace {
			fmt.Fprintf(os.Stderr, "Workspace preserved: %s\n", workspace.Path())
			if err := workspace.Preserve(); err != nil {
				slog.Warn("failed to release preserved workspace handles", "path", workspace.Path(), "error", err)
			}
		} else if err := workspace.CleanupAndRelease(); err != nil {
			slog.Warn("failed to cleanup stale workspace", "path", workspace.Path(), "error", err)
		}
	}
	if !e.keepWorkspace {
		gitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		for _, resource := range gitResources {
			if _, deferred := resource.(gitResourceAfterWorkspaceRemoval); !deferred {
				continue
			}
			if err := cleanupGitResourceAfterWorkspaceRemoval(gitCtx, resource); err != nil {
				gitErr = errors.Join(gitErr, err)
				failed = append(failed, resource)
			}
		}
	}
	if gitErr != nil {
		e.retainFailedCleanup(true, failed, nil, false)
		return fmt.Errorf("git resource cleanup failed after workspace removal: %w", gitErr)
	}
	return nil
}

func (e *CopilotEngine) captureUsage(parent context.Context, sessionID string, session CopilotSession, collector *SessionUsageCollector, final bool) {
	timeout := e.usageMetricsTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	metricsCtx, cancelMetrics := cleanupContext(parent, timeout)
	metrics, err := session.UsageMetrics(metricsCtx)
	cancelMetrics()
	if err == nil && metrics != nil {
		collector.SetMetrics(metrics)
		if op := operationFrom(parent); op != nil {
			reportUsageObservation(op, StageUsageMetrics, sessionID, collector.Observation())
		}
		return
	}
	if err == nil {
		err = errors.New("empty usage metrics response")
	}
	if op := operationFrom(parent); op != nil {
		op.report(StageUsageMetrics, CodeUsageMissingOrPartial, sessionID)
	} else {
		slog.Warn("final usage metrics unavailable; using session events", "sessionID", sessionID, "error", err)
	}
	if !final {
		return
	}
	fallbackCtx, cancelFallback := cleanupContext(parent, 30*time.Second)
	defer cancelFallback()
	e.captureShutdownUsage(fallbackCtx, sessionID, session, collector)
}

func cleanupContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if errors.Is(context.Cause(parent), errEngineShuttingDown) {
		// Shutdown, not the caller, ended the request; its cleanup keeps the full budget.
		parent = context.WithoutCancel(parent)
	}
	grace := sendCancellationGrace
	if parent.Err() != nil && timeout > 2*grace {
		timeout = 2 * grace
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), timeout)
	stopParent := context.AfterFunc(parent, func() {
		if errors.Is(context.Cause(parent), errEngineShuttingDown) {
			return // shutdown began during cleanup; keep the full budget
		}
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-ctx.Done():
		}
	})
	return ctx, func() {
		stopParent()
		cancel()
	}
}

func (e *CopilotEngine) captureShutdownUsage(ctx context.Context, sessionID string, session CopilotSession, collector *SessionUsageCollector) {
	e.sessionsMu.Lock()
	unfinished := e.unfinishedDisconnects[sessionID] > 0
	e.sessionsMu.Unlock()
	if unfinished {
		if op := operationFrom(ctx); op != nil {
			op.report(StageShutdownUsage, CodeUsageMissingOrPartial, sessionID)
		} else {
			slog.Warn("shutdown usage unavailable: disconnect not joined", "sessionID", sessionID)
		}
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var shutdown *copilot.SessionShutdownData
	var err error
	if op := operationFrom(ctx); op != nil {
		if reporter, ok := session.(interface {
			shutdownUsageDiagnostic(context.Context, func(DiagnosticCode), bool) (*copilot.SessionShutdownData, error)
		}); ok {
			shutdown, err = reporter.shutdownUsageDiagnostic(ctx, func(code DiagnosticCode) { op.report(StageShutdownUsage, code, sessionID) }, !e.disableAmbientDiscovery)
		} else {
			shutdown, err = session.ShutdownUsage(ctx)
			if err != nil {
				op.report(StageShutdownUsage, CodeShutdownRPC, sessionID)
			}
		}
		if shutdown != nil {
			collector.On(copilot.SessionEvent{Data: shutdown})
		}
		if shutdown == nil && err == nil {
			op.report(StageShutdownUsage, CodeUsageMissingOrPartial, sessionID)
		}
		reportUsageObservation(op, StageShutdownUsage, sessionID, collector.Observation())
		return
	}
	if wrapper, ok := session.(*copilotSessionWrapper); ok {
		shutdown, err = wrapper.shutdownUsage(ctx, nil, !e.disableAmbientDiscovery)
	} else {
		shutdown, err = session.ShutdownUsage(ctx)
	}
	if err != nil {
		slog.Warn("shutdown usage unavailable", "sessionID", sessionID, "error", err)
		return
	}
	if shutdown == nil {
		slog.Warn("no final shutdown usage reported", "sessionID", sessionID)
		return
	}
	collector.On(copilot.SessionEvent{Data: shutdown})
}

func (e *CopilotEngine) commandMockSession(workspace string, req *ExecutionRequest) (*commandmock.Session, error) {
	workspace, err := filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("resolving command-mock workspace: %w", err)
	}
	e.commandMocksMu.Lock()
	defer e.commandMocksMu.Unlock()
	if session := e.commandMockSessions[workspace]; session != nil {
		return session, nil
	}
	if len(req.CommandMocks) == 0 {
		return nil, nil
	}
	session, err := commandmock.NewSession(workspace, req.CommandMocks, req.CommandMocksBaseDir)
	if err != nil {
		return nil, fmt.Errorf("setting up command mocks: %w", err)
	}
	e.commandMockSessions[workspace] = session
	return session, nil
}

// FinalizeCommandMocks closes the task's command-mock state after all turns.
func (e *CopilotEngine) FinalizeCommandMocks(workspace string) ([]models.CommandInvocation, error) {
	if e.diagnostics != nil {
		return e.finalizeCommandMocksDiagnostic(workspace)
	}
	return e.finalizeCommandMocks(workspace)
}

func (e *CopilotEngine) finalizeCommandMocks(workspace string) ([]models.CommandInvocation, error) {
	workspace, err := filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("resolving command-mock workspace: %w", err)
	}
	e.commandMocksMu.Lock()
	session := e.commandMockSessions[workspace]
	delete(e.commandMockSessions, workspace)
	e.commandMocksMu.Unlock()
	if session == nil {
		return nil, nil
	}
	return session.Close()
}

// DeleteSession removes a persistent session created via Execute (with
// EphemeralSession=false) and stops tracking it for shutdown cleanup. It is
// used by callers that own a long-lived session, such as the responder, to
// tear it down promptly rather than waiting for engine Shutdown.
func (e *CopilotEngine) DeleteSession(ctx context.Context, sessionID string) error {
	if e.diagnostics != nil {
		return e.deleteSessionDiagnostic(ctx, sessionID)
	}
	return e.deleteSession(ctx, sessionID)
}

func (e *CopilotEngine) deleteSession(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	e.sessionsMu.Lock()
	session := e.sessions[sessionID]
	client := e.sessionClients[sessionID]
	e.sessionsMu.Unlock()
	if client == nil {
		client = e.currentClient()
	}
	e.usageCollectorsMu.RLock()
	collector := e.usageCollectors[sessionID]
	e.usageCollectorsMu.RUnlock()
	if session != nil && collector != nil {
		e.captureUsage(ctx, sessionID, session, collector, true)
	}
	// Delete the remote session first; only drop local tracking on success so a
	// failed remote delete leaves the session registered for shutdown cleanup
	// rather than leaking it and losing usage collection.
	if err := client.DeleteSession(ctx, sessionID); err != nil {
		return err
	}

	e.sessionsMu.Lock()
	delete(e.sessions, sessionID)
	delete(e.sessionClients, sessionID)
	e.sessionsMu.Unlock()

	return nil
}

// SessionUsageRevision identifies the last execution contributing to a
// snapshot, preventing an older evaluation from absorbing a later resumed turn.
func (e *CopilotEngine) SessionUsageRevision(sessionID string) uint64 {
	e.usageCollectorsMu.RLock()
	collector := e.usageCollectors[sessionID]
	e.usageCollectorsMu.RUnlock()
	if collector == nil {
		return 0
	}
	return collector.revision()
}

// SessionUsage returns the final usage stats for a session. Call after Shutdown()
// to get data from session.shutdown events (ModelMetrics, TotalPremiumRequests).
// When BYOK was active for this session, the returned stats include sanitized
// provider metadata so downstream consumers can label PremiumRequests accurately
// (custom endpoint vs Copilot MaaS).
func (e *CopilotEngine) SessionUsage(sessionID string) *models.UsageStats {
	e.usageCollectorsMu.RLock()
	defer e.usageCollectorsMu.RUnlock()

	var usage *models.UsageStats
	if u := e.usageCollectors[sessionID]; u != nil {
		usage = u.UsageStats()
		e.provider.applyToUsage(usage)
	}
	return usage
}

func (e *CopilotEngine) extractReqParams(req *ExecutionRequest) (modelID string, sourceDir string, err error) {
	modelID = e.defaultModelID

	if req.ModelID != "" {
		modelID = req.ModelID // override the default model for the engine
	}

	sourceDir = req.SourceDir

	if req.SourceDir == "" {
		cwd, err := os.Getwd()

		if err != nil {
			return "", "", fmt.Errorf("failed to get current directory: %w", err)
		}

		sourceDir = cwd
	}

	return modelID, sourceDir, nil
}

// extractSessionParams resolves request values that must agree before any
// session creation or resume can reinterpret relative paths.
func (e *CopilotEngine) extractSessionParams(req *ExecutionRequest) (string, string, []string, error) {
	modelID, sourceDir, err := e.extractReqParams(req)
	if err != nil {
		return "", "", nil, err
	}
	agentDirs, err := e.getAgentDirs(sourceDir, req)
	return modelID, sourceDir, agentDirs, err
}

func (e *CopilotEngine) getSkillDirs(cwd string, req *ExecutionRequest) []string {
	skillDirs := []string{cwd}

	seen := map[string]bool{
		cwd: true,
	}

	// Add skill directories from request, avoiding duplicates
	for _, rawPath := range req.SkillPaths {
		path := strings.TrimSpace(rawPath)
		if path == "" {
			continue
		}
		if !seen[path] {
			seen[path] = true
			skillDirs = append(skillDirs, path)
		} else if e.diagnostics == nil {
			slog.Warn("Skill directory included more than once in request", "path", path)
		}
	}

	// Log skill directories in verbose mode
	for _, dir := range skillDirs {
		if e.diagnostics != nil {
			continue
		}
		slog.Debug("Adding skill directory", "path", dir)
	}

	return skillDirs
}

// getAgentDirs resolves only explicitly configured agent roots. It avoids
// ambient workspace discovery and distinguishes omitted roots from an
// explicit empty resume override.
func (e *CopilotEngine) getAgentDirs(sourceDir string, req *ExecutionRequest) ([]string, error) {
	if len(req.AgentPaths) == 0 {
		if req.SessionID != "" && req.AgentPaths != nil {
			return []string{}, nil
		}
		return nil, nil
	}
	resolved, err := models.ResolveAgentPaths(req.AgentPaths, sourceDir)
	if err != nil {
		return nil, err
	}

	agentDirs := make([]string, 0, len(resolved))
	seen := make(map[string]bool, len(resolved))
	for _, absolute := range resolved {
		if seen[absolute] {
			if e.diagnostics == nil {
				slog.Warn("Agent directory included more than once in request", "path", absolute)
			}
			continue
		}
		seen[absolute] = true
		agentDirs = append(agentDirs, absolute)
		if e.diagnostics == nil {
			slog.Debug("Adding agent directory", "path", absolute)
		}
	}
	return agentDirs, nil
}

func (e *CopilotEngine) workspaceForRequest(ctx context.Context, req *ExecutionRequest) (string, []GitResource, error) {
	if req.WorkspaceDir != "" {
		return req.WorkspaceDir, nil, nil
	}
	return e.setupWorkspace(ctx, req.Resources, req.GitResources)
}

func (e *CopilotEngine) precheckInitialWorkspace(ctx context.Context, req *ExecutionRequest, workspaceDir string, resources []GitResource, modelID string, start time.Time) *ExecutionResponse {
	if !req.WorkspaceCapturePrecheck || req.SkipWorkspaceCapture || req.SessionID != "" || req.WorkspaceDir != "" {
		return nil
	}
	check := e.checkWorkspace
	if check == nil {
		check = func(_ context.Context, dir string, paths []string) error { return precheckWorkspaceFiles(dir, paths) }
	}
	if captureErr := check(ctx, workspaceDir, req.WorkspaceCapturePaths); captureErr != nil {
		return e.precheckFailureResponse(ctx, workspaceDir, resources, modelID, start, captureErr)
	}
	return nil
}

func (e *CopilotEngine) setupWorkspace(ctx context.Context, resources []ResourceFile, gitResources []models.GitResource) (string, []GitResource, error) {
	e.workspacesMu.Lock()
	shuttingDown := e.shuttingDown
	e.workspacesMu.Unlock()
	if shuttingDown {
		return "", nil, errEngineShutdownDuringWorkspaceStaging
	}
	workspace, err := allocateOwnedWorkspace(&e.workspaceParents, e.workspaceRoot, "waza-")
	if err != nil {
		return "", nil, err
	}
	workspaceDir := workspace.Path()

	if err := e.beginWorkspaceStaging(workspace); err != nil {
		return "", nil, errors.Join(err, e.cleanupStagedWorkspace(ctx, workspace, nil))
	}

	// Write resource files to workspace
	if err := setupWorkspaceResources(workspaceDir, resources); err != nil {
		setupErr := fmt.Errorf("failed to setup resources at workspace %s: %w", workspaceDir, err)
		return "", nil, errors.Join(setupErr, e.abortWorkspaceStaging(ctx, workspace, nil))
	}

	var gitRes []GitResource
	if e.cloneGitResources == nil {
		gitRes, err = CloneGitResources(ctx, gitResources, workspaceDir, workspace)
	} else {
		gitRes, err = e.cloneGitResources(ctx, gitResources, workspaceDir)
	}
	if err != nil {
		setupErr := fmt.Errorf("failed to materialize git resources at workspace %s: %w", workspaceDir, err)
		if len(gitRes) != 0 {
			return "", nil, errors.Join(setupErr, e.finishWorkspaceStaging(ctx, workspace, gitRes))
		}
		return "", nil, errors.Join(setupErr, e.abortWorkspaceStaging(ctx, workspace, nil))
	}
	if err := e.finishWorkspaceStaging(ctx, workspace, gitRes); err != nil {
		return "", nil, err
	}

	return workspaceDir, gitRes, nil
}

var errEngineShutdownDuringWorkspaceStaging = errors.New("engine shut down during workspace staging")

func (e *CopilotEngine) finishWorkspaceStaging(ctx context.Context, workspace *ownedWorkspace, resources []GitResource) error {
	e.workspacesMu.Lock()
	staged, stagingOwned := e.stagingWorkspaces[workspace.Path()]
	delete(e.stagingWorkspaces, workspace.Path())
	shuttingDown := e.shuttingDown
	if stagingOwned && staged == workspace && !shuttingDown {
		e.workspaces = append(e.workspaces, workspace)
		e.gitResources = append(e.gitResources, resources...)
	}
	e.workspacesMu.Unlock()

	if !stagingOwned || staged != workspace {
		return fmt.Errorf("workspace %q is not staging-owned", workspace.Path())
	}
	if !shuttingDown {
		return nil
	}

	shutdownErr := fmt.Errorf("%w at workspace %q", errEngineShutdownDuringWorkspaceStaging, workspace.Path())
	cleanupErr := e.cleanupStagedWorkspace(ctx, workspace, resources)
	if cleanupErr != nil {
		return errors.Join(shutdownErr, fmt.Errorf("clean staged workspace: %w", cleanupErr))
	}
	return shutdownErr
}

func (e *CopilotEngine) beginWorkspaceStaging(workspace *ownedWorkspace) error {
	e.workspacesMu.Lock()
	defer e.workspacesMu.Unlock()
	if e.shuttingDown {
		return fmt.Errorf("%w at workspace %q", errEngineShutdownDuringWorkspaceStaging, workspace.Path())
	}
	if e.stagingWorkspaces == nil {
		e.stagingWorkspaces = make(map[string]*ownedWorkspace)
	}
	e.stagingWorkspaces[workspace.Path()] = workspace
	return nil
}

func (e *CopilotEngine) abortWorkspaceStaging(ctx context.Context, workspace *ownedWorkspace, resources []GitResource) error {
	e.workspacesMu.Lock()
	staged, stagingOwned := e.stagingWorkspaces[workspace.Path()]
	delete(e.stagingWorkspaces, workspace.Path())
	e.workspacesMu.Unlock()
	if !stagingOwned || staged != workspace {
		return fmt.Errorf("workspace %q is not staging-owned", workspace.Path())
	}
	return e.cleanupStagedWorkspace(ctx, workspace, resources)
}

func (e *CopilotEngine) cleanupStagedWorkspace(ctx context.Context, workspace *ownedWorkspace, resources []GitResource) error {
	cleanupCtx, cancel := cleanupContext(ctx, 30*time.Second)
	defer cancel()
	return e.cleanupWorkspaceAndGitResources(cleanupCtx, workspace, resources)
}

func (e *CopilotEngine) cleanupWorkspaceAndGitResources(ctx context.Context, workspace *ownedWorkspace, resources []GitResource) error {
	if e.keepWorkspace {
		var cleanupErr error
		for _, resource := range resources {
			if err := cleanupGitResourceForWorkspace(ctx, resource, workspace); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
			}
		}
		if cleanupErr != nil {
			e.retainFailedCleanup(true, resources, workspace, true)
			return cleanupErr
		}
		fmt.Fprintf(os.Stderr, "Workspace preserved: %s\n", workspace.Path())
		return workspace.Preserve()
	}
	var cleanupErr error
	for _, resource := range resources {
		if _, deferred := resource.(gitResourceAfterWorkspaceRemoval); !deferred {
			if err := cleanupGitResourceForWorkspace(ctx, resource, workspace); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
			}
		}
	}
	if cleanupErr != nil {
		e.retainFailedCleanup(true, resources, workspace, true)
		return cleanupErr
	}
	cleanupErr = workspace.CleanupAndRelease()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	for _, resource := range resources {
		if _, deferred := resource.(gitResourceAfterWorkspaceRemoval); deferred {
			if err := cleanupGitResourceAfterWorkspaceRemoval(ctx, resource); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
				e.retainFailedCleanup(true, []GitResource{resource}, nil, false)
			}
		}
	}
	return cleanupErr
}

func (e *CopilotEngine) precheckFailureResponse(ctx context.Context, workspaceDir string, resources []GitResource, modelID string, start time.Time, captureErr error) *ExecutionResponse {
	response := &ExecutionResponse{
		ModelID:                        modelID,
		DurationMs:                     time.Since(start).Milliseconds(),
		ErrorMsg:                       captureErr.Error(),
		WorkspaceDir:                   workspaceDir,
		WorkspaceCaptureError:          captureErr.Error(),
		WorkspaceCaptureCause:          captureErr,
		WorkspaceCapturePrecheckFailed: true,
	}
	if err := e.cleanupPrecheckWorkspace(ctx, workspaceDir, resources, false); err != nil {
		if errors.Is(err, errPrecheckWorkspaceAlreadyClaimed) {
			response.ErrorMsg += "; staged workspace cleanup was already claimed; see workspace_dir"
		} else {
			response.ErrorMsg += "; staged workspace cleanup failed; see workspace_dir"
		}
		response.AdditionalInfrastructureFailure = true
	}
	return response
}

var errPrecheckWorkspaceAlreadyClaimed = errors.New("staged workspace cleanup was already claimed")

// With retain, anything that fails to clean up stays owned by engine shutdown.
func (e *CopilotEngine) cleanupPrecheckWorkspace(ctx context.Context, workspaceDir string, resources []GitResource, retain bool) error {
	workspace, workspaceClaimed, claimedResources := e.claimPrecheckWorkspace(workspaceDir, resources)

	cleanupCtx, cancel := cleanupContext(ctx, 30*time.Second)
	defer cancel()
	failed, cleanupErr := e.cleanupPrecheckResources(cleanupCtx, workspace, claimedResources)
	retain = retain || errors.Is(context.Cause(ctx), errEngineShuttingDown)
	if cleanupErr != nil {
		if retain || e.shuttingDown {
			e.retainFailedCleanup(retain, failed, workspace, workspaceClaimed)
		} else if workspaceClaimed && workspace != nil {
			cleanupErr = errors.Join(cleanupErr, workspace.Preserve())
		}
		if !workspaceClaimed {
			return errors.Join(cleanupErr, errPrecheckWorkspaceAlreadyClaimed)
		}
		return cleanupErr
	}
	if !workspaceClaimed {
		return errPrecheckWorkspaceAlreadyClaimed
	}
	if e.keepWorkspace {
		fmt.Fprintf(os.Stderr, "Workspace preserved: %s\n", workspace.Path())
		return workspace.Preserve()
	}
	if err := workspace.CleanupAndRelease(); err != nil {
		e.retainFailedCleanup(retain, failed, workspace, true)
		return err
	}
	for _, resource := range claimedResources {
		if _, deferred := resource.(gitResourceAfterWorkspaceRemoval); !deferred {
			continue
		}
		if err := cleanupGitResourceAfterWorkspaceRemoval(cleanupCtx, resource); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			failed = append(failed, resource)
		}
	}
	if len(failed) != 0 {
		e.retainFailedCleanup(true, failed, nil, false)
	}
	return cleanupErr
}

// cleanupPrecheckResources cleans resources that do not depend on workspace
// removal and retains the failed records for shutdown retry.
func (e *CopilotEngine) cleanupPrecheckResources(
	ctx context.Context,
	workspace *ownedWorkspace,
	resources []GitResource,
) ([]GitResource, error) {
	var cleanupErr error
	var failed []GitResource
	for _, resource := range resources {
		if !e.keepWorkspace {
			if _, deferred := resource.(gitResourceAfterWorkspaceRemoval); deferred {
				continue
			}
		}
		if err := cleanupGitResourceForWorkspace(ctx, resource, workspace); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			failed = append(failed, resource)
		}
	}
	return failed, cleanupErr
}

// claimPrecheckWorkspace transfers matching cleanup records from the engine
// registry to the current operation so only one cleanup attempt can own them.
func (e *CopilotEngine) claimPrecheckWorkspace(
	workspaceDir string,
	resources []GitResource,
) (*ownedWorkspace, bool, []GitResource) {
	e.workspacesMu.Lock()
	defer e.workspacesMu.Unlock()
	workspaceClaimed := false
	var workspace *ownedWorkspace
	for i, registered := range e.workspaces {
		if registered.Path() == workspaceDir {
			e.workspaces = append(e.workspaces[:i], e.workspaces[i+1:]...)
			workspaceClaimed = true
			workspace = registered
			break
		}
	}
	claimedResources := make([]GitResource, 0, len(resources))
	for _, resource := range resources {
		for i, registered := range e.gitResources {
			if registered == resource {
				e.gitResources = append(e.gitResources[:i], e.gitResources[i+1:]...)
				claimedResources = append(claimedResources, resource)
				break
			}
		}
	}
	return workspace, workspaceClaimed, claimedResources
}

type gitResourceAfterWorkspaceRemoval interface {
	CleanupAfterWorkspaceRemoval(context.Context) error
}

// workspaceForGitResource finds the ownership record containing a worktree target.
func workspaceForGitResource(workspaces []*ownedWorkspace, resource GitResource) *ownedWorkspace {
	worktree, ok := resource.(*gitWorktree)
	if !ok {
		return nil
	}
	for _, workspace := range workspaces {
		rel, err := filepath.Rel(workspace.Path(), worktree.target)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return workspace
		}
	}
	return nil
}

// cleanupGitResourceForWorkspace avoids pathname-based git cleanup after replacement.
func cleanupGitResourceForWorkspace(ctx context.Context, resource GitResource, workspace *ownedWorkspace) error {
	worktree, isWorktree := resource.(*gitWorktree)
	if !isWorktree {
		return resource.Cleanup(ctx)
	}
	if (workspace == nil && worktree.MatchesTarget()) ||
		(workspace != nil && workspace.MatchesPath() && worktree.MatchesTarget()) {
		return resource.Cleanup(ctx)
	}
	path := worktree.target
	if workspace != nil {
		path = workspace.Path()
	}
	slog.Warn("workspace or checkout path ownership changed; retaining replacement and unregistering git metadata only",
		"path", path)
	if _, ok := resource.(gitResourceAfterWorkspaceRemoval); ok {
		return cleanupGitResourceAfterWorkspaceRemoval(ctx, resource)
	}
	return fmt.Errorf("cannot safely clean git resource after workspace path ownership changed at %s", path)
}

func cleanupGitResourceAfterWorkspaceRemoval(ctx context.Context, resource GitResource) error {
	if deferred, ok := resource.(gitResourceAfterWorkspaceRemoval); ok {
		return deferred.CleanupAfterWorkspaceRemoval(ctx)
	}
	return resource.Cleanup(ctx)
}

// retainFailedCleanup returns resources that failed cleanup to engine ownership.
func (e *CopilotEngine) retainFailedCleanup(retain bool, failed []GitResource, workspace *ownedWorkspace, workspaceClaimed bool) {
	e.workspacesMu.Lock()
	defer e.workspacesMu.Unlock()
	if !retain && !e.shuttingDown {
		return
	}
	e.gitResources = append(e.gitResources, failed...)
	if workspaceClaimed && workspace != nil {
		e.workspaces = append(e.workspaces, workspace)
	}
}

func joinStrings(parts []string) string {
	var builder strings.Builder
	for _, p := range parts {
		builder.WriteString(p)
	}
	return builder.String()
}

func allowAllTools(request copilot.PermissionRequest, invocation copilot.PermissionInvocation) (rpc.PermissionDecision, error) {
	return &rpc.PermissionDecisionApproveOnce{}, nil
}

// streamingPtr converts the caller's bool Streaming field into the *bool the
// SDK expects. We always pass an explicit value (never nil) so behavior is
// stable regardless of any future change to the SDK's default. If we ever
// need tri-state ("use SDK default") semantics, the caller field should
// become a *bool itself.
func streamingPtr(streaming bool) *bool {
	return copilot.Bool(streaming)
}

// skillDefinition holds the content extracted from a SKILL.md file.
type skillDefinition struct {
	Name        string
	Description string
	Content     string // full raw SKILL.md content
	Dir         string
	Path        string
}

// buildSkillSystemMessage scans skill directories for SKILL.md files and returns
// a system message that injects the target skill's full definition when
// injectSkillBody is true and a skill matching skillName is found.
//
// It intentionally does NOT emit a synthetic <available_skills> inventory:
// the Copilot SDK already advertises the skills passed via SkillDirectories
// with correctly-parsed metadata, so a second waza-authored inventory would
// duplicate that content — and, historically, corrupt it because this
// package's local frontmatter parser only reads the description line and
// therefore emitted the block-scalar indicator (">-", ">", "|") as the
// literal description for skills scaffolded by `waza new skill`. See #578.
func buildSkillSystemMessage(skillDirs []string, skillName string, injectSkillBody bool) string {
	message, err := buildSkillSystemMessageChecked(skillDirs, skillName, injectSkillBody, true)
	if err != nil {
		slog.Warn("failed to resolve skill definition", "error", err)
		return ""
	}
	return message
}

func buildSkillSystemMessageChecked(skillDirs []string, skillName string, injectSkillBody, logRaw bool) (string, error) {
	if !injectSkillBody || skillName == "" {
		return "", nil
	}

	sd, err := findSkillDefinitionWithLogging(skillDirs, skillName, logRaw)
	if err != nil {
		return "", err
	}
	if sd != nil {
		return skillContextBlock(sd), nil
	}
	return "", nil
}

// TargetDefinitionDirs returns the roots searched for the target SKILL.md or
// .agent.md: cwd, skill paths, then the eval directory (#1466), dropping blank
// entries and later duplicates of the same absolute path.
func TargetDefinitionDirs(cwd string, skillPaths []string, evalDir string) []string {
	dirs := make([]string, 0, len(skillPaths)+2)
	seen := make(map[string]bool, len(skillPaths)+2)
	for _, dir := range append(append([]string{cwd}, skillPaths...), evalDir) {
		key, err := filepath.Abs(dir)
		if err != nil {
			key = filepath.Clean(dir)
		}
		if strings.TrimSpace(dir) == "" || seen[key] {
			continue
		}
		seen[key] = true
		dirs = append(dirs, dir)
	}
	return dirs
}

// ResolveAgentDefinition uses the same selection and SKILL.md precedence as
// system-message injection, including nested directories and fallback names.
func ResolveAgentDefinition(skillDirs []string, skillName string) (string, *skill.AgentFrontmatter, error) {
	return resolveAgentDefinition(skillDirs, skillName, runtimeDefinitionReader)
}

// ResolveAgentDefinitionOffline applies ResolveAgentDefinition precedence for
// static inspection, but reads only regular definitions and reports any
// unreadable SKILL.md instead of blocking or falling back to agent files.
func ResolveAgentDefinitionOffline(skillDirs []string, skillName string) (string, *skill.AgentFrontmatter, error) {
	return resolveAgentDefinition(skillDirs, skillName, offlineDefinitionReader)
}

func resolveAgentDefinition(skillDirs []string, skillName string, reader definitionReader) (string, *skill.AgentFrontmatter, error) {
	sd, err := findSkillDefinitionWithReader(skillDirs, skillName, true, reader)
	if err != nil || sd == nil || !skill.IsAgentFile(sd.Path) {
		return "", nil, err
	}
	fm, _, err := skill.ParseAgentFrontmatter(sd.Content)
	if err != nil {
		return "", nil, &AgentDefinitionParseError{Path: sd.Path, Err: err}
	}
	return sd.Path, fm, nil
}

// AgentDefinitionParseError reports malformed agent frontmatter. Err may quote
// frontmatter values, so reports that must not disclose them should use Path.
type AgentDefinitionParseError struct {
	Path string
	Err  error
}

func (e *AgentDefinitionParseError) Error() string {
	return fmt.Sprintf("parsing agent %q: %v", e.Path, e.Err)
}

func (e *AgentDefinitionParseError) Unwrap() error { return e.Err }

// ResolveSkillDefinitionPath returns the SKILL.md or agent file selected for
// skillName with the same discovery used for system-message injection.
func ResolveSkillDefinitionPath(skillDirs []string, skillName string) (string, error) {
	sd, err := findSkillDefinitionWithLogging(skillDirs, skillName, false)
	if err != nil || sd == nil {
		return "", err
	}
	return sd.Path, nil
}

// IsSkillAvailable reports whether the target skill can be discovered from the
// effective skill directories passed to the engine.
func IsSkillAvailable(skillDirs []string, skillName string) bool {
	sd, err := findSkillDefinition(skillDirs, skillName)
	return err == nil && sd != nil
}

// TriggerSkillRoutingAvailable keeps a requested routing control only when a
// SKILL.md for the target is in the SDK's skill roots, warning when it is dropped.
// The SDK skill tool cannot invoke an agent-only target (#1674, #1688).
func TriggerSkillRoutingAvailable(requested bool, skillDirs []string, skillName string) bool {
	if !requested {
		return false
	}
	if sd, err := findSkillDefinitionWithReader(skillDirs, skillName, false, routingDefinitionReader); err == nil && sd != nil {
		return true
	}
	slog.Warn("trigger_skill_routing requested but no SKILL.md for the target skill is in the session's skill directories; routing instruction omitted", "skill", skillName, "dirs", skillDirs)
	return false
}
func findSkillDefinition(skillDirs []string, skillName string) (*skillDefinition, error) {
	return findSkillDefinitionWithLogging(skillDirs, skillName, true)
}

// definitionReader reads a definition file. strictSkill reports every SKILL.md
// read error other than absence instead of falling back to agent files.
// skillOnly never falls back to agent files.
type definitionReader struct {
	read        func(string) ([]byte, error)
	strictSkill bool
	skillOnly   bool
}

var (
	runtimeDefinitionReader = definitionReader{read: os.ReadFile}
	offlineDefinitionReader = definitionReader{read: workspace.ReadSkillDefinition, strictSkill: true}
	routingDefinitionReader = definitionReader{read: os.ReadFile, skillOnly: true}
)

func findSkillDefinitionWithLogging(skillDirs []string, skillName string, logRaw bool) (*skillDefinition, error) {
	return findSkillDefinitionWithReader(skillDirs, skillName, logRaw, runtimeDefinitionReader)
}

func findSkillDefinitionWithReader(skillDirs []string, skillName string, logRaw bool, reader definitionReader) (*skillDefinition, error) {
	if skillName == "" {
		return nil, nil
	}
	var found *skillDefinition
	err := skill.WalkDirectories(skillDirs, func(dir string, _ bool) (skill.WalkAction, error) {
		sd, err := loadSkillDefinitionWithReader(dir, logRaw, reader, skillName)
		if err != nil {
			return skill.WalkStop, err
		}
		if sd != nil {
			if strings.EqualFold(sd.Name, skillName) {
				found = sd
				return skill.WalkStop, nil
			}
			return skill.AfterDefinition(sd.Path), nil
		}
		return skill.WalkContinue, nil
	})
	return found, err
}

// skillContextBlock prefixes the skill body with its absolute directory so
// relative links resolve from the temp workspace; a disable-model-invocation
// skill has no other way to learn it (#656).
func skillContextBlock(sd *skillDefinition) string {
	dir, err := filepath.Abs(sd.Dir)
	if err != nil {
		dir = sd.Dir
	}
	var sb strings.Builder
	sb.WriteString("\n<skill_context>\n")
	sb.WriteString("Base directory for this skill: ")
	sb.WriteString(dir)
	sb.WriteString("\n\n")
	sb.WriteString(sd.Content)
	sb.WriteString("\n</skill_context>\n")
	return sb.String()
}

func buildTriggerSkillRoutingSystemMessage(skillName string, enabled bool) string {
	if !enabled || skillName == "" {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("\n<skill_routing_control>\n")
	sb.WriteString("This evaluation measures trigger precision for the target skill ")
	sb.WriteString(strconv.Quote(skillName))
	sb.WriteString(". Before answering, decide whether the user's task falls within that target skill's scope based on the skills made available by the runtime. ")
	sb.WriteString("If it does, invoke that skill with the skill tool and then follow the skill. ")
	sb.WriteString("If it does not, do not invoke the target skill; answer normally or ask a clarifying question as appropriate.\n")
	sb.WriteString("</skill_routing_control>\n")
	return sb.String()
}

func buildInstructionSystemMessage(instructions []InstructionFile) string {
	if len(instructions) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("\n<instruction_files>\n")
	sb.WriteString("The following instruction files apply to this evaluation task. Follow them as additional repository instructions.\n")
	for _, instruction := range instructions {
		if instruction.Path == "" {
			continue
		}
		sb.WriteString("\n<instruction_file>\n")
		fmt.Fprintf(&sb, "<path>%s</path>\n", instruction.Path)
		sb.WriteString("<content>\n")
		sb.Write(instruction.Content)
		if len(instruction.Content) == 0 || instruction.Content[len(instruction.Content)-1] != '\n' {
			sb.WriteString("\n")
		}
		sb.WriteString("</content>\n")
		sb.WriteString("</instruction_file>\n")
	}
	sb.WriteString("</instruction_files>\n")

	return sb.String()
}

func loadSkillDefinitionWithReader(dir string, logRaw bool, reader definitionReader, selectedName ...string) (*skillDefinition, error) {
	// Try SKILL.md first (existing behavior)
	skillPath := filepath.Join(dir, "SKILL.md")
	data, err := reader.read(skillPath)
	if err != nil && reader.strictSkill && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading skill %q: %w", skillPath, err)
	}
	if err == nil {
		content := string(data)
		name, desc := parseSkillFrontmatter(content)
		if name == "" {
			name = filepath.Base(dir)
		}
		if logRaw {
			slog.Debug("Loaded skill definition", "name", name, "dir", dir)
		}
		return &skillDefinition{Name: name, Description: desc, Content: content, Dir: dir, Path: skillPath}, nil
	}

	// Try .agent.md files
	entries, listErr := listAgentEntries(dir, reader)
	if listErr != nil {
		return nil, listErr
	}
	var first *skillDefinition
	for _, entry := range entries {
		if !entry.IsDir() && skill.IsAgentFile(entry.Name()) {
			agentPath := filepath.Join(dir, entry.Name())
			agentData, readErr := reader.read(agentPath)
			if readErr != nil {
				return nil, fmt.Errorf("reading agent %q: %w", agentPath, readErr)
			}
			content := string(agentData)
			fm, _, parseErr := skill.ParseAgentFrontmatter(content)
			if parseErr != nil {
				return nil, &AgentDefinitionParseError{Path: agentPath, Err: parseErr}
			}
			name, desc := fm.Name, fm.Description
			if name == "" {
				name = strings.TrimSuffix(entry.Name(), ".agent.md")
			}
			if logRaw {
				slog.Debug("Loaded agent definition", "name", name, "dir", dir)
			}
			sd := &skillDefinition{Name: name, Description: desc, Content: content, Dir: dir, Path: agentPath}
			if len(selectedName) == 0 || strings.EqualFold(name, selectedName[0]) {
				return sd, nil
			}
			if first == nil {
				first = sd
			}
		}
	}
	return first, nil
}

// listAgentEntries applies the reader's SKILL.md policy to the directory
// listing: strict readers report every failure other than absence, and
// skillOnly readers list no agents.
func listAgentEntries(dir string, reader definitionReader) ([]os.DirEntry, error) {
	if reader.skillOnly {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil && reader.strictSkill && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("listing agents in %q: %w", dir, err)
	}
	if err != nil {
		return nil, nil //nolint:nilerr // the runtime reader treats an unreadable directory as having no agents, matching its SKILL.md fallback
	}
	return entries, nil
}

// parseSkillFrontmatter extracts name and description from SKILL.md YAML
// frontmatter. It uses yaml.Unmarshal so multi-line block scalar values
// (>-, >, |, |-, |+) fold or preserve correctly instead of being returned
// as the literal indicator characters. Kept in this package (rather than
// calling into internal/skill) to keep execution decoupled from the
// scoring package's richer Skill type.
func parseSkillFrontmatter(content string) (name, description string) {
	if !strings.HasPrefix(content, "---") {
		return "", ""
	}

	rest := content[3:]
	if strings.HasPrefix(rest, "\r\n") {
		rest = rest[2:]
	} else if strings.HasPrefix(rest, "\n") {
		rest = rest[1:]
	}

	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return "", ""
	}

	yamlBlock := rest[:idx]

	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(yamlBlock), &fm); err != nil {
		return "", ""
	}

	return strings.TrimSpace(fm.Name), strings.TrimSpace(fm.Description)
}
