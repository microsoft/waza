package newtask

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/utils"
	"github.com/stretchr/testify/require"
)

func TestCreateTestCaseFromCopilotLog_UsingSkillFixture(t *testing.T) {
	testCopilotLog := filepath.Join("..", "..", "..", "internal", "testdata", "copilot_events_using_skill.json")

	tc, err := CreateTestCaseFromCopilotLog(testCopilotLog, &CreateTestCaseFromCopilotLogOptions{
		DisplayName: "fixture-case",
		TestID:      "fixture-id",
		Tags:        []string{"from-fixture"},
	})

	require.NoError(t, err)

	expected := &models.TestCase{
		DisplayName: "fixture-case",
		TestID:      "fixture-id",
		Tags:        []string{"from-fixture"},
		Stimulus: models.TaskStimulus{
			Message: "use the example horn",
		},
		Validators: []models.ValidatorInline{
			{
				Identifier: "skills-check",
				Kind:       models.GraderKindSkillInvocation,
				Parameters: models.SkillInvocationGraderParameters{
					RequiredSkills: []string{"example"},
					Mode:           models.SkillMatchingModeAnyOrder,
				},
			},
			{
				Identifier: "tools-check",
				Kind:       models.GraderKindToolConstraint,
				Parameters: models.ToolConstraintGraderParameters{
					ExpectTools: []models.ToolSpecParameters{{
						Tool:         "skill",
						SkillPattern: "example",
					}},
				},
			},
			{
				Identifier: "check-response",
				Kind:       models.GraderKindText,
				Parameters: models.TextGraderParameters{
					RegexMatch: []string{nonBlankResponsePattern},
				},
			},
		},
	}

	require.Equal(t, expected, tc)
}

func TestCreateTestCaseFromCopilotEvents_UsesFinalAssistantMessage(t *testing.T) {
	logPath := filepath.Join("..", "..", "..", "internal", "testdata", "copilot_events_using_skill.json")
	var events []copilot.SessionEvent
	for event, err := range utils.NewCopilotLogIterator(logPath) {
		require.NoError(t, err)
		events = append(events, event)
	}
	options := &CreateTestCaseFromCopilotLogOptions{
		DisplayName: "fixture-case",
		TestID:      "fixture-id",
		Tags:        []string{"from-fixture"},
	}
	actual, err := CreateTestCaseFromCopilotEvents(events, options)
	require.NoError(t, err)
	require.Len(t, actual.Validators, 3)
	responseCheck := actual.Validators[2]
	require.Equal(t, "check-response", responseCheck.Identifier)
	params, ok := responseCheck.Parameters.(models.TextGraderParameters)
	require.True(t, ok)
	require.Equal(t, []string{nonBlankResponsePattern}, params.RegexMatch)

	grader, err := graders.Create(responseCheck.Identifier, params)
	require.NoError(t, err)
	result, err := grader.Grade(context.Background(), &graders.Context{Output: "yes"})
	require.NoError(t, err)
	require.True(t, result.Passed)
}

func TestCreateTestCaseFromCopilotEvents_NormalizesWorkspacePathPattern(t *testing.T) {
	newViewStartEvent := func(callID, toolPath string) copilot.SessionEvent {
		raw, err := json.Marshal(map[string]any{
			"type": "tool.execution_start",
			"data": map[string]any{
				"toolCallId": callID,
				"toolName":   "view",
				"arguments": map[string]any{
					"path": toolPath,
				},
			},
		})
		require.NoError(t, err)
		var event copilot.SessionEvent
		require.NoError(t, json.Unmarshal(raw, &event))
		return event
	}

	var assistantEvent copilot.SessionEvent
	require.NoError(t, json.Unmarshal([]byte(`{"type":"assistant.message","data":{"content":"done"}}`), &assistantEvent))

	t.Run("windows temp workspace from issue 1499", func(t *testing.T) {
		workspaceDir := `C:\Users\alice\AppData\Local\Temp\waza-18406967927568061220`
		events := []copilot.SessionEvent{
			newViewStartEvent("call-1", workspaceDir+`\sample.py`),
			newViewStartEvent("call-2", workspaceDir),
			newViewStartEvent("call-3", workspaceDir+`\src\sub+dir\file(1).py`),
			assistantEvent,
		}

		tc, err := CreateTestCaseFromCopilotEvents(events, &CreateTestCaseFromCopilotLogOptions{
			DisplayName:  "fp-generated",
			TestID:       "fp-generated",
			WorkspaceDir: workspaceDir,
		})
		require.NoError(t, err)
		require.Len(t, tc.Validators, 2)

		toolsCheck := tc.Validators[0]
		require.Equal(t, "tools-check", toolsCheck.Identifier)
		params, ok := toolsCheck.Parameters.(models.ToolConstraintGraderParameters)
		require.True(t, ok)
		require.Equal(t, []models.ToolSpecParameters{
			{Tool: "view", PathPattern: `(?:^|[/\\])sample\.py[/\\]*$`},
			{Tool: "view", PathPattern: ""},
			{Tool: "view", PathPattern: `(?:^|[/\\])src[/\\]+sub\+dir[/\\]+file\(1\)\.py[/\\]*$`},
		}, params.ExpectTools)

		grader, err := graders.Create(toolsCheck.Identifier, params)
		require.NoError(t, err)

		for _, rerunDir := range []string{
			`/tmp/waza-999999999999`,
			`C:\Users\bob\AppData\Local\Temp\waza-999999999999`,
		} {
			sep := "/"
			if rerunDir[0] == 'C' {
				sep = `\`
			}
			res, err := grader.Grade(context.Background(), &graders.Context{
				Session: &models.SessionDigest{
					ToolsUsed: []string{"view"},
					ToolCalls: []models.ToolCall{
						{Name: "view", Arguments: models.ToolCallArgs{Path: rerunDir + sep + "sample.py"}},
						{Name: "view", Arguments: models.ToolCallArgs{Path: rerunDir}},
						{Name: "view", Arguments: models.ToolCallArgs{Path: rerunDir + sep + "src" + sep + "sub+dir" + sep + "file(1).py"}},
					},
				},
			})
			require.NoError(t, err)
			require.True(t, res.Passed, "expected rerun in %s to pass: %s", rerunDir, res.Feedback)
		}
	})

	t.Run("posix temp workspace", func(t *testing.T) {
		workspaceDir := "/tmp/waza-18406967927568061220"
		events := []copilot.SessionEvent{
			newViewStartEvent("call-1", workspaceDir+"/sample.py"),
			newViewStartEvent("call-2", workspaceDir+"/"),
			assistantEvent,
		}

		tc, err := CreateTestCaseFromCopilotEvents(events, &CreateTestCaseFromCopilotLogOptions{
			DisplayName:  "fp-generated",
			TestID:       "fp-generated",
			WorkspaceDir: workspaceDir,
		})
		require.NoError(t, err)
		params, ok := tc.Validators[0].Parameters.(models.ToolConstraintGraderParameters)
		require.True(t, ok)
		require.Equal(t, []models.ToolSpecParameters{
			{Tool: "view", PathPattern: `(?:^|[/\\])sample\.py[/\\]*$`},
			{Tool: "view", PathPattern: ""},
		}, params.ExpectTools)
	})
}

func TestCreateTestCaseFromCopilotEvents_ResponseCheckSurvivesRewording(t *testing.T) {
	recorded := []string{
		"Let me check what files exist in the current directory:",
		"The function `add` in sample.py returns the sum of its two arguments.",
	}
	var events []copilot.SessionEvent
	for _, content := range recorded {
		raw, err := json.Marshal(map[string]any{"type": "assistant.message", "data": map[string]any{"content": content}})
		require.NoError(t, err)
		var event copilot.SessionEvent
		require.NoError(t, json.Unmarshal(raw, &event))
		events = append(events, event)
	}

	tc, err := CreateTestCaseFromCopilotEvents(events, &CreateTestCaseFromCopilotLogOptions{TestID: "fp-generated"})
	require.NoError(t, err)
	require.Len(t, tc.Validators, 1)
	check := tc.Validators[0]
	require.Equal(t, "check-response", check.Identifier)
	require.Equal(t, models.GraderKindText, check.Kind)
	params, ok := check.Parameters.(models.TextGraderParameters)
	require.True(t, ok)

	encoded, err := json.Marshal(params)
	require.NoError(t, err)
	for _, content := range recorded {
		require.NotContains(t, string(encoded), content, "response check must not embed the recorded response")
	}

	grader, err := graders.Create(check.Identifier, params)
	require.NoError(t, err)
	grade := func(output string) bool {
		res, err := grader.Grade(context.Background(), &graders.Context{Output: output})
		require.NoError(t, err)
		return res.Passed
	}
	require.True(t, grade(recorded[0]+recorded[1]), "recorded response must pass")
	require.True(t, grade("sample.py defines add(a, b), which adds the two numbers and returns the result."),
		"an equivalent, differently worded rerun must pass")
	require.False(t, grade(""), "an empty response must fail")
	require.False(t, grade(" \n\t\u00a0\u2003"), "a whitespace-only response must fail")
}

func TestNonBlankResponsePattern_AgreesWithTrimSpace(t *testing.T) {
	re := regexp.MustCompile(nonBlankResponsePattern)
	for r := rune(0); r <= 0xFFFF; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		s := string(r)
		require.Equal(t, strings.TrimSpace(s) != "", re.MatchString(s), "rune %U", r)
	}
}

func TestCreateTestCaseFromCopilotEvents_RefusesWhitespaceOnlyResponse(t *testing.T) {
	var event copilot.SessionEvent
	require.NoError(t, json.Unmarshal([]byte(`{"type":"assistant.message","data":{"content":" \n\u00a0"}}`), &event))
	tc, err := CreateTestCaseFromCopilotEvents([]copilot.SessionEvent{event}, nil)
	require.EqualError(t, err, "no assistant response was captured; refusing to generate an always-passing response check")
	require.Nil(t, tc)
}

func TestNormalizeToolPathPattern_RoundTripsAndRejectsOtherFiles(t *testing.T) {
	grade := func(t *testing.T, pattern, recorded string) bool {
		t.Helper()
		params := models.ToolConstraintGraderParameters{
			ExpectTools: []models.ToolSpecParameters{{Tool: "view", PathPattern: pattern}},
		}
		grader, err := graders.Create("tools-check", params)
		require.NoError(t, err)
		res, err := grader.Grade(context.Background(), &graders.Context{
			Session: &models.SessionDigest{
				ToolsUsed: []string{"view"},
				ToolCalls: []models.ToolCall{{Name: "view", Arguments: models.ToolCallArgs{Path: recorded}}},
			},
		})
		require.NoError(t, err)
		return res.Passed
	}

	tests := []struct {
		name, workspace, recorded, pattern string
		accept, reject                     []string
	}{
		{
			name:      "dot component",
			workspace: "/tmp/waza-123",
			recorded:  "/tmp/waza-123/src/./sample.py",
			pattern:   `(?:^|[/\\])src[/\\]+\.[/\\]+sample\.py[/\\]*$`,
			accept:    []string{"/tmp/new/src/./sample.py", `C:\Temp\waza-9\src\.\sample.py`},
			reject:    []string{"/tmp/new/src/sample.py", "/tmp/new/other-src/./sample.py"},
		},
		{
			name:      "repeated separators",
			workspace: "/tmp/waza-123",
			recorded:  "/tmp/waza-123//src//sample.py",
			pattern:   `(?:^|[/\\])src[/\\]+sample\.py[/\\]*$`,
			accept:    []string{"/tmp/new//src//sample.py", "/tmp/new/src/sample.py"},
			reject:    []string{"/tmp/new/src/sample.py.bak"},
		},
		{
			name:      "basename boundary",
			workspace: `C:\Users\alice\AppData\Local\Temp\waza-1`,
			recorded:  `c:\users\alice\appdata\local\temp\waza-1\sample.py`,
			pattern:   `(?:^|[/\\])sample\.py[/\\]*$`,
			accept:    []string{"sample.py", `D:\tmp\new\sample.py`},
			reject:    []string{"/tmp/new/other-sample.py", `C:\tmp\new\sample.py.orig`, "/tmp/new/sample.py/extra"},
		},
		{
			name:      "UNC workspace",
			workspace: `\\fileserver\Share\Temp\waza-7`,
			recorded:  `\\FILESERVER\share\Temp\waza-7\src\sample.py`,
			pattern:   `(?:^|[/\\])src[/\\]+sample\.py[/\\]*$`,
			accept:    []string{`\\nas\share\Temp\waza-9\src\sample.py`, "/tmp/new/src/sample.py"},
			reject:    []string{`\\nas\share\Temp\waza-9\src\other-sample.py`},
		},
		{
			name:      "UNC workspace on another share is not the workspace",
			workspace: `\\fileserver\Share\Temp\waza-7`,
			recorded:  `\\fileserver\Other\Temp\waza-7\src\sample.py`,
			pattern:   regexp.QuoteMeta(`\\fileserver\Other\Temp\waza-7\src\sample.py`),
			accept:    []string{`\\fileserver\Other\Temp\waza-7\src\sample.py`},
			reject:    []string{`\\nas\share\Temp\waza-9\src\sample.py`},
		},
		{
			name:      "workspace name prefix is not the workspace",
			workspace: "/tmp/waza-1",
			recorded:  "/tmp/waza-12/sample.py",
			pattern:   regexp.QuoteMeta("/tmp/waza-12/sample.py"),
			accept:    []string{"/tmp/waza-12/sample.py"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pattern := normalizeToolPathPattern(tt.recorded, tt.workspace)
			require.Equal(t, tt.pattern, pattern)
			require.True(t, grade(t, pattern, tt.recorded), "recorded path must satisfy its own pattern")
			for _, p := range tt.accept {
				require.True(t, grade(t, pattern, p), "expected %q to match %q", p, pattern)
			}
			for _, p := range tt.reject {
				require.False(t, grade(t, pattern, p), "expected %q not to match %q", p, pattern)
			}
		})
	}
}
