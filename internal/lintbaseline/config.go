package lintbaseline

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"gopkg.in/yaml.v3"
)

// This is an admission contract, not a second golangci-lint schema. New
// configuration needs explicit review because it can hide findings before Filter.
const coverageConfig = `
version: "2"
linters:
  enable: [errcheck, govet, ineffassign, misspell, unconvert, unused, staticcheck, nolintlint, godox, gocyclo, errorlint, bodyclose, nilerr]
  settings:
    errcheck:
      check-type-assertions: true
    gocyclo:
      min-complexity: 15
    govet:
      enable-all: true
      disable: [shadow, fieldalignment]
    misspell:
      locale: US
    nolintlint:
      require-specific: true
      require-explanation: true
      allow-unused: false
issues:
  max-issues-per-linter: 0
  max-same-issues: 0
  uniq-by-line: false
formatters:
  enable: [gofmt, goimports]
run:
  tests: true
  modules-download-mode: readonly
`

func CheckConfig(root string) error {
	data, err := os.ReadFile(filepath.Join(root, ".golangci.yml"))
	if err != nil {
		return fmt.Errorf("read full-tree lint configuration: %w", err)
	}
	config, err := decodeCoverageConfig(data)
	if err != nil {
		return fmt.Errorf("decode full-tree lint configuration: %w", err)
	}
	required, err := decodeCoverageConfig([]byte(coverageConfig))
	if err != nil {
		return fmt.Errorf("decode required lint coverage contract: %w", err)
	}
	if !reflect.DeepEqual(config, required) {
		return fmt.Errorf("lint configuration must retain the exact approved linter, formatter, settings, and full-tree reporting contract")
	}
	return nil
}

func decodeCoverageConfig(data []byte) (any, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}
	if err := checkCoverageNodes(&document); err != nil {
		return nil, err
	}
	var trailing yaml.Node
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, fmt.Errorf("decode trailing lint configuration: %w", err)
		}
		return nil, fmt.Errorf("lint configuration must contain exactly one YAML document")
	}
	var config any
	if err := document.Decode(&config); err != nil {
		return nil, err
	}
	return normalizeCoverageSets(config), nil
}

func checkCoverageNodes(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode || node.Anchor != "" || node.Tag == "!!merge" {
		return fmt.Errorf("lint configuration must not use YAML aliases, anchors, or merge keys")
	}
	if node.Tag != "" && !slices.Contains([]string{"!!map", "!!seq", "!!str", "!!bool", "!!int", "!!null", "!!float"}, node.ShortTag()) {
		return fmt.Errorf("lint configuration must not use custom YAML tags")
	}
	for _, child := range node.Content {
		if err := checkCoverageNodes(child); err != nil {
			return err
		}
	}
	return nil
}

func normalizeCoverageSets(value any) any {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			value[key] = normalizeCoverageSets(child)
		}
	case []any:
		names := make([]string, len(value))
		for i, child := range value {
			name, ok := child.(string)
			if !ok {
				return value
			}
			names[i] = name
		}
		slices.Sort(names)
		return names
	}
	return value
}
