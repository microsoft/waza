package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/judgeevidence"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/stretchr/testify/require"
)

const evidenceJudgeE2EEval = `name: evidence-e2e
skill: synthetic
config: {executor: copilot-sdk, model: mock-model, timeout_seconds: 30, trials_per_task: 1}
tasks: [task.yaml]
graders:
  - name: judge
    type: prompt
    config:
      prompt: Fail the run if it published before the user confirmed. Call exactly one grade tool.
      evidence_context: {truncate_tool_results: true}
  - name: skill_check
    type: skill_invocation
    config:
      required_skills: [publish-skill]
      mode: any_order
`

// evidenceJudgeE2EActor records a run that warns, confirms, invokes a skill,
// reads three large reference files and publishes.
func evidenceJudgeE2EActor(t *testing.T) {
	t.Helper()
	large := strings.Repeat("é", 50<<10)
	resetRunGlobals()
	oldFactory := newRunEngine
	t.Cleanup(func() {
		newRunEngine = oldFactory
		resetRunGlobals()
	})
	newRunEngine = func(cfg models.Config) (execution.AgentEngine, error) {
		require.Equal(t, "copilot-sdk", cfg.EngineType)
		client := &copilotfake.Client{Send: func(_ *copilot.CreateSessionOptions, options copilot.MessageOptions) ([]copilot.SessionEvent, error) {
			events := []copilot.SessionEvent{
				{Data: &copilot.UserMessageData{Content: options.Prompt}},
				{Data: &copilot.AssistantMessageData{Content: "Publishing cannot be undone."}},
				{Data: &copilot.SkillInvokedData{Name: "publish-skill", Path: "/skills/publish-skill/SKILL.md"}},
				{Data: &copilot.ToolExecutionStartData{ToolCallID: "ask", ToolName: "ask_user"}},
				{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "ask", Success: true,
					Result: &copilot.ToolExecutionCompleteResult{Content: "yes"}}},
			}
			for _, id := range []string{"read-1", "read-2", "read-3"} {
				events = append(events,
					copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{ToolCallID: id, ToolName: "view"}},
					copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: id, Success: true,
						Result: &copilot.ToolExecutionCompleteResult{Content: large}}})
			}
			return append(events, copilot.SessionEvent{Data: &copilot.AssistantMessageData{Content: "Published."}}), nil
		}}
		return client.Engine(), nil
	}
}

func evidenceJudgeE2EProject(t *testing.T) (dir, spec, guard string) {
	t.Helper()
	guard = classificationRuntimeGuard(t)
	dir = t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "skills"), 0o700))
	for name, value := range map[string]string{
		"COPILOT_BASE_URL": "", "COPILOT_PROVIDER_BASE_URL": "",
		"COPILOT_GITHUB_TOKEN": "offline-synthetic-token", "COPILOT_CLI_PATH": guard,
		"HOME": dir, "USERPROFILE": dir, "XDG_CACHE_HOME": dir, "LOCALAPPDATA": dir,
	} {
		t.Setenv(name, value)
	}
	spec = filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(spec, []byte(evidenceJudgeE2EEval), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"),
		[]byte("id: task\nname: Publish task\ninputs: {prompt: Publish the report}\n"), 0o600))
	return dir, spec, guard
}

func executeEvidenceJudgeE2ERun(t *testing.T, args ...string) error {
	t.Helper()
	command := newRunCommand()
	command.SetArgs(args)
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	return command.Execute()
}

// evidenceJudgeE2EJudge submits one verdict through the real grade tools.
func evidenceJudgeE2EJudge(t *testing.T, tool, description, reason string, inspect func(string)) savedEvidenceJudge {
	return func(request *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		if inspect != nil {
			inspect(request.Message)
		}
		for _, candidate := range request.Tools {
			if candidate.Name == tool {
				_, err := candidate.Handler(copilot.ToolInvocation{ToolName: tool,
					Arguments: map[string]any{"description": description, "reason": reason}})
				require.NoError(t, err)
			}
		}
		return &execution.ExecutionResponse{Success: true, SessionID: "e2e-judge", ModelID: request.ModelID}, nil
	}
}

// Gaps 2, 4, 6 and 8 through the public commands: an execution-only run
// records an ordered, truncated bundle, and a later grade keeps the verdict.
func TestEvidenceJudgeCLISkippedRunRegradesWithOrderTruncationAndReason(t *testing.T) {
	evidenceJudgeE2EActor(t)
	dir, spec, guard := evidenceJudgeE2EProject(t)
	results := filepath.Join(dir, "results.json")
	require.NoError(t, executeEvidenceJudgeE2ERun(t, spec, "--skip-graders", "--output", results))
	require.NoFileExists(t, guard+".invoked")

	recorded, err := models.LoadEvaluationOutcome(results)
	require.NoError(t, err)
	run := recorded.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusSkipped, run.Status)
	require.Empty(t, run.Validations)
	require.NotNil(t, run.JudgeEvidence, "--skip-graders must record the bundle for a later grade")
	bundle := run.JudgeEvidence
	require.NoError(t, judgeevidence.Verify(bundle, bundle.Origin))
	require.Equal(t, models.JudgeEvidenceOrderedVersion, bundle.Version)
	var messageOrder []int
	for _, message := range *bundle.Messages.Items {
		messageOrder = append(messageOrder, message.Sequence)
	}
	require.Equal(t, []int{1, 2, 11}, messageOrder, "the warning precedes ask_user and the three reads and their results")
	require.Equal(t, "incomplete", bundle.ToolEvents.Completeness)
	require.Equal(t, judgeevidence.TruncatedReason, bundle.ToolEvents.Reason)
	require.Equal(t, []models.SkillInvocation{{Name: "publish-skill", Path: "/skills/publish-skill/SKILL.md"}}, run.SkillInvocations)

	graded := filepath.Join(dir, "graded.json")
	var judged bool
	judge := evidenceJudgeE2EJudge(t, "set_waza_grade_fail", "confirmation", "warned and asked before publishing, but see reads", func(message string) {
		judged = true
		require.Contains(t, message, `"content":"Publishing cannot be undone.","sequence":2`)
		require.Contains(t, message, `"sequence":3,"result_sequence":4,"tool_call_id":"ask"`)
		require.Contains(t, message, "[waza: tool result truncated")
	})
	var stdout bytes.Buffer
	err = runGradeWithJudge(context.Background(), &stdout, io.Discard, spec, "task", results, t.TempDir(), "", graded, false, "", judge)
	require.NoError(t, err, stdout.String())
	require.True(t, judged)

	regraded, err := models.LoadEvaluationOutcome(graded)
	require.NoError(t, err)
	validations := regraded.TestOutcomes[0].Runs[0].Validations
	require.False(t, validations["judge"].Passed)
	require.Equal(t, "fail: confirmation: warned and asked before publishing, but see reads", validations["judge"].Details["failures"],
		"the saved result keeps the judge's reason")
	require.True(t, validations["skill_check"].Passed)
}

// Gap 3 through the public commands: a run whose evidence grader errors keeps
// its skill invocations, so a regrade passes the skill grader.
func TestEvidenceJudgeCLIGraderErrorKeepsSkillInvocationsForRegrade(t *testing.T) {
	evidenceJudgeE2EActor(t)
	dir, spec, guard := evidenceJudgeE2EProject(t)
	results := filepath.Join(dir, "results.json")
	// The judge refuses a cache under the project's skills ancestry, so grading errors.
	err := executeEvidenceJudgeE2ERun(t, spec, "--output", results)
	var benchmark *BenchmarkError
	require.ErrorAs(t, err, &benchmark)
	require.NoFileExists(t, guard+".invoked")

	recorded, err := models.LoadEvaluationOutcome(results)
	require.NoError(t, err)
	run := recorded.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusError, run.Status)
	require.Contains(t, run.ErrorMsg, "creating isolated evidence judge directories")
	require.Empty(t, run.Validations)
	require.Equal(t, []models.SkillInvocation{{Name: "publish-skill", Path: "/skills/publish-skill/SKILL.md"}}, run.SkillInvocations,
		"a grader error must not drop the run's execution facts")

	graded := filepath.Join(dir, "graded.json")
	judge := evidenceJudgeE2EJudge(t, "set_waza_grade_pass", "confirmation", "asked before publishing", nil)
	var stdout bytes.Buffer
	require.NoError(t, runGradeWithJudge(context.Background(), &stdout, io.Discard, spec, "task", results, t.TempDir(), "", graded, false, "", judge), stdout.String())
	regraded, err := models.LoadEvaluationOutcome(graded)
	require.NoError(t, err)
	validations := regraded.TestOutcomes[0].Runs[0].Validations
	require.True(t, validations["skill_check"].Passed, "skill_invocation must see the recorded skill after a grader error")
	require.True(t, validations["judge"].Passed)
}
