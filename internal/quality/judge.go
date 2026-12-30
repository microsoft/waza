package quality

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/skill"
)

const defaultJudgeTimeout = 120

// JudgeOptions configures the quality judge.
type JudgeOptions struct {
	SkillPath  string
	TimeoutSec int
	Rubric     []Dimension // nil means use DefaultRubric()
}

// SkillInput is SKILL.md content that has been resolved, read and parsed.
type SkillInput struct {
	Path    string
	Content []byte
}

// LoadSkill resolves, reads and parses a SKILL.md once, so callers can reject
// invalid local input before starting a judge runtime.
func LoadSkill(skillPath string) (*SkillInput, error) {
	skillFile, err := resolveSkillFile(skillPath)
	if err != nil {
		return nil, err
	}

	content, err := os.ReadFile(skillFile)
	if err != nil {
		return nil, &SkillError{Err: fmt.Errorf("reading SKILL.md: %w", err)}
	}

	var sk skill.Skill
	if err := sk.UnmarshalTextWithoutTokenCount(content); err != nil {
		return nil, &SkillError{Invalid: true, Err: fmt.Errorf("parsing SKILL.md: %w", err)}
	}
	return &SkillInput{Path: skillFile, Content: content}, nil
}

// Judge runs an LLM-based quality assessment against a SKILL.md file.
func Judge(ctx context.Context, engine execution.AgentEngine, opts JudgeOptions) (*JudgeResponse, error) {
	input, err := LoadSkill(opts.SkillPath)
	if err != nil {
		return nil, err
	}
	return JudgeSkill(ctx, engine, input, opts)
}

// JudgeSkill runs an LLM-based quality assessment against admitted SKILL.md
// content. opts.SkillPath is ignored.
func JudgeSkill(ctx context.Context, engine execution.AgentEngine, input *SkillInput, opts JudgeOptions) (*JudgeResponse, error) {
	if input == nil {
		return nil, errors.New("skill input is required")
	}
	content := input.Content

	rubric := opts.Rubric
	if rubric == nil {
		rubric = DefaultRubric()
	}

	timeoutSec := opts.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultJudgeTimeout
	}

	prompt := BuildJudgePrompt(string(content), rubric)

	execCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	resp, err := engine.Execute(execCtx, &execution.ExecutionRequest{
		Message: prompt,
	})
	// Read before cancel: a missing or unparseable answer after a timeout or
	// cancellation is that interruption, not a bad judge response.
	interrupted := execCtx.Err()
	cancel()
	if err != nil {
		return nil, fmt.Errorf("judge execution: %w", err)
	}
	if resp == nil {
		return nil, judgeResponseFailure(interrupted, errors.New("empty engine response from judge"))
	}
	if err := resp.Failure(); err != nil {
		return nil, fmt.Errorf("judge execution: %w", err)
	}

	judgeResp, err := ParseJudgeResponse(resp.FinalOutput)
	if err != nil {
		return nil, judgeResponseFailure(interrupted, fmt.Errorf("parsing judge response: %w", err))
	}

	issues := ValidateJudgeResponse(judgeResp, rubric)
	if len(issues) > 0 {
		return judgeResp, &JudgeResponseError{Err: fmt.Errorf("judge response validation: %s", strings.Join(issues, "; "))}
	}

	return judgeResp, nil
}

// judgeResponseFailure admits a bad answer only when the judge ran to
// completion; otherwise the timeout or cancellation is the cause.
func judgeResponseFailure(interrupted, err error) error {
	if interrupted != nil {
		return fmt.Errorf("judge execution: %w", errors.Join(interrupted, err))
	}
	return &JudgeResponseError{Err: err}
}

// BuildJudgePrompt constructs the system prompt for the LLM judge.
func BuildJudgePrompt(skillContent string, rubric []Dimension) string {
	var b strings.Builder
	b.WriteString("You are a skill quality judge. Evaluate the following SKILL.md content against each quality dimension.\n\n")
	b.WriteString("Score each dimension from 1 (poor) to 5 (excellent). Provide specific, actionable feedback for each.\n\n")
	b.WriteString("Quality dimensions:\n")
	for _, d := range rubric {
		fmt.Fprintf(&b, "- **%s**: %s\n", d.Name, d.Description)
	}
	b.WriteString("\nRespond with ONLY a JSON object in this exact format (no markdown fences, no extra text):\n")
	b.WriteString(`{
  "dimensions": [
    {"name": "<dimension_name>", "score": <1-5>, "feedback": "<specific feedback>"}
  ],
  "overall_score": <1.0-5.0>,
  "summary": "<overall assessment>"
}`)
	b.WriteString("\n\nImportant rules:\n")
	b.WriteString("- Include ALL dimensions listed above, in the same order\n")
	b.WriteString("- overall_score should be the weighted average of dimension scores\n")
	b.WriteString("- Keep feedback concise but actionable (1-2 sentences per dimension)\n")
	b.WriteString("- Be critical but fair — a score of 5 means exceptional quality\n\n")
	b.WriteString("SKILL.md content to evaluate:\n")
	b.WriteString("---\n")
	b.WriteString(skillContent)
	b.WriteString("\n---\n")
	return b.String()
}

// ParseJudgeResponse extracts a JudgeResponse from LLM output.
func ParseJudgeResponse(raw string) (*JudgeResponse, error) {
	cleaned := extractJSON(raw)
	if cleaned == "" {
		return nil, errors.New("no JSON found in judge response")
	}

	var resp JudgeResponse
	if err := json.Unmarshal([]byte(cleaned), &resp); err != nil {
		return nil, fmt.Errorf("invalid judge JSON: %w", err)
	}

	return &resp, nil
}

// extractJSON pulls a JSON object from potentially decorated LLM output.
func extractJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	// Try to find JSON in fenced code block
	if start := strings.Index(trimmed, "```"); start >= 0 {
		rest := trimmed[start+3:]
		// Skip language tag (e.g., ```json)
		if nl := strings.Index(rest, "\n"); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
	}

	// Try to find bare JSON object
	start := strings.Index(trimmed, "{")
	if start < 0 {
		return ""
	}
	end := strings.LastIndex(trimmed, "}")
	if end < start {
		return ""
	}
	return trimmed[start : end+1]
}

// resolveSkillFile resolves a path to a SKILL.md file. Every failure except
// an unavailable working directory is a SkillError.
func resolveSkillFile(input string) (string, error) {
	if strings.TrimSpace(input) == "" {
		return "", &SkillError{Err: errors.New("skill path is required")}
	}

	resolved := input
	if !filepath.IsAbs(resolved) {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("getting working directory: %w", err)
		}
		resolved = filepath.Join(wd, resolved)
	}

	info, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", &SkillError{Err: fmt.Errorf("skill path does not exist: %s", input)}
		}
		return "", &SkillError{Err: fmt.Errorf("checking skill path: %w", err)}
	}

	if info.IsDir() {
		resolved = filepath.Join(resolved, "SKILL.md")
	}

	if filepath.Base(resolved) != "SKILL.md" {
		return "", &SkillError{Err: fmt.Errorf("expected SKILL.md or skill directory, got %s", input)}
	}
	if _, err := os.Stat(resolved); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", &SkillError{Err: fmt.Errorf("no SKILL.md found in %s", input)}
		}
		return "", &SkillError{Err: fmt.Errorf("checking SKILL.md: %w", err)}
	}
	return resolved, nil
}
