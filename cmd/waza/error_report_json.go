package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/microsoft/waza/internal/usagetelemetry"
)

// ErrorFormatEnv selects the top-level error format. "json" replaces the
// message and fault line with one cli-error-1.0 JSON object on stderr.
const ErrorFormatEnv = "WAZA_ERROR_FORMAT"

const cliErrorSchemaVersion = "1.0"

// cliError is one cli-error-1.0 object (schemas/cli-error-1.0.schema.json).
type cliError struct {
	SchemaVersion string  `json:"schema_version"`
	Message       string  `json:"message"`
	ErrorCode     *string `json:"error_code"`
	Fault         *string `json:"fault"`
	Service       string  `json:"service,omitempty"`
	Hint          *string `json:"hint"`
	ExitCode      int     `json:"exit_code"`
}

func newCLIError(message string, exit int, fc failureContext, applies bool) cliError {
	report := cliError{SchemaVersion: cliErrorSchemaVersion, Message: message, ExitCode: exit}
	if !applies {
		return report
	}
	fault, hint := string(usagetelemetry.FaultWaza), unclassifiedHint
	if fc.commandLine {
		fault, hint = string(usagetelemetry.FaultUser), commandLineHint
	}
	if spec, ok := usagetelemetry.LookupError(fc.code); ok {
		code := string(fc.code)
		report.ErrorCode = &code
		fault, hint, report.Service = string(spec.Fault), spec.Hint, spec.Service
		if fc.usage != nil {
			hint = fc.usage.hint(hint)
		}
	}
	report.Fault, report.Hint = &fault, &hint
	return report
}

// writeJSONFailure prints one cli-error-1.0 object when WAZA_ERROR_FORMAT=json
// and reports whether it did.
func writeJSONFailure(diagnostics io.Writer, message string, exit int, fc failureContext, applies bool) bool {
	if !fc.annotate || os.Getenv(ErrorFormatEnv) != "json" {
		return false
	}
	body, err := json.Marshal(newCLIError(message, exit, fc, applies))
	if err != nil {
		return false
	}
	_, _ = fmt.Fprintln(diagnostics, string(body))
	return true
}
