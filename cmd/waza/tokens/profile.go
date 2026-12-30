package tokens

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/microsoft/waza/internal/projectconfig"
	"github.com/microsoft/waza/internal/tokens"
	"github.com/microsoft/waza/internal/workspace"
	"github.com/spf13/cobra"
)

func newProfileCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile [skill-name | path]",
		Short: "Structural analysis of SKILL.md files",
		Long: `Analyze the structure of SKILL.md files, reporting token count,
section count, code block count, and workflow step detection.

If the argument looks like a skill name (no path separators or file
extension), it is resolved via workspace detection. If no skill has that name
but a file or directory of that name exists, it is treated as a path.

Produces a one-line summary and optional warnings for each file.`,
		Args: cobra.ArbitraryArgs,
		RunE: runProfile,
	}
	cmd.Flags().String("format", "text", "Output format: json | text")
	cmd.Flags().String("tokenizer", "bpe", "Tokenizer to use: "+strings.Join(tokens.ValidTokenizers, " | "))
	return cmd
}

// SkillProfile holds structural analysis results for a single SKILL.md file.
type SkillProfile struct {
	Name          string   `json:"name"`
	Path          string   `json:"path"`
	Tokens        int      `json:"tokens"`
	Sections      int      `json:"sections"`
	CodeBlocks    int      `json:"codeBlocks"`
	WorkflowSteps int      `json:"workflowSteps"`
	DetailLevel   string   `json:"detailLevel"`
	Warnings      []string `json:"warnings,omitempty"`
}

const sectionWarningMinimum = 3

// profileWorkspace returns the working directory, the workspace DetectOptions
// from its .waza.yaml and its token warning threshold, which falls back to
// 2500 when .waza.yaml does not set it.
func profileWorkspace() (string, []workspace.DetectOption, int, error) {
	rootDir, opts, err := tokensWorkspace()
	if err != nil {
		return "", nil, 0, err
	}
	cfg, err := loadProjectConfig(rootDir)
	if err != nil {
		return "", nil, 0, err
	}
	if cfg.Tokens.WarningThreshold <= 0 {
		return rootDir, opts, projectconfig.DefaultTokenWarningThreshold, nil
	}
	return rootDir, opts, cfg.Tokens.WarningThreshold, nil
}

var numberedStepRe = regexp.MustCompile(`(?m)^\s*\d+\.\s+`)

// analyzeSkillProfile performs structural analysis on SKILL.md content.
func analyzeSkillProfile(content string, relPath string, counter tokens.Counter, threshold int) *SkillProfile {
	name := inferSkillName(relPath)
	toks := counter.Count(content)
	sections := countSections(content)
	codeBlocks := countCodeBlocks(content)
	steps := countWorkflowSteps(content)

	detail := "minimal"
	if sections >= 5 && codeBlocks >= 2 {
		detail = "detailed"
	} else if sections >= 3 {
		detail = "standard"
	}

	var warnings []string
	if steps == 0 {
		warnings = append(warnings, "no workflow steps detected")
	}
	if toks > threshold {
		warnings = append(warnings, fmt.Sprintf("token count %d exceeds %d", toks, threshold))
	}
	if sections < sectionWarningMinimum {
		warnings = append(warnings, fmt.Sprintf("only %d sections (minimum recommended: %d)", sections, sectionWarningMinimum))
	}

	return &SkillProfile{
		Name:          name,
		Path:          relPath,
		Tokens:        toks,
		Sections:      sections,
		CodeBlocks:    codeBlocks,
		WorkflowSteps: steps,
		DetailLevel:   detail,
		Warnings:      warnings,
	}
}

// countSections counts markdown headings (lines starting with ## or deeper).
func countSections(content string) int {
	n := 0
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "### ") ||
			strings.HasPrefix(trimmed, "#### ") || strings.HasPrefix(trimmed, "##### ") {
			n++
		}
	}
	return n
}

// countCodeBlocks counts fenced code blocks (``` delimiters).
func countCodeBlocks(content string) int {
	n := 0
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			n++
		}
	}
	return n / 2 // each block has opening and closing fence
}

// countWorkflowSteps counts numbered list items (e.g., "1. Step one").
func countWorkflowSteps(content string) int {
	return len(numberedStepRe.FindAllString(content, -1))
}

// inferSkillName extracts skill name from the file path.
func inferSkillName(relPath string) string {
	dir := filepath.Dir(relPath)
	if dir == "." || dir == "" {
		return strings.TrimSuffix(filepath.Base(relPath), filepath.Ext(relPath))
	}
	return filepath.Base(dir)
}

func runProfile(cmd *cobra.Command, args []string) error {
	format, err := cmd.Flags().GetString("format")
	if err != nil {
		return err
	}
	if format != "text" && format != "json" {
		return invalidOptions(fmt.Errorf("invalid format %q: expected text or json", format))
	}
	tokenizer, err := cmd.Flags().GetString("tokenizer")
	if err != nil {
		return err
	}
	if err = tokens.ValidateTokenizer(tokenizer); err != nil {
		return invalidOptions(err)
	}

	rootDir, opts, threshold, err := profileWorkspace()
	if err != nil {
		return err
	}

	// If the first arg looks like a skill name, resolve via workspace,
	// falling back to a path when no such skill exists but the path does.
	if len(args) > 0 && !workspace.LooksLikePath(args[0]) {
		skillDir, isPath, resolveErr := resolveSkillArg(rootDir, args[0], opts...)
		if resolveErr != nil {
			return resolveErr
		}
		if !isPath {
			rootDir = skillDir
			args = nil
		}
	}

	// Find SKILL.md files specifically
	files, err := findSkillFiles(args, rootDir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return writeReport(cmd.OutOrStdout(), "No SKILL.md files found.\n")
	}

	counter, err := tokens.NewCounter(tokens.Tokenizer(tokenizer))
	if err != nil {
		return err
	}

	var profiles []*SkillProfile
	for _, f := range files {
		content, readErr := os.ReadFile(f)
		if readErr != nil {
			return &tokensInputError{err: fmt.Errorf("reading %s: %w", f, readErr), boundary: boundaryFileRead}
		}
		rel, relErr := filepath.Rel(rootDir, f)
		if relErr != nil {
			rel = f
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		profiles = append(profiles, analyzeSkillProfile(string(content), rel, counter, threshold))
	}

	out := cmd.OutOrStdout()
	if format == "json" {
		return outputProfileJSON(outputWriter{w: out}, profiles)
	}
	return writeReport(out, profileText(profiles))
}

// findSkillFiles finds SKILL.md files in the given paths or rootDir.
func findSkillFiles(paths []string, rootDir string) ([]string, error) {
	allMD, err := findMarkdownFiles(paths, rootDir)
	if err != nil {
		return nil, err
	}
	var result []string
	for _, f := range allMD {
		base := strings.ToUpper(filepath.Base(f))
		if base == "SKILL.MD" || base == "SKILL.MDX" {
			result = append(result, f)
		}
	}
	return result, nil
}

func profileText(profiles []*SkillProfile) string {
	var w strings.Builder
	for _, p := range profiles {
		detailMark := "✗"
		if p.DetailLevel == "detailed" {
			detailMark = "✓"
		}
		_, _ = fmt.Fprintf(&w, "📊 %s: %s tokens (%s %s), %d sections, %d code blocks\n",
			p.Name, formatNumber(p.Tokens), p.DetailLevel, detailMark, p.Sections, p.CodeBlocks)
		for _, warn := range p.Warnings {
			_, _ = fmt.Fprintf(&w, "   ⚠️  %s\n", warn)
		}
	}
	return w.String()
}

func outputProfileJSON(w io.Writer, profiles []*SkillProfile) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if len(profiles) == 1 {
		return enc.Encode(profiles[0])
	}
	return enc.Encode(profiles)
}

// formatNumber adds comma separators to integers (e.g., 1722 → "1,722").
func formatNumber(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var result []byte
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			result = append(result, ',')
		}
		result = append(result, byte(c))
	}
	return string(result)
}
