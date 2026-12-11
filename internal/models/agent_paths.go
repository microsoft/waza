package models

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// AgentPathList preserves an explicit empty task override while rejecting
// YAML scalar coercions that could silently reinterpret agent directory paths.
type AgentPathList []string

// UnmarshalYAML accepts only sequences. The decoder bypasses this method for a
// null task pointer so task-level null can retain its inheritance meaning.
func (l *AgentPathList) UnmarshalYAML(node *yaml.Node) error {
	for node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if node.Kind != yaml.SequenceNode {
		return fmt.Errorf("agent_directories must be a sequence")
	}

	paths := make(AgentPathList, 0, len(node.Content))
	for i, item := range node.Content {
		for item.Kind == yaml.AliasNode && item.Alias != nil {
			item = item.Alias
		}
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return fmt.Errorf("agent_directories[%d] must be a string", i)
		}
		if strings.TrimSpace(item.Value) == "" {
			return fmt.Errorf("agent_directories[%d] must not be blank", i)
		}
		if strings.TrimSpace(item.Value) != item.Value {
			return fmt.Errorf("agent_directories[%d] must not have leading or trailing whitespace", i)
		}
		paths = append(paths, item.Value)
	}
	*l = paths
	return nil
}

// UnmarshalJSON accepts only arrays. As with YAML, encoding/json bypasses this
// method for a null pointer field, preserving task-level inheritance while
// rejecting null eval-level configuration.
func (l *AgentPathList) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '[' {
		return fmt.Errorf("agent_directories must be an array")
	}

	var items []json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}
	paths := make(AgentPathList, 0, len(items))
	for i, item := range items {
		item = bytes.TrimSpace(item)
		if len(item) == 0 || item[0] != '"' {
			return fmt.Errorf("agent_directories[%d] must be a string", i)
		}
		var path string
		if err := json.Unmarshal(item, &path); err != nil {
			return fmt.Errorf("agent_directories[%d] must be a string: %w", i, err)
		}
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("agent_directories[%d] must not be blank", i)
		}
		if strings.TrimSpace(path) != path {
			return fmt.Errorf("agent_directories[%d] must not have leading or trailing whitespace", i)
		}
		paths = append(paths, path)
	}
	*l = paths
	return nil
}

// ValidateAgentPaths rejects blank or SDK-trimmed programmatically constructed entries.
func ValidateAgentPaths(paths []string) error {
	for i, path := range paths {
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("agent_directories[%d] must not be blank", i)
		}
		if strings.TrimSpace(path) != path {
			return fmt.Errorf("agent_directories[%d] must not have leading or trailing whitespace", i)
		}
	}
	return nil
}

// ResolveAgentPaths validates raw configuration before resolving it relative to
// baseDir. It preserves nil and explicitly empty slices so callers can retain
// their request-level presence semantics.
func ResolveAgentPaths(paths []string, baseDir string) ([]string, error) {
	if err := ValidateAgentPaths(paths); err != nil {
		return nil, err
	}
	if paths == nil {
		return nil, nil
	}

	resolved := make([]string, len(paths))
	for i, path := range paths {
		if !filepath.IsAbs(path) && baseDir != "" {
			path = filepath.Join(baseDir, path)
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolving agent directory %q: %w", paths[i], err)
		}
		absolute = filepath.Clean(absolute)
		if err := ValidateAgentPaths([]string{absolute}); err != nil {
			return nil, fmt.Errorf("resolved agent directory: %w", err)
		}
		resolved[i] = absolute
	}
	return resolved, nil
}
