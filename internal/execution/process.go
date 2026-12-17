package execution

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"

	"github.com/microsoft/waza/internal/agentevent"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

const (
	processProtocolVersion    = "0.1"
	processMaxLineBytes       = 16 * 1024 * 1024 // 16 MiB per JSON-RPC message
	defaultProcessInitTimeout = 30 * time.Second
)

// defaultProcessEnvKeys is the minimal OS baseline forwarded to an
// out-of-process executor. Arbitrary host secrets are excluded unless
// explicitly allowed via config.process.env_allowlist or set in
// config.process.env.
var defaultProcessEnvKeys = map[string]bool{
	"PATH":          true,
	"HOME":          true,
	"TMPDIR":        true,
	"TMP":           true,
	"TEMP":          true,
	"LANG":          true,
	"LC_ALL":        true,
	"TZ":            true,
	"NO_COLOR":      true,
	"SSL_CERT_FILE": true,
	"SSL_CERT_DIR":  true,
}

var windowsBaselineEnvKeys = map[string]bool{
	"SYSTEMROOT":             true,
	"WINDIR":                 true,
	"COMSPEC":                true,
	"USERPROFILE":            true,
	"LOCALAPPDATA":           true,
	"APPDATA":                true,
	"PATHEXT":                true,
	"NUMBER_OF_PROCESSORS":   true,
	"PROCESSOR_ARCHITECTURE": true,
	"OS":                     true,
	"PROGRAMDATA":            true,
	"PROGRAMFILES":           true,
	"PROGRAMFILES(X86)":      true,
	"COMMONPROGRAMFILES":     true,
	"SYSTEMDRIVE":            true,
}

type processSessionHandle struct {
	gen              uint64
	adapterID        string
	tokensIncomplete bool
}

// ProcessEngine executes agent turns by delegating to an external subprocess
// over newline-delimited JSON-RPC 2.0 on stdin/stdout.
type ProcessEngine struct {
	modelID       string
	cfg           models.ProcessConfig
	keepWorkspace bool
	initTimeout   time.Duration

	turnSem chan struct{}

	procMu       sync.Mutex
	cmd          *exec.Cmd
	tree         ownedProcessTree
	stdin        io.WriteCloser
	reader       *bufio.Reader
	activeCancel context.CancelFunc

	mtx          sync.Mutex
	procGen      uint64
	activeGen    uint64
	sessions     map[string]processSessionHandle
	nextID       atomic.Int64
	sessionSeq   atomic.Int64
	toolCallSeq  atomic.Int64
	msgSeq       atomic.Int64
	initCalled   atomic.Bool
	shutDown     bool
	cleanedUp    bool
	workspaces   []string
	gitResources []GitResource
	usageBySess  map[string]*models.UsageStats
}

// NewProcessEngine creates an out-of-process AgentEngine.
func NewProcessEngine(modelID string, cfg *models.ProcessConfig) *ProcessEngine {
	var copyCfg models.ProcessConfig
	if cfg != nil {
		copyCfg.Command = cfg.Command
		copyCfg.Args = slices.Clone(cfg.Args)
		copyCfg.EnvAllowlist = slices.Clone(cfg.EnvAllowlist)
		if len(cfg.Env) > 0 {
			copyCfg.Env = make(map[string]string, len(cfg.Env))
			for k, v := range cfg.Env {
				copyCfg.Env[k] = v
			}
		}
	}
	return &ProcessEngine{
		modelID:     modelID,
		cfg:         copyCfg,
		turnSem:     make(chan struct{}, 1),
		sessions:    make(map[string]processSessionHandle),
		usageBySess: make(map[string]*models.UsageStats),
	}
}

// SetKeepWorkspace preserves temp workspaces after Shutdown for debugging.
func (p *ProcessEngine) SetKeepWorkspace(keep bool) {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	p.keepWorkspace = keep
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcOutboundResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type processInitializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
	ModelID         string `json:"modelId,omitempty"`
}

type processInitializeResult struct {
	ProtocolVersion string         `json:"protocolVersion,omitempty"`
	Name            string         `json:"name,omitempty"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
}

type processInstructionFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type processExecuteParams struct {
	Message             string                   `json:"message"`
	ModelID             string                   `json:"modelId,omitempty"`
	ReasoningEffort     string                   `json:"reasoningEffort,omitempty"`
	SessionID           string                   `json:"sessionId,omitempty"`
	WorkspaceDir        string                   `json:"workspaceDir,omitempty"`
	WorkDir             string                   `json:"workDir,omitempty"`
	SkillName           string                   `json:"skillName,omitempty"`
	SkillPaths          []string                 `json:"skillPaths,omitempty"`
	AgentPaths          *[]string                `json:"agentPaths,omitempty"`
	Instructions        []processInstructionFile `json:"instructions,omitempty"`
	NoSkills            bool                     `json:"noSkills,omitempty"`
	SuppressSkillBody   bool                     `json:"suppressSkillBody,omitempty"`
	TriggerSkillRouting bool                     `json:"triggerSkillRouting,omitempty"`
	TaskName            string                   `json:"taskName,omitempty"`
	TaskDescription     string                   `json:"taskDescription,omitempty"`
	Context             map[string]any           `json:"context,omitempty"`
	TimeoutSeconds      int                      `json:"timeoutSeconds,omitempty"`
}

type processUserInputParams struct {
	Question      *string  `json:"question"`
	Choices       []string `json:"choices,omitempty"`
	AllowFreeform *bool    `json:"allowFreeform,omitempty"`
	SessionID     string   `json:"sessionId,omitempty"`
}

type processUserInputResult struct {
	Answer      string `json:"answer"`
	WasFreeform bool   `json:"wasFreeform"`
}

type processEvent struct {
	Kind       string         `json:"kind"`
	Content    string         `json:"content,omitempty"`
	ToolCallID string         `json:"toolCallId,omitempty"`
	ToolName   string         `json:"toolName,omitempty"`
	Arguments  map[string]any `json:"arguments,omitempty"`
	Success    *bool          `json:"success,omitempty"`
	Result     *string        `json:"result,omitempty"`
	Error      string         `json:"error,omitempty"`
	Name       string         `json:"name,omitempty"`
	Path       string         `json:"path,omitempty"`
	Model      string         `json:"model,omitempty"`
}

type processToolCall struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
	Success   bool           `json:"success"`
}

type processSkillInvocation struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

type processUsage struct {
	InputTokens  int `json:"inputTokens,omitempty"`
	OutputTokens int `json:"outputTokens,omitempty"`
	Turns        int `json:"turns,omitempty"`

	hasInputTokens  bool
	hasOutputTokens bool
	hasTurns        bool
}

func (u *processUsage) hasCompleteTokens() bool {
	return u != nil && u.hasInputTokens && u.hasOutputTokens
}

func (u *processUsage) hasTurnCount() bool {
	return u != nil && u.hasTurns
}

var (
	allowedRPCEnvelopeFields = map[string]bool{
		"jsonrpc": true,
		"id":      true,
		"method":  true,
		"params":  true,
		"result":  true,
		"error":   true,
	}
	allowedRPCErrorFields = map[string]bool{
		"code":    true,
		"message": true,
		"data":    true,
	}
	allowedProcessToolCallFields = map[string]bool{
		"name":      true,
		"arguments": true,
		"success":   true,
	}
	allowedProcessSkillInvocationFields = map[string]bool{
		"name": true,
		"path": true,
	}
	allowedUserInputParamsFields = map[string]bool{
		"question":      true,
		"choices":       true,
		"allowFreeform": true,
		"sessionId":     true,
	}
	allowedProcessUsageFields = map[string]bool{
		"inputTokens":  true,
		"outputTokens": true,
		"turns":        true,
	}
	allowedExecuteResultFields = map[string]bool{
		"sessionId":            true,
		"finalOutput":          true,
		"modelId":              true,
		"success":              true,
		"errorMsg":             true,
		"durationMs":           true,
		"events":               true,
		"toolCalls":            true,
		"skillInvocations":     true,
		"workspaceFiles":       true,
		"workspaceFilesBase64": true,
		"usage":                true,
	}
	allowedProcessEventFields = map[string]bool{
		"kind":       true,
		"content":    true,
		"toolCallId": true,
		"toolName":   true,
		"arguments":  true,
		"success":    true,
		"result":     true,
		"error":      true,
		"name":       true,
		"path":       true,
		"model":      true,
	}
	validProcessEventKinds = map[string]bool{
		"user_message":            true,
		"assistant_message":       true,
		"assistant_reasoning":     true,
		"tool_execution_start":    true,
		"tool_execution_complete": true,
		"skill_invoked":           true,
	}
)

// decodeStrictJSONObject parses a JSON object enforcing exact case-sensitive
// field names from allowed and rejecting duplicate keys or trailing tokens.
func decodeStrictJSONObject(data []byte, allowed map[string]bool) (map[string]json.RawMessage, error) {
	if isJSONNull(data) {
		return nil, fmt.Errorf("must be an object, not null")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("must be a JSON object")
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("expected object key string")
		}
		if _, dup := fields[key]; dup {
			return nil, fmt.Errorf("duplicate field %q", key)
		}
		if allowed != nil && !allowed[key] {
			return nil, fmt.Errorf("unknown field %q", key)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		fields[key] = raw
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing JSON data")
	}
	return fields, nil
}

func (e *rpcError) UnmarshalJSON(data []byte) error {
	fields, err := decodeStrictJSONObject(data, allowedRPCErrorFields)
	if err != nil {
		return fmt.Errorf("invalid JSON-RPC error object: %w", err)
	}
	for _, key := range []string{"code", "message"} {
		if raw, ok := fields[key]; ok && isJSONNull(raw) {
			return fmt.Errorf("invalid JSON-RPC error object: field %q must not be null", key)
		}
	}
	type wireRPCError rpcError
	var decoded wireRPCError
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("invalid JSON-RPC error object: %w", err)
	}
	*e = rpcError(decoded)
	return nil
}

func (e *rpcEnvelope) UnmarshalJSON(data []byte) error {
	fields, err := decodeStrictJSONObject(data, allowedRPCEnvelopeFields)
	if err != nil {
		return fmt.Errorf("invalid JSON-RPC envelope: %w", err)
	}
	if err := validateRPCEnvelopeShape(fields); err != nil {
		return err
	}
	type wireRPCEnvelope rpcEnvelope
	var decoded wireRPCEnvelope
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("invalid JSON-RPC envelope: %w", err)
	}
	if _, hasMethod := fields["method"]; hasMethod && decoded.Method == "" {
		return fmt.Errorf("invalid JSON-RPC envelope: method must be a non-empty string")
	}
	*e = rpcEnvelope(decoded)
	return nil
}

func validateRPCEnvelopeShape(fields map[string]json.RawMessage) error {
	rawMethod, hasMethod := fields["method"]
	if hasMethod {
		if isJSONNull(rawMethod) {
			return fmt.Errorf("invalid JSON-RPC envelope: method must be a string, not null")
		}
		return nil
	}
	_, hasResult := fields["result"]
	rawErr, hasError := fields["error"]
	if hasError && isJSONNull(rawErr) {
		return fmt.Errorf("invalid JSON-RPC response: error must be an object, not null")
	}
	if hasResult == hasError {
		return fmt.Errorf("invalid JSON-RPC response: must contain exactly one of result or error")
	}
	return nil
}

func (t *processToolCall) UnmarshalJSON(data []byte) error {
	fields, err := decodeStrictJSONObject(data, allowedProcessToolCallFields)
	if err != nil {
		return fmt.Errorf("invalid toolCall payload: %w", err)
	}
	for k, v := range fields {
		if isJSONNull(v) {
			return fmt.Errorf("invalid toolCall payload: field %q must not be null", k)
		}
	}
	type wireToolCall processToolCall
	var decoded wireToolCall
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return fmt.Errorf("invalid toolCall payload: %w", err)
	}
	if strings.TrimSpace(decoded.Name) == "" {
		return fmt.Errorf("invalid toolCall payload: missing required name")
	}
	*t = processToolCall(decoded)
	return nil
}

func (s *processSkillInvocation) UnmarshalJSON(data []byte) error {
	fields, err := decodeStrictJSONObject(data, allowedProcessSkillInvocationFields)
	if err != nil {
		return fmt.Errorf("invalid skillInvocation payload: %w", err)
	}
	for k, v := range fields {
		if isJSONNull(v) {
			return fmt.Errorf("invalid skillInvocation payload: field %q must not be null", k)
		}
	}
	type wireSkillInvocation processSkillInvocation
	var decoded wireSkillInvocation
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("invalid skillInvocation payload: %w", err)
	}
	if strings.TrimSpace(decoded.Name) == "" {
		return fmt.Errorf("invalid skillInvocation payload: missing required name")
	}
	*s = processSkillInvocation(decoded)
	return nil
}

func (e *processEvent) UnmarshalJSON(data []byte) error {
	fields, err := decodeStrictJSONObject(data, allowedProcessEventFields)
	if err != nil {
		return fmt.Errorf("invalid event payload: %w", err)
	}
	for k, v := range fields {
		if isJSONNull(v) {
			return fmt.Errorf("invalid event payload: field %q must not be null", k)
		}
	}
	type wireEvent processEvent
	var decoded wireEvent
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return fmt.Errorf("invalid event payload: %w", err)
	}
	*e = processEvent(decoded)
	return nil
}

func (u *processUsage) UnmarshalJSON(data []byte) error {
	fields, err := decodeStrictJSONObject(data, allowedProcessUsageFields)
	if err != nil {
		return fmt.Errorf("invalid usage payload: %w", err)
	}
	for k, v := range fields {
		if isJSONNull(v) {
			return fmt.Errorf("invalid usage payload: field %q must be an integer, not null", k)
		}
	}
	type wireUsage processUsage
	var decoded wireUsage
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&decoded); err != nil {
		return fmt.Errorf("invalid usage payload: %w", err)
	}
	if decoded.InputTokens < 0 || decoded.OutputTokens < 0 || decoded.Turns < 0 {
		return fmt.Errorf("invalid usage payload: token and turn counts must not be negative")
	}
	_, decoded.hasInputTokens = fields["inputTokens"]
	_, decoded.hasOutputTokens = fields["outputTokens"]
	_, decoded.hasTurns = fields["turns"]
	*u = processUsage(decoded)
	return nil
}

type processExecuteResult struct {
	SessionID         string                   `json:"sessionId,omitempty"`
	FinalOutput       *string                  `json:"finalOutput"`
	ModelID           string                   `json:"modelId,omitempty"`
	Success           *bool                    `json:"success,omitempty"`
	ErrorMsg          string                   `json:"errorMsg,omitempty"`
	DurationMs        *int64                   `json:"durationMs,omitempty"`
	Events            []processEvent           `json:"events,omitempty"`
	ToolCalls         []processToolCall        `json:"toolCalls,omitempty"`
	SkillInvocations  []processSkillInvocation `json:"skillInvocations,omitempty"`
	WorkspaceFiles    map[string]string        `json:"workspaceFiles,omitempty"`
	WorkspaceFilesB64 map[string]string        `json:"workspaceFilesBase64,omitempty"`
	Usage             *processUsage            `json:"usage,omitempty"`

	hasEvents           bool
	hasToolCalls        bool
	hasSkillInvocations bool
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func validateNonNullStringMap(fieldName string, raw json.RawMessage) error {
	if isJSONNull(raw) {
		return fmt.Errorf("execute result field %q must be an object, not null", fieldName)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return fmt.Errorf("execute result field %q must be an object: %w", fieldName, err)
	}
	for k, v := range entries {
		if isJSONNull(v) {
			return fmt.Errorf("execute result %s[%q] must be a string, not null", fieldName, k)
		}
	}
	return nil
}

func validateExecuteResultRaw(data []byte) (map[string]json.RawMessage, error) {
	fields, err := decodeStrictJSONObject(data, allowedExecuteResultFields)
	if err != nil {
		return nil, fmt.Errorf("invalid execute result: %w", err)
	}
	for _, spec := range []struct {
		key string
		typ string
	}{
		{"success", "a boolean"},
		{"usage", "an object"},
		{"durationMs", "an integer"},
		{"events", "an array"},
		{"toolCalls", "an array"},
		{"skillInvocations", "an array"},
	} {
		if rawVal, present := fields[spec.key]; present && isJSONNull(rawVal) {
			return nil, fmt.Errorf("execute result field %q must be %s, not null", spec.key, spec.typ)
		}
	}
	for _, key := range []string{"workspaceFiles", "workspaceFilesBase64"} {
		if rawMap, present := fields[key]; present {
			if err := validateNonNullStringMap(key, rawMap); err != nil {
				return nil, err
			}
		}
	}
	return fields, nil
}

func (r *processExecuteResult) UnmarshalJSON(data []byte) error {
	fields, err := validateExecuteResultRaw(data)
	if err != nil {
		return err
	}
	type wireExecuteResult processExecuteResult
	var decoded wireExecuteResult
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return err
	}
	if decoded.DurationMs != nil && *decoded.DurationMs < 0 {
		return fmt.Errorf("execute result field \"durationMs\" must not be negative")
	}
	_, decoded.hasEvents = fields["events"]
	_, decoded.hasToolCalls = fields["toolCalls"]
	_, decoded.hasSkillInvocations = fields["skillInvocations"]
	*r = processExecuteResult(decoded)
	return nil
}

func resolveProcessDurationMs(reported *int64, start time.Time) int64 {
	if reported != nil {
		return *reported
	}
	return time.Since(start).Milliseconds()
}

func (p *ProcessEngine) acquireTurn(ctx context.Context) error {
	select {
	case p.turnSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *ProcessEngine) releaseTurn() {
	<-p.turnSem
}

func (p *ProcessEngine) isShutDown() bool {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	return p.shutDown
}

func (p *ProcessEngine) startProcess(ctx context.Context) error {
	if err := p.cfg.Validate(); err != nil {
		return err
	}
	if p.isShutDown() {
		return fmt.Errorf("process engine has already shut down")
	}

	cmd := exec.Command(p.cfg.Command, p.cfg.Args...)
	cmd.Stderr = os.Stderr
	cmd.Env = buildProcessEnv(os.Environ(), p.cfg.EnvAllowlist, p.cfg.Env)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("process engine stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("process engine stdout pipe: %w", err)
	}
	tree, err := startOwnedProcessTree(cmd)
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("starting process engine %q: %w", p.cfg.Command, err)
	}

	p.procMu.Lock()
	p.cmd = cmd
	p.tree = tree
	p.stdin = stdin
	p.reader = bufio.NewReaderSize(stdout, 64*1024)
	p.procMu.Unlock()

	// Recheck shutdown after publishing handles so a concurrent Shutdown that
	// already ran killProcess cannot miss this newly spawned subprocess.
	if p.isShutDown() {
		p.killProcess()
		return fmt.Errorf("process engine has already shut down")
	}

	initTimeout := p.initTimeout
	if initTimeout <= 0 {
		initTimeout = defaultProcessInitTimeout
	}
	initCtx, cancelInit := context.WithTimeout(ctx, initTimeout)
	defer cancelInit()

	var initRes processInitializeResult
	if err := p.call(initCtx, "initialize", processInitializeParams{
		ProtocolVersion: processProtocolVersion,
		ModelID:         p.modelID,
	}, &initRes, nil); err != nil {
		p.killProcess()
		return fmt.Errorf("initializing process engine %q: %w", p.cfg.Command, err)
	}
	if v := strings.TrimSpace(initRes.ProtocolVersion); v != "" && v != processProtocolVersion {
		p.killProcess()
		return fmt.Errorf("initializing process engine %q: unsupported protocolVersion %q (expected %q)", p.cfg.Command, initRes.ProtocolVersion, processProtocolVersion)
	}

	p.mtx.Lock()
	if p.shutDown {
		p.mtx.Unlock()
		p.killProcess()
		return fmt.Errorf("process engine has already shut down")
	}
	p.procGen++
	p.activeGen = p.procGen
	p.mtx.Unlock()
	return nil
}

func (p *ProcessEngine) ensureProcessForRequest(ctx context.Context, sessionHandle string) (string, uint64, error) {
	if sessionHandle != "" {
		p.mtx.Lock()
		h, known := p.sessions[sessionHandle]
		activeGen := p.activeGen
		p.mtx.Unlock()
		if !known || activeGen == 0 || h.gen != activeGen || !p.hasRunningProcess() {
			return "", 0, fmt.Errorf("cannot resume process session %q: subprocess was terminated", sessionHandle)
		}
		if h.adapterID == "" {
			return "", 0, fmt.Errorf("cannot resume process session %q: adapter did not return a sessionId", sessionHandle)
		}
		return h.adapterID, activeGen, nil
	}

	if !p.hasRunningProcess() {
		if err := p.startProcess(ctx); err != nil {
			return "", 0, err
		}
	}
	p.mtx.Lock()
	gen := p.activeGen
	p.mtx.Unlock()
	return "", gen, nil
}

// Initialize starts the configured subprocess and completes the JSON-RPC
// initialize handshake.
func (p *ProcessEngine) Initialize(ctx context.Context) error {
	if err := p.acquireTurn(ctx); err != nil {
		return err
	}
	defer p.releaseTurn()

	if p.initCalled.Load() {
		return nil
	}
	initCtx, cancelInit := context.WithCancel(ctx)
	p.setActiveCancel(cancelInit)
	defer func() {
		p.clearActiveCancel()
		cancelInit()
	}()
	if p.isShutDown() {
		return fmt.Errorf("process engine has already shut down")
	}
	if err := p.startProcess(initCtx); err != nil {
		return err
	}
	p.initCalled.Store(true)
	return nil
}

func (p *ProcessEngine) validateExecuteRequest(ctx context.Context, req *ExecutionRequest) error {
	if !p.initCalled.Load() {
		return fmt.Errorf("engine was not initialized. Initialize needs to be called before Execute")
	}
	if req.ToolPolicy != nil && req.ToolPolicy.Mode != ToolPolicyUnrestricted {
		return fmt.Errorf("process engine does not support restrictive tool policy (mode %q)", req.ToolPolicy.Mode)
	}
	return ctx.Err()
}

// Execute runs one turn via the subprocess "execute" RPC, handling any
// incoming bidirectional "user_input" callbacks while the turn is in flight.
func (p *ProcessEngine) Execute(ctx context.Context, req *ExecutionRequest) (*ExecutionResponse, error) {
	if err := p.validateExecuteRequest(ctx, req); err != nil {
		return nil, err
	}
	if err := p.acquireTurn(ctx); err != nil {
		return nil, err
	}
	defer p.releaseTurn()

	turnCtx, cancelTurn := context.WithCancel(ctx)
	p.setActiveCancel(cancelTurn)
	releaseUserInput := req.UserInput.BindTurn(turnCtx)
	defer func() {
		p.clearActiveCancel()
		cancelTurn()
		releaseUserInput()
	}()

	if err := turnCtx.Err(); err != nil {
		return nil, err
	}
	if p.isShutDown() {
		return nil, fmt.Errorf("process engine has already shut down")
	}
	adapterSessionID, activeGen, err := p.ensureProcessForRequest(turnCtx, req.SessionID)
	if err != nil {
		return nil, err
	}
	// Terminate the owned process tree if turnCtx expires even while a
	// synchronous user_input callback is blocked ignoring ctx. Disarmed and
	// joined before releasing turnSem so it cannot affect later generations.
	stopCancelWatcher := p.startTurnCancelWatcher(turnCtx)
	defer stopCancelWatcher()

	start := time.Now()
	workspaceDir, err := p.prepareWorkspace(turnCtx, req)
	if err != nil {
		return nil, err
	}
	workDir, err := ResolveWorkDir(workspaceDir, req.WorkDir)
	if err != nil {
		return nil, err
	}
	if activity := ActivityObserverFrom(turnCtx); activity != nil {
		activity.ModelTurnStarted()
		if err := turnCtx.Err(); err != nil {
			return nil, err
		}
	}

	modelID := req.ModelID
	if modelID == "" {
		modelID = p.modelID
	}

	userInputRejectionMark := req.UserInput.rejectionCount()

	var res processExecuteResult
	if err := p.call(turnCtx, "execute", buildProcessExecuteParams(req, adapterSessionID, workspaceDir, workDir, modelID, turnCtx), &res, p.userInputCallback(req)); err != nil {
		wrapped := fmt.Errorf("process engine execute: %w", err)
		return &ExecutionResponse{
			ModelID:                  modelID,
			DurationMs:               time.Since(start).Milliseconds(),
			ToolEvidenceUnavailable:  true,
			SkillEvidenceUnavailable: true,
			UsageEvidenceUnavailable: true,
			TurnEvidenceUnavailable:  true,
			ErrorMsg:                 wrapped.Error(),
			ExecutionCause:           wrapped,
			Success:                  false,
			ExecutionSucceeded:       false,
			WorkspaceDir:             workspaceDir,
			UserInputRequests:        req.UserInput.Records(),
			Usage:                    customUnavailableUsage(),
		}, wrapped
	}
	if res.FinalOutput == nil {
		missingErr := fmt.Errorf("process engine execute: missing required finalOutput string")
		return p.buildFailedTurnResponse(req, activeGen, adapterSessionID, workspaceDir, modelID, start, &res, missingErr), missingErr
	}

	if err := writeProcessWorkspaceFiles(turnCtx, workspaceDir, res.WorkspaceFiles, res.WorkspaceFilesB64); err != nil {
		if turnCtx.Err() != nil {
			p.killProcess()
		}
		wrapped := fmt.Errorf("writing process workspace files: %w", err)
		return p.buildFailedTurnResponse(req, activeGen, adapterSessionID, workspaceDir, modelID, start, &res, wrapped), wrapped
	}

	return p.buildExecuteResponse(turnCtx, req, activeGen, adapterSessionID, workspaceDir, modelID, start, userInputRejectionMark, &res)
}

func (p *ProcessEngine) buildFailedTurnResponse(
	req *ExecutionRequest,
	activeGen uint64,
	adapterSessionID, workspaceDir, modelID string,
	start time.Time,
	res *processExecuteResult,
	turnErr error,
) *ExecutionResponse {
	sessionHandle, resolvedAdapterID := p.resolveProcessSessionHandle(activeGen, req.SessionID, adapterSessionID, res.SessionID)
	reportedModel := res.ModelID
	if reportedModel == "" {
		reportedModel = modelID
	}
	durationMs := resolveProcessDurationMs(res.DurationMs, start)
	finalOutput := ""
	if res.FinalOutput != nil {
		finalOutput = *res.FinalOutput
	}
	usage := p.recordSessionState(sessionHandle, activeGen, resolvedAdapterID, res.Usage)
	return &ExecutionResponse{
		FinalOutput:              finalOutput,
		ModelID:                  reportedModel,
		DurationMs:               durationMs,
		ToolEvidenceUnavailable:  true,
		SkillEvidenceUnavailable: true,
		UsageEvidenceUnavailable: !res.Usage.hasCompleteTokens(),
		TurnEvidenceUnavailable:  !res.Usage.hasTurnCount(),
		ErrorMsg:                 turnErr.Error(),
		ExecutionCause:           turnErr,
		Success:                  false,
		ExecutionSucceeded:       false,
		WorkspaceDir:             workspaceDir,
		UserInputRequests:        req.UserInput.Records(),
		SessionID:                sessionHandle,
		Usage:                    usage,
	}
}

func (p *ProcessEngine) setActiveCancel(cancel context.CancelFunc) {
	p.procMu.Lock()
	p.activeCancel = cancel
	p.procMu.Unlock()
}

func (p *ProcessEngine) clearActiveCancel() {
	p.procMu.Lock()
	p.activeCancel = nil
	p.procMu.Unlock()
}

func (p *ProcessEngine) cancelActiveTurn() {
	p.procMu.Lock()
	cancel := p.activeCancel
	p.procMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func buildProcessExecuteParams(req *ExecutionRequest, adapterSessionID, workspaceDir, workDir, modelID string, ctx context.Context) processExecuteParams {
	var instructions []processInstructionFile
	if len(req.Instructions) > 0 {
		instructions = make([]processInstructionFile, 0, len(req.Instructions))
		for _, inst := range req.Instructions {
			instructions = append(instructions, processInstructionFile{
				Path:    inst.Path,
				Content: string(inst.Content),
			})
		}
	}
	var agentPaths *[]string
	if req.AgentPaths != nil {
		cloned := slices.Clone(req.AgentPaths)
		agentPaths = &cloned
	}
	return processExecuteParams{
		Message:             req.Message,
		ModelID:             modelID,
		ReasoningEffort:     req.ReasoningEffort,
		SessionID:           adapterSessionID,
		WorkspaceDir:        workspaceDir,
		WorkDir:             workDir,
		SkillName:           req.SkillName,
		SkillPaths:          req.SkillPaths,
		AgentPaths:          agentPaths,
		Instructions:        instructions,
		NoSkills:            req.NoSkills,
		SuppressSkillBody:   req.SuppressSkillBody,
		TriggerSkillRouting: req.TriggerSkillRouting,
		TaskName:            req.TaskName,
		TaskDescription:     req.TaskDescription,
		Context:             req.Context,
		TimeoutSeconds:      remainingTimeoutSeconds(ctx),
	}
}

func (p *ProcessEngine) prepareWorkspace(ctx context.Context, req *ExecutionRequest) (string, error) {
	if req.WorkspaceDir != "" {
		return req.WorkspaceDir, nil
	}
	tmpDir, err := os.MkdirTemp("", "waza-process-*")
	if err != nil {
		return "", fmt.Errorf("failed to create process workspace: %w", err)
	}
	p.mtx.Lock()
	p.workspaces = append(p.workspaces, tmpDir)
	p.mtx.Unlock()
	if err := setupWorkspaceResources(tmpDir, req.Resources); err != nil {
		return "", fmt.Errorf("failed to setup process workspace resources: %w", err)
	}
	gitRes, err := CloneGitResources(ctx, req.GitResources, tmpDir)
	if err != nil {
		return "", fmt.Errorf("failed to materialize process git resources: %w", err)
	}
	p.mtx.Lock()
	p.gitResources = append(p.gitResources, gitRes...)
	p.mtx.Unlock()
	return tmpDir, nil
}

func (p *ProcessEngine) buildExecuteResponse(
	turnCtx context.Context,
	req *ExecutionRequest,
	activeGen uint64,
	adapterSessionID, workspaceDir, modelID string,
	start time.Time,
	userInputRejectionMark int,
	res *processExecuteResult,
) (*ExecutionResponse, error) {
	finalOutput := *res.FinalOutput
	sessionHandle, resolvedAdapterID := p.resolveProcessSessionHandle(activeGen, req.SessionID, adapterSessionID, res.SessionID)
	reportedModel := res.ModelID
	if reportedModel == "" {
		reportedModel = modelID
	}
	success, errorMsg := normalizeProcessOutcome(res.Success, res.ErrorMsg)

	if err := validateRawProcessEvents(res.Events); err != nil {
		return p.buildFailedTurnResponse(req, activeGen, adapterSessionID, workspaceDir, modelID, start, res, err), err
	}
	events := p.buildTurnEvents(req.Message, finalOutput, reportedModel, res.Events, res.ToolCalls, res.SkillInvocations)
	sdkEvents := copilotevents.ToSDK(events)
	toolCalls, err := resolveProcessToolCalls(sdkEvents, res.Events, res.ToolCalls)
	if err != nil {
		return p.buildFailedTurnResponse(req, activeGen, adapterSessionID, workspaceDir, modelID, start, res, err), err
	}
	skills, err := resolveProcessSkillInvocations(sdkEvents, res.SkillInvocations)
	if err != nil {
		return p.buildFailedTurnResponse(req, activeGen, adapterSessionID, workspaceDir, modelID, start, res, err), err
	}

	captured := captureProcessTurnWorkspace(turnCtx, req, workspaceDir)

	durationMs := resolveProcessDurationMs(res.DurationMs, start)

	usage := p.recordSessionState(sessionHandle, activeGen, resolvedAdapterID, res.Usage)
	resp := &ExecutionResponse{
		FinalOutput:              finalOutput,
		Events:                   events,
		ModelID:                  reportedModel,
		SkillInvocations:         skills,
		DurationMs:               durationMs,
		ToolCalls:                toolCalls,
		ToolEvidenceUnavailable:  !res.hasEvents && !res.hasToolCalls,
		SkillEvidenceUnavailable: !res.hasEvents && !res.hasSkillInvocations,
		UsageEvidenceUnavailable: !res.Usage.hasCompleteTokens(),
		TurnEvidenceUnavailable:  !res.Usage.hasTurnCount(),
		ErrorMsg:                 errorMsg,
		Success:                  success,
		ExecutionSucceeded:       success,
		WorkspaceDir:             workspaceDir,
		WorkspaceFiles:           captured.files,
		JudgeFiles:               captured.judgeFiles,
		UserInputRequests:        req.UserInput.Records(),
		SessionID:                sessionHandle,
		Usage:                    usage,
	}
	if !success && errorMsg != "" {
		resp.ExecutionCause = errors.New(errorMsg)
	}
	applyProcessResponseFailures(resp, req.UserInput.rejectionsSince(userInputRejectionMark), captured.err)
	if err := turnCtx.Err(); err != nil {
		// Enforce process-tree teardown and invalidate active generation handles
		// on late cancellation (e.g. during workspace or judge-file capture).
		p.killProcess()
		resp.Success = false
		resp.ExecutionSucceeded = false
		if resp.ErrorMsg == "" {
			resp.ErrorMsg = err.Error()
		}
		resp.ExecutionCause = errors.Join(resp.ExecutionCause, err)
		return resp, err
	}
	return resp, nil
}

type processTurnCapture struct {
	files      map[string][]byte
	judgeFiles *models.JudgeFileCapture
	err        error
}

func captureProcessTurnWorkspace(
	turnCtx context.Context,
	req *ExecutionRequest,
	workspaceDir string,
) processTurnCapture {
	if turnCtx.Err() != nil {
		return processTurnCapture{}
	}
	var out processTurnCapture
	if !req.SkipWorkspaceCapture {
		out.files, out.err = captureWorkspaceFiles(workspaceDir, req.WorkspaceCapturePaths)
	}
	if turnCtx.Err() != nil {
		return out
	}
	if req.CaptureJudgeFiles != nil && out.err == nil {
		out.judgeFiles = req.CaptureJudgeFiles(workspaceDir)
	}
	return out
}

func (p *ProcessEngine) resolveProcessSessionHandle(gen uint64, requestedHandle, priorAdapterID, reportedAdapterID string) (string, string) {
	adapterID := reportedAdapterID
	if adapterID == "" {
		adapterID = priorAdapterID
	}
	if requestedHandle != "" {
		return requestedHandle, adapterID
	}
	if adapterID == "" {
		return fmt.Sprintf("proc-ephemeral-%d:%d", gen, p.sessionSeq.Add(1)), ""
	}
	return fmt.Sprintf("proc-%d:%s", gen, adapterID), adapterID
}

func normalizeProcessOutcome(reportedSuccess *bool, rawErrorMsg string) (bool, string) {
	errorMsg := strings.TrimSpace(rawErrorMsg)
	success := true
	if reportedSuccess != nil {
		success = *reportedSuccess
	}
	if errorMsg != "" {
		success = false
	}
	if !success && errorMsg == "" {
		errorMsg = "process executor reported failure"
	}
	return success, errorMsg
}

func customUnavailableUsage() *models.UsageStats {
	return &models.UsageStats{
		Provider:          models.UsageProviderCustom,
		TokensUnavailable: true,
	}
}

func (p *ProcessEngine) recordSessionState(handle string, gen uint64, adapterID string, raw *processUsage) *models.UsageStats {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	prevHandle := p.sessions[handle]
	turnTokensUnavailable := !raw.hasCompleteTokens()
	sessTokensIncomplete := prevHandle.tokensIncomplete || turnTokensUnavailable
	p.sessions[handle] = processSessionHandle{
		gen:              gen,
		adapterID:        adapterID,
		tokensIncomplete: sessTokensIncomplete,
	}
	if raw == nil {
		if prev := p.usageBySess[handle]; prev != nil {
			prev.TokensUnavailable = true
			prev.InputTokens = 0
			prev.OutputTokens = 0
		} else {
			p.usageBySess[handle] = customUnavailableUsage()
		}
		return customUnavailableUsage()
	}
	turnUsage := &models.UsageStats{
		Turns:             raw.Turns,
		Provider:          models.UsageProviderCustom,
		TokensUnavailable: turnTokensUnavailable,
	}
	if !turnTokensUnavailable {
		turnUsage.InputTokens = raw.InputTokens
		turnUsage.OutputTokens = raw.OutputTokens
	}
	if prev := p.usageBySess[handle]; prev != nil {
		merged := &models.UsageStats{
			Turns:             prev.Turns + turnUsage.Turns,
			Provider:          models.UsageProviderCustom,
			TokensUnavailable: sessTokensIncomplete || prev.TokensUnavailable,
		}
		if !merged.TokensUnavailable {
			merged.InputTokens = prev.InputTokens + turnUsage.InputTokens
			merged.OutputTokens = prev.OutputTokens + turnUsage.OutputTokens
		}
		p.usageBySess[handle] = merged
	} else {
		copyUsage := *turnUsage
		if sessTokensIncomplete {
			copyUsage.TokensUnavailable = true
			copyUsage.InputTokens = 0
			copyUsage.OutputTokens = 0
		}
		p.usageBySess[handle] = &copyUsage
	}
	return turnUsage
}

func applyProcessResponseFailures(resp *ExecutionResponse, rejected error, workspaceCaptureErr error) {
	if rejected != nil {
		resp.ExecutionSucceeded = false
		if resp.Success {
			resp.Success = false
			resp.ErrorMsg = rejected.Error()
			resp.ExecutionCause = rejected
		}
	}
	if workspaceCaptureErr != nil {
		resp.Success = false
		resp.WorkspaceCaptureError = workspaceCaptureErr.Error()
		resp.WorkspaceCaptureCause = workspaceCaptureErr
	}
}

func (p *ProcessEngine) userInputCallback(req *ExecutionRequest) func(json.RawMessage) (any, *rpcError) {
	return func(raw json.RawMessage) (any, *rpcError) {
		params, rpcErr := decodeProcessUserInputParams(raw)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if req.UserInput == nil {
			return nil, &rpcError{Code: -32001, Message: "user_input is not configured for this evaluation (enable config.native_user_input)"}
		}
		sessionID := params.SessionID
		if sessionID == "" {
			sessionID = req.SessionID
		}
		reply, err := req.UserInput.Handler()(
			copilot.UserInputRequest{
				Question:      *params.Question,
				Choices:       params.Choices,
				AllowFreeform: params.AllowFreeform,
			},
			copilot.UserInputInvocation{SessionID: sessionID},
		)
		if err != nil {
			return nil, &rpcError{Code: -32002, Message: err.Error()}
		}
		return processUserInputResult{
			Answer:      reply.Answer,
			WasFreeform: reply.WasFreeform,
		}, nil
	}
}

func decodeProcessUserInputParams(raw json.RawMessage) (processUserInputParams, *rpcError) {
	fields, err := decodeStrictJSONObject(raw, allowedUserInputParamsFields)
	if err != nil {
		return processUserInputParams{}, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid user_input params: %v", err)}
	}
	for k, v := range fields {
		if isJSONNull(v) {
			return processUserInputParams{}, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid user_input params: field %q must not be null", k)}
		}
	}
	if rawChoices, ok := fields["choices"]; ok {
		if rpcErr := validateNonNullStringArray("choices", rawChoices); rpcErr != nil {
			return processUserInputParams{}, rpcErr
		}
	}
	var params processUserInputParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return processUserInputParams{}, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid user_input params: %v", err)}
	}
	if params.Question == nil {
		return processUserInputParams{}, &rpcError{Code: -32602, Message: "invalid user_input params: missing required question string"}
	}
	return params, nil
}

func validateNonNullStringArray(fieldName string, raw json.RawMessage) *rpcError {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return &rpcError{Code: -32602, Message: fmt.Sprintf("invalid user_input params: %s must be an array of strings", fieldName)}
	}
	for i, item := range items {
		if isJSONNull(item) {
			return &rpcError{Code: -32602, Message: fmt.Sprintf("invalid user_input params: %s[%d] must be a string, not null", fieldName, i)}
		}
	}
	return nil
}

// Shutdown sends a graceful shutdown RPC, terminates the subprocess, and
// cleans up any engine-owned workspaces and git resources. If an earlier
// Shutdown timed out waiting for an active turn, a subsequent Shutdown call
// completes cleanup once the turn exits.
func (p *ProcessEngine) Shutdown(ctx context.Context) error {
	p.mtx.Lock()
	if p.cleanedUp {
		p.mtx.Unlock()
		return nil
	}
	p.shutDown = true
	p.mtx.Unlock()

	graceful, err := p.acquireTurnForShutdown(ctx)
	if err != nil {
		return err
	}
	defer p.releaseTurn()

	p.mtx.Lock()
	if p.cleanedUp {
		p.mtx.Unlock()
		return nil
	}
	p.mtx.Unlock()

	var shutdownErr error
	if graceful && p.initCalled.Load() && p.hasRunningProcess() {
		shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if callErr := p.call(shutCtx, "shutdown", map[string]any{}, nil, nil); callErr != nil {
			shutdownErr = fmt.Errorf("process engine shutdown RPC: %w", callErr)
		}
		cancel()
	}
	p.killProcess()
	p.cleanupResources(ctx)
	p.mtx.Lock()
	p.cleanedUp = true
	p.mtx.Unlock()
	return shutdownErr
}

func (p *ProcessEngine) acquireTurnForShutdown(ctx context.Context) (bool, error) {
	select {
	case p.turnSem <- struct{}{}:
		return true, nil
	default:
		// An active Execute holds turnSem; cancel any in-flight user_input
		// callback and kill the subprocess tree to unblock it, then wait
		// bounded by ctx so Shutdown never hangs past its deadline or deletes
		// workspaces still in use.
		p.cancelActiveTurn()
		p.killProcess()
		select {
		case p.turnSem <- struct{}{}:
			return false, nil
		case <-ctx.Done():
			return false, fmt.Errorf("process engine shutdown waiting for active turn: %w", ctx.Err())
		}
	}
}

func (p *ProcessEngine) hasRunningProcess() bool {
	p.procMu.Lock()
	defer p.procMu.Unlock()
	return p.cmd != nil && p.stdin != nil && p.reader != nil
}

func (p *ProcessEngine) cleanupResources(ctx context.Context) {
	p.mtx.Lock()
	gitResources := p.gitResources
	p.gitResources = nil
	var workspaces []string
	if !p.keepWorkspace {
		workspaces = p.workspaces
		p.workspaces = nil
	}
	p.mtx.Unlock()

	for _, gr := range gitResources {
		if err := gr.Cleanup(ctx); err != nil {
			slog.Warn("failed to cleanup process git resource", "error", err)
		}
	}
	for _, dir := range workspaces {
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("failed to remove process workspace", "dir", dir, "error", err)
		}
	}
}

// SessionUsage returns cumulative reported usage statistics for sessionID.
func (p *ProcessEngine) SessionUsage(sessionID string) *models.UsageStats {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	u := p.usageBySess[sessionID]
	if u == nil {
		return nil
	}
	copied := *u
	return &copied
}

func (p *ProcessEngine) currentTransport() (io.WriteCloser, *bufio.Reader) {
	p.procMu.Lock()
	defer p.procMu.Unlock()
	return p.stdin, p.reader
}

func (p *ProcessEngine) call(
	ctx context.Context,
	method string,
	params any,
	out any,
	onUserInput func(json.RawMessage) (any, *rpcError),
) error {
	stdin, reader := p.currentTransport()
	if stdin == nil || reader == nil {
		return errors.New("process engine is not running")
	}
	id := p.nextID.Add(1)
	payload, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return fmt.Errorf("encode %s request: %w", method, err)
	}
	notifyExecuteDispatch(ctx, method)
	if err := p.writeLineBytesWithContext(ctx, stdin, append(payload, '\n')); err != nil {
		p.killProcess()
		return fmt.Errorf("write %s request: %w", method, err)
	}

	for {
		line, err := p.readLineWithContext(ctx, reader)
		if err != nil {
			p.killProcess()
			return fmt.Errorf("read %s response: %w", method, err)
		}
		var env rpcEnvelope
		if err := json.Unmarshal(line, &env); err != nil {
			p.killProcess()
			return fmt.Errorf("decode %s message: %w", method, err)
		}
		if env.JSONRPC != "2.0" {
			p.killProcess()
			return fmt.Errorf("invalid JSON-RPC version for %s: got %q, want \"2.0\"", method, env.JSONRPC)
		}
		if env.Method != "" {
			notifyExecuteStart(ctx, method)
			if err := p.handleIncomingRequest(ctx, stdin, &env, onUserInput); err != nil {
				p.killProcess()
				return fmt.Errorf("handle %s callback %q: %w", method, env.Method, err)
			}
			continue
		}
		if err := decodeRPCResult(method, id, &env, out); err != nil {
			if errors.Is(err, errRPCIDMismatch) {
				p.killProcess()
			} else {
				notifyExecuteStart(ctx, method)
			}
			return err
		}
		notifyExecuteStart(ctx, method)
		return nil
	}
}

func notifyExecuteDispatch(ctx context.Context, method string) {
	if method == "execute" {
		NotifyActorDispatch(ctx)
	}
}

func notifyExecuteStart(ctx context.Context, method string) {
	if method == "execute" {
		NotifyActorStart(ctx)
	}
}

func (p *ProcessEngine) handleIncomingRequest(
	ctx context.Context,
	stdin io.WriteCloser,
	env *rpcEnvelope,
	onUserInput func(json.RawMessage) (any, *rpcError),
) error {
	// Notifications have no id and expect no response.
	if len(env.ID) == 0 {
		return nil
	}
	var result any
	var rpcErr *rpcError
	if env.Method == "user_input" && onUserInput != nil {
		result, rpcErr = onUserInput(env.Params)
	} else {
		rpcErr = &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", env.Method)}
	}
	return p.writeJSONLineWithContext(ctx, stdin, rpcOutboundResponse{
		JSONRPC: "2.0",
		ID:      env.ID,
		Result:  result,
		Error:   rpcErr,
	})
}

var errRPCIDMismatch = errors.New("mismatched JSON-RPC id")

func decodeRPCResult(method string, expectedID int64, env *rpcEnvelope, out any) error {
	var respID int64
	if err := json.Unmarshal(env.ID, &respID); err != nil || respID != expectedID {
		return fmt.Errorf("%w for %s: got %s, want %d", errRPCIDMismatch, method, strings.TrimSpace(string(env.ID)), expectedID)
	}
	if env.Error != nil {
		return fmt.Errorf("process RPC error %d: %s", env.Error.Code, env.Error.Message)
	}
	if out == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(env.Result)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("missing or null JSON-RPC result for %s", method)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("decode %s result: %w", method, err)
	}
	return nil
}

func (p *ProcessEngine) writeJSONLineWithContext(ctx context.Context, stdin io.WriteCloser, msg any) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return p.writeLineBytesWithContext(ctx, stdin, append(payload, '\n'))
}

func (p *ProcessEngine) writeLineBytesWithContext(ctx context.Context, stdin io.WriteCloser, payload []byte) error {
	type writeResult struct {
		err error
	}
	done := make(chan writeResult, 1)
	go func() {
		_, writeErr := stdin.Write(payload)
		done <- writeResult{err: writeErr}
	}()

	select {
	case <-ctx.Done():
		p.killProcess()
		<-done
		return ctx.Err()
	case res := <-done:
		return res.err
	}
}

func (p *ProcessEngine) readLineWithContext(ctx context.Context, reader *bufio.Reader) ([]byte, error) {
	type lineResult struct {
		line []byte
		err  error
	}
	ch := make(chan lineResult, 1)
	go func() {
		line, err := readBoundedLine(reader, processMaxLineBytes)
		ch <- lineResult{line: line, err: err}
	}()

	select {
	case <-ctx.Done():
		p.killProcess()
		<-ch
		return nil, ctx.Err()
	case res := <-ch:
		return res.line, res.err
	}
}

func (p *ProcessEngine) startTurnCancelWatcher(turnCtx context.Context) func() {
	disarm := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-turnCtx.Done():
			p.killProcess()
		case <-disarm:
		}
	}()
	return func() {
		close(disarm)
		<-done
	}
}

func (p *ProcessEngine) killProcess() {
	p.procMu.Lock()
	stdin := p.stdin
	cmd := p.cmd
	tree := p.tree
	p.stdin = nil
	p.cmd = nil
	p.tree = nil
	p.reader = nil
	p.procMu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		// Terminate the owned process tree BEFORE cmd.Wait() reaps the leader
		// so that even an adapter exiting immediately on stdin EOF stays an
		// unreaped zombie (reserving its PID/PGID on Unix) while any child
		// processes in its group or Windows Job Object are killed.
		if tree != nil {
			tree.terminate()
		} else {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}
	if tree != nil {
		tree.cleanup()
	}

	p.mtx.Lock()
	p.activeGen = 0
	p.mtx.Unlock()
}

func remainingTimeoutSeconds(ctx context.Context) int {
	if deadline, ok := ctx.Deadline(); ok {
		if rem := int(time.Until(deadline).Seconds()); rem > 0 {
			return rem
		}
	}
	return 0
}

func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		buf = append(buf, chunk...)
		if len(buf) > limit {
			return nil, fmt.Errorf("JSON-RPC line exceeds %d byte limit", limit)
		}
		if !isPrefix {
			return buf, nil
		}
	}
}

type processEnvAllowRule struct {
	exact  string
	prefix string
}

func parseProcessEnvAllowlist(allowlist []string, normKey func(string) string) []processEnvAllowRule {
	rules := make([]processEnvAllowRule, 0, len(allowlist))
	for _, raw := range allowlist {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if strings.HasSuffix(entry, "*") {
			rules = append(rules, processEnvAllowRule{prefix: normKey(strings.TrimSuffix(entry, "*"))})
		} else {
			rules = append(rules, processEnvAllowRule{exact: normKey(entry)})
		}
	}
	return rules
}

func processEnvKeyAllowed(key string, caseInsensitive bool, normKey func(string) string, rules []processEnvAllowRule) bool {
	upper := strings.ToUpper(key)
	if defaultProcessEnvKeys[upper] || (caseInsensitive && windowsBaselineEnvKeys[upper]) {
		return true
	}
	return matchesProcessAllowRules(normKey(key), rules)
}

func matchesProcessAllowRules(nk string, rules []processEnvAllowRule) bool {
	for _, r := range rules {
		if (r.exact != "" && nk == r.exact) || (r.prefix != "" && strings.HasPrefix(nk, r.prefix)) {
			return true
		}
	}
	return false
}

func isTelemetryPolicyEnvKey(key string) bool {
	for _, pk := range usagetelemetry.PolicyEnvKeys() {
		if strings.EqualFold(key, pk) {
			return true
		}
	}
	return false
}

// buildProcessEnv constructs a minimal, isolated environment for the child
// process: safe OS baseline variables, Waza telemetry-policy variables, host
// variables matching allowlist (exact name or trailing '*' prefix), and
// explicit overrides from cfg.Env.
func buildProcessEnv(hostEnv []string, allowlist []string, explicit map[string]string) []string {
	caseInsensitive := runtime.GOOS == "windows"
	normKey := func(k string) string {
		if caseInsensitive {
			return strings.ToUpper(k)
		}
		return k
	}
	rules := parseProcessEnvAllowlist(allowlist, normKey)

	merged := make(map[string]string)
	origName := make(map[string]string)
	for _, entry := range hostEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		allowed := processEnvKeyAllowed(k, caseInsensitive, normKey, rules)
		if !allowed && isTelemetryPolicyEnvKey(k) {
			if strings.EqualFold(k, usagetelemetry.CIEnv) {
				if !usagetelemetry.CIContextMarkerEnabled(v) {
					continue
				}
				v = "1"
			}
			allowed = true
		}
		if !allowed {
			continue
		}
		nk := normKey(k)
		merged[nk] = v
		origName[nk] = k
	}
	for k, v := range explicit {
		nk := normKey(k)
		merged[nk] = v
		origName[nk] = k
	}

	keys := make([]string, 0, len(merged))
	for nk := range merged {
		keys = append(keys, nk)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, nk := range keys {
		out = append(out, origName[nk]+"="+merged[nk])
	}
	return out
}

var processWorkspaceWriteSeq atomic.Int64

type plannedWorkspaceWrite struct {
	clean string
	data  []byte
}

func planProcessWorkspaceWrites(utf8Files map[string]string, b64Files map[string]string) ([]plannedWorkspaceWrite, error) {
	seen := make(map[string]string, len(utf8Files)+len(b64Files))
	planned := make([]plannedWorkspaceWrite, 0, len(utf8Files)+len(b64Files))
	add := func(rel string, data []byte) error {
		clean, err := validateWorkspaceRelPath(rel)
		if err != nil {
			return err
		}
		// Fold case unconditionally so payloads cannot silently overwrite files
		// on case-insensitive Windows or macOS workspaces.
		folded := strings.ToLower(clean)
		if prev, dup := seen[folded]; dup {
			return fmt.Errorf("duplicate workspace file destination %q (from %q and %q)", clean, prev, rel)
		}
		seen[folded] = rel
		planned = append(planned, plannedWorkspaceWrite{clean: clean, data: data})
		return nil
	}
	for rel, content := range utf8Files {
		if err := add(rel, []byte(content)); err != nil {
			return nil, err
		}
	}
	for rel, encoded := range b64Files {
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, fmt.Errorf("decode base64 for %q: %w", rel, err)
		}
		if err := add(rel, raw); err != nil {
			return nil, err
		}
	}
	sort.Slice(planned, func(i, j int) bool { return planned[i].clean < planned[j].clean })
	return planned, nil
}

func writeProcessWorkspaceFiles(ctx context.Context, workspaceDir string, utf8Files map[string]string, b64Files map[string]string) error {
	if len(utf8Files) == 0 && len(b64Files) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	planned, err := planProcessWorkspaceWrites(utf8Files, b64Files)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return fmt.Errorf("open workspace root: %w", err)
	}
	defer func() { _ = root.Close() }()

	for _, item := range planned {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := writeProcessWorkspaceFile(root, item.clean, item.data); err != nil {
			return err
		}
	}
	return nil
}

// writeProcessWorkspaceFile rejects non-regular existing entries (such as FIFOs,
// symlinks, devices, or directories) and replaces the leaf via an exclusive
// temporary file inside root so a FIFO cannot block WriteFile indefinitely.
func writeProcessWorkspaceFile(root *os.Root, relPath string, data []byte) error {
	clean, err := validateWorkspaceRelPath(relPath)
	if err != nil {
		return err
	}
	dir := filepath.Dir(clean)
	if dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	perm := os.FileMode(0o644)
	if info, statErr := root.Lstat(clean); statErr == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("workspace file %q is not a regular file", relPath)
		}
		perm = info.Mode().Perm()
	}
	tmpName := fmt.Sprintf(".waza-proc-%d-%d.tmp", os.Getpid(), processWorkspaceWriteSeq.Add(1))
	tmpPath := tmpName
	if dir != "." {
		tmpPath = filepath.Join(dir, tmpName)
	}
	f, err := root.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpPath)
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpPath)
		return err
	}
	if err := root.Rename(tmpPath, clean); err != nil {
		_ = root.Remove(tmpPath)
		return err
	}
	return nil
}

func validateWorkspaceRelPath(relPath string) (string, error) {
	if relPath == "" || filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, `\`) {
		return "", fmt.Errorf("invalid workspace file path %q", relPath)
	}
	for _, seg := range strings.FieldsFunc(relPath, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", fmt.Errorf("invalid workspace file path %q", relPath)
		}
	}
	clean := filepath.Clean(filepath.FromSlash(relPath))
	if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid workspace file path %q", relPath)
	}
	return clean, nil
}

func resolveProcessToolCalls(sdkEvents []copilot.SessionEvent, rawEvents []processEvent, explicit []processToolCall) ([]models.ToolCall, error) {
	if err := validateToolEventPairing(sdkEvents); err != nil {
		return nil, err
	}
	derived := models.FilterToolCalls(sdkEvents)
	rawStarts := rawToolStartArgs(rawEvents)
	if len(rawStarts) == len(derived) {
		for i := range derived {
			derived[i].Arguments = toToolCallArgs(rawStarts[i])
		}
	}
	if len(explicit) == 0 {
		return derived, nil
	}
	if len(rawStarts) == 0 {
		// Aggregate-only toolCalls: events were synthesized directly from explicit,
		// so preserve full raw arguments (including non-string fields like path arrays).
		if hasRawToolEvent(rawEvents) {
			return nil, fmt.Errorf("process execute result has inconsistent toolCalls (%d) vs tool events (0)", len(explicit))
		}
		if len(derived) == len(explicit) {
			for i := range derived {
				derived[i].Arguments = toToolCallArgs(explicit[i].Arguments)
			}
			return derived, nil
		}
		return convertProcessToolCalls(explicit), nil
	}
	if len(explicit) != len(derived) {
		return nil, fmt.Errorf("process execute result has inconsistent toolCalls (%d) vs tool events (%d)", len(explicit), len(derived))
	}
	for i := range derived {
		if explicit[i].Name != derived[i].Name || explicit[i].Success != derived[i].Success || !rawToolArgsEqual(explicit[i].Arguments, rawStarts[i]) {
			return nil, fmt.Errorf("process execute result toolCalls[%d] (%s, success=%t) does not match tool events (%s, success=%t)",
				i, explicit[i].Name, explicit[i].Success, derived[i].Name, derived[i].Success)
		}
	}
	return derived, nil
}

func rawToolStartArgs(raw []processEvent) []map[string]any {
	var out []map[string]any
	for _, ev := range raw {
		if ev.Kind == "tool_execution_start" {
			out = append(out, ev.Arguments)
		}
	}
	return out
}

func hasRawToolEvent(raw []processEvent) bool {
	for _, ev := range raw {
		if ev.Kind == "tool_execution_start" || ev.Kind == "tool_execution_complete" {
			return true
		}
	}
	return false
}

func rawToolArgsEqual(a, b map[string]any) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func validateRawProcessEvents(raw []processEvent) error {
	seen := make(map[string]bool)
	for i, ev := range raw {
		if !validProcessEventKinds[ev.Kind] {
			return fmt.Errorf("process execute result events[%d] has unsupported kind %q", i, ev.Kind)
		}
		if ev.Kind == "skill_invoked" && strings.TrimSpace(ev.Name) == "" {
			return fmt.Errorf("process execute result events[%d] skill_invoked is missing required name", i)
		}
		if ev.Kind != "tool_execution_start" || ev.ToolCallID == "" {
			continue
		}
		if seen[ev.ToolCallID] {
			return fmt.Errorf("process execute result contains duplicate tool_execution_start toolCallId %q", ev.ToolCallID)
		}
		seen[ev.ToolCallID] = true
	}
	return nil
}

func validateToolEventPairing(sdkEvents []copilot.SessionEvent) error {
	started := make(map[string]bool)
	var startedOrder []string
	completed := make(map[string]bool)
	for _, ev := range sdkEvents {
		if start, ok := copilotevents.ToolStart(ev); ok {
			if strings.TrimSpace(start.ToolName) == "" {
				return fmt.Errorf("process execute result contains tool_execution_start toolCallId %q without a toolName", start.ToolCallID)
			}
			if start.ToolCallID == "" {
				continue
			}
			if started[start.ToolCallID] {
				return fmt.Errorf("process execute result contains duplicate tool_execution_start toolCallId %q", start.ToolCallID)
			}
			started[start.ToolCallID] = true
			startedOrder = append(startedOrder, start.ToolCallID)
			continue
		}
		if complete, ok := copilotevents.ToolComplete(ev); ok {
			if !started[complete.ToolCallID] {
				return fmt.Errorf("process execute result contains unmatched tool_execution_complete toolCallId %q without a preceding tool_execution_start", complete.ToolCallID)
			}
			if completed[complete.ToolCallID] {
				return fmt.Errorf("process execute result contains duplicate tool_execution_complete toolCallId %q", complete.ToolCallID)
			}
			completed[complete.ToolCallID] = true
		}
	}
	for _, id := range startedOrder {
		if !completed[id] {
			return fmt.Errorf("process execute result contains dangling tool_execution_start toolCallId %q without a matching tool_execution_complete", id)
		}
	}
	return nil
}

func resolveProcessSkillInvocations(sdkEvents []copilot.SessionEvent, explicit []processSkillInvocation) ([]SkillInvocation, error) {
	derived := extractSkillInvocationsFromEvents(sdkEvents)
	converted := convertProcessSkillInvocations(explicit)
	if len(converted) == 0 {
		return derived, nil
	}
	if len(derived) == 0 {
		return converted, nil
	}
	if len(converted) != len(derived) {
		return nil, fmt.Errorf("process execute result has inconsistent skillInvocations (%d) vs skill_invoked events (%d)", len(converted), len(derived))
	}
	for i := range derived {
		if converted[i].Name != derived[i].Name {
			return nil, fmt.Errorf("process execute result skillInvocations[%d] (%q) does not match skill_invoked event (%q)",
				i, converted[i].Name, derived[i].Name)
		}
	}
	return converted, nil
}

func extractSkillInvocationsFromEvents(sdkEvents []copilot.SessionEvent) []SkillInvocation {
	var out []SkillInvocation
	for _, ev := range sdkEvents {
		if data, ok := copilotevents.SkillInvoked(ev); ok {
			out = append(out, SkillInvocation{Name: data.Name, Path: data.Path})
		}
	}
	return out
}

func convertProcessToolCalls(raw []processToolCall) []models.ToolCall {
	out := make([]models.ToolCall, 0, len(raw))
	for _, tc := range raw {
		out = append(out, models.ToolCall{
			Name:      tc.Name,
			Arguments: toToolCallArgs(tc.Arguments),
			Success:   tc.Success,
		})
	}
	return out
}

func convertProcessSkillInvocations(raw []processSkillInvocation) []SkillInvocation {
	out := make([]SkillInvocation, 0, len(raw))
	for _, si := range raw {
		out = append(out, SkillInvocation(si))
	}
	return out
}

func toToolCallArgs(raw map[string]any) models.ToolCallArgs {
	var args models.ToolCallArgs
	if len(raw) == 0 {
		return args
	}
	extra := make(map[string]any)
	for k, v := range raw {
		if assignKnownToolArg(&args, k, v) {
			continue
		}
		extra[k] = v
	}
	if len(extra) > 0 {
		args.Extra = extra
	}
	return args
}

func assignKnownToolArg(args *models.ToolCallArgs, key string, val any) bool {
	s, ok := val.(string)
	if !ok {
		return false
	}
	switch key {
	case "path":
		args.Path = s
	case "file_text":
		args.FileText = s
	case "command":
		args.Command = s
	case "description":
		args.Description = s
	case "skill":
		args.Skill = s
	default:
		return false
	}
	return true
}

type pendingAutoToolCall struct {
	id   string
	name string
}

type autoToolIDTracker struct {
	nextID     func() string
	local      int
	bySupplied map[string]string
	pending    []pendingAutoToolCall
}

func (t *autoToolIDTracker) allocID() string {
	if t.nextID != nil {
		return t.nextID()
	}
	t.local++
	return "proc-tc-" + strconv.Itoa(t.local)
}

func (t *autoToolIDTracker) remapSupplied(suppliedID string) string {
	if t.bySupplied == nil {
		t.bySupplied = make(map[string]string)
	}
	if mapped, ok := t.bySupplied[suppliedID]; ok {
		return mapped
	}
	mapped := t.allocID()
	t.bySupplied[suppliedID] = mapped
	return mapped
}

func (t *autoToolIDTracker) start(suppliedID, toolName string) string {
	if suppliedID != "" {
		return t.remapSupplied(suppliedID)
	}
	id := t.allocID()
	t.pending = append(t.pending, pendingAutoToolCall{id: id, name: toolName})
	return id
}

func (t *autoToolIDTracker) complete(suppliedID, toolName string) string {
	if suppliedID != "" {
		return t.remapSupplied(suppliedID)
	}
	if len(t.pending) == 0 {
		return t.allocID()
	}
	idx := -1
	if toolName == "" {
		idx = 0
	} else {
		for i, p := range t.pending {
			if p.name == toolName {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return t.allocID()
	}
	id := t.pending[idx].id
	t.pending = append(t.pending[:idx], t.pending[idx+1:]...)
	return id
}

func (p *ProcessEngine) nextToolCallID() string {
	return "proc-tc-" + strconv.FormatInt(p.toolCallSeq.Add(1), 10)
}

func (p *ProcessEngine) nextMessageID() string {
	return "proc-msg-" + strconv.FormatInt(p.msgSeq.Add(1), 10)
}

func (p *ProcessEngine) buildTurnEvents(
	userMessage, finalOutput, modelID string,
	raw []processEvent,
	explicitTools []processToolCall,
	explicitSkills []processSkillInvocation,
) []agentevent.Event {
	return convertProcessEventsWithAggregates(
		userMessage, finalOutput, modelID, raw, explicitTools, explicitSkills,
		p.nextToolCallID, p.nextMessageID,
	)
}

func convertProcessEvents(userMessage, finalOutput, modelID string, raw []processEvent) []agentevent.Event {
	return convertProcessEventsWithAggregates(userMessage, finalOutput, modelID, raw, nil, nil, nil, nil)
}

type processEventPresence struct {
	user      bool
	assistant bool
	tool      bool
	skill     bool
}

func (p *processEventPresence) record(kind string) {
	switch kind {
	case "user_message":
		p.user = true
	case "assistant_message":
		p.assistant = true
	case "tool_execution_start", "tool_execution_complete":
		p.tool = true
	case "skill_invoked":
		p.skill = true
	}
}

func convertProcessEventsWithAggregates(
	userMessage, finalOutput, modelID string,
	raw []processEvent,
	explicitTools []processToolCall,
	explicitSkills []processSkillInvocation,
	nextToolID func() string,
	nextMsgID func() string,
) []agentevent.Event {
	var modelPtr *string
	if modelID != "" {
		m := modelID
		modelPtr = &m
	}
	tracker := autoToolIDTracker{nextID: nextToolID}
	allocMsgID := func(fallbackIndex int) string {
		if nextMsgID != nil {
			return nextMsgID()
		}
		return "proc-msg-" + strconv.Itoa(fallbackIndex+1)
	}

	var out []agentevent.Event
	var seen processEventPresence
	for i, ev := range raw {
		wrapped, ok := wrapProcessEvent(i, ev, modelPtr, &tracker, allocMsgID)
		if !ok {
			continue
		}
		seen.record(ev.Kind)
		out = append(out, wrapped)
	}

	if !seen.tool && len(explicitTools) > 0 {
		out = insertBeforeAssistant(out, synthesizeToolEvents(explicitTools, modelPtr, &tracker))
	}
	if !seen.skill && len(explicitSkills) > 0 {
		out = insertBeforeAssistant(out, synthesizeSkillEvents(explicitSkills, modelPtr))
	}
	return ensureConversationEndpoints(out, seen, userMessage, finalOutput, modelPtr, allocMsgID)
}

func ensureConversationEndpoints(
	out []agentevent.Event,
	seen processEventPresence,
	userMessage, finalOutput string,
	modelPtr *string,
	allocMsgID func(int) string,
) []agentevent.Event {
	if !seen.user && userMessage != "" {
		userEv := copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.UserMessageData{Content: userMessage},
		})
		out = append([]agentevent.Event{userEv}, out...)
	}
	if !seen.assistant {
		out = append(out, copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.AssistantMessageData{
				MessageID: allocMsgID(len(out)),
				Content:   finalOutput,
				Model:     modelPtr,
			},
		}))
	}
	return out
}

func synthesizeToolEvents(calls []processToolCall, modelPtr *string, tracker *autoToolIDTracker) []agentevent.Event {
	out := make([]agentevent.Event, 0, len(calls)*2)
	for _, tc := range calls {
		callID := tracker.allocID()
		out = append(out,
			copilotevents.WrapSDKEvent(copilot.SessionEvent{
				Data: &copilot.ToolExecutionStartData{
					ToolCallID: callID,
					ToolName:   tc.Name,
					Arguments:  tc.Arguments,
					Model:      modelPtr,
				},
			}),
			copilotevents.WrapSDKEvent(copilot.SessionEvent{
				Data: &copilot.ToolExecutionCompleteData{
					ToolCallID: callID,
					Success:    tc.Success,
					Model:      modelPtr,
				},
			}),
		)
	}
	return out
}

func synthesizeSkillEvents(skills []processSkillInvocation, modelPtr *string) []agentevent.Event {
	out := make([]agentevent.Event, 0, len(skills))
	for _, si := range skills {
		out = append(out, copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.SkillInvokedData{
				Name:  si.Name,
				Path:  si.Path,
				Model: modelPtr,
			},
		}))
	}
	return out
}

func insertBeforeAssistant(events, extra []agentevent.Event) []agentevent.Event {
	if len(extra) == 0 {
		return events
	}
	for i, ev := range events {
		if ev.Kind() == agentevent.KindAssistantMessage {
			out := make([]agentevent.Event, 0, len(events)+len(extra))
			out = append(out, events[:i]...)
			out = append(out, extra...)
			out = append(out, events[i:]...)
			return out
		}
	}
	return append(events, extra...)
}

func wrapProcessEvent(
	index int,
	ev processEvent,
	defaultModel *string,
	tracker *autoToolIDTracker,
	allocMsgID func(int) string,
) (agentevent.Event, bool) {
	evModel := defaultModel
	if ev.Model != "" {
		m := ev.Model
		evModel = &m
	}
	switch ev.Kind {
	case "user_message":
		return copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.UserMessageData{Content: ev.Content},
		}), true
	case "assistant_message":
		return copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.AssistantMessageData{
				MessageID: allocMsgID(index),
				Content:   ev.Content,
				Model:     evModel,
			},
		}), true
	case "assistant_reasoning":
		return copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.AssistantReasoningData{Content: ev.Content},
		}), true
	case "tool_execution_start":
		callID := tracker.start(ev.ToolCallID, ev.ToolName)
		return copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.ToolExecutionStartData{
				ToolCallID: callID,
				ToolName:   ev.ToolName,
				Arguments:  ev.Arguments,
				Model:      evModel,
			},
		}), true
	case "tool_execution_complete":
		callID := tracker.complete(ev.ToolCallID, ev.ToolName)
		ok := false
		if ev.Success != nil {
			ok = *ev.Success
		}
		if strings.TrimSpace(ev.Error) != "" {
			ok = false
		}
		data := &copilot.ToolExecutionCompleteData{
			ToolCallID: callID,
			Success:    ok,
			Model:      evModel,
		}
		if ev.Result != nil {
			data.Result = &copilot.ToolExecutionCompleteResult{Content: *ev.Result}
		}
		if ev.Error != "" {
			data.Error = &copilot.ToolExecutionCompleteError{Message: ev.Error}
		}
		return copilotevents.WrapSDKEvent(copilot.SessionEvent{Data: data}), true
	case "skill_invoked":
		return copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.SkillInvokedData{
				Name:  ev.Name,
				Path:  ev.Path,
				Model: evModel,
			},
		}), true
	default:
		return agentevent.Event{}, false
	}
}
