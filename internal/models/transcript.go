package models

import (
	"encoding/json"
	"time"
)

// TaskTranscript is the per-task JSON file written to the transcript directory.
// A task with one run keeps that run's data in the top-level fields. A task
// with several runs records each run in Trials and omits the per-run
// top-level keys, which could only hold one trial's data.
type TaskTranscript struct {
	TaskID      string                   `json:"task_id"`
	TaskName    string                   `json:"task_name"`
	Status      Status                   `json:"status"`
	StartedAt   time.Time                `json:"started_at"`
	CompletedAt time.Time                `json:"completed_at"`
	DurationMs  int64                    `json:"duration_ms"`
	Prompt      string                   `json:"prompt"`
	FinalOutput string                   `json:"final_output"`
	Transcript  []TranscriptEvent        `json:"transcript"`
	Validations map[string]GraderResults `json:"validations,omitempty"`
	Session     SessionDigest            `json:"session"`
	ErrorMsg    string                   `json:"error_msg,omitempty"`
	Trials      []TrialTranscript        `json:"trials,omitempty"`
}

// TrialTranscript is one run of a multi-trial task transcript.
type TrialTranscript struct {
	RunNumber           int                      `json:"run_number"`
	Attempts            int                      `json:"attempts"`
	Prompt              *string                  `json:"prompt,omitempty"`
	Status              Status                   `json:"status"`
	DurationMs          int64                    `json:"duration_ms"`
	DurationUnavailable bool                     `json:"duration_unavailable,omitempty"`
	FinalOutput         string                   `json:"final_output"`
	Transcript          []TranscriptEvent        `json:"transcript"`
	Validations         map[string]GraderResults `json:"validations,omitempty"`
	PartialValidations  map[string]GraderResults `json:"partial_validations,omitempty"`
	Session             SessionDigest            `json:"session"`
	ErrorMsg            string                   `json:"error_msg,omitempty"`
}

type multiTrialTaskTranscript struct {
	TaskID      string            `json:"task_id"`
	TaskName    string            `json:"task_name"`
	Status      Status            `json:"status"`
	StartedAt   time.Time         `json:"started_at"`
	CompletedAt time.Time         `json:"completed_at"`
	DurationMs  int64             `json:"duration_ms"`
	Prompt      string            `json:"prompt"`
	Trials      []TrialTranscript `json:"trials"`
}

// MarshalJSON writes only task-level fields beside Trials when trials are present.
func (t TaskTranscript) MarshalJSON() ([]byte, error) {
	if len(t.Trials) == 0 {
		type legacy TaskTranscript
		return json.Marshal(legacy(t))
	}
	return json.Marshal(multiTrialTaskTranscript{
		TaskID:      t.TaskID,
		TaskName:    t.TaskName,
		Status:      t.Status,
		StartedAt:   t.StartedAt,
		CompletedAt: t.CompletedAt,
		DurationMs:  t.DurationMs,
		Prompt:      t.Prompt,
		Trials:      t.Trials,
	})
}
