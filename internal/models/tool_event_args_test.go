package models_test

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestToolEventArgumentPresence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wire       string
		present    bool
		wantOutput string
	}{
		{"omitted", `{"tool_name":"read"}`, false, `{"turn":0,"sequence":0,"tool_name":"read","success":false}`},
		{"empty", `{"tool_name":"read","args":{}}`, true, `{"turn":0,"sequence":0,"tool_name":"read","args":{},"success":false}`},
		{"null", `{"tool_name":"read","args":null}`, true, `{"turn":0,"sequence":0,"tool_name":"read","success":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var event models.ToolEvent
			require.NoError(t, json.Unmarshal([]byte(tc.wire), &event))
			require.Equal(t, tc.present, event.HasArgs())

			data, err := json.Marshal(event)
			require.NoError(t, err)
			require.JSONEq(t, tc.wantOutput, string(data))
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
