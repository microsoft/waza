package execution

import (
	"bufio"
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

	mtx          sync.Mutex
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	reader       *bufio.Reader
	nextID       atomic.Int64
	initCalled   atomic.Bool
	shutDown     bool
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

type processExecuteParams struct {
	Message         string         `json:"message"`
	ModelID         string         `json:"modelId,omitempty"`
	ReasoningEffort string         `json:"reasoningEffort,omitempty"`
	SessionID       string         `json:"sessionId,omitempty"`
	WorkspaceDir    string         `json:"workspaceDir,omitempty"`
	SkillName       string         `json:"skillName,omitempty"`
	SkillPaths      []string       `json:"skillPaths,omitempty"`
	NoSkills        bool           `json:"noSkills,omitempty"`
	TaskName        string         `json:"taskName,omitempty"`
	TaskDescription string         `json:"taskDescription,omitempty"`
	Context         map[string]any `json:"context,omitempty"`
	TimeoutSeconds  int            `json:"timeoutSeconds,omitempty"`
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
	FinalOutput       string                   `json:"finalOutput"`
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

// Initialize starts the configured subprocess and completes the JSON-RPC
// initialize handshake.
func (p *ProcessEngine) Initialize(ctx context.Context) error {
	p.mtx.Lock()
	defer p.mtx.Unlock()

	if p.initCalled.Load() {
		return nil
	}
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

	p.cmd = cmd
	p.stdin = stdin
	p.reader = bufio.NewReaderSize(stdout, 64*1024)

	var initRes processInitializeResult
	if err := p.callLocked(ctx, "initialize", processInitializeParams{
		ProtocolVersion: processProtocolVersion,
		ModelID:         p.modelID,
	}, &initRes, nil); err != nil {
		p.killLocked()
		return fmt.Errorf("initializing process engine %q: %w", p.cfg.Command, err)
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

	p.mtx.Lock()
	defer p.mtx.Unlock()

	if p.shutDown {
		return nil, fmt.Errorf("process engine has already shut down")
	}

	start := time.Now()
	workspaceDir, err := p.prepareWorkspaceLocked(ctx, req)
	if err != nil {
		return nil, err
	}
	if _, err := ResolveWorkDir(workspaceDir, req.WorkDir); err != nil {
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
	if err := p.callLocked(ctx, "execute", processExecuteParams{
		Message:         req.Message,
		ModelID:         modelID,
		ReasoningEffort: req.ReasoningEffort,
		SessionID:       req.SessionID,
		WorkspaceDir:    workspaceDir,
		SkillName:       req.SkillName,
		SkillPaths:      req.SkillPaths,
		NoSkills:        req.NoSkills,
		TaskName:        req.TaskName,
		TaskDescription: req.TaskDescription,
		Context:         req.Context,
		TimeoutSeconds:  remainingTimeoutSeconds(ctx),
	}, &res, p.userInputCallback(req)); err != nil {
		return nil, fmt.Errorf("process engine execute: %w", err)
	}

	if err := writeProcessWorkspaceFiles(workspaceDir, res.WorkspaceFiles, res.WorkspaceFilesB64); err != nil {
		return nil, fmt.Errorf("writing process workspace files: %w", err)
	}

	return p.buildExecuteResponseLocked(req, workspaceDir, modelID, start, userInputRejectionMark, &res), nil
}

func (p *ProcessEngine) prepareWorkspaceLocked(ctx context.Context, req *ExecutionRequest) (string, error) {
	if req.WorkspaceDir != "" {
		return req.WorkspaceDir, nil
	}
	tmpDir, err := os.MkdirTemp("", "waza-process-*")
	if err != nil {
		return "", fmt.Errorf("failed to create process workspace: %w", err)
	}
	p.workspaces = append(p.workspaces, tmpDir)
	if err := setupWorkspaceResources(tmpDir, req.Resources); err != nil {
		return "", fmt.Errorf("failed to setup process workspace resources: %w", err)
	}
	gitRes, err := CloneGitResources(ctx, req.GitResources, tmpDir)
	if err != nil {
		return "", fmt.Errorf("failed to materialize process git resources: %w", err)
	}
	p.gitResources = append(p.gitResources, gitRes...)
	return tmpDir, nil
}

func (p *ProcessEngine) buildExecuteResponseLocked(
	req *ExecutionRequest,
	workspaceDir, modelID string,
	start time.Time,
	userInputRejectionMark int,
	res *processExecuteResult,
) *ExecutionResponse {
	sessionID := res.SessionID
	if sessionID == "" {
		sessionID = req.SessionID
	}
	if sessionID == "" {
		sessionID = fmt.Sprintf("process-session-%d", time.Now().UnixNano())
	}

	reportedModel := res.ModelID
	if reportedModel == "" {
		reportedModel = modelID
	}

	success := true
	if res.Success != nil {
		success = *res.Success
	} else if res.ErrorMsg != "" {
		success = false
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

	var usage *models.UsageStats
	if res.Usage != nil {
		usage = &models.UsageStats{
			InputTokens:  res.Usage.InputTokens,
			OutputTokens: res.Usage.OutputTokens,
			Turns:        res.Usage.Turns,
		}
		p.usageBySess[sessionID] = usage
	}

	resp := &ExecutionResponse{
		FinalOutput:        res.FinalOutput,
		Events:             convertProcessEvents(req.Message, res.FinalOutput, reportedModel, res.Events),
		ModelID:            reportedModel,
		SkillInvocations:   convertProcessSkillInvocations(res.SkillInvocations),
		DurationMs:         durationMs,
		ToolCalls:          convertProcessToolCalls(res.ToolCalls),
		ErrorMsg:           res.ErrorMsg,
		Success:            success,
		ExecutionSucceeded: success,
		WorkspaceDir:       workspaceDir,
		WorkspaceFiles:     workspaceFiles,
		JudgeFiles:         judgeFiles,
		UserInputRequests:  req.UserInput.Records(),
		SessionID:          sessionID,
		Usage:              usage,
	}
	if rejected := req.UserInput.rejectionsSince(userInputRejectionMark); rejected != nil {
		resp.ExecutionSucceeded = false
		if resp.Success {
			resp.Success = false
			resp.ErrorMsg = rejected.Error()
		}
	}
	if workspaceCaptureErr != nil {
		resp.Success = false
		resp.WorkspaceCaptureError = workspaceCaptureErr.Error()
		resp.WorkspaceCaptureCause = workspaceCaptureErr
	}
	return resp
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
	defer p.mtx.Unlock()

	if p.shutDown {
		return nil
	}
	p.shutDown = true

	if p.cmd != nil && p.initCalled.Load() {
		shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = p.callLocked(shutCtx, "shutdown", map[string]any{}, nil, nil)
		cancel()
	}
	p.killLocked()

	for _, gr := range p.gitResources {
		if err := gr.Cleanup(ctx); err != nil {
			slog.Warn("failed to cleanup process git resource", "error", err)
		}
	}
	p.gitResources = nil

	if !p.keepWorkspace {
		for _, dir := range p.workspaces {
			if err := os.RemoveAll(dir); err != nil {
				slog.Warn("failed to remove process workspace", "dir", dir, "error", err)
			}
		}
		p.workspaces = nil
	}
	return nil
}

// SessionUsage returns the last reported usage statistics for sessionID.
func (p *ProcessEngine) SessionUsage(sessionID string) *models.UsageStats {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	return p.usageBySess[sessionID]
}

func (p *ProcessEngine) callLocked(
	ctx context.Context,
	method string,
	params any,
	out any,
	onUserInput func(json.RawMessage) (any, *rpcError),
) error {
	if p.stdin == nil || p.reader == nil {
		return errors.New("process engine is not running")
	}
	id := p.nextID.Add(1)
	if err := p.writeJSONLineLocked(rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}); err != nil {
		return fmt.Errorf("write %s request: %w", method, err)
	}

	for {
		line, err := p.readLineWithContextLocked(ctx)
		if err != nil {
			return fmt.Errorf("read %s response: %w", method, err)
		}
		var env rpcEnvelope
		if err := json.Unmarshal(line, &env); err != nil {
			return fmt.Errorf("decode %s message: %w", method, err)
		}
		if env.Method != "" {
			if err := p.handleIncomingRequestLocked(&env, onUserInput); err != nil {
				return fmt.Errorf("handle %s callback %q: %w", method, env.Method, err)
			}
			continue
		}
		return decodeRPCResult(method, id, &env, out)
	}
}

func (p *ProcessEngine) handleIncomingRequestLocked(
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
	return p.writeJSONLineLocked(rpcOutboundResponse{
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
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("decode %s result: %w", method, err)
		}
	}
	return nil
}

func (p *ProcessEngine) writeJSONLineLocked(msg any) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	_, err = p.stdin.Write(payload)
	return err
}

func (p *ProcessEngine) readLineWithContextLocked(ctx context.Context) ([]byte, error) {
	type lineResult struct {
		line []byte
		err  error
	}
	reader := p.reader
	ch := make(chan lineResult, 1)
	go func() {
		line, err := readBoundedLine(reader, processMaxLineBytes)
		ch <- lineResult{line: line, err: err}
	}()

	select {
	case <-ctx.Done():
		p.killLocked()
		<-ch
		return nil, ctx.Err()
	case res := <-ch:
		return res.line, res.err
	}
}

func (p *ProcessEngine) killLocked() {
	if p.stdin != nil {
		_ = p.stdin.Close()
		p.stdin = nil
	}
	if p.cmd != nil && p.cmd.Process != nil {
		done := make(chan error, 1)
		go func(c *exec.Cmd) { done <- c.Wait() }(p.cmd)
		select {
		case <-done:
		case <-time.After(1 * time.Second):
			_ = p.cmd.Process.Kill()
			<-done
		}
		p.cmd = nil
	}
	p.reader = nil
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
		out = append(out, SkillInvocation{Name: si.Name, Path: si.Path})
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

func convertProcessEvents(userMessage, finalOutput, modelID string, raw []processEvent) []agentevent.Event {
	var modelPtr *string
	if modelID != "" {
		m := modelID
		modelPtr = &m
	}
	if len(raw) == 0 {
		return synthesizeMinimalProcessEvents(userMessage, finalOutput, modelPtr)
	}
	out := make([]agentevent.Event, 0, len(raw))
	for i, ev := range raw {
		if wrapped, ok := wrapProcessEvent(i, ev, modelPtr); ok {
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

func wrapProcessEvent(index int, ev processEvent, defaultModel *string) (agentevent.Event, bool) {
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
			callID = "proc-tc-" + strconv.Itoa(index+1)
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
			callID = "proc-tc-" + strconv.Itoa(index+1)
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
