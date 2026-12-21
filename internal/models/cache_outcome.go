package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"unicode/utf8"

	copilot "github.com/microsoft/copilot-sdk/go/v2"

	"github.com/microsoft/waza/internal/jsonutil"
)

// ValidateCacheOutcomeJSON rejects unknown typed fields before custom result
// unmarshallers can discard them. Dynamic arguments remain opaque.
func ValidateCacheOutcomeJSON(data []byte) error {
	if !utf8.Valid(data) || !json.Valid(data) {
		return errors.New("invalid cache JSON")
	}
	if err := jsonutil.ValidateUnicodeEscapes(data); err != nil {
		return err
	}
	return validateCacheJSONMembers(data, reflect.TypeFor[TestOutcome](), 0)
}

func validateCacheJSONMembers(data []byte, kind reflect.Type, depth int) error {
	if depth > 64 {
		return errors.New("cache JSON exceeds the supported nesting depth")
	}
	for kind.Kind() == reflect.Pointer {
		kind = kind.Elem()
	}
	if kind == reflect.TypeFor[copilot.ToolExecutionCompleteResult]() {
		if err := validateCacheToolResultJSON(data); err != nil {
			return err
		}
	}
	switch kind.Kind() {
	case reflect.Struct, reflect.Map:
		return validateCacheJSONObject(data, kind, depth)
	case reflect.Slice, reflect.Array:
		if bytes.TrimSpace(data)[0] == '[' {
			var items []json.RawMessage
			if err := json.Unmarshal(data, &items); err != nil {
				return err
			}
			for _, item := range items {
				if err := validateCacheJSONMembers(item, kind.Elem(), depth+1); err != nil {
					return err
				}
			}
		}
	}
	return nil // The subsequent typed decode validates shapes.
}

func validateCacheJSONObject(data []byte, kind reflect.Type, depth int) error {
	if bytes.TrimSpace(data)[0] != '{' {
		return nil
	}
	var fields map[string]reflect.Type
	if kind.Kind() == reflect.Struct {
		fields = nativeJSONFields(kind)
	} else if kind.Elem().Kind() == reflect.Interface {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if _, err := decoder.Token(); err != nil {
		return err
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok || seen[key] {
			return errors.New("invalid or duplicate cache JSON key")
		}
		seen[key] = true
		member := fields[key]
		if kind.Kind() == reflect.Map {
			member = kind.Elem()
		}
		if member == nil {
			return fmt.Errorf("unknown cache JSON field %q", key)
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return err
		}
		if err := validateCacheJSONMembers(raw, member, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// SDK union variants supply their wire discriminators through custom marshalers.
func validateCacheToolResultJSON(data []byte) error {
	var result *copilot.ToolExecutionCompleteResult
	if err := json.Unmarshal(data, &result); err != nil {
		return err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	var before, after any
	if err := json.Unmarshal(data, &before); err != nil {
		return err
	}
	if err := json.Unmarshal(encoded, &after); err != nil {
		return err
	}
	if !preservesJSONMembers(before, after) {
		return errors.New("unknown cache tool result JSON member")
	}
	return nil
}

func preservesJSONMembers(before, after any) bool {
	switch source := before.(type) {
	case map[string]any:
		target, _ := after.(map[string]any)
		for key, child := range source {
			if member, exists := target[key]; !exists || !preservesJSONMembers(child, member) {
				return false
			}
		}
	case []any:
		target, _ := after.([]any)
		return slices.EqualFunc(source, target, preservesJSONMembers)
	}
	return true
}
