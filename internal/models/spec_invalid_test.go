package models

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestErrInvalidEvalSpecExcludesReferencedResourceFailures(t *testing.T) {
	missing := testutil.FileURL(filepath.Join(t.TempDir(), "missing-schema.json"))
	matcher := classifierValidBody + fmt.Sprintf(`graders:
  - name: resource-matcher
    type: tool_calls
    config:
      expect:
        - tool: read_file
          args:
            path:
              json_schema: {$ref: %q}
`, missing)
	finiteExternal := "schemaVersion: '2.0'\nscenario: recovery\n" + classifierValidBody + `mcp_mocks:
  - name: host
    tools:
      ask_user:
        responses:
          - match_schema: {$ref: "https://schema.invalid/denied.json"}
            sequence: [{return: {answer: x}}]
`
	for name, tc := range map[string]struct {
		parse   func([]byte, string) (*EvalSpec, error)
		data    string
		invalid bool
	}{
		"native matcher missing schema":  {ParseEvalSpec, matcher, false},
		"finite MCP external reference":  {ParseEvalSpec, finiteExternal, false},
		"offline external matcher":       {ParseCapturedEvalSpecOffline, matcher, false},
		"syntax error":                   {ParseEvalSpec, "name: [unterminated\n", true},
		"field type":                     {ParseEvalSpec, classifierValidBody + "tasks: {path: task.yaml}\n", true},
		"captured syntax error":          {ParseCapturedEvalSpecOffline, "name: [unterminated\n", true},
		"captured field type":            {ParseCapturedEvalSpecOffline, classifierValidBody + "tasks: {path: task.yaml}\n", true},
		"captured invalid configuration": {ParseCapturedEvalSpecOffline, "name: x\nconfig:\n  workspace_capture: bogus\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := tc.parse([]byte(tc.data), "eval.yaml")
			require.Error(t, err)
			require.Equal(t, tc.invalid, errors.Is(err, ErrInvalidEvalSpec), "%v", err)
		})
	}
}

func TestErrInvalidEvalSpecPreservesDiagnosticAndReadErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eval.yaml")
	require.NoError(t, os.WriteFile(path, []byte("name: [unterminated\n"), 0o600))
	_, err := LoadEvalSpec(path)
	require.ErrorIs(t, err, ErrInvalidEvalSpec)
	require.Contains(t, err.Error(), "parsing eval spec YAML")
	require.NotContains(t, err.Error(), ErrInvalidEvalSpec.Error(), "the mark must not change the message")

	_, err = LoadEvalSpec(filepath.Join(t.TempDir(), "absent.yaml"))
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NotErrorIs(t, err, ErrInvalidEvalSpec)
}
