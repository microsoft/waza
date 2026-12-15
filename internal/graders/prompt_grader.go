package graders

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

const AllPromptsPassed = "All prompts passed"
const noPromptVerdict = "Judge returned no verdict"
const wazaPassToolName = "set_waza_grade_pass"
const wazaFailToolName = "set_waza_grade_fail"

// defaultPromptGraderTimeout bounds how long a single prompt-grader send waits
// for the judge session to reach session.idle (see Session.SendAndWait). Heavy
// multi-turn judge sessions — e.g. a long lifecycle transcript graded by a cheap
// model — can need longer than this to settle, so the value is overridable via
// promptGraderTimeoutEnv.
const defaultPromptGraderTimeout = 120 * time.Second

// promptGraderTimeoutEnv overrides defaultPromptGraderTimeout. Accepts a Go
// duration string ("5m", "300s") or a bare integer number of seconds ("300").
const promptGraderTimeoutEnv = "WAZA_PROMPT_GRADER_TIMEOUT"

// resolvePromptGraderTimeout returns the prompt-grader send timeout, honoring the
// promptGraderTimeoutEnv override when it parses to a positive duration. Empty,
// invalid, zero, or negative values fall back to defaultPromptGraderTimeout so a
// misconfiguration can never disable the timeout entirely.
func resolvePromptGraderTimeout() time.Duration {
	return resolvePromptGraderTimeoutWithRedaction(false)
}

func resolvePromptGraderTimeoutWithRedaction(redact bool) time.Duration {
	raw := strings.TrimSpace(os.Getenv(promptGraderTimeoutEnv))
	if raw == "" {
		return defaultPromptGraderTimeout
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		// Guard against int64 overflow: secs * time.Second wraps negative for
		// absurdly large values, which would make context.WithTimeout produce an
		// already-expired context — the very "context deadline exceeded" failure
		// this timeout exists to avoid. Reject and fall back to the default.
		if d := time.Duration(secs) * time.Second; d > 0 {
			return d
		}
	}
	if redact {
		slog.Warn("ignoring invalid "+promptGraderTimeoutEnv+", using default",
			"default", defaultPromptGraderTimeout)
	} else {
		slog.Warn("ignoring invalid "+promptGraderTimeoutEnv+", using default",
			"value", raw, "default", defaultPromptGraderTimeout)
	}
	return defaultPromptGraderTimeout
}

type promptGrader struct {
	args   models.PromptGraderParameters
	name   string
	rubric *Rubric
}

func NewPromptGrader(name string, args models.PromptGraderParameters) (*promptGrader, error) {
	if err := validatePromptSeed(name, args); err != nil {
		return nil, err
	}

	var rubric *Rubric
	if strings.TrimSpace(args.Rubric) != "" {
		r, err := ResolveRubric(args.Rubric)
		if err != nil {
			return nil, fmt.Errorf("rubric %q: %w", args.Rubric, err)
		}
		rubric = r
	}
	return newPromptGraderWithRubric(name, args, rubric)
}

func newPromptGraderWithRubric(name string, args models.PromptGraderParameters, rubric *Rubric) (*promptGrader, error) {
	if err := validatePromptSeed(name, args); err != nil {
		return nil, err
	}
	if rubric != nil && args.Prompt == "" {
		args.Prompt = rubric.Body
	}
	if args.Prompt == "" {
		return nil, errors.New("required field 'prompt' is missing (provide 'prompt' or 'rubric')")
	}

	return &promptGrader{
		name:   name,
		args:   args,
		rubric: rubric,
	}, nil
}

func validatePromptSeed(name string, args models.PromptGraderParameters) error {
	if err := args.ValidateEvidenceContext(); err != nil {
		return err
	}
	if name == "" {
		return errors.New("missing name")
	}
	if args.Prompt == "" && strings.TrimSpace(args.Rubric) == "" {
		return errors.New("required field 'prompt' is missing (provide 'prompt' or 'rubric')")
	}
	return nil
}

// Grade implements [Grader].
func (p *promptGrader) Grade(ctx context.Context, gradingContext *Context) (*models.GraderResults, error) {
	usagetelemetry.RecordFeature(usagetelemetry.FeatureLLMJudge)
	if p.args.EvidenceContext != nil {
		return p.gradeEvidence(ctx, gradingContext)
	}
	if p.args.Mode == models.PromptGraderModePairwise {
		if gradingContext == nil {
			return nil, errors.New("pairwise prompt grading requires grading context")
		}
		if !gradingContext.OutputPresent {
			return nil, errors.New("pairwise prompt grading requires an observed candidate output")
		}
		if !gradingContext.BaselineOutputPresent {
			return nil, errors.New("pairwise prompt grading requires an observed baseline output")
		}
		return p.gradePairwise(ctx, gradingContext)
	}
	return p.gradeIndependent(ctx, gradingContext)
}

// Kind implements [Grader].
func (p *promptGrader) Kind() models.GraderKind {
	return models.GraderKindPrompt
}

// Name implements [Grader].
func (p *promptGrader) Name() string {
	return p.name
}

// gradeIndependent runs the standard single-output prompt grading.
func (p *promptGrader) gradeIndependent(ctx context.Context, gradingContext *Context) (*models.GraderResults, error) {
	return measureTime(func() (*models.GraderResults, error) {
		wazaTools := newWazaGraderTools()

		if gradingContext == nil {
			return nil, errors.New("prompt grader requires grading context")
		}
		resumeID := ""
		if p.args.ContinueSession {
			if gradingContext.SessionID == "" {
				return nil, errors.New("no session id set, can't continue session in prompt grading")
			}
			resumeID = gradingContext.SessionID
		}
		message := p.renderJudgePrompt(gradingContext)
		req := &execution.ExecutionRequest{
			ModelID:              p.args.Model,
			ReasoningEffort:      p.args.ReasoningEffort,
			Message:              message,
			Tools:                wazaTools.Tools,
			MessageMode:          execution.MessageModeEnqueue,
			Streaming:            true,
			SessionID:            resumeID,
			WorkspaceDir:         gradingContext.WorkspaceDir,
			AgentPaths:           promptGraderAgentPaths(p.args.ContinueSession),
			NoSkills:             true,
			EphemeralSession:     true,
			SkipWorkspaceCapture: true,
		}
		if gradingContext.OutputPresent && !p.args.ContinueSession && p.args.Mode != models.PromptGraderModePairwise {
			allowed := make([]string, 0, len(req.Tools))
			for _, tool := range req.Tools {
				allowed = append(allowed, "custom:"+tool.Name)
			}

			req.ToolPolicy = execution.NewToolPolicy(&allowed)
			// Source-bearing permissions must represent actual custom callbacks,
			// not a workflow or hook borrowing an allowlisted callback name.
			req.PermissionHandler = func(request copilot.PermissionRequest, _ copilot.PermissionInvocation) (rpc.PermissionDecision, error) {
				custom, ok := request.(*copilot.PermissionRequestCustomTool)
				if ok && custom != nil {
					for _, tool := range req.Tools {
						if custom.ToolName == tool.Name {
							return &rpc.PermissionDecisionApproveOnce{}, nil
						}
					}
				}
				return &rpc.PermissionDecisionReject{}, nil
			}
		}
		resp, err := executePromptGrader(ctx, gradingContext, req)

		// The SDK unconditionally sends tool results back to the model after
		// the grade tool calls fire, which starts a follow-up assistant turn.
		// That follow-up turn can fail ("Failed to get response from the AI
		// model") even though the grades were already collected. If we have
		// grade data, use it — the error is from an unnecessary follow-up
		// turn, not from the grading itself.
		if err != nil || (resp != nil && resp.ErrorMsg != "") {
			total := len(wazaTools.Failures) + len(wazaTools.Passes)
			if total == 0 {
				if err != nil {
					return nil, fmt.Errorf("failed to send prompt: %w", err)
				}
				return nil, fmt.Errorf("failed to send prompt: %w", resp.Failure())
			}
			slog.WarnContext(ctx, "prompt grader: ignoring post-grade session error (grades already collected)",
				"err", promptGraderErrorMessage(resp, err), "passes", len(wazaTools.Passes), "failures", len(wazaTools.Failures))
		}

		var score = 0.0
		total := len(wazaTools.Failures) + len(wazaTools.Passes)

		if total > 0 {
			// Can happen if they possibly messed up (we didn't get any failures or successes)
			// We'll fail the test, and avoid a divide by zero.
			score = float64(len(wazaTools.Passes)) / float64(total)
		}

		respContent := "<no response content>"
		if resp != nil && strings.TrimSpace(resp.FinalOutput) != "" {
			respContent = resp.FinalOutput
		}

		feedback := AllPromptsPassed

		if len(wazaTools.Failures) > 0 {
			feedback = strings.Join(wazaTools.Failures, ";")
		} else if len(wazaTools.Passes) == 0 {
			feedback = noPromptVerdict
		}

		return &models.GraderResults{
			Name:     p.name,
			Type:     p.Kind(),
			Passed:   len(wazaTools.Failures) == 0 && len(wazaTools.Passes) > 0,
			Score:    score,
			Feedback: feedback,
			Details:  p.detailsWith(message, respContent, wazaTools.Passes, wazaTools.Failures),
		}, nil
	})
}

// promptGraderAgentPaths explicitly clears SDK agent roots only when a judge
// resumes the actor session; fresh judges retain ordinary omission semantics.
func promptGraderAgentPaths(continueSession bool) []string {
	if continueSession {
		return []string{}
	}
	return nil
}

// detailsWith builds the per-grade Details map, including rubric metadata when
// the grader was configured with a rubric reference.
func (p *promptGrader) detailsWith(prompt, response string, passes, failures []string) map[string]any {
	details := map[string]any{
		"response": response,
		"prompt":   prompt,
		"passes":   strings.Join(passes, ";"),
		"failures": strings.Join(failures, ";"),
	}
	if p.rubric != nil {
		details["rubric"] = map[string]any{
			"name":    p.rubric.Name,
			"version": p.rubric.Version,
			"scale":   string(p.rubric.Scale),
			"source":  p.rubric.Source,
		}
	}
	return details
}

// renderJudgePrompt returns the final prompt to send to the judge. When the
// grading context carries a candidate output (i.e. the judge will not be
// resuming the agent's session), the configured prompt is expanded with the
// task input and candidate output so the judge has something to evaluate.
//
// With continue_session: true, the judge resumes the agent's live session and
// reads the conversation directly — injecting Output here would be redundant
// (and misleading if Output is some stale or summarized snapshot), so we leave
// the rubric body untouched in that mode.
func (p *promptGrader) renderJudgePrompt(gradingContext *Context) string {
	if gradingContext != nil && gradingContext.OutputPresent && !p.args.ContinueSession && p.args.Mode != models.PromptGraderModePairwise {
		taskInput := ""
		if gradingContext.TestCase != nil {
			taskInput = gradingContext.TestCase.Stimulus.Message
		}
		effective := &Rubric{Body: p.args.Prompt}
		return effective.RenderPromptExact(taskInput, "", gradingContext.Output)
	}
	if p.rubric == nil || gradingContext == nil {
		return p.args.Prompt
	}
	if p.args.ContinueSession {
		return p.args.Prompt
	}
	output := ""
	if gradingContext.OutputPresent {
		output = gradingContext.Output
	}
	if strings.TrimSpace(output) == "" {
		return p.args.Prompt
	}
	taskInput := ""
	if gradingContext.TestCase != nil {
		taskInput = gradingContext.TestCase.Stimulus.Message
	}
	return p.rubric.RenderPrompt(taskInput, "", output)
}

func executePromptGrader(ctx context.Context, gradingContext *Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	if gradingContext == nil {
		return nil, errors.New("prompt grader requires grading context")
	}
	if gradingContext.Executor == nil {
		return nil, errors.New("prompt grader requires an execution engine")
	}
	execCtx, cancel := context.WithTimeout(ctx, resolvePromptGraderTimeoutWithRedaction(gradingContext.OutputPresent))
	defer cancel()
	resp, err := execution.ExecuteRecorded(usagetelemetry.WithModelRole(execCtx, usagetelemetry.ModelRoleJudge), gradingContext.Executor, req)
	if resp != nil {
		if gradingContext.RecordResponseUsage != nil {
			gradingContext.RecordResponseUsage(resp)
		} else if gradingContext.RecordUsage != nil {
			gradingContext.RecordUsage(models.SessionDigest{SessionID: resp.SessionID, Usage: resp.Usage})
		}
	}
	if gradingContext.ObserveResponseUsage != nil {
		gradingContext.ObserveResponseUsage(gradingContext.Executor, req.SessionID, resp)
	}
	return resp, err
}

func promptGraderErrorMessage(resp *execution.ExecutionResponse, err error) string {
	if err != nil {
		return err.Error()
	}
	if resp != nil {
		return resp.ErrorMsg
	}
	return ""
}

func newWazaGraderTools() *struct {
	Tools    []copilot.Tool
	Passes   []string
	Failures []string
} {
	r := &struct {
		Tools    []copilot.Tool
		Passes   []string
		Failures []string
	}{}

	r.Tools = []copilot.Tool{
		{
			Name:        wazaPassToolName,
			Description: "Used by waza graders, this marks the check as passed. This can be called multiple times.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"description": map[string]any{
						"type":        "string",
						"description": "Optional description of the passing check",
					},
					"reason": map[string]any{
						"type":        "string",
						"description": "Optional reason for the passing check",
					},
				},
			},
			Handler: func(invocation copilot.ToolInvocation) (copilot.ToolResult, error) {
				var args *struct {
					Description string `mapstructure:"description"`
					Reason      string `mapstructure:"reason"`
				}

				var pass string

				if err := mapstructure.Decode(invocation.Arguments, &args); err != nil {
					pass = "pass" // can't extract an argument, shouldn't cause a test to fail.
				} else {
					pass = fmt.Sprintf("pass: %s: %s", args.Description, args.Reason)
				}

				r.Passes = append(r.Passes, pass)
				return copilot.ToolResult{}, nil
			},
		},
		{
			Name:        wazaFailToolName,
			Description: "Used by waza graders, this marks the check as failed, with an optional reason. This can be called multiple times.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"description": map[string]any{
						"type":        "string",
						"description": "Optional description of the failing check",
					},
					"reason": map[string]any{
						"type":        "string",
						"description": "Optional reason for the failing check",
					},
				},
			},
			Handler: func(invocation copilot.ToolInvocation) (copilot.ToolResult, error) {
				var args *struct {
					Description string `mapstructure:"description"`
					Reason      string `mapstructure:"reason"`
				}

				var failure string

				if err := mapstructure.Decode(invocation.Arguments, &args); err != nil {
					failure = "fail"
				} else {
					failure = fmt.Sprintf("fail: %s: %s", args.Description, args.Reason)
				}

				r.Failures = append(r.Failures, failure)
				return copilot.ToolResult{}, nil
			},
		},
	}

	return r
}

// gradePairwise runs the prompt grader in pairwise comparison mode.
// It presents both outputs (baseline and skill) to the LLM judge, then
// swaps positions and re-judges to detect position bias.
func (p *promptGrader) gradePairwise(ctx context.Context, gradingContext *Context) (*models.GraderResults, error) {
	return measureTime(func() (*models.GraderResults, error) {
		// Run comparison twice with swapped positions
		resultAB, err := p.runPairwiseOnce(ctx, gradingContext, gradingContext.BaselineOutput, gradingContext.Output, "A", "B")
		if err != nil {
			return nil, fmt.Errorf("pairwise pass 1 (A=baseline, B=skill) failed: %w", err)
		}

		resultBA, err := p.runPairwiseOnce(ctx, gradingContext, gradingContext.Output, gradingContext.BaselineOutput, "A", "B")
		if err != nil {
			return nil, fmt.Errorf("pairwise pass 2 (A=skill, B=baseline) failed: %w", err)
		}

		// Normalize winners to canonical labels
		winnerAB := normalizePairwiseWinner(resultAB.winner, "A", "B", "baseline", "skill")
		winnerBA := normalizePairwiseWinner(resultBA.winner, "A", "B", "skill", "baseline")

		positionConsistent := winnerAB == winnerBA

		finalWinner := winnerAB
		finalMagnitude := resultAB.magnitude
		finalReasoning := resultAB.reasoning
		if !positionConsistent {
			finalWinner = "inconsistent"
			finalMagnitude = "equal"
			finalReasoning = fmt.Sprintf("Position-inconsistent: pass1=%s, pass2=%s.", winnerAB, winnerBA)
		}

		score := pairwiseWinnerToScore(finalWinner)
		passed := finalWinner == "skill" || finalWinner == "tie"

		pairwise := &models.PairwiseResult{
			Winner:             finalWinner,
			Magnitude:          finalMagnitude,
			Reasoning:          finalReasoning,
			PositionConsistent: positionConsistent,
		}

		details := map[string]any{
			"pairwise": pairwise,
			"pass1": pairwiseJudgmentDetails{
				Winner: resultAB.winner, Magnitude: resultAB.magnitude, Reasoning: resultAB.reasoning,
			},
			"pass2": pairwiseJudgmentDetails{
				Winner: resultBA.winner, Magnitude: resultBA.magnitude, Reasoning: resultBA.reasoning,
			},
			"prompt": p.args.Prompt,
			"mode":   "pairwise",
		}
		if p.rubric != nil {
			details["rubric"] = map[string]any{
				"name":    p.rubric.Name,
				"version": p.rubric.Version,
				"scale":   string(p.rubric.Scale),
				"source":  p.rubric.Source,
			}
		}

		return &models.GraderResults{
			Name:   p.name,
			Type:   p.Kind(),
			Passed: passed,
			Score:  score,
			Feedback: fmt.Sprintf("pairwise: winner=%s, magnitude=%s, consistent=%v",
				finalWinner, finalMagnitude, positionConsistent),
			Details: details,
		}, nil
	})
}

type pairwiseJudgment struct {
	winner    string // "A", "B", or "tie"
	magnitude string
	reasoning string
	set       bool
}

type pairwiseJudgmentDetails struct {
	Winner    string `json:"winner"`
	Magnitude string `json:"magnitude"`
	Reasoning string `json:"reasoning"`
}

const pairwisePickToolName = "set_pairwise_winner"

func (p *promptGrader) runPairwiseOnce(
	ctx context.Context,
	gradingContext *Context,
	outputA, outputB string,
	labelA, labelB string,
) (*pairwiseJudgment, error) {
	if gradingContext == nil {
		return nil, errors.New("prompt grader requires grading context")
	}

	judgment := &pairwiseJudgment{}

	tools := []copilot.Tool{
		{
			Name:        pairwisePickToolName,
			Description: "Report the winner of the pairwise comparison.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"winner": map[string]any{
						"type":        "string",
						"enum":        []string{labelA, labelB, "tie"},
						"description": fmt.Sprintf("Which output is better: %s, %s, or tie", labelA, labelB),
					},
					"magnitude": map[string]any{
						"type":        "string",
						"enum":        []string{"much-better", "slightly-better", "equal"},
						"description": "How much better the winner is",
					},
					"reasoning": map[string]any{
						"type":        "string",
						"description": "Brief explanation of why this output won",
					},
				},
				"required": []string{"winner", "magnitude", "reasoning"},
			},
			Handler: func(invocation copilot.ToolInvocation) (copilot.ToolResult, error) {
				var args struct {
					Winner    string `mapstructure:"winner"`
					Magnitude string `mapstructure:"magnitude"`
					Reasoning string `mapstructure:"reasoning"`
				}
				if err := mapstructure.Decode(invocation.Arguments, &args); err != nil {
					return copilot.ToolResult{}, nil //nolint:nilerr // malformed arguments record no verdict, and a missing verdict fails the grade
				}
				if args.Winner != labelA && args.Winner != labelB && args.Winner != "tie" {
					return copilot.ToolResult{}, fmt.Errorf("invalid pairwise winner %q; expected %q, %q, or tie", args.Winner, labelA, labelB)
				}
				judgment.winner = args.Winner
				judgment.magnitude = args.Magnitude
				judgment.reasoning = args.Reasoning
				judgment.set = true
				return copilot.ToolResult{}, nil
			},
		},
	}

	prompt := buildPairwisePrompt(p.args.Prompt, outputA, outputB, labelA, labelB)
	resp, err := executePromptGrader(ctx, gradingContext, &execution.ExecutionRequest{
		ModelID:              p.args.Model,
		ReasoningEffort:      p.args.ReasoningEffort,
		Message:              prompt,
		Tools:                tools,
		MessageMode:          execution.MessageModeEnqueue,
		Streaming:            true,
		WorkspaceDir:         gradingContext.WorkspaceDir,
		NoSkills:             true,
		EphemeralSession:     true,
		SkipWorkspaceCapture: true,
	})
	if err != nil || (resp != nil && resp.ErrorMsg != "") {
		if judgment.set {
			slog.WarnContext(ctx, "pairwise prompt grader: ignoring post-grade session error (judgment already collected)",
				"err", promptGraderErrorMessage(resp, err))
			return judgment, nil
		}
		if err != nil {
			return nil, fmt.Errorf("failed to send pairwise prompt: %w", err)
		}
		return nil, fmt.Errorf("failed to send pairwise prompt: %w", resp.Failure())
	}

	if !judgment.set {
		return nil, errors.New("judge session completed without calling set_pairwise_winner with a valid verdict")
	}

	return judgment, nil
}

func buildPairwisePrompt(rubric, outputA, outputB, labelA, labelB string) string {
	var sb strings.Builder
	sb.WriteString("You are a judge comparing two outputs for the same task.\n\n")
	sb.WriteString("## Rubric\n")
	sb.WriteString(rubric)
	sb.WriteString("\n\n")
	fmt.Fprintf(&sb, "## Output %s\n```\n%s\n```\n\n", labelA, outputA)
	fmt.Fprintf(&sb, "## Output %s\n```\n%s\n```\n\n", labelB, outputB)
	fmt.Fprintf(&sb, "Compare both outputs against the rubric. Call set_pairwise_winner with your verdict: \"%s\", \"%s\", or \"tie\".\n", labelA, labelB)
	return sb.String()
}

// normalizePairwiseWinner maps positional labels (A/B) to semantic labels (baseline/skill).
func normalizePairwiseWinner(winner, labelA, labelB, semanticA, semanticB string) string {
	switch winner {
	case labelA:
		return semanticA
	case labelB:
		return semanticB
	case "tie":
		return "tie"
	default:
		return "invalid"
	}
}

func pairwiseWinnerToScore(winner string) float64 {
	switch winner {
	case "skill":
		return 1.0
	case "tie":
		return 0.5
	default: // "baseline"
		return 0.0
	}
}
