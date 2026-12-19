package models

import (
	"bytes"
	"fmt"
	"os"

	"github.com/microsoft/waza/internal/hooks"
	"gopkg.in/yaml.v3"
)

// InspectEvalSpecForAdmission reads only command-level admission fields.
//
// Resource-bearing grader parameters remain undecoded here so callers can
// perform read-only placement and isolation admission without resolving local
// or external schemas. Runtime loading still performs complete validation.
func InspectEvalSpecForAdmission(path string) (*EvalSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	version, scenario, err := ClassifyEvalSpec(data, path)
	if err != nil {
		return nil, invalidEvalSpec(err)
	}
	if err := validateWorkspaceCaptureFields(data, path); err != nil {
		return nil, invalidEvalSpec(err)
	}
	var admission struct {
		SpecIdentity `yaml:",inline"`
		Scenario     string              `yaml:"scenario,omitempty"`
		SkillName    string              `yaml:"skill"`
		Config       Config              `yaml:"config"`
		Hooks        hooks.HooksConfig   `yaml:"hooks,omitempty"`
		MCPMocks     []MCPMockConfig     `yaml:"mcp_mocks,omitempty"`
		CommandMocks []CommandMockConfig `yaml:"command_mocks,omitempty"`
		Adversarial  *AdversarialConfig  `yaml:"adversarial,omitempty"`
		Inputs       map[string]string   `yaml:"inputs,omitempty"`
		TasksFrom    string              `yaml:"tasks_from,omitempty"`
		Range        [2]int              `yaml:"range,omitempty"`
		Metrics      []MeasurementDef    `yaml:"metrics"`
		Tasks        []string            `yaml:"tasks"`
		Baseline     bool                `yaml:"baseline,omitempty"`
		Graders      []struct {
			Kind       GraderKind `yaml:"type"`
			Identifier string     `yaml:"name"`
			Config     struct {
				ReasoningEffort string    `yaml:"reasoning_effort,omitempty"`
				EvidenceContext *struct{} `yaml:"evidence_context,omitempty"`
			} `yaml:"config,omitempty"`
		} `yaml:"graders,omitempty"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&admission); err != nil {
		return nil, invalidEvalSpec(fmt.Errorf("parsing eval spec YAML (%s): %w", path, err))
	}
	specGraders := make([]GraderConfig, 0, len(admission.Graders))
	for _, grader := range admission.Graders {
		projected := GraderConfig{Kind: grader.Kind, Identifier: grader.Identifier}
		if grader.Kind == GraderKindPrompt {
			params := PromptGraderParameters{ReasoningEffort: grader.Config.ReasoningEffort}
			if grader.Config.EvidenceContext != nil {
				params.EvidenceContext = &PromptEvidenceContext{}
			}
			projected.Parameters = params
		}
		specGraders = append(specGraders, projected)
	}
	spec := &EvalSpec{
		SchemaVersion:  version,
		SpecIdentity:   admission.SpecIdentity,
		Scenario:       scenario,
		SkillName:      admission.SkillName,
		Config:         admission.Config,
		Hooks:          admission.Hooks,
		MCPMocks:       admission.MCPMocks,
		CommandMocks:   admission.CommandMocks,
		Adversarial:    admission.Adversarial,
		Inputs:         admission.Inputs,
		TasksFrom:      admission.TasksFrom,
		Range:          admission.Range,
		Metrics:        admission.Metrics,
		Tasks:          admission.Tasks,
		Baseline:       admission.Baseline,
		Graders:        specGraders,
		sourceDocument: data,
	}
	if err := spec.Validate(); err != nil {
		return nil, invalidEvalSpec(err)
	}
	return spec, nil
}
