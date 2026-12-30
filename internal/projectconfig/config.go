// Copyright 2024 Microsoft Corp. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

// cspell:ignore unmarshals

// Package projectconfig provides the ProjectConfig struct and loader for
// .waza.yaml project-level configuration files.
package projectconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	wazaconfig "github.com/microsoft/waza/internal/config"
	"gopkg.in/yaml.v3"
)

// Default values for project configuration. These are the single source of
// truth — New() references them and no other code should duplicate them.
const (
	DefaultSkillsDir  = "skills/"
	DefaultEvalsDir   = "evals/"
	DefaultResultsDir = "results/"

	DefaultEvalFile       = "eval.yaml"
	DefaultTaskGlob       = "tasks/*.yaml"
	DefaultTaskFileSuffix = ".yaml"

	DefaultEngine  = "copilot-sdk"
	DefaultModel   = "auto"
	DefaultTimeout = 300
	DefaultWorkers = 0

	DefaultCacheDir = ".waza-cache"

	DefaultServerPort       = 3000
	DefaultServerResultsDir = "results/"

	DefaultDevModel         = DefaultModel
	DefaultDevTarget        = "medium-high"
	DefaultDevMaxIterations = 5

	DefaultTokenWarningThreshold = 500
	DefaultTokenFallbackLimit    = 1000

	DefaultGraderProgramTimeout = 30

	DefaultStorageContainerName = "waza-results"
)

// PathsConfig holds directory paths for skills, evals, and results.
// NOTE: these paths should be considered relative to the project root. See [ProjectConfig.Dir].
type PathsConfig struct {
	Skills  string `yaml:"skills,omitempty"`
	Evals   string `yaml:"evals,omitempty"`
	Results string `yaml:"results,omitempty"`
}

// FilesConfig holds naming conventions for generated and discovered eval files.
type FilesConfig struct {
	EvalFile       string `yaml:"evalFile,omitempty"`
	TaskGlob       string `yaml:"taskGlob,omitempty"`
	TaskFileSuffix string `yaml:"taskFileSuffix,omitempty"`
}

// DefaultsConfig holds default execution parameters.
type DefaultsConfig struct {
	Engine     string `yaml:"engine,omitempty"`
	Model      string `yaml:"model,omitempty"`
	JudgeModel string `yaml:"judgeModel,omitempty"`
	Timeout    int    `yaml:"timeout,omitempty"`
	Parallel   *bool  `yaml:"parallel,omitempty"`
	Workers    int    `yaml:"workers,omitempty"`
	Verbose    *bool  `yaml:"verbose,omitempty"`
	SessionLog *bool  `yaml:"sessionLog,omitempty"`

	modelPresent bool
}

// CacheConfig holds cache settings.
type CacheConfig struct {
	Enabled *bool `yaml:"enabled,omitempty"`

	// Dir is relative to the project root. See [ProjectConfig.Dir].
	Dir string `yaml:"dir,omitempty"`
}

// ServerConfig holds dashboard server settings.
type ServerConfig struct {
	Port int `yaml:"port,omitempty"`

	// ResultsDir is relative to the project root. See [ProjectConfig.Dir].
	ResultsDir string `yaml:"resultsDir,omitempty"`
}

// DevConfig holds waza dev command settings.
type DevConfig struct {
	Model         string `yaml:"model,omitempty"`
	Target        string `yaml:"target,omitempty"`
	MaxIterations int    `yaml:"maxIterations,omitempty"`
}

// TokenLimitsConfig holds per-file token limit maps, keyed by glob/path patterns.
type TokenLimitsConfig struct {
	Defaults  map[string]int `yaml:"defaults,omitempty"`
	Overrides map[string]int `yaml:"overrides,omitempty"`
}

// TokensConfig holds token budget settings.
type TokensConfig struct {
	WarningThreshold int                `yaml:"warningThreshold,omitempty"`
	FallbackLimit    int                `yaml:"fallbackLimit,omitempty"`
	Limits           *TokenLimitsConfig `yaml:"limits,omitempty"`
}

// GradersConfig holds grader execution settings.
type GradersConfig struct {
	ProgramTimeout int `yaml:"programTimeout,omitempty"`
}

// StorageConfig holds remote result storage settings.
type StorageConfig struct {
	Provider      string `yaml:"provider,omitempty"`      // "azure-blob" or empty for local
	AccountName   string `yaml:"accountName,omitempty"`   // Azure storage account name
	ContainerName string `yaml:"containerName,omitempty"` // blob container (default: "waza-results")
	Enabled       bool   `yaml:"enabled,omitempty"`       // true when remote storage is configured
}

// TelemetryConfig holds the project's product usage telemetry denial.
type TelemetryConfig struct {
	Disabled bool `yaml:"disabled,omitempty"`
}

// ProjectConfig is the top-level configuration loaded from .waza.yaml.
type ProjectConfig struct {
	// Dir is the directory of the .waza.yaml file. If this ProjectConfig was not
	// loaded from disk then this field will be empty.
	//
	// Dir affects:
	// 	- [ProjectConfig.Paths],
	// 	- [ServerConfig.ResultsDir]
	// 	- [CacheConfig.Dir]
	Dir string `yaml:"-"`

	Paths PathsConfig `yaml:"paths,omitempty"`
	Files FilesConfig `yaml:"files,omitempty"`

	Defaults DefaultsConfig `yaml:"defaults,omitempty"`
	Cache    CacheConfig    `yaml:"cache,omitempty"`
	Server   ServerConfig   `yaml:"server,omitempty"`
	Dev      DevConfig      `yaml:"dev,omitempty"`
	Tokens   TokensConfig   `yaml:"tokens,omitempty"`
	Graders  GradersConfig  `yaml:"graders,omitempty"`
	Storage  StorageConfig  `yaml:"storage,omitempty"`

	// Telemetry is read independently by the usage telemetry policy before
	// any command runs; it is declared here so strict loading accepts it.
	Telemetry TelemetryConfig `yaml:"telemetry,omitempty"`

	Registries []wazaconfig.RegistrySource `yaml:"registries,omitempty"`
}

// New returns a ProjectConfig with all hard-coded defaults populated.
func New() *ProjectConfig {
	return &ProjectConfig{
		Paths: PathsConfig{
			Skills:  DefaultSkillsDir,
			Evals:   DefaultEvalsDir,
			Results: DefaultResultsDir,
		},
		Files: FilesConfig{
			EvalFile:       DefaultEvalFile,
			TaskGlob:       DefaultTaskGlob,
			TaskFileSuffix: DefaultTaskFileSuffix,
		},
		Defaults: DefaultsConfig{
			Engine:     DefaultEngine,
			Model:      DefaultModel,
			JudgeModel: "",
			Timeout:    DefaultTimeout,
			Parallel:   boolPtr(false),
			Workers:    DefaultWorkers,
			Verbose:    boolPtr(false),
			SessionLog: boolPtr(false),
		},
		Cache: CacheConfig{
			Enabled: boolPtr(false),
			Dir:     DefaultCacheDir,
		},
		Server: ServerConfig{
			Port:       DefaultServerPort,
			ResultsDir: DefaultResultsDir,
		},
		Dev: DevConfig{
			Model:         DefaultDevModel,
			Target:        DefaultDevTarget,
			MaxIterations: DefaultDevMaxIterations,
		},
		Tokens: TokensConfig{
			WarningThreshold: DefaultTokenWarningThreshold,
			FallbackLimit:    DefaultTokenFallbackLimit,
		},
		Graders: GradersConfig{
			ProgramTimeout: DefaultGraderProgramTimeout,
		},
		Storage: StorageConfig{
			ContainerName: DefaultStorageContainerName,
		},
		Registries: wazaconfig.DefaultRegistrySources(),
	}
}

// Load finds .waza.yaml by walking up from startDir (max 10 levels),
// unmarshals it, and fills in missing fields with defaults.
// If no config file is found, returns defaults with a nil error.
// Real I/O errors (e.g. permission denied) are returned to the caller.
func Load(startDir string) (*ProjectConfig, error) {
	cfg := New()

	configPath, data, err := findConfigFile(startDir)

	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil // no file found → return defaults
		}
		if errors.Is(err, errNotRegularFile) {
			return nil, &LoadError{detail: "must be a regular file", cause: err}
		}
		return nil, &LoadError{detail: "cannot read project configuration; check file access", cause: err}
	}

	cfg.Dir = filepath.Dir(configPath)

	var fileCfg ProjectConfig
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	if err := decoder.Decode(&fileCfg); errors.Is(err, io.EOF) {
		return nil, &LoadError{detail: "expected a YAML mapping"}
	} else if err != nil {
		return nil, parseLoadError(err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err == nil {
		return nil, &LoadError{line: strconv.Itoa(extra.Line), detail: "expected a single YAML document"}
	} else if !errors.Is(err, io.EOF) {
		return nil, parseLoadError(err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, parseLoadError(err)
	}
	root := document.Content[0] // Successful Decode guarantees a document.
	if root.Kind != yaml.MappingNode {
		return nil, &LoadError{line: strconv.Itoa(root.Line), detail: "expected a YAML mapping"}
	}
	fileCfg.Defaults.modelPresent = projectModelPresent(&document)

	// Merge file values onto defaults.
	mergeConfig(cfg, &fileCfg)
	if err := validateConfig(cfg); err != nil {
		return nil, &LoadError{line: fieldLine(&document, err.key), detail: err.key + " " + err.reason}
	}

	return cfg, nil
}

// findConfigFile walks up from dir looking for .waza.yaml (max 10 levels).
// Returns os.ErrNotExist if no config file is found. Propagates real I/O
// errors (e.g. permission denied) instead of silently swallowing them.
func findConfigFile(dir string) (string, []byte, error) {
	// Convert to absolute path so filepath.Dir(".") walks correctly.
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", nil, fmt.Errorf("resolving path %q: %w", dir, err)
	}
	dir = absDir

	for i := 0; i < 10; i++ {
		p := filepath.Join(dir, ".waza.yaml")
		data, err := readRegularFile(p)
		if err == nil {
			return p, data, nil
		}
		if errors.Is(err, os.ErrNotExist) {
			// A dangling symlink is present but unreadable; don't skip it.
			if _, lstatErr := os.Lstat(p); lstatErr == nil {
				err = errNotRegularFile
			}
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", nil, fmt.Errorf("reading %q: %w", p, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break // reached filesystem root
		}
		dir = parent
	}
	return "", nil, os.ErrNotExist
}

// mergeConfig overlays non-zero values from src onto dst.
func mergeConfig(dst, src *ProjectConfig) {
	// Paths
	if src.Paths.Skills != "" {
		dst.Paths.Skills = src.Paths.Skills
	}
	if src.Paths.Evals != "" {
		dst.Paths.Evals = src.Paths.Evals
	}
	if src.Paths.Results != "" {
		dst.Paths.Results = src.Paths.Results
	}

	// Files
	if src.Files.EvalFile != "" {
		dst.Files.EvalFile = src.Files.EvalFile
	}
	if src.Files.TaskGlob != "" {
		dst.Files.TaskGlob = src.Files.TaskGlob
	}
	if src.Files.TaskFileSuffix != "" {
		dst.Files.TaskFileSuffix = src.Files.TaskFileSuffix
	}

	// Defaults
	if src.Defaults.Engine != "" {
		dst.Defaults.Engine = src.Defaults.Engine
	}
	if shouldMergeProjectModel(src.Defaults) {
		dst.Defaults.Model = src.Defaults.Model
	}
	dst.Defaults.modelPresent = src.Defaults.modelPresent
	if src.Defaults.JudgeModel != "" {
		dst.Defaults.JudgeModel = src.Defaults.JudgeModel
	}

	if src.Defaults.Timeout != 0 {
		dst.Defaults.Timeout = src.Defaults.Timeout
	}
	if src.Defaults.Parallel != nil {
		dst.Defaults.Parallel = src.Defaults.Parallel
	}
	if src.Defaults.Workers != 0 {
		dst.Defaults.Workers = src.Defaults.Workers
	}
	if src.Defaults.Verbose != nil {
		dst.Defaults.Verbose = src.Defaults.Verbose
	}
	if src.Defaults.SessionLog != nil {
		dst.Defaults.SessionLog = src.Defaults.SessionLog
	}

	// Cache
	if src.Cache.Enabled != nil {
		dst.Cache.Enabled = src.Cache.Enabled
	}
	if src.Cache.Dir != "" {
		dst.Cache.Dir = src.Cache.Dir
	}

	// Server
	if src.Server.Port != 0 {
		dst.Server.Port = src.Server.Port
	}
	if src.Server.ResultsDir != "" {
		dst.Server.ResultsDir = src.Server.ResultsDir
	}

	// Dev
	if src.Dev.Model != "" {
		dst.Dev.Model = src.Dev.Model
	}
	if src.Dev.Target != "" {
		dst.Dev.Target = src.Dev.Target
	}
	if src.Dev.MaxIterations != 0 {
		dst.Dev.MaxIterations = src.Dev.MaxIterations
	}

	// Tokens
	if src.Tokens.WarningThreshold != 0 {
		dst.Tokens.WarningThreshold = src.Tokens.WarningThreshold
	}
	if src.Tokens.FallbackLimit != 0 {
		dst.Tokens.FallbackLimit = src.Tokens.FallbackLimit
	}
	if src.Tokens.Limits != nil {
		dst.Tokens.Limits = src.Tokens.Limits
	}

	// Graders
	if src.Graders.ProgramTimeout != 0 {
		dst.Graders.ProgramTimeout = src.Graders.ProgramTimeout
	}

	// Storage
	if src.Storage.Provider != "" {
		dst.Storage.Provider = src.Storage.Provider
	}
	if src.Storage.AccountName != "" {
		dst.Storage.AccountName = src.Storage.AccountName
	}
	if src.Storage.ContainerName != "" {
		dst.Storage.ContainerName = src.Storage.ContainerName
	}
	dst.Storage.Enabled = src.Storage.Enabled
	dst.Telemetry.Disabled = src.Telemetry.Disabled

	if len(src.Registries) > 0 {
		dst.Registries = src.Registries
	}
}

func shouldMergeProjectModel(defaults DefaultsConfig) bool {
	return defaults.modelPresent || defaults.Model != ""
}

// ModelPresent reports whether the loaded project file explicitly declared
// defaults.model, including empty and null values.
func (c *DefaultsConfig) ModelPresent() bool {
	return c != nil && c.modelPresent
}

func projectModelPresent(document *yaml.Node) bool {
	defaults := yamlMappingValue(document, "defaults", make(map[*yaml.Node]bool))
	return yamlMappingValue(defaults, "model", make(map[*yaml.Node]bool)) != nil
}

func yamlMappingValue(node *yaml.Node, key string, visited map[*yaml.Node]bool) *yaml.Node {
	if node == nil {
		return nil
	}
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return nil
		}
		return yamlMappingValue(node.Content[0], key, visited)
	}
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node == nil || visited[node] {
		return nil
	}
	visited[node] = true
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		mappingKey := node.Content[i]
		keyValue := mappingKey.Value
		if mappingKey.Kind == yaml.AliasNode && mappingKey.Alias != nil {
			keyValue = mappingKey.Alias.Value
		}
		if keyValue == key {
			return node.Content[i+1]
		}
	}
	return yamlMergedMappingValue(node, key, visited)
}

func yamlMergedMappingValue(node *yaml.Node, key string, visited map[*yaml.Node]bool) *yaml.Node {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value != "<<" {
			continue
		}
		merged := node.Content[i+1]
		if merged.Kind == yaml.SequenceNode {
			for _, item := range merged.Content {
				if value := yamlMappingValue(item, key, visited); value != nil {
					return value
				}
			}
		} else if value := yamlMappingValue(merged, key, visited); value != nil {
			return value
		}
	}
	return nil
}

func validateConfig(cfg *ProjectConfig) *invalidField {
	if err := validateFileName("files.evalFile", cfg.Files.EvalFile); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Files.TaskGlob) == "" {
		return &invalidField{"files.taskGlob", "must not be empty"}
	}
	if err := validateFileSuffix("files.taskFileSuffix", cfg.Files.TaskFileSuffix); err != nil {
		return err
	}
	registryNames := make(map[string]int, len(cfg.Registries))
	for i, registry := range cfg.Registries {
		name := strings.TrimSpace(registry.Name)
		if name == "" {
			return &invalidField{fmt.Sprintf("registries[%d].name", i), "must not be empty"}
		}
		if strings.TrimSpace(registry.URL) == "" {
			return &invalidField{fmt.Sprintf("registries[%d].url", i), "must not be empty"}
		}
		if previous, exists := registryNames[name]; exists {
			return &invalidField{fmt.Sprintf("registries[%d].name", i), fmt.Sprintf("duplicates registries[%d].name", previous)}
		}
		registryNames[name] = i
	}
	return nil
}

func validateFileName(field, value string) *invalidField {
	if strings.TrimSpace(value) == "" {
		return &invalidField{field, "must not be empty"}
	}
	if filepath.Base(value) != value || strings.ContainsAny(value, `/\`) || value == "." || value == ".." {
		return &invalidField{field, "must be a filename"}
	}
	return nil
}

func validateFileSuffix(field, value string) *invalidField {
	if strings.TrimSpace(value) == "" {
		return &invalidField{field, "must not be empty"}
	}
	if strings.ContainsAny(value, `/\`) || strings.Contains(value, "..") {
		return &invalidField{field, "must be a filename suffix"}
	}
	return nil
}

func boolPtr(b bool) *bool {
	return &b
}
