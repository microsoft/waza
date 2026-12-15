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
)

const (
	processProtocolVersion = "0.1"
	processMaxLineBytes    = 16 * 1024 * 1024 // 16 MiB per JSON-RPC message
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

// ProcessEngine executes agent turns by delegating to an external subprocess
// over newline-delimited JSON-RPC 2.0 on stdin/stdout.
type ProcessEngine struct {
	modelID       string
	cfg           models.ProcessConfig
	keepWorkspace bool

	turnSem chan struct{}

	procMu sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Reader

	mtx                sync.Mutex
	liveSessions       map[string]bool
	terminatedSessions map[string]bool
	nextID             atomic.Int64
	initCalled         atomic.Bool
	shutDown           bool
	workspaces         []string
	gitResources       []GitResource
	usageBySess        map[string]*models.UsageStats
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
		modelID:            modelID,
		cfg:                copyCfg,
		turnSem:            make(chan struct{}, 1),
		liveSessions:       make(map[string]bool),
		terminatedSessions: make(map[string]bool),
		usageBySess:        make(map[string]*models.UsageStats),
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
	Message         string                   `json:"message"`
	ModelID         string                   `json:"modelId,omitempty"`
	ReasoningEffort string                   `json:"reasoningEffort,omitempty"`
	SessionID       string                   `json:"sessionId,omitempty"`
	WorkspaceDir    string                   `json:"workspaceDir,omitempty"`
	WorkDir         string                   `json:"workDir,omitempty"`
	SkillName       string                   `json:"skillName,omitempty"`
	SkillPaths      []string                 `json:"skillPaths,omitempty"`
	AgentPaths      []string                 `json:"agentPaths,omitempty"`
	Instructions    []processInstructionFile `json:"instructions,omitempty"`
	NoSkills        bool                     `json:"noSkills,omitempty"`
	TaskName        string                   `json:"taskName,omitempty"`
	TaskDescription string                   `json:"taskDescription,omitempty"`
	Context         map[string]any           `json:"context,omitempty"`
	TimeoutSeconds  int                      `json:"timeoutSeconds,omitempty"`
}

type processUserInputParams struct {
	Question      string   `json:"question"`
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
	Result     string         `json:"result,omitempty"`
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
	InputTokens  int     `json:"inputTokens,omitempty"`
	OutputTokens int     `json:"outputTokens,omitempty"`
	Turns        int     `json:"turns,omitempty"`
	CostUSD      float64 `json:"costUsd,omitempty"`
}

type processExecuteResult struct {
	SessionID         string                   `json:"sessionId,omitempty"`
	FinalOutput       *string                  `json:"finalOutput"`
	ModelID           string                   `json:"modelId,omitempty"`
	Success           *bool                    `json:"success,omitempty"`
	ErrorMsg          string                   `json:"errorMsg,omitempty"`
	DurationMs        int64                    `json:"durationMs,omitempty"`
	Events            []processEvent           `json:"events,omitempty"`
	ToolCalls         []processToolCall        `json:"toolCalls,omitempty"`
	SkillInvocations  []processSkillInvocation `json:"skillInvocations,omitempty"`
	WorkspaceFiles    map[string]string        `json:"workspaceFiles,omitempty"`
	WorkspaceFilesB64 map[string]string        `json:"workspaceFilesBase64,omitempty"`
	Usage             *processUsage            `json:"usage,omitempty"`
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
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("starting process engine %q: %w", p.cfg.Command, err)
	}

	p.procMu.Lock()
	p.cmd = cmd
	p.stdin = stdin
	p.reader = bufio.NewReaderSize(stdout, 64*1024)
	p.procMu.Unlock()

	var initRes processInitializeResult
	if err := p.call(ctx, "initialize", processInitializeParams{
		ProtocolVersion: processProtocolVersion,
		ModelID:         p.modelID,
	}, &initRes, nil); err != nil {
		p.killProcess()
		return fmt.Errorf("initializing process engine %q: %w", p.cfg.Command, err)
	}
	return nil
}

func (p *ProcessEngine) ensureProcessForRequest(ctx context.Context, sessionID string) error {
	p.mtx.Lock()
	lost := sessionID != "" && p.terminatedSessions[sessionID]
	p.mtx.Unlock()
	if lost {
		return fmt.Errorf("cannot resume process session %q: subprocess was terminated", sessionID)
	}

	p.procMu.Lock()
	running := p.cmd != nil && p.stdin != nil && p.reader != nil
	p.procMu.Unlock()
	if running {
		return nil
	}
	if sessionID != "" {
		return fmt.Errorf("cannot resume process session %q: subprocess was terminated", sessionID)
	}
	return p.startProcess(ctx)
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
	if p.isShutDown() {
		return fmt.Errorf("process engine has already shut down")
	}
	if err := p.startProcess(ctx); err != nil {
		return err
	}
	p.initCalled.Store(true)
	return nil
}

// Execute runs one turn via the subprocess "execute" RPC, handling any
// incoming bidirectional "user_input" callbacks while the turn is in flight.
func (p *ProcessEngine) Execute(ctx context.Context, req *ExecutionRequest) (*ExecutionResponse, error) {
	if !p.initCalled.Load() {
		return nil, fmt.Errorf("engine was not initialized. Initialize needs to be called before Execute")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.acquireTurn(ctx); err != nil {
		return nil, err
	}
	defer p.releaseTurn()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.isShutDown() {
		return nil, fmt.Errorf("process engine has already shut down")
	}
	if err := p.ensureProcessForRequest(ctx, req.SessionID); err != nil {
		return nil, err
	}

	start := time.Now()
	workspaceDir, err := p.prepareWorkspace(ctx, req)
	if err != nil {
		return nil, err
	}
	workDir, err := ResolveWorkDir(workspaceDir, req.WorkDir)
	if err != nil {
		return nil, err
	}
	if activity := ActivityObserverFrom(ctx); activity != nil {
		activity.ModelTurnStarted()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	NotifyActorDispatch(ctx)
	NotifyActorStart(ctx)

	modelID := req.ModelID
	if modelID == "" {
		modelID = p.modelID
	}

	userInputRejectionMark := req.UserInput.rejectionCount()
	userInputCtx, cancelUserInput := context.WithCancel(ctx)
	releaseUserInput := req.UserInput.BindTurn(userInputCtx)
	defer func() {
		cancelUserInput()
		releaseUserInput()
	}()

	var res processExecuteResult
	if err := p.call(ctx, "execute", buildProcessExecuteParams(req, workspaceDir, workDir, modelID, ctx), &res, p.userInputCallback(req)); err != nil {
		return nil, fmt.Errorf("process engine execute: %w", err)
	}
	if res.FinalOutput == nil {
		return nil, fmt.Errorf("process engine execute: missing required finalOutput string")
	}

	if err := writeProcessWorkspaceFiles(workspaceDir, res.WorkspaceFiles, res.WorkspaceFilesB64); err != nil {
		return nil, fmt.Errorf("writing process workspace files: %w", err)
	}

	return p.buildExecuteResponse(req, workspaceDir, modelID, start, userInputRejectionMark, &res)
}

func buildProcessExecuteParams(req *ExecutionRequest, workspaceDir, workDir, modelID string, ctx context.Context) processExecuteParams {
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
	return processExecuteParams{
		Message:         req.Message,
		ModelID:         modelID,
		ReasoningEffort: req.ReasoningEffort,
		SessionID:       req.SessionID,
		WorkspaceDir:    workspaceDir,
		WorkDir:         workDir,
		SkillName:       req.SkillName,
		SkillPaths:      req.SkillPaths,
		AgentPaths:      req.AgentPaths,
		Instructions:    instructions,
		NoSkills:        req.NoSkills,
		TaskName:        req.TaskName,
		TaskDescription: req.TaskDescription,
		Context:         req.Context,
		TimeoutSeconds:  remainingTimeoutSeconds(ctx),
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
	req *ExecutionRequest,
	workspaceDir, modelID string,
	start time.Time,
	userInputRejectionMark int,
	res *processExecuteResult,
) (*ExecutionResponse, error) {
	finalOutput := *res.FinalOutput
	sessionID := resolveProcessSessionID(res.SessionID, req.SessionID)
	reportedModel := res.ModelID
	if reportedModel == "" {
		reportedModel = modelID
	}
	success, errorMsg := normalizeProcessOutcome(res.Success, res.ErrorMsg)

	events := convertProcessEvents(req.Message, finalOutput, reportedModel, res.Events)
	sdkEvents := copilotevents.ToSDK(events)
	toolCalls, err := resolveProcessToolCalls(sdkEvents, res.ToolCalls)
	if err != nil {
		return nil, err
	}
	skills, err := resolveProcessSkillInvocations(sdkEvents, res.SkillInvocations)
	if err != nil {
		return nil, err
	}

	var workspaceFiles map[string][]byte
	var workspaceCaptureErr error
	if !req.SkipWorkspaceCapture {
		workspaceFiles, workspaceCaptureErr = captureWorkspaceFiles(workspaceDir, req.WorkspaceCapturePaths)
	}
	var judgeFiles *models.JudgeFileCapture
	if req.CaptureJudgeFiles != nil && workspaceCaptureErr == nil {
		judgeFiles = req.CaptureJudgeFiles(workspaceDir)
	}

	durationMs := res.DurationMs
	if durationMs <= 0 {
		durationMs = time.Since(start).Milliseconds()
	}

	usage := p.recordSessionState(sessionID, res.Usage)
	resp := &ExecutionResponse{
		FinalOutput:        finalOutput,
		Events:             events,
		ModelID:            reportedModel,
		SkillInvocations:   skills,
		DurationMs:         durationMs,
		ToolCalls:          toolCalls,
		ErrorMsg:           errorMsg,
		Success:            success,
		ExecutionSucceeded: success,
		WorkspaceDir:       workspaceDir,
		WorkspaceFiles:     workspaceFiles,
		JudgeFiles:         judgeFiles,
		UserInputRequests:  req.UserInput.Records(),
		SessionID:          sessionID,
		Usage:              usage,
	}
	if !success && errorMsg != "" {
		resp.ExecutionCause = errors.New(errorMsg)
	}
	applyProcessResponseFailures(resp, req.UserInput.rejectionsSince(userInputRejectionMark), workspaceCaptureErr)
	return resp, nil
}

func resolveProcessSessionID(reported, requested string) string {
	if reported != "" {
		return reported
	}
	if requested != "" {
		return requested
	}
	return fmt.Sprintf("process-session-%d", time.Now().UnixNano())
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

func (p *ProcessEngine) recordSessionState(sessionID string, raw *processUsage) *models.UsageStats {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	p.liveSessions[sessionID] = true
	if raw == nil {
		return nil
	}
	usage := &models.UsageStats{
		InputTokens:  raw.InputTokens,
		OutputTokens: raw.OutputTokens,
		Turns:        raw.Turns,
	}
	p.usageBySess[sessionID] = usage
	return usage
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
		var params processUserInputParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid user_input params: %v", err)}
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
				Question:      params.Question,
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

// Shutdown sends a graceful shutdown RPC, terminates the subprocess, and
// cleans up any engine-owned workspaces and git resources.
func (p *ProcessEngine) Shutdown(ctx context.Context) error {
	p.mtx.Lock()
	if p.shutDown {
		p.mtx.Unlock()
		return nil
	}
	p.shutDown = true
	p.mtx.Unlock()

	graceful := false
	select {
	case p.turnSem <- struct{}{}:
		graceful = true
	default:
		// An active Execute holds turnSem; terminate the subprocess to unblock
		// it, then wait for it to release turnSem before removing workspaces.
		p.killProcess()
		p.turnSem <- struct{}{}
	}
	defer p.releaseTurn()

	if graceful && p.initCalled.Load() {
		shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = p.call(shutCtx, "shutdown", map[string]any{}, nil, nil)
		cancel()
	}
	p.killProcess()
	p.cleanupResources(ctx)
	return nil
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

// SessionUsage returns the last reported usage statistics for sessionID.
func (p *ProcessEngine) SessionUsage(sessionID string) *models.UsageStats {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	return p.usageBySess[sessionID]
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
	if err := p.writeJSONLineWithContext(ctx, stdin, rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}); err != nil {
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
			return fmt.Errorf("decode %s message: %w", method, err)
		}
		if env.Method != "" {
			if err := p.handleIncomingRequest(ctx, stdin, &env, onUserInput); err != nil {
				p.killProcess()
				return fmt.Errorf("handle %s callback %q: %w", method, env.Method, err)
			}
			continue
		}
		return decodeRPCResult(method, id, &env, out)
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

func decodeRPCResult(method string, expectedID int64, env *rpcEnvelope, out any) error {
	var respID int64
	if err := json.Unmarshal(env.ID, &respID); err != nil || respID != expectedID {
		return fmt.Errorf("mismatched JSON-RPC id for %s: got %s, want %d", method, strings.TrimSpace(string(env.ID)), expectedID)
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
	if err := json.Unmarshal(trimmed, out); err != nil {
		return fmt.Errorf("decode %s result: %w", method, err)
	}
	return nil
}

func (p *ProcessEngine) writeJSONLineWithContext(ctx context.Context, stdin io.WriteCloser, msg any) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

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

func (p *ProcessEngine) killProcess() {
	p.procMu.Lock()
	stdin := p.stdin
	cmd := p.cmd
	p.stdin = nil
	p.cmd = nil
	p.reader = nil
	p.procMu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		done := make(chan struct{})
		go func(c *exec.Cmd) {
			_ = c.Wait()
			close(done)
		}(cmd)
		select {
		case <-done:
		case <-time.After(1 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}

	p.mtx.Lock()
	for sid := range p.liveSessions {
		p.terminatedSessions[sid] = true
	}
	clear(p.liveSessions)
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
	nk := normKey(key)
	for _, r := range rules {
		if (r.exact != "" && nk == r.exact) || (r.prefix != "" && strings.HasPrefix(nk, r.prefix)) {
			return true
		}
	}
	return false
}

// buildProcessEnv constructs a minimal, isolated environment for the child
// process: safe OS baseline variables, host variables matching allowlist
// (exact name or trailing '*' prefix), and explicit overrides from cfg.Env.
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
		if !ok || k == "" || !processEnvKeyAllowed(k, caseInsensitive, normKey, rules) {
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

func writeProcessWorkspaceFiles(workspaceDir string, utf8Files map[string]string, b64Files map[string]string) error {
	if len(utf8Files) == 0 && len(b64Files) == 0 {
		return nil
	}
	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return fmt.Errorf("open workspace root: %w", err)
	}
	defer func() { _ = root.Close() }()

	writeOne := func(relPath string, data []byte) error {
		clean, err := validateWorkspaceRelPath(relPath)
		if err != nil {
			return err
		}
		if dir := filepath.Dir(clean); dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		return root.WriteFile(clean, data, 0o600)
	}

	for rel, content := range utf8Files {
		if err := writeOne(rel, []byte(content)); err != nil {
			return err
		}
	}
	for rel, encoded := range b64Files {
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return fmt.Errorf("decode base64 for %q: %w", rel, err)
		}
		if err := writeOne(rel, raw); err != nil {
			return err
		}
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

func resolveProcessToolCalls(sdkEvents []copilot.SessionEvent, explicit []processToolCall) ([]models.ToolCall, error) {
	derived := models.FilterToolCalls(sdkEvents)
	converted := convertProcessToolCalls(explicit)
	if len(converted) == 0 {
		return derived, nil
	}
	if len(derived) == 0 {
		return converted, nil
	}
	if len(converted) != len(derived) {
		return nil, fmt.Errorf("process execute result has inconsistent toolCalls (%d) vs tool events (%d)", len(converted), len(derived))
	}
	for i := range derived {
		if converted[i].Name != derived[i].Name || converted[i].Success != derived[i].Success {
			return nil, fmt.Errorf("process execute result toolCalls[%d] (%s, success=%t) does not match tool events (%s, success=%t)",
				i, converted[i].Name, converted[i].Success, derived[i].Name, derived[i].Success)
		}
	}
	return converted, nil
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
	seq     int
	pending []pendingAutoToolCall
}

func (t *autoToolIDTracker) start(toolName string) string {
	t.seq++
	id := "proc-tc-" + strconv.Itoa(t.seq)
	t.pending = append(t.pending, pendingAutoToolCall{id: id, name: toolName})
	return id
}

func (t *autoToolIDTracker) complete(toolName string) string {
	if len(t.pending) == 0 {
		t.seq++
		return "proc-tc-" + strconv.Itoa(t.seq)
	}
	idx := 0
	if toolName != "" {
		for i, p := range t.pending {
			if p.name == toolName {
				idx = i
				break
			}
		}
	}
	id := t.pending[idx].id
	t.pending = append(t.pending[:idx], t.pending[idx+1:]...)
	return id
}

func convertProcessEvents(userMessage, finalOutput, modelID string, raw []processEvent) []agentevent.Event {
	var modelPtr *string
	if modelID != "" {
		m := modelID
		modelPtr = &m
	}
	if len(raw) == 0 {
		return synthesizeMinimalProcessEvents(userMessage, finalOutput, modelPtr)
	}
	var tracker autoToolIDTracker
	out := make([]agentevent.Event, 0, len(raw))
	for i, ev := range raw {
		if wrapped, ok := wrapProcessEvent(i, ev, modelPtr, &tracker); ok {
			out = append(out, wrapped)
		}
	}
	return out
}

func synthesizeMinimalProcessEvents(userMessage, finalOutput string, modelPtr *string) []agentevent.Event {
	out := make([]agentevent.Event, 0, 2)
	if userMessage != "" {
		out = append(out, copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.UserMessageData{Content: userMessage},
		}))
	}
	if finalOutput != "" {
		out = append(out, copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.AssistantMessageData{Content: finalOutput, Model: modelPtr},
		}))
	}
	return out
}

func wrapProcessEvent(index int, ev processEvent, defaultModel *string, tracker *autoToolIDTracker) (agentevent.Event, bool) {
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
				MessageID: "proc-msg-" + strconv.Itoa(index+1),
				Content:   ev.Content,
				Model:     evModel,
			},
		}), true
	case "assistant_reasoning":
		return copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.AssistantReasoningData{Content: ev.Content},
		}), true
	case "tool_execution_start":
		callID := ev.ToolCallID
		if callID == "" {
			callID = tracker.start(ev.ToolName)
		}
		return copilotevents.WrapSDKEvent(copilot.SessionEvent{
			Data: &copilot.ToolExecutionStartData{
				ToolCallID: callID,
				ToolName:   ev.ToolName,
				Arguments:  ev.Arguments,
				Model:      evModel,
			},
		}), true
	case "tool_execution_complete":
		callID := ev.ToolCallID
		if callID == "" {
			callID = tracker.complete(ev.ToolName)
		}
		ok := true
		if ev.Success != nil {
			ok = *ev.Success
		}
		data := &copilot.ToolExecutionCompleteData{
			ToolCallID: callID,
			Success:    ok,
			Model:      evModel,
		}
		if ev.Result != "" {
			data.Result = &copilot.ToolExecutionCompleteResult{Content: ev.Result}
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
