// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

// cspell: ignore santhosh tekuri

package validation

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"gopkg.in/yaml.v3"
)

const redactedSegment = "*"

// ValidateEvalBytesRedacted reports eval schema violations as "<location>: <reason>"
// without instance values or user-chosen keys, for payload-free reports.
func ValidateEvalBytesRedacted(data []byte) []string {
	return validateYAMLBytesRedacted(evalSchema(), data)
}

// ValidateTaskBytesRedacted is ValidateEvalBytesRedacted for task files.
func ValidateTaskBytesRedacted(data []byte) []string {
	return validateYAMLBytesRedacted(taskSchema(), data)
}

func validateYAMLBytesRedacted(schema *jsonschema.Schema, data []byte) []string {
	var doc any
	if err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&doc); err != nil {
		return []string{"/: YAML could not be parsed"}
	}
	err := schema.Validate(convertToJSONCompatible(doc))
	if err == nil {
		return nil
	}
	ve, ok := errors.AsType[*jsonschema.ValidationError](err)
	if !ok {
		return []string{"/: schema validation could not complete"}
	}
	var out []string
	collectRedacted(ve, nil, nil, &out, map[string]bool{})
	// Validator traversal follows map order, so sort for stable reports.
	slices.Sort(out)
	return out
}

func collectRedacted(ve *jsonschema.ValidationError, parentLoc, parentRendered []string, out *[]string, seen map[string]bool) {
	rendered := redactedLocation(parentLoc, parentRendered, ve)
	if len(ve.Causes) == 0 {
		msg := "/" + strings.Join(rendered, "/") + ": " + redactedReason(ve.ErrorKind)
		if !seen[msg] {
			seen[msg] = true
			*out = append(*out, msg)
		}
		return
	}
	for _, cause := range ve.Causes {
		collectRedacted(cause, ve.InstanceLocation, rendered, out, seen)
	}
}

// redactedLocation keeps an instance segment only when this error's schema
// location shows it was reached through a declared property or an array index.
func redactedLocation(parentLoc, parentRendered []string, ve *jsonschema.ValidationError) []string {
	loc := ve.InstanceLocation
	if len(loc) < len(parentLoc) || !slices.Equal(loc[:len(parentLoc)], parentLoc) {
		return slices.Repeat([]string{redactedSegment}, len(loc))
	}
	added := loc[len(parentLoc):]
	if len(added) == 0 {
		return parentRendered
	}
	rendered := slices.Repeat([]string{redactedSegment}, len(added))
	tokens, isName := schemaKeywordTokens(ve.SchemaURL)
	i, j := len(added)-1, len(tokens)-1
	for i >= 0 && j >= 0 {
		segment, consumed, ok := consumeSegment(tokens, isName, j, added[i])
		if !ok {
			break
		}
		if consumed == 0 {
			j--
			continue
		}
		rendered[i] = segment
		i, j = i-1, j-consumed
	}
	return append(slices.Clone(parentRendered), rendered...)
}

// consumeSegment matches the schema keyword ending at tokens[j] to one instance
// segment. It returns the segment's rendering and how many tokens the keyword
// spans (0 when the keyword does not descend), and false on a property mismatch.
func consumeSegment(tokens []string, isName []bool, j int, segment string) (string, int, bool) {
	if isName[j] {
		switch tokens[j-1] {
		case "properties":
			return segment, 2, tokens[j] == segment
		case "prefixItems":
			if isIndex(segment) && tokens[j] == segment {
				return segment, 2, true
			}
			return redactedSegment, 2, true
		case "patternProperties":
			return redactedSegment, 2, true
		}
		return "", 0, true
	}
	switch tokens[j] {
	case "items":
		if isIndex(segment) {
			return segment, 1, true
		}
		return redactedSegment, 1, true
	case "additionalProperties", "unevaluatedProperties", "additionalItems", "unevaluatedItems", "contains":
		return redactedSegment, 1, true
	}
	return "", 0, true
}

// schemaKeywordTokens splits a schema URL fragment and marks tokens that are
// names or indexes rather than keywords.
func schemaKeywordTokens(schemaURL string) ([]string, []bool) {
	_, fragment, _ := strings.Cut(schemaURL, "#")
	fragment = strings.TrimPrefix(fragment, "/")
	if fragment == "" {
		return nil, nil
	}
	tokens := strings.Split(fragment, "/")
	isName := make([]bool, len(tokens))
	for k, token := range tokens {
		if unescaped, err := url.PathUnescape(token); err == nil {
			token = unescaped
		}
		tokens[k] = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
		isName[k] = k > 0 && !isName[k-1] && slices.Contains([]string{
			"properties", "patternProperties", "prefixItems", "$defs", "definitions",
			"dependentSchemas", "allOf", "anyOf", "oneOf",
		}, tokens[k-1])
	}
	return tokens, isName
}

func isIndex(segment string) bool {
	n, err := strconv.Atoi(segment)
	return err == nil && n >= 0 && strconv.Itoa(n) == segment
}

// redactedReason renders only schema-authored or structural details; other
// kinds can echo instance values, so they name only the failed keyword.
func redactedReason(k jsonschema.ErrorKind) string {
	switch k := k.(type) {
	case *kind.AdditionalProperties:
		if len(k.Properties) == 1 {
			return "1 additional property not allowed"
		}
		return fmt.Sprintf("%d additional properties not allowed", len(k.Properties))
	case *kind.Required, *kind.Type, *kind.Enum, *kind.Const, *kind.MinItems, *kind.MaxItems,
		*kind.MinLength, *kind.MaxLength, *kind.MinProperties, *kind.MaxProperties,
		*kind.AllOf, *kind.AnyOf, *kind.OneOf, *kind.Not, *kind.FalseSchema, *kind.UniqueItems,
		*kind.Dependency, *kind.DependentRequired, *kind.AdditionalItems, *kind.Contains,
		*kind.MinContains, *kind.MaxContains:
		return k.LocalizedString(defaultPrinter)
	}
	if path := k.KeywordPath(); len(path) > 0 {
		return fmt.Sprintf("value does not satisfy '%s'", path[len(path)-1])
	}
	return "value does not satisfy the schema"
}
