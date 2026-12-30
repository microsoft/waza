package schemas

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/microsoft/waza/internal/schemaloader"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	// UsageErrorTelemetryMaxBytes is the exact JSON-encoded body budget for
	// one prequeue or collector occurrence.
	UsageErrorTelemetryMaxBytes   = 4096
	usageErrorTelemetrySchemaID   = "https://microsoft.github.io/waza/schemas/usage-error-telemetry-1.2.schema.json"
	usageErrorTelemetry13SchemaID = "https://microsoft.github.io/waza/schemas/usage-error-telemetry-1.3.schema.json"
	usageErrorTelemetry14SchemaID = "https://microsoft.github.io/waza/schemas/usage-error-telemetry-1.4.schema.json"
	usageErrorTelemetry15SchemaID = "https://microsoft.github.io/waza/schemas/usage-error-telemetry-1.5.schema.json"
)

var (
	errUsageErrorDuplicateField    = errors.New("usage error event contains duplicate field")
	errUsageErrorCaseAliasedFields = errors.New("usage error event contains case-aliased fields")
	errUsageErrorUnknownField      = errors.New("usage error event contains unknown field")
)

var usageErrorTelemetryFields = map[string]struct{}{
	"schema_version":    {},
	"event_id":          {},
	"event":             {},
	"waza_version":      {},
	"os":                {},
	"arch":              {},
	"distribution":      {},
	"ci":                {},
	"installation_id":   {},
	"command":           {},
	"outcome":           {},
	"duration_bucket":   {},
	"surface":           {},
	"execution_mode":    {},
	"task_count_bucket": {},
	"taxonomy_version":  {},
	"error_code":        {},
	"error_stage":       {},
}

var compiledUsageErrorTelemetrySchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileOfflineSchema(usageErrorTelemetrySchemaID, UsageErrorTelemetrySchemaJSON)
})

var compiledUsageErrorTelemetry13Schema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileOfflineSchema(usageErrorTelemetry13SchemaID, UsageErrorTelemetry13SchemaJSON)
})

var compiledUsageErrorTelemetry14Schema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileOfflineSchema(usageErrorTelemetry14SchemaID, UsageErrorTelemetry14SchemaJSON)
})

var compiledUsageErrorTelemetry15Schema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileOfflineSchema(usageErrorTelemetry15SchemaID, UsageErrorTelemetry15SchemaJSON)
})

func compileOfflineSchema(id, raw string) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(schemaloader.Offline{})
	if err := compiler.AddResource(id, doc); err != nil {
		return nil, err
	}
	return compiler.Compile(id)
}

// ValidateUsageErrorTelemetryEvent validates one exact schema-1.2 usage event
// body before lossy object decoding. Schema 1.2 is the 1.0 command_completed or
// execution_completed event carrying a typed error classification; 1.0 and 1.1
// events remain validated by usagetelemetry.ValidateEvent.
func ValidateUsageErrorTelemetryEvent(body []byte) error {
	return validateUsageErrorEvent(body, compiledUsageErrorTelemetrySchema, "1.2")
}

// ValidateUsageErrorTelemetry13Event validates one exact schema-1.3 usage
// event body (taxonomy 1.1 waza run input coordinates) with the same
// pre-decoding checks as schema 1.2.
func ValidateUsageErrorTelemetry13Event(body []byte) error {
	return validateUsageErrorEvent(body, compiledUsageErrorTelemetry13Schema, "1.3")
}

// ValidateUsageErrorTelemetry14Event validates one exact schema-1.4 usage
// event body (taxonomy 1.2 waza run coordinates after spec loading) with the
// same pre-decoding checks as schema 1.2.
func ValidateUsageErrorTelemetry14Event(body []byte) error {
	return validateUsageErrorEvent(body, compiledUsageErrorTelemetry14Schema, "1.4")
}

// ValidateUsageErrorTelemetry15Event validates one exact schema-1.5 usage
// event body (taxonomy 1.3 coordinates: waza run runtime errors, command-line
// and pre-entry setup errors) with the same pre-decoding checks as schema 1.2.
func ValidateUsageErrorTelemetry15Event(body []byte) error {
	return validateUsageErrorEvent(body, compiledUsageErrorTelemetry15Schema, "1.5")
}

func validateUsageErrorEvent(body []byte, compile func() (*jsonschema.Schema, error), version string) error {
	if len(body) > UsageErrorTelemetryMaxBytes {
		return fmt.Errorf("usage error event exceeds %d bytes", UsageErrorTelemetryMaxBytes)
	}
	if err := validateOriginalFieldNames(body); err != nil {
		if errors.Is(err, errUsageErrorDuplicateField) ||
			errors.Is(err, errUsageErrorCaseAliasedFields) ||
			errors.Is(err, errUsageErrorUnknownField) {
			return err
		}
		return errors.New("usage error event is not valid JSON")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return errors.New("usage error event is not valid JSON")
	}
	compiled, err := compile()
	if err != nil {
		return err
	}
	if err := compiled.Validate(doc); err != nil {
		return fmt.Errorf("usage error event does not satisfy schema %s", version)
	}
	return nil
}

// validateOriginalFieldNames walks the original token stream so unknown,
// duplicate and case-aliased names cannot disappear during object decoding.
func validateOriginalFieldNames(body []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := validateOriginalJSONValue(decoder, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return errors.New("usage error event contains trailing JSON data")
		}
		return err
	}
	return nil
}

func validateOriginalJSONValue(decoder *json.Decoder, depth int) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		return validateOriginalJSONObject(decoder, depth)
	case '[':
		return validateOriginalJSONArray(decoder, depth)
	default:
		return errors.New("usage error event contains unexpected delimiter")
	}
}

func validateOriginalJSONObject(decoder *json.Decoder, depth int) error {
	seen := map[string]string{}
	for decoder.More() {
		if err := admitOriginalJSONKey(decoder, depth, seen); err != nil {
			return err
		}
		if err := validateOriginalJSONValue(decoder, depth+1); err != nil {
			return err
		}
	}
	return expectOriginalJSONEnd(decoder, '}', "usage error event object is not closed")
}

func admitOriginalJSONKey(decoder *json.Decoder, depth int, seen map[string]string) error {
	keyToken, err := decoder.Token()
	if err != nil {
		return err
	}
	key, ok := keyToken.(string)
	if !ok {
		return errors.New("usage error event object key is not a string")
	}
	folded := strings.ToLower(key)
	if previous, exists := seen[folded]; exists {
		if previous == key {
			return errUsageErrorDuplicateField
		}
		return errUsageErrorCaseAliasedFields
	}
	if depth == 0 {
		if _, ok := usageErrorTelemetryFields[key]; !ok {
			return errUsageErrorUnknownField
		}
	}
	seen[folded] = key
	return nil
}

func validateOriginalJSONArray(decoder *json.Decoder, depth int) error {
	for decoder.More() {
		if err := validateOriginalJSONValue(decoder, depth+1); err != nil {
			return err
		}
	}
	return expectOriginalJSONEnd(decoder, ']', "usage error event array is not closed")
}

func expectOriginalJSONEnd(decoder *json.Decoder, delim json.Delim, message string) error {
	end, err := decoder.Token()
	if err != nil {
		return err
	}
	if end != delim {
		return errors.New(message)
	}
	return nil
}
