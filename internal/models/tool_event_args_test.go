package models_test

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestToolEventArgumentPresenceAndNumberPrecision(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wire       string
		present    bool
		wantNumber bool
	}{
		{"omitted", `{"tool_name":"read"}`, false, false},
		{"empty", `{"tool_name":"read","args":{}}`, true, false},
		{"null", `{"tool_name":"read","args":null}`, true, false},
		{"number", `{"tool_name":"read","args":{"value":9007199254740993}}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var event models.ToolEvent
			require.NoError(t, json.Unmarshal([]byte(tc.wire), &event))
			require.Equal(t, tc.present, event.HasArgs())
			if tc.wantNumber {
				args := event.Args.(map[string]any)
				require.Equal(t, json.Number("9007199254740993"), args["value"])
			}

			data, err := json.Marshal(event)
			require.NoError(t, err)
			if tc.name == "omitted" {
				require.NotContains(t, string(data), `"args"`)
			} else {
				require.Contains(t, string(data), `"args"`)
			}
		})
	}
}

func TestToolEventPreservesExactResultNumbers(t *testing.T) {
	var event models.ToolEvent
	require.NoError(t, json.Unmarshal([]byte(
		`{"tool_name":"read","args":{"value":9007199254740993},"result":{"value":9007199254740993}}`,
	), &event))

	args := event.Args.(map[string]any)
	require.Equal(t, json.Number("9007199254740993"), args["value"])
	result := event.Result.(map[string]any)
	require.Equal(t, json.Number("9007199254740993"), result["value"])
}
