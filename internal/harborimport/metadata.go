package harborimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"gopkg.in/yaml.v3"
)

const (
	exportMetadataFile    = "waza-export.json"
	exportSchemaVersion   = 1
	exportExpectationType = "expectations"
)

// exportMetadata mirrors the per-task waza-export.json written by
// `waza export harbor`. Grader objects use eval YAML field names.
type exportMetadata struct {
	SchemaVersion   int              `json:"schema_version"`
	SourceEval      string           `json:"source_eval"`
	Skill           string           `json:"skill"`
	TaskID          string           `json:"task_id"`
	TaskYAML        string           `json:"task_yaml"`
	Graders         []map[string]any `json:"graders"`
	DeferredGraders []struct {
		Grader map[string]any `json:"grader"`
		Reason string         `json:"reason"`
	} `json:"deferred_graders"`
}

// graderSpec is a configured grader plus whether the export assigned it to
// Harbor's verifier (so a missing reward is a verifier gap, not a host job).
type graderSpec struct {
	config   models.GraderConfig
	verifier bool
	// decodeErr marks a grader whose configuration could not be decoded
	// offline; it is reported as unsupported rather than silently dropped.
	decodeErr error
}

// taskGraders is everything needed to grade one Harbor task host-side.
type taskGraders struct {
	DisplayName string
	Golden      bool
	Graders     []graderSpec
	Expectation models.TaskExpectation
}

// graderSource resolves graders for a Harbor task name.
type graderSource struct {
	skill     string
	evalName  string
	judge     string
	tasks     map[string]*taskGraders
	datasetFn func(task string) (*taskGraders, string, error)
}

func (s *graderSource) lookup(task string) (*taskGraders, error) {
	if s == nil {
		return nil, nil
	}
	if tg, ok := s.tasks[task]; ok {
		return tg, nil
	}
	if s.datasetFn != nil {
		tg, skill, err := s.datasetFn(task)
		if err != nil || tg == nil {
			return nil, err
		}
		if s.skill == "" {
			s.skill = skill
		}
		s.tasks[task] = tg
		return tg, nil
	}
	return nil, nil
}

// loadEvalSource loads graders from the original eval.yaml and its tasks.
func loadEvalSource(evalPath string, spec *models.EvalSpec) (*graderSource, error) {
	if spec == nil {
		var err error
		spec, err = models.LoadEvalSpecOffline(evalPath)
		if err != nil {
			return nil, fmt.Errorf("loading eval spec: %w", err)
		}
	}
	tasks, err := orchestration.LoadSelectedTestCasesOffline(spec, filepath.Dir(evalPath), time.Now())
	if err != nil {
		return nil, fmt.Errorf("loading eval tasks: %w", err)
	}
	src := &graderSource{skill: spec.SkillName, evalName: spec.Name, judge: spec.Config.JudgeModel, tasks: map[string]*taskGraders{}}
	for _, tc := range tasks {
		tg := &taskGraders{DisplayName: tc.DisplayName, Golden: tc.Golden, Expectation: tc.Expectation}
		for _, g := range spec.Graders {
			tg.Graders = append(tg.Graders, graderSpec{config: g})
		}
		for _, v := range tc.Validators {
			tg.Graders = append(tg.Graders, graderSpec{config: models.GraderConfig{
				Kind: v.Kind, Identifier: v.Identifier, Rubric: v.Rubric, Weight: v.Weight, Parameters: v.Parameters,
			}})
		}
		src.tasks[tc.TestID] = tg
	}
	return src, nil
}

// datasetSource reads per-task export metadata from an exported Harbor
// dataset directory. Captured source paths are provenance only and are never
// dereferenced.
func datasetSource(datasetDir string) *graderSource {
	src := &graderSource{tasks: map[string]*taskGraders{}}
	src.datasetFn = func(task string) (*taskGraders, string, error) {
		if !safeTaskName(task) {
			return nil, "", fmt.Errorf("task name %q is not a single path component", task)
		}
		meta, err := readExportMetadata(datasetDir, task)
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("task %s export metadata: %w", task, err)
		}
		tg, err := meta.taskGraders()
		return tg, meta.Skill, err
	}
	return src
}

// safeTaskName rejects job-supplied task names that could escape the dataset.
func safeTaskName(task string) bool {
	return task != "" && task != "." && task != ".." && !strings.ContainsAny(task, `/\:`) && filepath.Base(task) == task
}

func readExportMetadata(datasetDir, task string) (*exportMetadata, error) {
	root, err := os.OpenRoot(datasetDir)
	if err != nil {
		return nil, err
	}
	defer root.Close() //nolint:errcheck // the dataset root is only read; readJSONFile reports read errors
	var meta exportMetadata
	if err := readJSONFile(root, filepath.Join(task, exportMetadataFile), &meta); err != nil {
		return nil, err
	}
	if meta.SchemaVersion != exportSchemaVersion {
		return nil, fmt.Errorf("unsupported waza-export.json schema_version %d (want %d)", meta.SchemaVersion, exportSchemaVersion)
	}
	return &meta, nil
}

func (m *exportMetadata) taskGraders() (*taskGraders, error) {
	tg := &taskGraders{DisplayName: m.TaskID}
	if m.TaskYAML != "" {
		// Only the golden flag is read; the embedded task is never loaded,
		// so none of its paths or references are dereferenced.
		var task struct {
			Golden bool `yaml:"golden"`
		}
		if err := yaml.Unmarshal([]byte(m.TaskYAML), &task); err != nil {
			return nil, fmt.Errorf("decoding task_yaml: %w", err)
		}
		tg.Golden = task.Golden
	}
	for _, obj := range m.Graders {
		tg.Graders = append(tg.Graders, decodeGrader(obj, true))
	}
	for _, deferred := range m.DeferredGraders {
		if kind, _ := deferred.Grader["type"].(string); kind == exportExpectationType {
			exp, err := decodeExpectation(deferred.Grader["config"])
			if err != nil {
				return nil, fmt.Errorf("decoding deferred expectations: %w", err)
			}
			tg.Expectation = exp
			continue
		}
		tg.Graders = append(tg.Graders, decodeGrader(deferred.Grader, false))
	}
	return tg, nil
}

// decodeGrader decodes one eval-YAML grader object through the native YAML
// decoder so parameters get the same typed validation as eval.yaml.
func decodeGrader(obj map[string]any, verifier bool) graderSpec {
	name, _ := obj["name"].(string)
	kind, _ := obj["type"].(string)
	spec := graderSpec{verifier: verifier, config: models.GraderConfig{Identifier: name, Kind: models.GraderKind(kind)}}
	if w, ok := obj["weight"].(float64); ok {
		spec.config.Weight = w
	}
	data, err := yaml.Marshal(obj)
	if err == nil {
		var cfg models.GraderConfig
		if cfg, err = models.DecodeGraderConfigOffline(data); err == nil {
			spec.config = cfg
			return spec
		}
	}
	spec.decodeErr = err
	return spec
}

func decodeExpectation(config any) (models.TaskExpectation, error) {
	var exp models.TaskExpectation
	if config == nil {
		return exp, nil
	}
	data, err := json.Marshal(config)
	if err != nil {
		return exp, err
	}
	err = json.Unmarshal(data, &exp)
	return exp, err
}
