package graders

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/graders/argmatcher"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestToolConstraintCanonicalArgumentPresenceAndPolarity(t *testing.T) {
	authMatcher := map[string]argmatcher.Matcher{
		"query": {Kind: argmatcher.KindEquals, Equals: "auth"},
	}
	decodedNull := decodeConstraintEvent(t, `{"sequence":1,"tool_call_id":"call","tool_name":"search","args":null}`)
	decodedScalar := decodeConstraintEvent(t, `{"sequence":1,"tool_call_id":"call","tool_name":"search","args":"auth"}`)
	decodedArray := decodeConstraintEvent(t, `{"sequence":1,"tool_call_id":"call","tool_name":"search","args":[]}`)

	for _, field := range []string{"expect_tools", "reject_tools", "allow_only"} {
		t.Run(field, func(t *testing.T) {
			params := models.ToolConstraintGraderParameters{}
			specs := []models.ToolSpecParameters{{Tool: "search", Args: authMatcher}}
			switch field {
			case "expect_tools":
				params.ExpectTools = specs
			case "reject_tools":
				params.RejectTools = specs
			case "allow_only":
				params.AllowOnly = &specs
			}
			grader, err := NewToolConstraintGrader(field, params)
			require.NoError(t, err)
			call := models.ToolCall{
				ID: "call", Name: "search", Success: true,
				Arguments: models.ToolCallArgs{Extra: map[string]any{"query": "auth"}},
			}

			for _, tc := range []struct {
				name    string
				events  []models.ToolEvent
				passed  bool
				wantErr bool
			}{
				{"no events", nil, field != "reject_tools", false},
				{"absent args", []models.ToolEvent{{Sequence: 1, ToolCallID: "call", ToolName: "search"}}, field != "reject_tools", false},
				{"empty args", []models.ToolEvent{{Sequence: 1, ToolCallID: "call", ToolName: "search", Args: map[string]any{}}}, field == "reject_tools", false},
				{"explicit null", []models.ToolEvent{decodedNull}, false, true},
				{"scalar", []models.ToolEvent{decodedScalar}, false, true},
				{"array", []models.ToolEvent{decodedArray}, false, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					result, err := grader.Grade(t.Context(), &Context{
						Session:    &models.SessionDigest{ToolCalls: []models.ToolCall{call}},
						ToolEvents: tc.events,
					})
					if tc.wantErr {
						require.ErrorContains(t, err, "canonical tool arguments")
						require.Nil(t, result)
						return
					}
					require.NoError(t, err)
					require.Equal(t, tc.passed, result.Passed)
				})
			}
		})
	}
}

func TestToolConstraintCanonicalCorrelationControls(t *testing.T) {
	authMatcher := map[string]argmatcher.Matcher{
		"query": {Kind: argmatcher.KindEquals, Equals: "auth"},
	}
	newGrader := func(t *testing.T) *toolConstraintGrader {
		t.Helper()
		grader, err := NewToolConstraintGrader("expected", models.ToolConstraintGraderParameters{
			ExpectTools: []models.ToolSpecParameters{{Tool: "^search$", Args: authMatcher}},
		})
		require.NoError(t, err)
		return grader
	}
	grade := func(t *testing.T, calls []models.ToolCall, events []models.ToolEvent) (*models.GraderResults, error) {
		t.Helper()
		return newGrader(t).Grade(t.Context(), &Context{
			Session:    &models.SessionDigest{ToolCalls: calls},
			ToolEvents: events,
		})
	}

	t.Run("reordered by ID", func(t *testing.T) {
		result, err := grade(t,
			[]models.ToolCall{{ID: "a", Name: "search"}, {ID: "b", Name: "other"}},
			[]models.ToolEvent{
				{Sequence: 1, ToolCallID: "b", ToolName: "other", Args: map[string]any{"ignored": true}},
				{Sequence: 2, ToolCallID: "a", ToolName: "search", Args: map[string]any{"query": "auth"}},
			},
		)
		require.NoError(t, err)
		require.True(t, result.Passed)
	})

	t.Run("sequence with one missing ID", func(t *testing.T) {
		result, err := grade(t,
			[]models.ToolCall{{ID: "a", Name: "search"}},
			[]models.ToolEvent{{
				Sequence: 1, ToolName: "search", Args: map[string]any{"query": "auth"},
			}},
		)
		require.NoError(t, err)
		require.True(t, result.Passed)
	})

	t.Run("candidate event owned by another digest call is absent", func(t *testing.T) {
		result, err := grade(t,
			[]models.ToolCall{
				{ID: "a", Name: "search", Arguments: models.ToolCallArgs{Extra: map[string]any{"query": "auth"}}},
				{ID: "b", Name: "other"},
			},
			[]models.ToolEvent{{
				Sequence: 1, ToolCallID: "b", ToolName: "other", Args: map[string]any{"query": "other"},
			}},
		)
		require.NoError(t, err)
		require.True(t, result.Passed)
	})

	t.Run("position with missing sequence and ID", func(t *testing.T) {
		result, err := grade(t,
			[]models.ToolCall{{Name: "search"}},
			[]models.ToolEvent{{ToolName: "search", Args: map[string]any{"query": "auth"}}},
		)
		require.NoError(t, err)
		require.True(t, result.Passed)
	})

	t.Run("ambiguous sequence", func(t *testing.T) {
		_, err := grade(t,
			[]models.ToolCall{{Name: "search"}},
			[]models.ToolEvent{
				{Sequence: 1, ToolName: "search", Args: map[string]any{"query": "auth"}},
				{Sequence: 1, ToolName: "search", Args: map[string]any{"query": "other"}},
			},
		)
		require.ErrorContains(t, err, "ambiguous canonical tool event")
	})

	t.Run("duplicate canonical ID across all events", func(t *testing.T) {
		_, err := grade(t,
			[]models.ToolCall{{Name: "search"}},
			[]models.ToolEvent{
				{Sequence: 1, ToolCallID: "x", ToolName: "search", Args: map[string]any{"query": "auth"}},
				{Sequence: 2, ToolCallID: "x", ToolName: "other"},
			},
		)
		require.ErrorContains(t, err, "duplicate canonical tool event ID")
	})

	t.Run("owned event cannot be reused positionally", func(t *testing.T) {
		result, err := grade(t,
			[]models.ToolCall{{Name: "search"}, {ID: "x", Name: "other"}},
			[]models.ToolEvent{{Sequence: 1, ToolCallID: "x", ToolName: "search", Args: map[string]any{"query": "auth"}}},
		)
		require.NoError(t, err)
		require.False(t, result.Passed)
	})

	t.Run("duplicate digest ID", func(t *testing.T) {
		_, err := grade(t,
			[]models.ToolCall{{ID: "x", Name: "search"}, {ID: "x", Name: "search"}},
			[]models.ToolEvent{{Sequence: 1, ToolCallID: "x", ToolName: "search", Args: map[string]any{"query": "auth"}}},
		)
		require.ErrorContains(t, err, "duplicate digest tool call ID")
	})

	t.Run("conflicting names", func(t *testing.T) {
		_, err := grade(t,
			[]models.ToolCall{{ID: "x", Name: "search"}},
			[]models.ToolEvent{{ToolCallID: "x", ToolName: "write", Args: map[string]any{"query": "auth"}}},
		)
		require.ErrorContains(t, err, "conflicting tool names")
	})

	t.Run("source qualified alias", func(t *testing.T) {
		grader, err := NewToolConstraintGrader("alias", models.ToolConstraintGraderParameters{
			ExpectTools: []models.ToolSpecParameters{{Tool: "^view$", Args: authMatcher}},
		})
		require.NoError(t, err)
		result, err := grader.Grade(t.Context(), &Context{
			Session: &models.SessionDigest{ToolCalls: []models.ToolCall{{ID: "x", Name: "view"}}},
			ToolEvents: []models.ToolEvent{{
				ToolCallID: "x", ToolName: "builtin:fileRead", Args: map[string]any{"query": "auth"},
			}},
		})
		require.NoError(t, err)
		require.True(t, result.Passed)
	})

	t.Run("source qualified conflict", func(t *testing.T) {
		grader, err := NewToolConstraintGrader("source-conflict", models.ToolConstraintGraderParameters{
			ExpectTools: []models.ToolSpecParameters{{Tool: `^mcp:alpha-search$`, Args: authMatcher}},
		})
		require.NoError(t, err)
		_, err = grader.Grade(t.Context(), &Context{
			Session: &models.SessionDigest{ToolCalls: []models.ToolCall{{ID: "x", Name: "mcp:alpha-search"}}},
			ToolEvents: []models.ToolEvent{{
				ToolCallID: "x", ToolName: "mcp:beta-search", Args: map[string]any{"query": "auth"},
			}},
		})
		require.ErrorContains(t, err, "conflicting tool names")
	})

	t.Run("unrelated malformed event", func(t *testing.T) {
		nullEvent := decodeConstraintEvent(t, `{"sequence":2,"tool_call_id":"other","tool_name":"other","args":null}`)
		result, err := grade(t,
			[]models.ToolCall{{ID: "search", Name: "search"}, {ID: "other", Name: "other"}},
			[]models.ToolEvent{
				{Sequence: 1, ToolCallID: "search", ToolName: "search", Args: map[string]any{"query": "auth"}},
				nullEvent,
			},
		)
		require.NoError(t, err)
		require.True(t, result.Passed)
	})

	t.Run("name only ignores malformed canonical args", func(t *testing.T) {
		grader, err := NewToolConstraintGrader("name-only", models.ToolConstraintGraderParameters{
			ExpectTools: []models.ToolSpecParameters{{Tool: "^search$"}},
		})
		require.NoError(t, err)
		result, err := grader.Grade(t.Context(), &Context{
			Session:    &models.SessionDigest{ToolCalls: []models.ToolCall{{ID: "x", Name: "search"}}},
			ToolEvents: []models.ToolEvent{decodeConstraintEvent(t, `{"tool_call_id":"x","tool_name":"search","args":null}`)},
		})
		require.NoError(t, err)
		require.True(t, result.Passed)
	})
}

func TestToolConstraintCanonicalStringPatternsRequireStrings(t *testing.T) {
	for _, field := range []string{"command_pattern", "path_pattern", "skill_pattern"} {
		for _, polarity := range []string{"expect_tools", "reject_tools", "allow_only"} {
			t.Run(field+"/"+polarity, func(t *testing.T) {
				spec := models.ToolSpecParameters{Tool: "search"}
				switch field {
				case "command_pattern":
					spec.CommandPattern = "^$"
				case "path_pattern":
					spec.PathPattern = "^$"
				case "skill_pattern":
					spec.SkillPattern = "^$"
				}
				params := models.ToolConstraintGraderParameters{}
				specs := []models.ToolSpecParameters{spec}
				switch polarity {
				case "expect_tools":
					params.ExpectTools = specs
				case "reject_tools":
					params.RejectTools = specs
				case "allow_only":
					params.AllowOnly = &specs
				}
				grader, err := NewToolConstraintGrader("typed-pattern", params)
				require.NoError(t, err)

				key := strings.TrimSuffix(field, "_pattern")
				for _, tc := range []struct {
					name    string
					args    map[string]any
					matches bool
				}{
					{"empty string", map[string]any{key: ""}, true},
					{"nonempty string", map[string]any{key: "other"}, false},
					{"number", map[string]any{key: json.Number("42")}, false},
					{"boolean", map[string]any{key: true}, false},
					{"null", map[string]any{key: nil}, false},
					{"absent", map[string]any{}, false},
				} {
					t.Run(tc.name, func(t *testing.T) {
						result, err := grader.Grade(t.Context(), &Context{
							Session: &models.SessionDigest{ToolCalls: []models.ToolCall{{
								ID: "call", Name: "search",
							}}},
							ToolEvents: []models.ToolEvent{{
								Sequence: 1, ToolCallID: "call", ToolName: "search", Args: tc.args,
							}},
						})
						require.NoError(t, err)
						wantPassed := tc.matches
						if polarity == "reject_tools" {
							wantPassed = !wantPassed
						}
						require.Equal(t, wantPassed, result.Passed)
					})
				}
			})
		}
	}
}

func TestToolConstraintDigestOnlyEmptyCommandMatchesLegacyPattern(t *testing.T) {
	for _, polarity := range []string{"expect_tools", "reject_tools", "allow_only"} {
		t.Run(polarity, func(t *testing.T) {
			specs := []models.ToolSpecParameters{{
				Tool: "search", CommandPattern: "^$",
			}}
			params := models.ToolConstraintGraderParameters{}
			switch polarity {
			case "expect_tools":
				params.ExpectTools = specs
			case "reject_tools":
				params.RejectTools = specs
			case "allow_only":
				params.AllowOnly = &specs
			}
			grader, err := NewToolConstraintGrader("digest-empty", params)
			require.NoError(t, err)

			result, err := grader.Grade(t.Context(), &Context{
				Session: &models.SessionDigest{ToolCalls: []models.ToolCall{{
					Name: "search",
					Arguments: models.ToolCallArgs{
						Command: "",
						Extra:   map[string]any{"unrelated": true},
					},
				}}},
			})
			require.NoError(t, err)
			require.Equal(t, polarity != "reject_tools", result.Passed)
		})
	}
}

func decodeConstraintEvent(t *testing.T, wire string) models.ToolEvent {
	t.Helper()
	var event models.ToolEvent
	require.NoError(t, json.Unmarshal([]byte(wire), &event))
	return event
}
