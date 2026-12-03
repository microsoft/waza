// Package harbor exports self-contained Harbor tasks and runs their filesystem verifiers.
package harbor

import (
	"encoding/json"
	"fmt"

	"github.com/microsoft/waza/internal/models"
	"gopkg.in/yaml.v3"
)

const MetadataFile = "waza-export.json"
const SchemaVersion = 1

// Metadata is shared by the dataset manifest and each task's manifest.
// Grader objects use eval YAML field names, not models' saved-result JSON names.
type Metadata struct {
	SchemaVersion      int              `json:"schema_version"`
	SourceEval         string           `json:"source_eval"`
	Skill              string           `json:"skill"`
	EvalYAML           string           `json:"eval_yaml"`
	TaskID             string           `json:"task_id,omitempty"`
	SourceTask         string           `json:"source_task,omitempty"`
	TaskYAML           string           `json:"task_yaml,omitempty"`
	Tasks              []string         `json:"tasks,omitempty"`
	OutputFile         string           `json:"output_file,omitempty"`
	FilesystemPrograms bool             `json:"filesystem_programs,omitempty"`
	Graders            []map[string]any `json:"graders"`
	DeferredGraders    []DeferredGrader `json:"deferred_graders"`
}

type DeferredGrader struct {
	Grader map[string]any `json:"grader"`
	Reason string         `json:"reason"`
}

func graderObject(g models.GraderConfig) (map[string]any, error) {
	data, err := yaml.Marshal(g)
	if err != nil {
		return nil, err
	}
	var object map[string]any
	err = yaml.Unmarshal(data, &object)
	return object, err
}

func decodeGraders(objects []map[string]any) ([]models.GraderConfig, error) {
	data, err := yaml.Marshal(objects)
	if err != nil {
		return nil, err
	}
	var configs []models.GraderConfig
	if err := yaml.Unmarshal(data, &configs); err != nil {
		return nil, fmt.Errorf("decoding exported graders: %w", err)
	}
	return configs, nil
}

func encodeMetadata(m Metadata) ([]byte, error) {
	data, err := json.MarshalIndent(m, "", "  ")
	return append(data, '\n'), err
}
