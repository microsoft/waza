package projectconfig

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const configReference = "https://microsoft.github.io/waza/reference/waza-yaml/"

// LoadError reports only structural information about an invalid project file.
type LoadError struct {
	line   string
	detail string
	cause  error
}

func (e *LoadError) Error() string {
	location := ".waza.yaml"
	if e.line != "" && e.line != "0" {
		location += " line " + e.line
	}
	return fmt.Sprintf("%s: %s; see %s", location, e.detail, configReference)
}

func (e *LoadError) Unwrap() error { return e.cause }

var (
	yamlErrorLine  = regexp.MustCompile(`^(?:yaml: )?line ([0-9]+):`)
	yamlUnknownKey = regexp.MustCompile(`^line [0-9]+: field (.*) not found in type [\w.*]+$`)
)

func parseLoadError(err error) *LoadError {
	text, detail := err.Error(), "invalid YAML"
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) && len(typeErr.Errors) > 0 {
		text, detail = typeErr.Errors[0], "invalid field or value"
		if match := yamlUnknownKey.FindStringSubmatch(text); match != nil {
			detail = fmt.Sprintf("unknown key %q; fix or remove it", match[1])
		}
	}
	diagnostic := &LoadError{detail: detail, cause: err}
	if match := yamlErrorLine.FindStringSubmatch(text); match != nil {
		diagnostic.line = match[1]
	}
	return diagnostic
}

type invalidField struct {
	key, reason string
}

func (e *invalidField) Error() string { return e.key + " " + e.reason }

func fieldLine(document *yaml.Node, field string) string {
	node := document
	for _, part := range strings.FieldsFunc(field, func(r rune) bool { return r == '.' || r == '[' || r == ']' }) {
		node = fieldNode(node, part)
		if node == nil {
			return ""
		}
	}
	return strconv.Itoa(node.Line)
}

func fieldNode(node *yaml.Node, part string) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node != nil && node.Kind == yaml.SequenceNode {
		if i, err := strconv.Atoi(part); err == nil && i >= 0 && i < len(node.Content) {
			return node.Content[i]
		}
		return nil
	}
	return yamlMappingValue(node, part, make(map[*yaml.Node]bool))
}
