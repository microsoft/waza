package commandmock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/microsoft/waza/internal/faultsequence"
	"github.com/microsoft/waza/internal/models"
)

type storedConfig struct {
	Workspace string       `json:"workspace"`
	LogDir    string       `json:"log_dir"`
	CreatedAt time.Time    `json:"created_at"`
	Mocks     []storedMock `json:"mocks"`
}

type storedMock struct {
	Name         string           `json:"name"`
	ExpectCalls  *int             `json:"expect_calls,omitempty"`
	Responses    []storedResponse `json:"responses"`
	NativeConfig json.RawMessage  `json:"native_config,omitempty"`
}

type storedResponse struct {
	Args        []string          `json:"args,omitempty"`
	ArgsRegex   []string          `json:"args_regex,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
	WorkDir     string            `json:"workdir,omitempty"`
	HasWorkDir  bool              `json:"has_workdir,omitempty"`
	Stdout      []byte            `json:"stdout,omitempty"`
	Stderr      string            `json:"stderr,omitempty"`
	ExitCode    int               `json:"exit_code"`
	Sequence    []storedResponse  `json:"sequence,omitempty"`
	SequenceDir string            `json:"sequence_dir,omitempty"`
	DelayMS     int64             `json:"delay_ms,omitempty"`
}

type invocationRecord struct {
	RecordedAt time.Time                `json:"recorded_at"`
	Invocation models.CommandInvocation `json:"invocation"`
	Started    bool                     `json:"started,omitempty"`
	// Sequence is the session-wide call order; absent in historical records.
	Sequence *int `json:"sequence,omitempty"`
}

// Session owns the temporary configuration and invocation history for a task.
// Invocations and Close may run concurrently. Stop command processes before
// Close: this lock protects inspection, not external invocation writers.
type Session struct {
	mu        sync.RWMutex
	id        string
	dir       string
	logDir    string
	workspace string
	mocks     []models.CommandMockConfig
	closed    bool
	native    map[string]bool
}

// NewSession validates and materializes task-scoped mock config outside the
// workspace so fixtures and credentials are not captured in workspace snapshots.
func NewSession(workspace string, mocks []models.CommandMockConfig, baseDir string) (*Session, error) {
	return NewNativeSession(context.Background(), workspace, mocks, baseDir, nil)
}

// NewNativeSession optionally prepares opaque task-private configuration after
// the task directory exists, but before baseline responses are materialized.
// A nil preparation preserves NewSession's legacy configuration and behavior.
func NewNativeSession(ctx context.Context, workspace string, mocks []models.CommandMockConfig, baseDir string, prepare NativePrepare) (_ *Session, resultErr error) {
	if err := models.ValidateCommandMocks(mocks); err != nil {
		return nil, err
	}
	root, shimDir, err := runtimePaths()
	if err != nil {
		return nil, err
	}
	workspace, err = filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("resolving command-mock workspace: %w", err)
	}
	if baseDir == "" {
		baseDir = "."
	}
	baseDir, err = filepath.Abs(baseDir)
	if err != nil {
		return nil, fmt.Errorf("resolving command-mock fixture directory: %w", err)
	}

	sessionRoot := filepath.Join(root, "sessions")
	dir, err := os.MkdirTemp(sessionRoot, "task-*")
	if err != nil {
		return nil, fmt.Errorf("creating command-mock task directory: %w", err)
	}
	defer func() {
		if resultErr != nil {
			if err := os.RemoveAll(dir); err != nil {
				resultErr = errors.Join(resultErr, fmt.Errorf("removing command-mock task data: %w", err))
			}
		}
	}()
	native := make(map[string]bool)
	stored := make([]storedMock, 0, len(mocks))
	for mockIndex, mock := range mocks {
		if err := ensureShim(mock.Name, shimDir); err != nil {
			return nil, err
		}
		item := storedMock{Name: mock.Name, ExpectCalls: mock.ExpectCalls}
		if prepare != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			baselineJSON, err := json.Marshal(mock)
			if err != nil {
				return nil, fmt.Errorf("encoding typed command mock %q: %w", mock.Name, err)
			}
			item.NativeConfig, err = prepare(ctx, NativePrepareRequest{StateDir: dir, Workspace: workspace, Mock: baselineJSON})
			if err != nil {
				return nil, fmt.Errorf("preparing command mock %q: %w", mock.Name, err)
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if item.NativeConfig != nil {
				if !json.Valid(item.NativeConfig) {
					return nil, fmt.Errorf("preparing command mock %q: invalid private JSON", mock.Name)
				}
				native[mock.Name] = true
				stored = append(stored, item)
				continue
			}
		}
		for responseIndex, response := range mock.Responses {
			workDir := ""
			if response.WorkDir != "" {
				workDir = filepath.ToSlash(filepath.Clean(response.WorkDir))
			}
			stored := storedResponse{
				Args:        response.Args,
				ArgsRegex:   response.ArgsRegex,
				Environment: response.Environment,
				WorkDir:     workDir,
				HasWorkDir:  response.WorkDir != "",
				ExitCode:    response.ExitCode,
			}
			if len(response.Sequence) > 0 {
				stored.SequenceDir = filepath.Join(dir, "sequences", fmt.Sprintf("mock-%04d-response-%04d", mockIndex, responseIndex))
				if err := os.MkdirAll(stored.SequenceDir, 0700); err != nil {
					return nil, fmt.Errorf("creating command-mock sequence state: %w", err)
				}
				for _, step := range response.Sequence {
					output, err := responseOutput(models.CommandMockResponse{Stdout: step.Stdout, Fixture: step.Fixture}, baseDir)
					if err != nil {
						return nil, fmt.Errorf("command mock %q sequence fixture: %w", mock.Name, err)
					}
					stored.Sequence = append(stored.Sequence, storedResponse{
						Stdout: output, Stderr: step.Stderr, ExitCode: step.ExitCode, DelayMS: step.DelayMS,
					})
				}
			} else {
				output, err := responseOutput(response, baseDir)
				if err != nil {
					return nil, fmt.Errorf("command mock %q response fixture: %w", mock.Name, err)
				}
				stored.Stdout = output
				stored.Stderr = response.Stderr
				stored.ExitCode = response.ExitCode
			}
			item.Responses = append(item.Responses, stored)
		}
		stored = append(stored, item)
	}

	if len(native) != 0 {
		if err := os.Mkdir(filepath.Join(dir, "attempts"), 0700); err != nil {
			return nil, fmt.Errorf("creating command-mock attempt directory: %w", err)
		}
	}
	logDir, err := createHistoryDirectories(dir)
	if err != nil {
		return nil, err
	}
	config := storedConfig{
		Workspace: workspace,
		LogDir:    logDir,
		CreatedAt: time.Now().UTC(),
		Mocks:     stored,
	}
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("encoding command-mock config: %w", err)
	}
	configFile, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return nil, fmt.Errorf("writing command-mock config: %w", err)
	}
	configPath := configFile.Name()
	if err := errors.Join(writeNative(configFile, data), configFile.Close()); err != nil {
		return nil, fmt.Errorf("writing command-mock config: %w", err)
	}
	if err := os.Rename(configPath, filepath.Join(dir, "config.json")); err != nil {
		return nil, fmt.Errorf("writing command-mock config: %w", err)
	}
	return &Session{id: filepath.Base(dir), dir: dir, logDir: logDir, workspace: workspace, mocks: mocks, native: native}, nil
}

// ID returns the opaque task identifier passed to command-mock shims.
func (s *Session) ID() string {
	if s == nil {
		return ""
	}
	return s.id
}

func responseOutput(response models.CommandMockResponse, baseDir string) ([]byte, error) {
	if response.Fixture != "" {
		fixture := filepath.Join(baseDir, filepath.FromSlash(response.Fixture))
		data, err := os.ReadFile(fixture)
		if err != nil {
			return nil, err
		}
		return data, nil
	}
	if response.Stdout == nil {
		return nil, nil
	}
	if text, ok := response.Stdout.(string); ok {
		return []byte(text), nil
	}
	data, err := json.Marshal(response.Stdout)
	if err != nil {
		return nil, fmt.Errorf("encoding stdout as JSON: %w", err)
	}
	return data, nil
}

// Invocations returns sanitized invocation records in chronological order.
// Legacy records reflect selection, not stream delivery. Close checks private
// native capture integrity; this legacy accessor cannot report capture errors
// but omits corrupt or unmatched native receipts.
func (s *Session) Invocations() []models.CommandInvocation {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil
	}
	if len(s.native) != 0 {
		invocations, _, _ := s.nativeCapture()
		return invocations
	}
	invocations, err := s.readInvocations()
	if err != nil {
		slog.Error("reading command-mock invocation history", "error", err)
	}
	return invocations
}

func (s *Session) readInvocations() ([]models.CommandInvocation, error) {
	entries, err := os.ReadDir(s.logDir)
	if err != nil {
		return nil, fmt.Errorf("reading command-mock history: %w", err)
	}
	var records []invocationRecord
	var captureErr error
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		record, err := readInvocationRecord(filepath.Join(s.logDir, entry.Name()))
		if err != nil {
			captureErr = errors.Join(captureErr, err)
			continue
		}
		records = append(records, record)
	}
	sortInvocationRecords(records)
	invocations := make([]models.CommandInvocation, len(records))
	for i, record := range records {
		invocations[i] = record.Invocation
	}
	return invocations, captureErr
}

func readInvocationRecord(path string) (invocationRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return invocationRecord{}, fmt.Errorf("reading command-mock invocation: %w", err)
	}
	var record invocationRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return record, fmt.Errorf("decoding command-mock invocation: %w", err)
	}
	// Historical private records defaulted an omitted exit code to zero.
	if !record.Started && record.Invocation.ExitCode == nil {
		record.Invocation.ExitCode = new(0)
	}
	completed, err := os.ReadFile(path + ".completed")
	if errors.Is(err, os.ErrNotExist) {
		return record, nil
	}
	if err != nil {
		return record, fmt.Errorf("reading completed command-mock invocation: %w", err)
	}
	var final invocationRecord
	if err := json.Unmarshal(completed, &final); err != nil {
		return record, fmt.Errorf("decoding completed command-mock invocation: %w", err)
	}
	if final.Invocation.ExitCode == nil {
		return record, fmt.Errorf("completed command-mock invocation is missing its exit code")
	}
	return final, nil
}

// Close removes task-private configuration and verifies exact call counts.
func (s *Session) Close() ([]models.CommandInvocation, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var invocations []models.CommandInvocation
	var expectationErr error
	var attempts map[string]int
	if len(s.native) != 0 && !s.closed {
		invocations, attempts, expectationErr = s.nativeCapture()
	} else if !s.closed {
		invocations, expectationErr = s.readInvocations()
	}
	for _, mock := range s.mocks {
		if mock.ExpectCalls == nil {
			continue
		}
		count := 0
		for _, invocation := range invocations {
			if strings.EqualFold(invocation.Command, mock.Name) {
				count++
			}
		}
		if s.native[mock.Name] {
			if attempts == nil {
				// Lost attempt data cannot support an exact-count assertion.
				continue
			}
			count = attempts[mock.Name]
		}
		if count != *mock.ExpectCalls {
			expectationErr = errors.Join(expectationErr, fmt.Errorf("command mock %q expected %d call(s), got %d", mock.Name, *mock.ExpectCalls, count))
			break
		}
	}
	if !s.closed {
		s.closed = true
		if err := os.RemoveAll(s.dir); err != nil {
			expectationErr = errors.Join(expectationErr, fmt.Errorf("removing command-mock task data: %w", err))
		}
	}
	return invocations, expectationErr
}

type invocationResult struct {
	Stdout        []byte
	Stderr        string
	ExitCode      int
	ResponseIndex int
	PassThrough   bool
}

// Invoke chooses the first matching response for the task session. The cwd
// fallback supports callers without an explicit session ID.
func Invoke(root, sessionID, name string, args []string, cwd string) (invocationResult, error) {
	return InvokeContext(context.Background(), root, sessionID, name, args, cwd)
}

func InvokeContext(ctx context.Context, root, sessionID, name string, args []string, cwd string) (invocationResult, error) {
	if err := ctx.Err(); err != nil {
		return invocationResult{}, err
	}
	config, mock, err := findMock(root, sessionID, name, cwd)
	if err != nil {
		return invocationResult{}, err
	}
	if mock == nil {
		return invocationResult{PassThrough: true}, nil
	}
	if mock.NativeConfig != nil {
		return invocationResult{}, fmt.Errorf("command mock %q requires a private native dispatcher", name)
	}
	for i, response := range mock.Responses {
		matched, err := responseMatches(response, args, cwd, config.Workspace)
		if err != nil {
			return invocationResult{}, err
		}
		if !matched {
			continue
		}
		if len(response.Sequence) > 0 {
			attemptPath, attempt, err := startInvocation(config.LogDir, name, args, i)
			if err != nil {
				return invocationResult{}, err
			}
			return runStartedSequence(ctx, response, attemptPath, attempt)
		}
		result := invocationResult{
			Stdout:        response.Stdout,
			Stderr:        response.Stderr,
			ExitCode:      response.ExitCode,
			ResponseIndex: i,
		}
		if err := recordInvocation(config.LogDir, name, args, result.ExitCode, i); err != nil {
			return invocationResult{}, err
		}
		return result, nil
	}
	env := os.Environ()
	message := fmt.Sprintf("waza command mock: no matching response for executable %q with arguments %q in working directory %q; add a command_mocks.responses fixture for this CLI invocation",
		name, sanitizeArgs(args, env), sanitizeArgs([]string{cwd}, env)[0])
	if err := recordInvocation(config.LogDir, name, args, 127, -1); err != nil {
		return invocationResult{}, err
	}
	return invocationResult{Stderr: message + "\n", ExitCode: 127, ResponseIndex: -1}, nil
}

func runStartedSequence(ctx context.Context, response storedResponse, path string, attempt invocationRecord) (invocationResult, error) {
	responseIndex := attempt.Invocation.ResponseIndex
	complete := func(result invocationResult) (invocationResult, error) {
		attempt.Invocation.ExitCode = new(result.ExitCode)
		data, err := json.Marshal(attempt)
		if err != nil {
			return invocationResult{}, fmt.Errorf("encoding completed command-mock invocation: %w", err)
		}
		if err := publishNativeReceipt(filepath.Dir(path), filepath.Base(path)+".completed", data); err != nil {
			return invocationResult{}, fmt.Errorf("recording completed command-mock invocation: %w", err)
		}
		return result, nil
	}
	// Admission is irreversible once its start record is published. Request
	// cancellation must not skip reservation and replay this step on a retry.
	index, err := faultsequence.Reserve(context.WithoutCancel(ctx), response.SequenceDir, len(response.Sequence))
	if err != nil {
		if errors.Is(err, faultsequence.ErrExhausted) {
			message := fmt.Sprintf("waza command mock: response sequence exhausted for executable %q; define enough sequence steps for expected calls", attempt.Invocation.Command)
			return complete(invocationResult{Stderr: message + "\n", ExitCode: 127, ResponseIndex: responseIndex})
		}
		return invocationResult{}, err
	}
	step := response.Sequence[index]
	if err := faultsequence.Delay(ctx, step.DelayMS); err != nil {
		exitCode := 130
		if errors.Is(err, context.DeadlineExceeded) {
			exitCode = 124
		}
		result, completeErr := complete(invocationResult{ExitCode: exitCode, ResponseIndex: responseIndex})
		return result, errors.Join(err, completeErr)
	}
	return complete(invocationResult{
		Stdout: step.Stdout, Stderr: step.Stderr, ExitCode: step.ExitCode, ResponseIndex: responseIndex,
	})
}

func findMock(root, sessionID, name, cwd string) (storedConfig, *storedMock, error) {
	if sessionID != "" {
		if !strings.HasPrefix(sessionID, "task-") || filepath.Base(sessionID) != sessionID {
			return storedConfig{}, nil, fmt.Errorf("invalid command-mock session")
		}
		config, err := readStoredConfig(filepath.Join(root, "sessions", sessionID, "config.json"))
		if err != nil {
			return storedConfig{}, nil, err
		}
		return config, findStoredMock(config.Mocks, name), nil
	}

	sessions, err := os.ReadDir(filepath.Join(root, "sessions"))
	if err != nil {
		return storedConfig{}, nil, err
	}
	absCWD, err := filepath.Abs(cwd)
	if err != nil {
		return storedConfig{}, nil, fmt.Errorf("resolving command-mock working directory: %w", err)
	}
	var selected storedConfig
	var selectedMock *storedMock
	for _, session := range sessions {
		if !session.IsDir() {
			continue
		}
		path := filepath.Join(root, "sessions", session.Name(), "config.json")
		config, err := readStoredConfig(path)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(config.Workspace, absCWD)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		mock := findStoredMock(config.Mocks, name)
		if mock != nil && (selectedMock == nil || config.CreatedAt.After(selected.CreatedAt)) {
			selected = config
			selectedMock = mock
		}
	}
	return selected, selectedMock, nil
}

func readStoredConfig(path string) (storedConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return storedConfig{}, fmt.Errorf("reading command-mock config: %w", err)
	}
	var config storedConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return storedConfig{}, fmt.Errorf("reading command-mock config: %w", err)
	}
	return config, nil
}

func findStoredMock(mocks []storedMock, name string) *storedMock {
	for i := range mocks {
		if sameCommand(mocks[i].Name, name) {
			return &mocks[i]
		}
	}
	return nil
}

func sameCommand(left, right string) bool {
	if os.PathSeparator == '\\' {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func responseMatches(response storedResponse, args []string, cwd, workspace string) (bool, error) {
	if response.Args != nil {
		if len(response.Args) != len(args) {
			return false, nil
		}
		for i := range args {
			if response.Args[i] != args[i] {
				return false, nil
			}
		}
	} else {
		if len(response.ArgsRegex) != len(args) {
			return false, nil
		}
		for i, pattern := range response.ArgsRegex {
			re, err := regexp.Compile("^(?:" + pattern + ")$")
			if err != nil {
				return false, fmt.Errorf("invalid command-mock regex: %w", err)
			}
			if !re.MatchString(args[i]) {
				return false, nil
			}
		}
	}
	for key, expected := range response.Environment {
		if actual, ok := os.LookupEnv(key); !ok || actual != expected {
			return false, nil
		}
	}
	if response.HasWorkDir {
		rel, err := filepath.Rel(workspace, cwd)
		if err != nil || filepath.ToSlash(filepath.Clean(rel)) != response.WorkDir {
			return false, nil //nolint:nilerr // an unrelatable working directory is a non-match, not an error
		}
	}
	return true, nil
}

func startInvocation(logDir, name string, args []string, responseIndex int) (string, invocationRecord, error) {
	invocation := models.CommandInvocation{
		Command:       name,
		Args:          sanitizeArgs(args, os.Environ()),
		ResponseIndex: responseIndex,
	}
	record, err := newInvocationRecord(logDir, invocation)
	if err != nil {
		return "", record, err
	}
	record.Started = true
	path, err := writeInvocation(logDir, record)
	return path, record, err
}

func recordInvocation(logDir, name string, args []string, exitCode, responseIndex int) error {
	record, err := newInvocationRecord(logDir, models.CommandInvocation{
		Command: name, Args: sanitizeArgs(args, os.Environ()), ExitCode: new(exitCode), ResponseIndex: responseIndex,
	})
	if err != nil {
		return err
	}
	_, err = writeInvocation(logDir, record)
	return err
}

// invocationClock stamps records; tests freeze it to force timestamp ties.
var invocationClock = time.Now

// newInvocationRecord stamps a record with the next session-wide call sequence.
// Coarse wall clocks, as on Windows, tie back-to-back calls, so RecordedAt
// alone cannot order records written by concurrent shim processes.
func newInvocationRecord(logDir string, invocation models.CommandInvocation) (invocationRecord, error) {
	sequence, err := reserveCallSequence(callOrderDir(logDir))
	if err != nil {
		return invocationRecord{}, fmt.Errorf("ordering command-mock invocation: %w", err)
	}
	return invocationRecord{RecordedAt: invocationClock().UTC(), Invocation: invocation, Sequence: &sequence}, nil
}

func callOrderDir(logDir string) string { return filepath.Join(filepath.Dir(logDir), "call-order") }

func createHistoryDirectories(dir string) (string, error) {
	logDir := filepath.Join(dir, "calls")
	if err := os.Mkdir(logDir, 0700); err != nil {
		return "", fmt.Errorf("creating command-mock history directory: %w", err)
	}
	if err := os.Mkdir(callOrderDir(logDir), 0700); err != nil {
		return "", fmt.Errorf("creating command-mock call order directory: %w", err)
	}
	return logDir, nil
}

// reserveCallSequence exclusively creates the first absent marker. Markers are
// never removed and each creator targets an index whose predecessor exists, so
// markers stay dense and the first absent index is found by binary search.
func reserveCallSequence(dir string) (int, error) {
	exists := func(index int) (bool, error) {
		_, err := os.Lstat(filepath.Join(dir, strconv.Itoa(index)))
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return err == nil, err
	}
	low, high := 0, 1
	for {
		present, err := exists(high - 1)
		if err != nil {
			return 0, err
		}
		if !present {
			break
		}
		low, high = high, high*2
	}
	for low < high {
		mid := low + (high-low)/2
		present, err := exists(mid)
		if err != nil {
			return 0, err
		}
		if present {
			low = mid + 1
		} else {
			high = mid
		}
	}
	for index := low; ; index++ {
		file, err := os.OpenFile(filepath.Join(dir, strconv.Itoa(index)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		return index, file.Close()
	}
}

// sortInvocationRecords orders sequenced records by call sequence after any
// historical unsequenced records, which keep their timestamp order.
func sortInvocationRecords(records []invocationRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i].Sequence, records[j].Sequence
		if (a == nil) != (b == nil) {
			return a == nil
		}
		if a != nil {
			return *a < *b
		}
		return records[i].RecordedAt.Before(records[j].RecordedAt)
	})
}

func writeInvocation(logDir string, record invocationRecord) (_ string, resultErr error) {
	data, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(logDir, ".call-*")
	if err != nil {
		return "", fmt.Errorf("recording command-mock invocation: %w", err)
	}
	defer func() {
		if err := os.Remove(file.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			resultErr = errors.Join(resultErr, fmt.Errorf("removing unpublished command-mock invocation: %w", err))
		}
	}()
	if err := errors.Join(writeNative(file, data), file.Close()); err != nil {
		return "", fmt.Errorf("recording command-mock invocation: %w", err)
	}
	path := file.Name() + ".json"
	if err := os.Rename(file.Name(), path); err != nil {
		return "", fmt.Errorf("publishing command-mock invocation: %w", err)
	}
	return path, nil
}
