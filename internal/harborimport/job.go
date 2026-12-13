// Package harborimport converts Harbor job directories into waza results.
//
// Harbor runs agents against exported waza tasks in sandboxes and writes a job
// directory containing a job lock, per-trial results, verifier rewards and
// ATIF agent trajectories. This package reads that output without contacting
// Harbor, re-runs only the transcript-dependent waza graders host-side, and
// assembles a standard [models.EvaluationOutcome].
package harborimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/rootedfile"
)

const (
	maxJSONBytes      = 64 << 20
	lockFileName      = "lock.json"
	resultFileName    = "result.json"
	trajectoryRelPath = "agent/trajectory.json"
)

// harborTime accepts Harbor's RFC 3339 trial timestamps and the zone-less
// timestamps Harbor writes for job-level results (interpreted as UTC).
type harborTime struct{ time.Time }

func (t *harborTime) UnmarshalJSON(data []byte) error {
	var raw *string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil || *raw == "" {
		t.Time = time.Time{}
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if parsed, err := time.Parse(layout, *raw); err == nil {
			t.Time = parsed.UTC()
			return nil
		}
	}
	return fmt.Errorf("unrecognized timestamp %q", *raw)
}

type timing struct {
	StartedAt  harborTime `json:"started_at"`
	FinishedAt harborTime `json:"finished_at"`
}

func (t *timing) durationMs() (int64, bool) {
	// Identical timestamps indicate placeholder timing, not a measured run.
	if t == nil || t.StartedAt.IsZero() || t.FinishedAt.IsZero() || !t.FinishedAt.After(t.StartedAt.Time) {
		return 0, false
	}
	return t.FinishedAt.Sub(t.StartedAt.Time).Milliseconds(), true
}

type jobLock struct {
	SchemaVersion int `json:"schema_version"`
	Harbor        struct {
		Version string `json:"version"`
	} `json:"harbor"`
	Trials []trialLock `json:"trials"`
}

type skillLock struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type trialLock struct {
	Task struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
		Path   string `json:"path"`
	} `json:"task"`
	Agent struct {
		Name string `json:"name"`
	} `json:"agent"`
	Skills      []skillLock `json:"skills"`
	Environment struct {
		Type string `json:"type"`
	} `json:"environment"`
}

type jobResult struct {
	ID         string     `json:"id"`
	StartedAt  harborTime `json:"started_at"`
	FinishedAt harborTime `json:"finished_at"`
	// NTotalTrials is the number of trials Harbor planned for the job.
	NTotalTrials *int `json:"n_total_trials"`
}

type agentResult struct {
	NInputTokens  *int     `json:"n_input_tokens"`
	NCacheTokens  *int     `json:"n_cache_tokens"`
	NOutputTokens *int     `json:"n_output_tokens"`
	CostUSD       *float64 `json:"cost_usd"`
}

type verifierResult struct {
	Rewards map[string]float64 `json:"rewards"`
}

// exceptionInfo deliberately omits exception_message: Harbor messages can
// contain provider responses or credentials and are never imported.
type exceptionInfo struct {
	ExceptionType string `json:"exception_type"`
}

type modelInfo struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
}

type agentInfo struct {
	Name      string     `json:"name"`
	Version   string     `json:"version"`
	ModelInfo *modelInfo `json:"model_info"`
}

type trialConfig struct {
	JobID string `json:"job_id"`
	Agent struct {
		Name      string `json:"name"`
		ModelName string `json:"model_name"`
	} `json:"agent"`
	Environment struct {
		Type string `json:"type"`
	} `json:"environment"`
}

type trialResult struct {
	TaskName       string          `json:"task_name"`
	TrialName      string          `json:"trial_name"`
	Config         trialConfig     `json:"config"`
	AgentInfo      *agentInfo      `json:"agent_info"`
	AgentResult    *agentResult    `json:"agent_result"`
	VerifierResult *verifierResult `json:"verifier_result"`
	ExceptionInfo  *exceptionInfo  `json:"exception_info"`
	StartedAt      harborTime      `json:"started_at"`
	AgentExecution *timing         `json:"agent_execution"`
	StepResults    []stepResult    `json:"step_results"`

	// trajectoryModel is the ATIF agent.model_name, used when Harbor ran the
	// agent's default model and left model_name null.
	trajectoryModel string
}

// stepResult is one step of a Harbor multi-step trial. Harbor records agent
// usage, timing, rewards and handled exceptions per step and leaves the
// trial-level agent_result/agent_execution unset; the trial-level
// verifier_result is Harbor's own selection under the task's reward strategy.
type stepResult struct {
	StepName       string          `json:"step_name"`
	AgentResult    *agentResult    `json:"agent_result"`
	VerifierResult *verifierResult `json:"verifier_result"`
	ExceptionInfo  *exceptionInfo  `json:"exception_info"`
	AgentExecution *timing         `json:"agent_execution"`
}

func (r *trialResult) multiStep() bool { return r.StepResults != nil }

// totalAgentResult returns the trial's agent usage. Multi-step trials sum the
// per-step values; a field is reported only when every step recorded it, so
// a missing step can never be under-counted as a smaller total.
func (r *trialResult) totalAgentResult() *agentResult {
	if r.AgentResult != nil || !r.multiStep() {
		return r.AgentResult
	}
	if len(r.StepResults) == 0 {
		return nil
	}
	total := &agentResult{}
	sumInt := func(dst **int, get func(*agentResult) *int) {
		sum := 0
		for _, s := range r.StepResults {
			if s.AgentResult == nil || get(s.AgentResult) == nil {
				return
			}
			sum += *get(s.AgentResult)
		}
		*dst = &sum
	}
	sumInt(&total.NInputTokens, func(a *agentResult) *int { return a.NInputTokens })
	sumInt(&total.NCacheTokens, func(a *agentResult) *int { return a.NCacheTokens })
	sumInt(&total.NOutputTokens, func(a *agentResult) *int { return a.NOutputTokens })
	cost := 0.0
	for _, s := range r.StepResults {
		if s.AgentResult == nil || s.AgentResult.CostUSD == nil {
			return total
		}
		cost += *s.AgentResult.CostUSD
	}
	total.CostUSD = &cost
	return total
}

// agentDurationMs returns agent execution time; multi-step trials sum step
// durations and report none unless every step was timed.
func (r *trialResult) agentDurationMs() (int64, bool) {
	if r.AgentExecution != nil || !r.multiStep() {
		return r.AgentExecution.durationMs()
	}
	if len(r.StepResults) == 0 {
		return 0, false
	}
	var total int64
	for _, s := range r.StepResults {
		d, ok := s.AgentExecution.durationMs()
		if !ok {
			return 0, false
		}
		total += d
	}
	return total, true
}

// exceptions lists the trial exception first, then step exceptions in order.
func (r *trialResult) exceptions() []exceptionInfo {
	var out []exceptionInfo
	if r.ExceptionInfo != nil {
		out = append(out, *r.ExceptionInfo)
	}
	for _, s := range r.StepResults {
		if s.ExceptionInfo != nil {
			out = append(out, *s.ExceptionInfo)
		}
	}
	return out
}

// model returns the most specific model identifier Harbor recorded.
func (r *trialResult) model() string {
	if r.Config.Agent.ModelName != "" {
		return r.Config.Agent.ModelName
	}
	if r.AgentInfo != nil && r.AgentInfo.ModelInfo != nil && r.AgentInfo.ModelInfo.Name != "" {
		if r.AgentInfo.ModelInfo.Provider != "" && !strings.Contains(r.AgentInfo.ModelInfo.Name, "/") {
			return r.AgentInfo.ModelInfo.Provider + "/" + r.AgentInfo.ModelInfo.Name
		}
		return r.AgentInfo.ModelInfo.Name
	}
	return r.trajectoryModel
}

func (r *trialResult) agentName() string {
	if r.AgentInfo != nil && r.AgentInfo.Name != "" {
		return r.AgentInfo.Name
	}
	return r.Config.Agent.Name
}

func (r *trialResult) agentVersion() string {
	if r.AgentInfo != nil {
		return r.AgentInfo.Version
	}
	return ""
}

// trial is one discovered Harbor trial directory.
type trial struct {
	root   *os.Root
	dir    string // relative to root
	result trialResult
	lock   *trialLock
}

func (t *trial) sandbox() string {
	if t.result.Config.Environment.Type != "" {
		return t.result.Config.Environment.Type
	}
	if t.lock != nil {
		return t.lock.Environment.Type
	}
	return ""
}

// readRegularFile reads name inside root, refusing a symlinked final file and
// oversized input. The os.Root confines every path component to root, so a
// symlinked directory inside a crafted job cannot redirect reads elsewhere;
// symlinked ancestors above root (such as macOS /var) are unaffected.
func readRegularFile(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", filepath.Base(name))
	}
	// Open nonblocking so a FIFO swapped in after the Lstat cannot hang the
	// import, then require the opened descriptor to be the same regular file.
	// On Windows rootedfile.Open is a stat precheck, not an atomic guarantee.
	f, err := rootedfile.Open(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only handle; Stat and reads report their own errors
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%s: changed while opening", filepath.Base(name))
	}
	data, err := io.ReadAll(io.LimitReader(f, maxJSONBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxJSONBytes {
		return nil, fmt.Errorf("%s: exceeds %d bytes", filepath.Base(name), maxJSONBytes)
	}
	return data, nil
}

func readJSONFile(root *os.Root, name string, v any) error {
	data, err := readRegularFile(root, name)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return nil
}

// loadJob reads the job lock/result and discovers trial directories. Trials
// are direct subdirectories whose result.json names a trial; each trial's dir
// is relative to root.
func loadJob(root *os.Root) (*jobLock, *jobResult, []trial, error) {
	var lock jobLock
	if err := readJSONFile(root, lockFileName, &lock); err != nil {
		return nil, nil, nil, fmt.Errorf("reading Harbor job lock: %w", err)
	}
	var result jobResult
	if err := readJSONFile(root, resultFileName, &result); err != nil {
		return nil, nil, nil, fmt.Errorf("reading Harbor job result: %w", err)
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, nil, nil, err
	}
	var trials []trial
	identities := map[[2]string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		dir := entry.Name()
		var tr trialResult
		if err := readJSONFile(root, filepath.Join(dir, resultFileName), &tr); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, nil, nil, fmt.Errorf("trial %s: %w", entry.Name(), err)
		}
		if tr.TrialName == "" {
			continue
		}
		if tr.TaskName == "" {
			return nil, nil, nil, fmt.Errorf("trial %s: result.json has no task_name", entry.Name())
		}
		// Harbor writes each trial to <job>/<trial_name>. A copied or renamed
		// directory must not count as another attempt of the same task.
		if tr.TrialName != dir {
			return nil, nil, nil, fmt.Errorf("trial directory %s does not match its result trial_name", dir)
		}
		identity := [2]string{tr.TaskName, tr.TrialName}
		if identities[identity] {
			return nil, nil, nil, fmt.Errorf("trial %s appears more than once", tr.TrialName)
		}
		identities[identity] = true
		t := trial{root: root, dir: dir, result: tr}
		var own trialLock
		if err := readJSONFile(root, filepath.Join(dir, lockFileName), &own); err == nil {
			t.lock = &own
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil, fmt.Errorf("trial %s: %w", entry.Name(), err)
		}
		if t.lock == nil {
			for i := range lock.Trials {
				if lock.Trials[i].Task.Name == tr.TaskName {
					t.lock = &lock.Trials[i]
					break
				}
			}
		}
		trials = append(trials, t)
	}
	if len(trials) == 0 {
		return nil, nil, nil, errors.New("no Harbor trials found in the job directory")
	}
	sort.SliceStable(trials, func(i, j int) bool {
		a, b := trials[i].result, trials[j].result
		if !a.StartedAt.Equal(b.StartedAt.Time) {
			return a.StartedAt.Before(b.StartedAt.Time)
		}
		return a.TrialName < b.TrialName
	})
	return &lock, &result, trials, nil
}
