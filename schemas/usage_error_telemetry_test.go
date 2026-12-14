package schemas_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
)

const (
	usageErrorSchemaSHA256   = "0ca268aa4d3bee20ace8cfb5061988b17c7fca73f522f70bf78f4b60a2a8cb92"
	usageErrorTaxonomySHA256 = "68ef457439419060c217c5d103dc2f3526c86a7c9baa21e7e85ff484e05e414d"
	usageErrorManifestSHA256 = "5b84e12005bc9e5cacbfc5d1fe1d8cbe4a8af7dde354a7ff2f8222d94a51f35a"
)

type usageErrorFixtureManifest struct {
	Artifacts []struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	} `json:"artifacts"`
	Fixtures []struct {
		Path     string `json:"path"`
		Expected string `json:"expected"`
		SHA256   string `json:"sha256"`
	} `json:"fixtures"`
	BodyBoundary struct {
		Fixture         string `json:"fixture"`
		AcceptedFixture string `json:"accepted_fixture"`
		RejectedFixture string `json:"rejected_fixture"`
		AcceptedBytes   int    `json:"accepted_bytes"`
		RejectedBytes   int    `json:"rejected_bytes"`
	} `json:"body_boundary"`
}

func TestUsageErrorTelemetryCanonicalArtifacts(t *testing.T) {
	schemaBytes := []byte(schemas.UsageErrorTelemetrySchemaJSON)
	require.Equal(t, usageErrorSchemaSHA256, digest(canonicalLF(t, schemaBytes)))

	taxonomyBytes := []byte(schemas.UsageErrorTelemetryTaxonomyJSON)
	require.Equal(t, usageErrorTaxonomySHA256, digest(canonicalLF(t, taxonomyBytes)))

	manifestPath := filepath.Join("testdata", "usage-error-telemetry-1.2", "manifest.json")
	manifestBytes := canonicalFile(t, manifestPath)
	require.Equal(t, usageErrorManifestSHA256, digest(manifestBytes))

	var schema map[string]any
	require.NoError(t, json.Unmarshal(schemaBytes, &schema))
	walkJSON(t, schema, func(value string) {
		require.True(t, strings.HasPrefix(value, "#"), "schema ref %q is not internal", value)
	})
	require.NotContains(t, string(schemaBytes), "companion")
	require.NotContains(t, string(schemaBytes), "command_setup_error")
	require.NotContains(t, string(schemaBytes), "command_runtime_error")
	require.NotContains(t, string(schemaBytes), "execution_error\"")
	require.NotContains(t, string(schemaBytes), `"mock"`)
	require.NotContains(t, string(schemaBytes), "copilot_session_resume_failed")
	require.Contains(t, string(schemaBytes), `"max_body_bytes": 4096`)

	var commands struct {
		Defs struct {
			Command struct {
				Enum []string `json:"enum"`
			} `json:"command"`
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(schemaBytes, &commands))
	require.ElementsMatch(t, []string{"aggregate", "isolation preflight", "runner run"}, commands.Defs.Command.Enum)

	var taxonomy struct {
		Entries []struct {
			TaxonomyVersion string `json:"taxonomy_version"`
			ErrorCode       string `json:"error_code"`
			ErrorStage      string `json:"error_stage"`
			Category        string `json:"category"`
			Severity        string `json:"severity"`
			Classification  string `json:"classification"`
			Source          struct {
				Kind     string `json:"kind"`
				Value    string `json:"value"`
				Package  string `json:"package"`
				Boundary string `json:"boundary"`
			} `json:"source"`
			Coordinates []struct {
				Event           string  `json:"event"`
				Command         string  `json:"command"`
				Surface         *string `json:"surface"`
				ExecutionMode   string  `json:"execution_mode"`
				Outcome         string  `json:"outcome"`
				TaxonomyVersion string  `json:"taxonomy_version"`
				ErrorCode       string  `json:"error_code"`
				ErrorStage      string  `json:"error_stage"`
				Classification  string  `json:"classification"`
			} `json:"coordinates"`
		} `json:"entries"`
		Grouping struct {
			Tuple    []string `json:"tuple"`
			Excluded []string `json:"excluded"`
		} `json:"grouping"`
	}
	require.NoError(t, json.Unmarshal(taxonomyBytes, &taxonomy))
	wantCodes := []string{
		"aggregate_invalid_input",
		"copilot_auth_failed",
		"copilot_provider_failed",
		"copilot_session_create_failed",
		"copilot_session_send_failed",
		"copilot_start_failed",
		"isolation_invalid_input",
	}
	wantMappings := map[string]struct {
		stage, classification string
	}{
		"aggregate_invalid_input":       {stage: "input", classification: "expected_configuration"},
		"isolation_invalid_input":       {stage: "input", classification: "expected_configuration"},
		"copilot_provider_failed":       {stage: "initialize", classification: "expected_configuration"},
		"copilot_auth_failed":           {stage: "initialize", classification: "expected_configuration"},
		"copilot_start_failed":          {stage: "initialize", classification: "operational"},
		"copilot_session_create_failed": {stage: "execute", classification: "operational"},
		"copilot_session_send_failed":   {stage: "execute", classification: "operational"},
	}
	gotCodes := make([]string, 0, len(taxonomy.Entries))
	for _, entry := range taxonomy.Entries {
		mapping, ok := wantMappings[entry.ErrorCode]
		require.True(t, ok, entry.ErrorCode)
		require.Equal(t, mapping.stage, entry.ErrorStage)
		require.Equal(t, mapping.classification, entry.Classification)
		require.Equal(t, "1.0", entry.TaxonomyVersion)
		require.NotEmpty(t, entry.Category)
		require.Equal(t, "error", entry.Severity)
		require.Contains(t, []string{"expected_configuration", "operational"}, entry.Classification)
		require.Contains(t, []string{"sentinel", "typed_error"}, entry.Source.Kind)
		require.NotEmpty(t, entry.Source.Value)
		require.NotEmpty(t, entry.Source.Package)
		require.NotEmpty(t, entry.Source.Boundary)
		require.NotEmpty(t, entry.Coordinates)
		for _, coordinate := range entry.Coordinates {
			require.Contains(t, []string{"command_completed", "execution_completed"}, coordinate.Event)
			require.NotEmpty(t, coordinate.Command)
			require.NotEqual(t, "root", coordinate.Command)
			require.NotEqual(t, "unknown", coordinate.Command)
			require.NotEmpty(t, coordinate.Outcome)
			require.Equal(t, entry.TaxonomyVersion, coordinate.TaxonomyVersion)
			require.Equal(t, entry.ErrorCode, coordinate.ErrorCode)
			require.Equal(t, entry.ErrorStage, coordinate.ErrorStage)
			require.Equal(t, entry.Classification, coordinate.Classification)
			if coordinate.Command == "runner run" {
				require.Equal(t, "execution_completed", coordinate.Event)
				require.Equal(t, "error", coordinate.Outcome)
				require.Equal(t, "live", coordinate.ExecutionMode)
				require.Equal(t, "runner_unit", *coordinate.Surface)
			} else {
				require.Equal(t, "command_completed", coordinate.Event)
				require.Equal(t, "runtime_error", coordinate.Outcome)
				require.Empty(t, coordinate.ExecutionMode)
				require.Nil(t, coordinate.Surface)
			}
		}
		gotCodes = append(gotCodes, entry.ErrorCode)
	}
	slices.Sort(gotCodes)
	require.Equal(t, wantCodes, gotCodes)
	require.Equal(t, []string{"taxonomy_version", "command", "error_code", "error_stage"}, taxonomy.Grouping.Tuple)
	require.Contains(t, taxonomy.Grouping.Excluded, "event_id")
	require.Contains(t, taxonomy.Grouping.Excluded, "installation_id")
}

func TestUsageErrorTelemetryConformanceFixtures(t *testing.T) {
	root := filepath.Join("testdata", "usage-error-telemetry-1.2")
	manifestBytes := canonicalFile(t, filepath.Join(root, "manifest.json"))

	var manifest usageErrorFixtureManifest
	require.NoError(t, json.Unmarshal(manifestBytes, &manifest))
	for _, artifact := range manifest.Artifacts {
		data := canonicalFile(t, filepath.Join(root, artifact.Path))
		require.Equal(t, artifact.SHA256, digest(data), artifact.Path)
	}

	retained := map[string]bool{"manifest.json": true}
	for _, fixture := range manifest.Fixtures {
		require.False(t, retained[fixture.Path], "fixture listed more than once: %s", fixture.Path)
		retained[fixture.Path] = true
		t.Run(fixture.Path, func(t *testing.T) {
			data := canonicalFile(t, filepath.Join(root, fixture.Path))
			require.Equal(t, fixture.SHA256, digest(data), fixture.Path)
			validationErr := schemas.ValidateUsageErrorTelemetryEvent(data)
			switch fixture.Expected {
			case "valid":
				require.NoError(t, validationErr)
			case "invalid":
				require.Error(t, validationErr)
			case "legacy-valid":
				require.NoError(t, usagetelemetry.ValidateEvent(data))
				require.Error(t, validationErr, "legacy evidence must not be relabeled as 1.2")
				var fields map[string]any
				require.NoError(t, json.Unmarshal(data, &fields))
				require.Contains(t, []any{"1.0", "1.1"}, fields["schema_version"])
				require.NotContains(t, fields, "taxonomy_version")
				require.NotContains(t, fields, "error_code")
				require.NotContains(t, fields, "error_stage")
			default:
				t.Fatalf("unknown expected result %q", fixture.Expected)
			}
			switch fixture.Path {
			case "invalid-duplicate-field.json":
				require.EqualError(t, validationErr, "usage error event contains duplicate field")
			case "invalid-case-aliased-field.json":
				require.EqualError(t, validationErr, "usage error event contains case-aliased fields")
			case "invalid-chat.json", "invalid-context.json", "invalid-hash.json",
				"invalid-ip.json", "invalid-raw-text.json":
				require.EqualError(t, validationErr, "usage error event contains unknown field")
			case "invalid-missing-installation-id.json", "invalid-success-with-error-fields.json":
				require.EqualError(t, validationErr, "usage error event does not satisfy schema 1.2")
			}
		})
	}
	for _, required := range []string{
		"valid-command-aggregate-invalid.json",
		"valid-command-isolation-invalid.json",
		"valid-execution-runner-auth.json",
		"valid-execution-runner-create.json",
		"valid-execution-runner-send.json",
		"invalid-command-run-auth.json",
		"invalid-execution-run-create.json",
		"invalid-execution-runner-mock-send.json",
		"invalid-execution-runner-resume.json",
		"invalid-missing-installation-id.json",
		"invalid-success-with-error-fields.json",
	} {
		require.True(t, retained[required], "required envelope fixture missing: %s", required)
	}

	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	actual := map[string]bool{}
	for _, entry := range entries {
		require.False(t, entry.IsDir(), "fixture directory contains stale nested directory %s", entry.Name())
		actual[entry.Name()] = true
	}
	require.Equal(t, retained, actual, "fixture directory and manifest must contain the same retained files")
}

func TestUsageErrorTelemetryOccurrenceAndBodyBoundary(t *testing.T) {
	root := filepath.Join("testdata", "usage-error-telemetry-1.2")
	read := func(name string) []byte {
		t.Helper()
		return canonicalFile(t, filepath.Join(root, name))
	}

	retryA := read("valid-occurrence-retry-a.json")
	retryB := read("valid-occurrence-retry-b.json")
	distinct := read("valid-occurrence-distinct.json")
	require.Equal(t, retryA, retryB, "a transport retry must reuse exact bytes and occurrence ID")
	var a, d map[string]any
	require.NoError(t, json.Unmarshal(retryA, &a))
	require.NoError(t, json.Unmarshal(distinct, &d))
	require.NotEqual(t, a["event_id"], d["event_id"])
	delete(a, "event_id")
	delete(d, "event_id")
	require.Equal(t, a, d, "the only occurrence identity difference must be event_id")

	manifestBytes := canonicalFile(t, filepath.Join(root, "manifest.json"))
	var manifest usageErrorFixtureManifest
	require.NoError(t, json.Unmarshal(manifestBytes, &manifest))
	base := read(manifest.BodyBoundary.Fixture)
	accepted := read(manifest.BodyBoundary.AcceptedFixture)
	require.Len(t, accepted, manifest.BodyBoundary.AcceptedBytes)
	require.Equal(t, accepted[:len(base)], base)
	require.Equal(t, bytes.Repeat([]byte("\n"), manifest.BodyBoundary.AcceptedBytes-len(base)), accepted[len(base):])
	require.NoError(t, schemas.ValidateUsageErrorTelemetryEvent(accepted))
	rejected := read(manifest.BodyBoundary.RejectedFixture)
	require.Len(t, rejected, manifest.BodyBoundary.RejectedBytes)
	require.Equal(t, append(bytes.Clone(accepted), '\n'), rejected)
	require.ErrorContains(t, schemas.ValidateUsageErrorTelemetryEvent(rejected), "exceeds 4096 bytes")
}

func TestUsageErrorTelemetryRejectsWithoutEchoingInput(t *testing.T) {
	require.EqualError(t, schemas.ValidateUsageErrorTelemetryEvent([]byte(`{"schema_version":`)),
		"usage error event is not valid JSON")
	invalid := []byte(`{"schema_version":"1.2","event_id":"sensitive-canary"}`)
	err := schemas.ValidateUsageErrorTelemetryEvent(invalid)
	require.EqualError(t, err, "usage error event does not satisfy schema 1.2")
	require.NotContains(t, err.Error(), "sensitive-canary")
	unknown := schemas.ValidateUsageErrorTelemetryEvent([]byte(`{"private":"sensitive-canary"}`))
	require.EqualError(t, unknown, "usage error event contains unknown field")
	require.NotContains(t, unknown.Error(), "sensitive-canary")
}

func canonicalFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err, path)
	require.True(t, utf8.Valid(data), "%s is not UTF-8", path)
	require.NotContains(t, string(data), "\r", "%s contains CR bytes", path)
	return data
}

func canonicalLF(t *testing.T, data []byte) []byte {
	t.Helper()
	normalized := []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
	require.Equal(t, data, normalized, "canonical JSON artifacts must already use LF")
	require.NotContains(t, string(normalized), "\r", "canonical JSON artifacts must not contain lone CR bytes")
	return normalized
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum)
}

func walkJSON(t *testing.T, value any, checkRef func(string)) {
	t.Helper()
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if key == "$ref" {
				ref, ok := child.(string)
				require.True(t, ok)
				checkRef(ref)
			}
			walkJSON(t, child, checkRef)
		}
	case []any:
		for _, child := range value {
			walkJSON(t, child, checkRef)
		}
	}
}
