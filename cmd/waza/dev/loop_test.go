package dev

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/microsoft/waza/internal/scaffold"
	"github.com/microsoft/waza/internal/scoring"
	"github.com/microsoft/waza/internal/skill"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestDevLoop_LowSkillScored(t *testing.T) {
	// Create a Low-adherence skill in a temp directory.
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "test-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))

	skillContent := `---
name: test-skill
description: "A short description"
---

# Test Skill

Does things.
`
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644))

	skill, err := readSkillFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)

	result := (&scoring.HeuristicScorer{}).Score(skill)
	require.Equal(t, scoring.AdherenceLow, result.Level)
	require.NotEmpty(t, result.Issues)
}

func TestDevLoop_HighSkillPassesImmediately(t *testing.T) {
	// Create a High-adherence skill — the loop should pass without needing improvement.
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "good-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))

	skillContent := `---
name: good-skill
description: |
  **WORKFLOW SKILL** - Handle complex workflow operations involving multiple steps.
  USE FOR: "run workflow", "execute pipeline", "orchestrate tasks", "automate process".
  DO NOT USE FOR: simple one-off commands (use cli-runner), debugging (use debugger).
  INVOKES: task-runner for execution, config-parser for setup.
  FOR SINGLE OPERATIONS: Use task-runner directly for individual tasks.
---

# Good Skill

A well-documented skill.
`
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644))

	skill, err := readSkillFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)

	result := (&scoring.HeuristicScorer{}).Score(skill)
	require.Equal(t, scoring.AdherenceHigh, result.Level)
	require.True(t, result.Level.AtLeast(scoring.AdherenceMediumHigh),
		"High skill should pass MediumHigh target check")
}

func TestDevLoop_DisplayAfterScoring(t *testing.T) {
	// Verify that loading, scoring, and displaying works end-to-end.
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "display-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))

	skillContent := `---
name: display-skill
description: |
  Process various document formats including conversion, transformation, validation, and advanced formatting of structured data files.
  USE FOR: "convert document", "validate format", "transform data".
---

# Display Skill

Handles document processing.
`
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644))

	skill, err := readSkillFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)

	result := (&scoring.HeuristicScorer{}).Score(skill)
	require.Equal(t, scoring.AdherenceMedium, result.Level,
		"has triggers but no anti-triggers => Medium")

	var buf bytes.Buffer
	DisplayScore(&buf, skill, result)
	expected := `Skill: display-skill
Score: Medium
Tokens: 74
Description: 198 chars
Triggers: 3
Anti-triggers: 0

── Spec Compliance ──
  ✅ spec-frontmatter: Frontmatter structure valid with required fields
  ✅ spec-allowed-fields: All frontmatter fields are spec-allowed
  ✅ spec-name: Name follows spec naming rules
  ✅ spec-dir-match: Directory name matches skill name
  ✅ spec-description: Description is valid
  ✅ spec-security: No security risks detected in frontmatter
  ✅ spec-compatibility: No compatibility field (optional)
  ⚠️ spec-license: No license field found
     📎 Best practice: include a license field (e.g., MIT, Apache-2.0)
  ⚠️ spec-version: No metadata.version field found
     📎 Best practice: include metadata.version for tracking and compatibility

── Advisory Checks ──
  ✅ module-count: Found 0 reference module(s)
  ✅ complexity: Complexity: compact (74 tokens, 0 modules)
  ✅ negative-delta-risk: No negative delta risk patterns detected
  ✅ procedural-content: Description contains procedural language
  ✅ over-specificity: No over-specificity patterns detected
  🌟 cross-model-density: Description density is optimal for cross-model use
  ⚠️ body-structure: Advisory 17: body structure quality — body lacks actionable instructions (no code blocks, numbered steps, or commands); no examples section found; no error handling or troubleshooting section found
  ✅ progressive-disclosure: Content structure supports progressive disclosure
  ✅ scope-reduction: Capability scope: 3 signal(s) detected (3 USE FOR item(s))
`
	requireOutputMatch(t, expected, buf.String(), skill.Tokens)
}

func TestDevLoop_ScoreProgressionPath(t *testing.T) {
	// Verify the scoring algorithm follows the documented progression:
	// Low → add triggers → Medium → add anti-triggers → Medium-High → add routing → High

	base := "This is a sufficiently long description for a skill that does many important things and processes data."
	// Pad to >= 150 chars
	for len(base) < 150 {
		base += " More details about the skill."
	}

	// Step 0: Long enough but no markers → Low (no triggers)
	skill := makeSkill("progress-skill", base)
	scorer := &scoring.HeuristicScorer{}
	r := scorer.Score(skill)
	require.Equal(t, scoring.AdherenceLow, r.Level, "no triggers => Low")

	// Step 1: Add triggers → Medium
	withTriggers := base + "\nUSE FOR: \"process data\", \"transform files\"."
	skill = makeSkill("progress-skill", withTriggers)
	r = scorer.Score(skill)
	require.Equal(t, scoring.AdherenceMedium, r.Level, "triggers but no anti => Medium")

	// Step 2: Add anti-triggers → Medium-High
	withAnti := withTriggers + "\nDO NOT USE FOR: deleting files (use file-manager)."
	skill = makeSkill("progress-skill", withAnti)
	r = scorer.Score(skill)
	require.Equal(t, scoring.AdherenceMediumHigh, r.Level, "triggers + anti => Medium-High")

	// Step 3: Add routing → High
	withRouting := "**WORKFLOW SKILL** - " + withAnti + "\nINVOKES: data-tools for processing."
	skill = makeSkill("progress-skill", withRouting)
	r = scorer.Score(skill)
	require.Equal(t, scoring.AdherenceHigh, r.Level, "triggers + anti + routing => High")
}

func TestDevLoop_RunDevLoop_AlreadyCompliant(t *testing.T) {
	// A High skill with a target of medium-high should exit on the first iteration.
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "compliant-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))

	skillContent := `---
name: compliant-skill
description: |
  **UTILITY SKILL** - A compliant skill that meets all criteria for scoring.
  USE FOR: "do thing a", "do thing b", "handle task c".
  DO NOT USE FOR: unrelated tasks (use other-tool).
  INVOKES: helper-tools for processing.
  FOR SINGLE OPERATIONS: Use helper-tools directly.
---

# Compliant Skill

Already meets Medium-High target.
`
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644))

	var buf bytes.Buffer
	cfg := &devConfig{
		SkillDir:      skillDir,
		Target:        scoring.AdherenceMediumHigh,
		MaxIterations: 1,
		Auto:          true,
		Out:           &buf,
		In:            &bytes.Buffer{},
	}

	err := runDevLoop(cfg)
	require.NoError(t, err)

	sk, err := readSkillFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)

	expected := `Skill: compliant-skill
Score: High
Tokens: 94
Description: 266 chars
Triggers: 3
Anti-triggers: 1

── Spec Compliance ──
  ✅ spec-frontmatter: Frontmatter structure valid with required fields
  ✅ spec-allowed-fields: All frontmatter fields are spec-allowed
  ✅ spec-name: Name follows spec naming rules
  ✅ spec-dir-match: Directory name matches skill name
  ✅ spec-description: Description is valid
  ✅ spec-security: No security risks detected in frontmatter
  ✅ spec-compatibility: No compatibility field (optional)
  ⚠️ spec-license: No license field found
     📎 Best practice: include a license field (e.g., MIT, Apache-2.0)
  ⚠️ spec-version: No metadata.version field found
     📎 Best practice: include metadata.version for tracking and compatibility

MCP Integration: 1/4
  ⚠️ [mcp-tools-table] No MCP tools table found — add a Markdown table listing tools used
  ⚠️ [mcp-prerequisites] MCP prerequisites not documented — describe which MCP servers are needed
  ⚠️ [mcp-cli-fallback] No CLI fallback documented — describe behavior when MCP is unavailable

── Advisory Checks ──
  ✅ module-count: Found 0 reference module(s)
  ✅ complexity: Complexity: compact (94 tokens, 0 modules)
  ✅ negative-delta-risk: No negative delta risk patterns detected
  ✅ procedural-content: Description contains procedural language
  ✅ over-specificity: No over-specificity patterns detected
  ✅ cross-model-density: Advisory 16: first sentence doesn't lead with action verb (reduces clarity)
  ⚠️ body-structure: Advisory 17: body structure quality — body lacks actionable instructions (no code blocks, numbered steps, or commands); no examples section found; no error handling or troubleshooting section found
  ✅ progressive-disclosure: Content structure supports progressive disclosure
  ✅ scope-reduction: Capability scope: 3 signal(s) detected (3 USE FOR item(s))

✅ Target adherence level High reached!
`
	requireOutputMatch(t, expected, buf.String(), sk.Tokens)
}

func TestDevLoop_RunDevLoop_MaxIterationsHit(t *testing.T) {
	// A Low skill with max-iterations=1 and auto mode should show timeout.
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "low-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))

	skillContent := `---
name: low-skill
description: "Short"
---

# Low Skill
`
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644))

	initialSkill, err := readSkillFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)

	var buf bytes.Buffer
	cfg := &devConfig{
		SkillDir:      skillDir,
		Target:        scoring.AdherenceHigh, // very high target
		MaxIterations: 1,
		Auto:          true,
		Out:           &buf,
		In:            &bytes.Buffer{},
	}

	err = runDevLoop(cfg)
	require.NoError(t, err)

	expected := `
── Iteration 1/1 ──────────────────────────────────────────

Skill: low-skill
Score: Low
Tokens: 15
Description: 5 chars
Triggers: 0
Anti-triggers: 0

Issues:
  ❌ Description is 5 chars (need 150+)

── Spec Compliance ──
  ✅ spec-frontmatter: Frontmatter structure valid with required fields
  ✅ spec-allowed-fields: All frontmatter fields are spec-allowed
  ✅ spec-name: Name follows spec naming rules
  ✅ spec-dir-match: Directory name matches skill name
  ✅ spec-description: Description is valid
  ✅ spec-security: No security risks detected in frontmatter
  ✅ spec-compatibility: No compatibility field (optional)
  ⚠️ spec-license: No license field found
     📎 Best practice: include a license field (e.g., MIT, Apache-2.0)
  ⚠️ spec-version: No metadata.version field found
     📎 Best practice: include metadata.version for tracking and compatibility

── Advisory Checks ──
  ✅ module-count: Found 0 reference module(s)
  ✅ complexity: Complexity: compact (15 tokens, 0 modules)
  ✅ negative-delta-risk: No negative delta risk patterns detected
  ⚠️ procedural-content: Description lacks procedural language (no common lead words or procedure keywords found)
  ✅ over-specificity: No over-specificity patterns detected
  ✅ cross-model-density: Advisory 16: first sentence doesn't lead with action verb (reduces clarity)
  ⚠️ body-structure: Advisory 17: body structure quality — body lacks actionable instructions (no code blocks, numbered steps, or commands); no examples section found; no error handling or troubleshooting section found
  ✅ progressive-disclosure: Content structure supports progressive disclosure
  ⚠️ scope-reduction: Low capability scope: 0 signal(s) detected (minimum 2 recommended) — possible token-limit compression loss

📝 Suggested improvement (triggers):
────────────────────────────────────────
USE FOR: low-skill, low-skill help, use low-skill, how to low-skill, low-skill guide.
────────────────────────────────────────

  Verified: score is now Low

⏱️  Max iterations reached. Current level: Low
╔══════════════════════════════════════════════════════════════════╗
║  SENSEI SUMMARY: low-skill                                       ║
╠══════════════════════════════════════════════════════════════════╣
║  BEFORE                          AFTER                           ║
║  ──────                          ─────                           ║
║  Score: Low                      Score: Low                      ║
║  Tokens: 15                      Tokens: 66                      ║
║  Triggers: 0                     Triggers: 5                     ║
║  Anti-triggers: 0                Anti-triggers: 0                ║
║                                                                  ║
║  TOKEN STATUS: ✅ Under budget (66 < 500)                         ║
╚══════════════════════════════════════════════════════════════════╝
`
	requireOutputMatch(t, expected, buf.String(), initialSkill.Tokens)
}

func TestDevConfig_Defaults(t *testing.T) {
	// Verify the NewCommand sets proper defaults via flags.
	cmd := NewCommand()
	require.NotNil(t, cmd)

	target, err := cmd.Flags().GetString("target")
	require.NoError(t, err)
	require.Equal(t, "medium-high", target)

	maxIter, err := cmd.Flags().GetInt("max-iterations")
	require.NoError(t, err)
	require.Equal(t, 5, maxIter)

	auto, err := cmd.Flags().GetBool("auto")
	require.NoError(t, err)
	require.False(t, auto)
}

func TestDevLoop_AutoProgressionToHigh(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "auto-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))

	skillContent := `---
name: auto-skill
description: "Short"
---

# Auto Skill

## Data Processing

## File Management

## Report Generation
`
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644))

	initialSkill, err := readSkillFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)

	var buf bytes.Buffer
	cfg := &devConfig{
		SkillDir:      skillDir,
		Target:        scoring.AdherenceHigh,
		MaxIterations: 10,
		Auto:          true,
		Out:           &buf,
		In:            &bytes.Buffer{},
	}

	err = runDevLoop(cfg)
	require.NoError(t, err)

	expected := `
── Iteration 1/10 ──────────────────────────────────────────

Skill: auto-skill
Score: Low
Tokens: 31
Description: 5 chars
Triggers: 0
Anti-triggers: 0

Issues:
  ❌ Description is 5 chars (need 150+)

── Spec Compliance ──
  ✅ spec-frontmatter: Frontmatter structure valid with required fields
  ✅ spec-allowed-fields: All frontmatter fields are spec-allowed
  ✅ spec-name: Name follows spec naming rules
  ✅ spec-dir-match: Directory name matches skill name
  ✅ spec-description: Description is valid
  ✅ spec-security: No security risks detected in frontmatter
  ✅ spec-compatibility: No compatibility field (optional)
  ⚠️ spec-license: No license field found
     📎 Best practice: include a license field (e.g., MIT, Apache-2.0)
  ⚠️ spec-version: No metadata.version field found
     📎 Best practice: include metadata.version for tracking and compatibility

── Advisory Checks ──
  ✅ module-count: Found 0 reference module(s)
  ✅ complexity: Complexity: compact (31 tokens, 0 modules)
  ✅ negative-delta-risk: No negative delta risk patterns detected
  ⚠️ procedural-content: Description lacks procedural language (no common lead words or procedure keywords found)
  ✅ over-specificity: No over-specificity patterns detected
  ✅ cross-model-density: Advisory 16: first sentence doesn't lead with action verb (reduces clarity)
  ⚠️ body-structure: Advisory 17: body structure quality — body lacks actionable instructions (no code blocks, numbered steps, or commands); no examples section found; no error handling or troubleshooting section found
  ✅ progressive-disclosure: Content structure supports progressive disclosure
  ✅ scope-reduction: Capability scope: 3 signal(s) detected (3 level-2 heading(s))

📝 Suggested improvement (description-length):
────────────────────────────────────────
Short. This skill handles data processing, file management, report generation.
────────────────────────────────────────

  Verified: score is now Low

── Iteration 2/10 ──────────────────────────────────────────

Skill: auto-skill
Score: Low
Tokens: 83
Description: 78 chars
Triggers: 0
Anti-triggers: 0

Issues:
  ❌ Description is 78 chars (need 150+)

── Spec Compliance ──
  ✅ spec-frontmatter: Frontmatter structure valid with required fields
  ✅ spec-allowed-fields: All frontmatter fields are spec-allowed
  ✅ spec-name: Name follows spec naming rules
  ✅ spec-dir-match: Directory name matches skill name
  ✅ spec-description: Description is valid
  ✅ spec-security: No security risks detected in frontmatter
  ✅ spec-compatibility: No compatibility field (optional)
  ⚠️ spec-license: No license field found
     📎 Best practice: include a license field (e.g., MIT, Apache-2.0)
  ⚠️ spec-version: No metadata.version field found
     📎 Best practice: include metadata.version for tracking and compatibility

── Advisory Checks ──
  ✅ module-count: Found 0 reference module(s)
  ✅ complexity: Complexity: compact (83 tokens, 0 modules)
  ✅ negative-delta-risk: No negative delta risk patterns detected
  ✅ procedural-content: Description contains procedural language
  ✅ over-specificity: No over-specificity patterns detected
  ✅ cross-model-density: Advisory 16: first sentence doesn't lead with action verb (reduces clarity)
  ⚠️ body-structure: Advisory 17: body structure quality — body lacks actionable instructions (no code blocks, numbered steps, or commands); no examples section found; no error handling or troubleshooting section found
  ✅ progressive-disclosure: Content structure supports progressive disclosure
  ✅ scope-reduction: Capability scope: 3 signal(s) detected (3 level-2 heading(s))

📝 Suggested improvement (triggers):
────────────────────────────────────────
USE FOR: auto-skill, data processing, file management, report generation, auto-skill help.
────────────────────────────────────────

  Verified: score is now Medium

── Iteration 3/10 ──────────────────────────────────────────

Skill: auto-skill
Score: Medium
Tokens: 106
Description: 169 chars
Triggers: 5
Anti-triggers: 0

── Spec Compliance ──
  ✅ spec-frontmatter: Frontmatter structure valid with required fields
  ✅ spec-allowed-fields: All frontmatter fields are spec-allowed
  ✅ spec-name: Name follows spec naming rules
  ✅ spec-dir-match: Directory name matches skill name
  ✅ spec-description: Description is valid
  ✅ spec-security: No security risks detected in frontmatter
  ✅ spec-compatibility: No compatibility field (optional)
  ⚠️ spec-license: No license field found
     📎 Best practice: include a license field (e.g., MIT, Apache-2.0)
  ⚠️ spec-version: No metadata.version field found
     📎 Best practice: include metadata.version for tracking and compatibility

── Advisory Checks ──
  ✅ module-count: Found 0 reference module(s)
  ✅ complexity: Complexity: compact (106 tokens, 0 modules)
  ✅ negative-delta-risk: No negative delta risk patterns detected
  ✅ procedural-content: Description contains procedural language
  ✅ over-specificity: No over-specificity patterns detected
  ✅ cross-model-density: Advisory 16: first sentence doesn't lead with action verb (reduces clarity)
  ⚠️ body-structure: Advisory 17: body structure quality — body lacks actionable instructions (no code blocks, numbered steps, or commands); no examples section found; no error handling or troubleshooting section found
  ✅ progressive-disclosure: Content structure supports progressive disclosure
  ✅ scope-reduction: Capability scope: 3 signal(s) detected (3 level-2 heading(s))

📝 Suggested improvement (anti-triggers):
────────────────────────────────────────
DO NOT USE FOR: general coding questions unrelated to auto-skill, creating new projects from scratch.
────────────────────────────────────────

  Verified: score is now Medium-High

── Iteration 4/10 ──────────────────────────────────────────

Skill: auto-skill
Score: Medium-High
Tokens: 132
Description: 271 chars
Triggers: 5
Anti-triggers: 2

── Spec Compliance ──
  ✅ spec-frontmatter: Frontmatter structure valid with required fields
  ✅ spec-allowed-fields: All frontmatter fields are spec-allowed
  ✅ spec-name: Name follows spec naming rules
  ✅ spec-dir-match: Directory name matches skill name
  ✅ spec-description: Description is valid
  ✅ spec-security: No security risks detected in frontmatter
  ✅ spec-compatibility: No compatibility field (optional)
  ⚠️ spec-license: No license field found
     📎 Best practice: include a license field (e.g., MIT, Apache-2.0)
  ⚠️ spec-version: No metadata.version field found
     📎 Best practice: include metadata.version for tracking and compatibility

── Advisory Checks ──
  ✅ module-count: Found 0 reference module(s)
  ✅ complexity: Complexity: compact (132 tokens, 0 modules)
  ✅ negative-delta-risk: No negative delta risk patterns detected
  ✅ procedural-content: Description contains procedural language
  ✅ over-specificity: No over-specificity patterns detected
  ✅ cross-model-density: Advisory 16: first sentence doesn't lead with action verb (reduces clarity)
  ⚠️ body-structure: Advisory 17: body structure quality — body lacks actionable instructions (no code blocks, numbered steps, or commands); no examples section found; no error handling or troubleshooting section found
  ✅ progressive-disclosure: Content structure supports progressive disclosure
  ✅ scope-reduction: Capability scope: 3 signal(s) detected (3 level-2 heading(s))

📝 Suggested improvement (routing-clarity):
────────────────────────────────────────
**UTILITY SKILL** INVOKES: built-in analysis tools. FOR SINGLE OPERATIONS: Use auto-skill directly for simple queries.
────────────────────────────────────────

  Verified: score is now High

✅ Target adherence level High reached!
╔══════════════════════════════════════════════════════════════════╗
║  SENSEI SUMMARY: auto-skill                                      ║
╠══════════════════════════════════════════════════════════════════╣
║  BEFORE                          AFTER                           ║
║  ──────                          ─────                           ║
║  Score: Low                      Score: High                     ║
║  Tokens: 31                      Tokens: 162                     ║
║  Triggers: 0                     Triggers: 5                     ║
║  Anti-triggers: 0                Anti-triggers: 2                ║
║                                                                  ║
║  TOKEN STATUS: ✅ Under budget (162 < 500)                        ║
╚══════════════════════════════════════════════════════════════════╝
`
	requireOutputMatch(t, expected, buf.String(), initialSkill.Tokens)

	final, err := readSkillFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)
	desc := strings.ToLower(final.Frontmatter.Description)
	require.True(t, strings.Contains(desc, "use for:"), "should have triggers")
	require.True(t, strings.Contains(desc, "do not use for:"), "should have anti-triggers")
	require.True(t, strings.Contains(desc, "invokes:"), "should have routing clarity")
}

func TestDevLoop_NoSummaryWhenDeclined(t *testing.T) {
	withDevTestConfirm(t, func(_ io.Reader, _ io.Writer, _ string) bool {
		return false
	})

	dir := t.TempDir()
	skillDir := filepath.Join(dir, "declined-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))

	skillContent := `---
name: declined-skill
description: "Short"
---

# Declined Skill
`
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644))

	initialSkill, err := readSkillFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)

	var buf bytes.Buffer
	cfg := &devConfig{
		SkillDir:      skillDir,
		Target:        scoring.AdherenceHigh,
		MaxIterations: 3,
		Auto:          false,
		Out:           &buf,
		In:            strings.NewReader(""),
	}

	err = runDevLoop(cfg)
	require.NoError(t, err)

	expected := `
── Iteration 1/3 ──────────────────────────────────────────

Skill: declined-skill
Score: Low
Tokens: 17
Description: 5 chars
Triggers: 0
Anti-triggers: 0

Issues:
  ❌ Description is 5 chars (need 150+)

── Spec Compliance ──
  ✅ spec-frontmatter: Frontmatter structure valid with required fields
  ✅ spec-allowed-fields: All frontmatter fields are spec-allowed
  ✅ spec-name: Name follows spec naming rules
  ✅ spec-dir-match: Directory name matches skill name
  ✅ spec-description: Description is valid
  ✅ spec-security: No security risks detected in frontmatter
  ✅ spec-compatibility: No compatibility field (optional)
  ⚠️ spec-license: No license field found
     📎 Best practice: include a license field (e.g., MIT, Apache-2.0)
  ⚠️ spec-version: No metadata.version field found
     📎 Best practice: include metadata.version for tracking and compatibility

── Advisory Checks ──
  ✅ module-count: Found 0 reference module(s)
  ✅ complexity: Complexity: compact (17 tokens, 0 modules)
  ✅ negative-delta-risk: No negative delta risk patterns detected
  ⚠️ procedural-content: Description lacks procedural language (no common lead words or procedure keywords found)
  ✅ over-specificity: No over-specificity patterns detected
  ✅ cross-model-density: Advisory 16: first sentence doesn't lead with action verb (reduces clarity)
  ⚠️ body-structure: Advisory 17: body structure quality — body lacks actionable instructions (no code blocks, numbered steps, or commands); no examples section found; no error handling or troubleshooting section found
  ✅ progressive-disclosure: Content structure supports progressive disclosure
  ⚠️ scope-reduction: Low capability scope: 0 signal(s) detected (minimum 2 recommended) — possible token-limit compression loss

📝 Suggested improvement (triggers):
────────────────────────────────────────
USE FOR: declined-skill, declined-skill help, use declined-skill, how to declined-skill, declined-skill guide.
────────────────────────────────────────

No improvements applied.
`
	requireOutputMatch(t, expected, buf.String(), initialSkill.Tokens)
}

func TestSuggestExpandedDescription_PreservesTriggerClauses(t *testing.T) {
	t.Run("minimal fixture places body summary before USE FOR without generic filler", func(t *testing.T) {
		sk := &skill.Skill{
			Frontmatter: skill.Frontmatter{
				Name:        "greeter",
				Description: "USE FOR: greeting users by name. DO NOT USE FOR: math questions.",
			},
			Body: "# Greeter\n\nGreet the user by name.\n",
		}

		got := suggestExpandedDescription(sk)
		require.NotContains(t, got, "Provides comprehensive support")
		require.True(t, strings.Index(got, "Greet the user by name.") < strings.Index(got, "USE FOR:"), "expected added text before USE FOR:, got: %q", got)

		useFor, doNotUseFor := scaffold.ParseTriggerPhrases(got)
		require.Len(t, useFor, 1)
		require.Equal(t, "greeting users by name", useFor[0].Prompt)
		require.Len(t, doNotUseFor, 1)
		require.Equal(t, "math questions", doNotUseFor[0].Prompt)
	})

	t.Run("headings summary placed before USE FOR and not inside DO NOT USE FOR", func(t *testing.T) {
		sk := &skill.Skill{
			Frontmatter: skill.Frontmatter{
				Name:        "greeter",
				Description: "USE FOR: greeter tasks. DO NOT USE FOR: unrelated tasks.",
			},
			Body: "# Greeter\n\n## Overview\n\n## Usage\n\n## References\n",
		}

		got := suggestExpandedDescription(sk)
		require.NotContains(t, got, "Provides comprehensive support")
		require.Contains(t, got, "This skill handles overview, usage, references.")
		require.True(t, strings.Index(got, "This skill handles") < strings.Index(got, "USE FOR:"), "expected added text before USE FOR:, got: %q", got)

		_, doNotUseFor := scaffold.ParseTriggerPhrases(got)
		require.Len(t, doNotUseFor, 1)
		require.Equal(t, "unrelated tasks", doNotUseFor[0].Prompt)
	})

	t.Run("no generic filler when body has no extra content", func(t *testing.T) {
		sk := &skill.Skill{
			Frontmatter: skill.Frontmatter{
				Name:        "low-skill",
				Description: "Short",
			},
			Body: "# Low Skill\n",
		}

		got := suggestExpandedDescription(sk)
		require.Empty(t, got)
	})

	t.Run("no generic fallback when description and body are empty", func(t *testing.T) {
		sk := &skill.Skill{
			Frontmatter: skill.Frontmatter{
				Name:        "empty-skill",
				Description: "",
			},
			Body: "# Empty Skill\n",
		}

		got := suggestExpandedDescription(sk)
		require.Empty(t, got)
	})

	t.Run("no-period duplicate is not appended twice", func(t *testing.T) {
		sk := &skill.Skill{
			Frontmatter: skill.Frontmatter{
				Name:        "greeter",
				Description: "Greet the user by name",
			},
			Body: "# Greeter\n\nGreet the user by name.\n",
		}

		got := suggestExpandedDescription(sk)
		require.Empty(t, got)
	})

	t.Run("over-limit body line is bounded to 1024 runes", func(t *testing.T) {
		sk := &skill.Skill{
			Frontmatter: skill.Frontmatter{
				Name:        "verbose",
				Description: "USE FOR: verbose tasks. DO NOT USE FOR: short tasks.",
			},
			Body: "# Verbose\n\n" + strings.Repeat("word ", 300) + "\n",
		}

		got := suggestExpandedDescription(sk)
		require.NotEmpty(t, got)
		require.LessOrEqual(t, utf8.RuneCountInString(got), maxDescriptionRunes)

		sk.Frontmatter.Description = got
		score := (&scoring.HeuristicScorer{}).Score(sk)
		require.NotEqual(t, scoring.AdherenceInvalid, score.Level)

		useFor, doNotUseFor := scaffold.ParseTriggerPhrases(got)
		require.Len(t, useFor, 1)
		require.Equal(t, "verbose tasks", useFor[0].Prompt)
		require.Len(t, doNotUseFor, 1)
		require.Equal(t, "short tasks", doNotUseFor[0].Prompt)
	})

	t.Run("routing-label body line is skipped as prose summary", func(t *testing.T) {
		sk := &skill.Skill{
			Frontmatter: skill.Frontmatter{
				Name:        "greeter",
				Description: "USE FOR: greeting users. DO NOT USE FOR: math questions.",
			},
			Body: "# Greeter\n\nDO NOT USE FOR: sending email.\n\nGreets users warmly.\n",
		}

		got := suggestExpandedDescription(sk)
		require.NotContains(t, got, "sending email")
		require.Contains(t, got, "Greets users warmly.")
		require.Equal(t, 1, strings.Count(strings.ToUpper(got), "DO NOT USE FOR:"))

		_, doNotUseFor := scaffold.ParseTriggerPhrases(got)
		require.Len(t, doNotUseFor, 1)
		require.Equal(t, "math questions", doNotUseFor[0].Prompt)
	})

	t.Run("non-ASCII prefix does not shift routing clause offsets", func(t *testing.T) {
		sk := &skill.Skill{
			Frontmatter: skill.Frontmatter{
				Name:        "unicode-skill",
				Description: "ﬁle helper for ſkills USE FOR: file tasks. DO NOT USE FOR: network tasks.",
			},
			Body: "# Unicode Skill\n\nHandles local files safely.\n",
		}

		got := suggestExpandedDescription(sk)
		require.Equal(t, "ﬁle helper for ſkills. Handles local files safely. USE FOR: file tasks. DO NOT USE FOR: network tasks.", got)
	})
}

func TestDevLoop_AutoMode_PreservesTriggersAndAntiTriggers(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "greeter")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))

	skillContent := `---
name: greeter
description: "USE FOR: greeting users by name. DO NOT USE FOR: math questions."
---

# Greeter

Greet the user by name.
`
	skillPath := filepath.Join(skillDir, "SKILL.md")
	require.NoError(t, os.WriteFile(skillPath, []byte(skillContent), 0o644))

	var buf bytes.Buffer
	cfg := &devConfig{
		SkillDir:      skillDir,
		Target:        scoring.AdherenceMedium,
		MaxIterations: 2,
		Auto:          true,
		Out:           &buf,
		Err:           &buf,
		In:            strings.NewReader(""),
		Scorer:        &scoring.HeuristicScorer{},
	}

	err := runDevLoop(cfg)
	require.NoError(t, err)

	updated, err := readSkillFile(skillPath)
	require.NoError(t, err)
	require.NotContains(t, updated.Frontmatter.Description, "Provides comprehensive support")
	require.LessOrEqual(t, utf8.RuneCountInString(updated.Frontmatter.Description), maxDescriptionRunes)

	useFor, doNotUseFor := scaffold.ParseTriggerPhrases(updated.Frontmatter.Description)
	require.Len(t, useFor, 1)
	require.Equal(t, "greeting users by name", useFor[0].Prompt)
	require.Len(t, doNotUseFor, 1)
	require.Equal(t, "math questions", doNotUseFor[0].Prompt)

	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	require.NoError(t, runScaffoldTriggers(cmd, skillDir))

	triggerYAML, err := os.ReadFile(filepath.Join(skillDir, "tests", "trigger_tests.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(triggerYAML), "greeting users by name")
	require.Contains(t, string(triggerYAML), "math questions")
	require.NotContains(t, string(triggerYAML), "UTILITY SKILL")
}
