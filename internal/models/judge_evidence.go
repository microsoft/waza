package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/microsoft/waza/internal/fixtureliterals"
	"github.com/microsoft/waza/internal/jsonutil"
	"github.com/microsoft/waza/schemas"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

const (
	JudgeEvidenceVersion        = "1.0"
	JudgeEvidenceFixtureVersion = "1.1"
	// Ordered versions give messages and tool events one shared sequence.
	// Writers emit them; readers still admit 1.0 and 1.1.
	JudgeEvidenceOrderedVersion        = "1.2"
	JudgeEvidenceOrderedFixtureVersion = "1.3"
	JudgeEvidenceMaxFiles              = 64
	JudgeEvidenceMaxFileBytes          = 64 << 10
	JudgeEvidenceMaxBytes              = 256 << 10
)

// JudgeEvidenceOrdered reports whether a bundle version carries the shared
// message and tool-event sequence.
func JudgeEvidenceOrdered(version string) bool {
	return version == JudgeEvidenceOrderedVersion || version == JudgeEvidenceOrderedFixtureVersion
}

type PromptEvidenceContext struct {
	Files             []string  `yaml:"files,omitempty" json:"files,omitempty"`
	EvaluatorOnly     []string  `yaml:"evaluator_only,omitempty" json:"evaluator_only,omitempty"`
	NonSecretLiterals *[]string `yaml:"non_secret_literals,omitempty" json:"non_secret_literals,omitempty"`
	// TruncateToolResults lets this grader judge a bundle whose largest tool
	// results were shortened to fit the bundle limit.
	TruncateToolResults bool `yaml:"truncate_tool_results,omitempty" json:"truncate_tool_results,omitempty"`
}

func ValidateJudgeEvidencePath(name string) error {
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 1024 ||
		strings.ContainsAny(name, "\\:\x00*?[]") || path.IsAbs(name) {
		return errors.New("evidence_context paths must be exact slash-relative paths of at most 1024 characters")
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("evidence_context paths must not contain empty or traversal segments")
		}
	}
	return nil
}

func (p PromptGraderParameters) ValidateEvidenceContext() error {
	if p.EvidenceContext == nil {
		return nil
	}
	if p.ContinueSession || p.Mode != "" && p.Mode != PromptGraderModeIndependent {
		return errors.New("evidence_context requires independent mode and continue_session: false")
	}
	if p.EvidenceContext.NonSecretLiterals != nil {
		if *p.EvidenceContext.NonSecretLiterals == nil {
			return errors.New("non_secret_literals must be an array, not null")
		}
		if err := fixtureliterals.Validate(*p.EvidenceContext.NonSecretLiterals); err != nil {
			return err
		}
	}
	for _, paths := range [][]string{p.EvidenceContext.Files, p.EvidenceContext.EvaluatorOnly} {
		if len(paths) > JudgeEvidenceMaxFiles {
			return errors.New("evidence_context supports at most 64 files or exclusions")
		}
		seen := map[string]bool{}
		for _, name := range paths {
			if err := ValidateJudgeEvidencePath(name); err != nil {
				return err
			}
			if seen[name] {
				return errors.New("evidence_context paths must be unique")
			}
			seen[name] = true
		}
	}
	return nil
}

func validatePromptEvidenceNode(node *yaml.Node) error {
	if node == nil {
		return nil
	}
	if hasPromptEvidenceNode(node, map[*yaml.Node]bool{}) {
		if err := validateEvidenceYAMLStructure(node, 0); err != nil {
			return err
		}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value != "evidence_context" && strings.EqualFold(node.Content[i].Value, "evidence_context") {
			return errors.New("evidence_context must use its exact spelling")
		}
		if node.Content[i].Value != "evidence_context" {
			continue
		}
		value := node.Content[i+1]
		if value.Kind != yaml.MappingNode || value.Tag != "!!map" {
			return errors.New("evidence_context must be an object, not null or a scalar")
		}
		for j := 0; j+1 < len(value.Content); j += 2 {
			if err := validatePromptEvidenceEntry(value.Content[j], value.Content[j+1]); err != nil {
				return err
			}
		}
	}
	return nil
}

func validatePromptEvidenceEntry(key, entry *yaml.Node) error {
	if key.Tag == "!!str" && key.Value == "truncate_tool_results" {
		if entry.Kind != yaml.ScalarNode || entry.Tag != "!!bool" {
			return errors.New("evidence_context.truncate_tool_results must be a boolean")
		}
		return nil
	}
	if key.Tag != "!!str" || key.Value != "files" && key.Value != "evaluator_only" && key.Value != "non_secret_literals" {
		return errors.New("evidence_context only supports files, evaluator_only, non_secret_literals and truncate_tool_results")
	}
	if entry.Kind != yaml.SequenceNode || entry.Tag != "!!seq" {
		return fmt.Errorf("evidence_context.%s must be an array of strings", key.Value)
	}
	for _, item := range entry.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return errors.New("evidence_context entries must be strings, not aliases or coerced scalars")
		}
	}
	return nil
}

func hasPromptEvidenceNode(node *yaml.Node, seen map[*yaml.Node]bool) bool {
	if node == nil || seen[node] {
		return false
	}
	seen[node] = true
	if node.Kind == yaml.AliasNode {
		return hasPromptEvidenceNode(node.Alias, seen)
	}
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			if strings.EqualFold(node.Content[i].Value, "evidence_context") {
				return true
			}
			if node.Content[i].Tag == "!!merge" && hasPromptEvidenceNode(node.Content[i+1], seen) {
				return true
			}
		}
	case yaml.SequenceNode, yaml.DocumentNode:
		for _, child := range node.Content {
			if hasPromptEvidenceNode(child, seen) {
				return true
			}
		}
	}
	return false
}

func validateEvidenceYAMLStructure(node *yaml.Node, depth int) error {
	if node == nil || depth > 64 {
		return errors.New("evidence_context exceeds the supported YAML nesting depth")
	}
	if node.Kind == yaml.AliasNode || node.Tag == "!!merge" {
		return errors.New("evidence_context does not support YAML aliases or merges")
	}
	for _, child := range node.Content {
		if err := validateEvidenceYAMLStructure(child, depth+1); err != nil {
			return err
		}
	}
	return nil
}
func (p *PromptGraderParameters) UnmarshalJSON(data []byte) error {
	type plain PromptGraderParameters
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for key := range fields {
		if key != "evidence_context" && strings.EqualFold(key, "evidence_context") {
			return errors.New("evidence_context must use its exact spelling")
		}
	}
	if raw, present := fields["evidence_context"]; present {
		if _, err := jsonutil.Parse(data); err != nil {
			return err
		}
		var config PromptEvidenceContext
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return errors.New("evidence_context must be an object")
		}
		if err := decoder.Decode(&config); err != nil {
			return err
		}
		if err := ValidateNativeJSONKeys(raw, PromptEvidenceContext{}); err != nil {
			return err
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(raw, &members); err != nil {
			return err
		}
		for _, member := range []struct{ name, kind string }{
			{"files", "an array"}, {"evaluator_only", "an array"}, {"non_secret_literals", "an array"},
			{"truncate_tool_results", "a boolean"},
		} {
			if value, ok := members[member.name]; ok && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return fmt.Errorf("evidence_context.%s must be %s", member.name, member.kind)
			}
		}
	}
	var result plain
	if err := json.Unmarshal(data, &result); err != nil {
		return err
	}
	*p = PromptGraderParameters(result)
	return p.ValidateEvidenceContext()
}

type JudgeEvidenceMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// Sequence is shared with tool events in ordered bundle versions and
	// omitted from 1.0 and 1.1 bundles.
	Sequence int `json:"sequence,omitempty"`
}

type JudgeEvidenceFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	SHA256  string `json:"sha256"`
}

type JudgeEvidenceSection[T any] struct {
	Availability string `json:"availability"`
	Completeness string `json:"completeness"`
	Items        *T     `json:"items"`
	Reason       string `json:"reason,omitempty"`
}

// JudgeEvidence is independent of snapshot manifests. Its digest is integrity
// metadata, not authentication of the producer or truth of the contents.
type JudgeEvidence struct {
	Version         string                                       `json:"version"`
	SHA256          string                                       `json:"sha256"`
	Origin          EvidenceOrigin                               `json:"origin"`
	Boundary        string                                       `json:"boundary"`
	ExecutionMode   string                                       `json:"execution_mode"`
	Task            JudgeEvidenceSection[string]                 `json:"task"`
	Output          JudgeEvidenceSection[string]                 `json:"output"`
	Messages        JudgeEvidenceSection[[]JudgeEvidenceMessage] `json:"messages"`
	ToolEvents      JudgeEvidenceSection[[]ToolEvent]            `json:"tool_events"`
	Files           JudgeEvidenceSection[[]JudgeEvidenceFile]    `json:"files"`
	Selection       PromptEvidenceContext                        `json:"selection"`
	Redaction       EvidenceRedaction                            `json:"redaction"`
	Limits          JudgeEvidenceLimits                          `json:"limits"`
	Diagnostics     []EvidenceDiagnostic                         `json:"diagnostics,omitempty"`
	FixtureLiterals *JudgeFixtureLiterals                        `json:"fixture_literals,omitempty"`
}

// JudgeFixtureLiterals records policy use without retaining the declarations.
type JudgeFixtureLiterals struct {
	DeclaredCount    int `json:"declared_count"`
	PreservedMatches int `json:"preserved_matches"`
}

var judgeEvidenceSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileEvidenceManifestSchema(schemas.JudgeEvidenceSchemaJSON)
})

var judgeFixtureEvidenceSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileEvidenceManifestSchema(schemas.JudgeFixtureEvidenceSchemaJSON)
})

var judgeOrderedEvidenceSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileEvidenceManifestSchema(schemas.JudgeOrderedEvidenceSchemaJSON)
})

var judgeOrderedFixtureEvidenceSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileEvidenceManifestSchema(schemas.JudgeOrderedFixtureEvidenceSchemaJSON)
})

// judgeEvidenceSchemaFor selects the versioned schema. Unknown versions use
// the 1.0 schema, whose version constant rejects them.
func judgeEvidenceSchemaFor(version any) (*jsonschema.Schema, error) {
	switch version {
	case JudgeEvidenceFixtureVersion:
		return judgeFixtureEvidenceSchema()
	case JudgeEvidenceOrderedVersion:
		return judgeOrderedEvidenceSchema()
	case JudgeEvidenceOrderedFixtureVersion:
		return judgeOrderedFixtureEvidenceSchema()
	default:
		return judgeEvidenceSchema()
	}
}

func (e *JudgeEvidence) UnmarshalJSON(data []byte) error {
	// Ignore formatting without allocating or parsing beyond the compact limit.
	// Keep quoted whitespace, escapes and numeric tokens unchanged for admission.
	compact := make([]byte, 0, min(len(data), JudgeEvidenceMaxBytes))
	quoted, escaped := false, false
	for _, b := range data {
		if !quoted && (b == ' ' || b == '\t' || b == '\r' || b == '\n') {
			continue
		}
		if len(compact) == JudgeEvidenceMaxBytes {
			return errors.New("judge evidence exceeds the 256 KiB encoded limit")
		}
		compact = append(compact, b)
		if b == '"' && !escaped {
			quoted = !quoted
		}
		escaped = quoted && b == '\\' && !escaped
	}
	if !json.Valid(data) {
		return errors.New("judge evidence has invalid or ambiguous JSON")
	}
	data = compact
	instance, err := jsonutil.Parse(data)
	if err != nil {
		return errors.New("judge evidence has invalid or ambiguous JSON")
	}
	if err := ValidateNativeJSONKeys(data, JudgeEvidence{}); err != nil {
		return errors.New("judge evidence keys must use their exact spelling")
	}
	object, _ := instance.(map[string]any)
	schema, err := judgeEvidenceSchemaFor(object["version"])
	if err != nil {
		return err
	}
	if err := schema.Validate(instance); err != nil {
		return errors.New("judge evidence does not match its versioned schema")
	}
	type plain JudgeEvidence
	var result plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return errors.New("judge evidence has invalid or unknown fields")
	}
	*e = JudgeEvidence(result)
	return nil
}

type JudgeFileCapture struct {
	Files             []JudgeEvidenceFile
	Diagnostics       []EvidenceDiagnostic
	Redaction         EvidenceRedaction
	PreservedLiterals int
}

type JudgeEvidenceLimits struct {
	MaxFiles       int `json:"max_files"`
	MaxFileBytes   int `json:"max_file_bytes"`
	MaxBundleBytes int `json:"max_bundle_bytes"`
}

type PromptJudgeObservation struct {
	Grader             string                `json:"grader"`
	BundleSHA256       string                `json:"bundle_sha256,omitempty"`
	DeliverySHA256     string                `json:"delivery_sha256,omitempty"`
	Context            string                `json:"context"`
	State              string                `json:"state"`
	SubmissionObserved bool                  `json:"submission_observed"`
	Inspection         string                `json:"inspection"`
	EvidenceContext    PromptEvidenceContext `json:"evidence_context"`
	Purpose            string                `json:"purpose"`
	SessionID          string                `json:"session_id,omitempty"`
	Model              string                `json:"model,omitempty"`
	Usage              *UsageStats           `json:"usage,omitempty"`
	DurationMs         int64                 `json:"duration_ms"`
	Diagnostics        []EvidenceDiagnostic  `json:"diagnostics,omitempty"`
}

func UsesJudgeEvidence(graders []GraderConfig, task *TestCase) bool {
	for _, grader := range graders {
		if params, ok := grader.Parameters.(PromptGraderParameters); ok && params.EvidenceContext != nil {
			return true
		}
	}
	if task != nil {
		for _, grader := range task.Validators {
			if params, ok := grader.Parameters.(PromptGraderParameters); ok && params.EvidenceContext != nil {
				return true
			}
		}
	}
	return false
}
