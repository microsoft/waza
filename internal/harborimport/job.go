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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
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

type exceptionInfo struct {
	ExceptionType    string `json:"exception_type"`
	ExceptionMessage string `json:"exception_message"`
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
	StepResults    []any           `json:"step_results"`

	// trajectoryModel is the ATIF agent.model_name, used when Harbor ran the
	// agent's default model and left model_name null.
	trajectoryModel string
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
	dir    string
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

// readRegularFile reads a regular file, refusing symlinks and oversized input
// so a crafted job directory cannot redirect reads outside itself.
func readRegularFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck
	data, err := io.ReadAll(io.LimitReader(f, maxJSONBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxJSONBytes {
		return nil, fmt.Errorf("%s: exceeds %d bytes", filepath.Base(path), maxJSONBytes)
	}
	return data, nil
}

func readJSONFile(path string, v any) error {
	data, err := readRegularFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return nil
}

// loadJob reads the job lock/result and discovers trial directories. Trials
// are direct subdirectories whose result.json names a trial.
func loadJob(jobDir string) (*jobLock, *jobResult, []trial, error) {
	var lock jobLock
	if err := readJSONFile(filepath.Join(jobDir, lockFileName), &lock); err != nil {
		return nil, nil, nil, fmt.Errorf("reading Harbor job lock: %w", err)
	}
	var result jobResult
	if err := readJSONFile(filepath.Join(jobDir, resultFileName), &result); err != nil {
		return nil, nil, nil, fmt.Errorf("reading Harbor job result: %w", err)
	}
	entries, err := os.ReadDir(jobDir)
	if err != nil {
		return nil, nil, nil, err
	}
	var trials []trial
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		dir := filepath.Join(jobDir, entry.Name())
		var tr trialResult
		if err := readJSONFile(filepath.Join(dir, resultFileName), &tr); err != nil {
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
		t := trial{dir: dir, result: tr}
		var own trialLock
		if err := readJSONFile(filepath.Join(dir, lockFileName), &own); err == nil {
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
		return nil, nil, nil, fmt.Errorf("no Harbor trials found in %s", jobDir)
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
