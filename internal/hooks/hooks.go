package hooks

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode"

	wazatemplate "github.com/microsoft/waza/internal/template"
)

// hookWaitDelay bounds how long a hook may keep its output pipes open after it
// exits or is canceled, for example through a background descendant. After it,
// the pipes are closed and the hook returns.
var hookWaitDelay = 5 * time.Second

// HookConfig defines a single hook command.
type HookConfig struct {
	Command          string `yaml:"command" json:"command"`
	WorkingDirectory string `yaml:"working_directory,omitempty" json:"working_directory,omitempty"`
	ExitCodes        []int  `yaml:"exit_codes,omitempty" json:"exit_codes,omitempty"`
	ErrorOnFail      bool   `yaml:"error_on_fail,omitempty" json:"error_on_fail,omitempty"`
}

// HooksConfig holds all lifecycle hooks.
type HooksConfig struct {
	BeforeRun  []HookConfig `yaml:"before_run,omitempty" json:"before_run,omitempty"`
	AfterRun   []HookConfig `yaml:"after_run,omitempty" json:"after_run,omitempty"`
	BeforeTask []HookConfig `yaml:"before_task,omitempty" json:"before_task,omitempty"`
	AfterTask  []HookConfig `yaml:"after_task,omitempty" json:"after_task,omitempty"`
}

// Runner executes hook commands at lifecycle points.
type Runner struct {
	Verbose bool
	Vars    map[string]string
}

// Execute runs all hooks for a given lifecycle point.
// name identifies the lifecycle point (e.g. "before_run") for logging and error context.
func (r *Runner) Execute(ctx context.Context, name string, hooks []HookConfig) error {
	for i, h := range hooks {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("hook %s: context canceled: %w", name, err)
		}

		if err := r.runHook(ctx, name, i, h); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) runHook(ctx context.Context, name string, index int, h HookConfig) error {
	parts, err := r.renderHookCommand(name, index, h.Command)
	if err != nil {
		return err
	}
	//nolint:gosec // hook commands are user-configured in eval YAML, not untrusted input
	cmd := exec.CommandContext(ctx, parts[0], parts[1:]...)

	if h.WorkingDirectory != "" {
		cmd.Dir = h.WorkingDirectory
	}
	cmd.WaitDelay = hookWaitDelay
	configureHookProcess(cmd)

	output, err := cmd.CombinedOutput()
	if errors.Is(err, exec.ErrWaitDelay) {
		// The hook exited successfully but a descendant still held its output.
		fmt.Printf("[WARN] hook %s[%d] left a background process holding its output; continuing\n", name, index)
		err = nil
	}

	if r.Verbose && len(output) > 0 {
		fmt.Printf("[hook:%s] %s\n", name, string(output))
	}

	if err != nil {
		var exitErr *exec.ExitError
		if ok := errors.As(err, &exitErr); ok {
			exitCode := exitErr.ExitCode()

			if !isAcceptableExit(exitCode, h.ExitCodes) {
				if h.ErrorOnFail {
					return fmt.Errorf("hook %s[%d]: command exited with code %d", name, index, exitCode)
				}
				fmt.Printf("[WARN] hook %s[%d] exited with code %d (continuing)\n", name, index, exitCode)
			}
		} else {
			// Non-exit error (e.g. command not found)
			if h.ErrorOnFail {
				return fmt.Errorf("hook %s[%d]: %w", name, index, err)
			}
			fmt.Printf("[WARN] hook %s[%d] failed: %v\n", name, index, err)
		}
		return nil
	}

	// err == nil means exit code 0; verify 0 is acceptable
	if !isAcceptableExit(0, h.ExitCodes) {
		if h.ErrorOnFail {
			return fmt.Errorf("hook %s[%d]: command exited with code 0 but expected %v", name, index, h.ExitCodes)
		}
		fmt.Printf("[WARN] hook %s[%d] exited with code 0 but expected %v (continuing)\n", name, index, h.ExitCodes)
	}

	return nil
}

func (r *Runner) renderHookCommand(name string, index int, command string) ([]string, error) {
	if strings.TrimSpace(command) == "" {
		return nil, fmt.Errorf("hook %s[%d]: empty command", name, index)
	}

	parts, err := splitTemplateCommand(command)
	if err != nil {
		return nil, fmt.Errorf("hook %s[%d]: %w", name, index, err)
	}
	for i, part := range parts {
		rendered, err := wazatemplate.RenderHook(part, &wazatemplate.Context{Vars: r.Vars})
		if err != nil {
			return nil, fmt.Errorf("hook %s[%d]: render command argument %d: %w", name, index, i, err)
		}
		parts[i] = rendered
	}
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		return nil, fmt.Errorf("hook %s[%d]: rendered command is empty", name, index)
	}
	return parts, nil
}

type commandSplitter struct {
	runes      []rune
	pos        int
	parts      []string
	part       strings.Builder
	hasPart    bool
	inTemplate bool
	inComment  bool
	tmplQuote  rune
	tmplEscape bool
	argQuote   rune
}

func splitTemplateCommand(command string) ([]string, error) {
	s := commandSplitter{
		runes: []rune(command),
		parts: make([]string, 0, len(strings.Fields(command))),
	}
	for s.pos < len(s.runes) {
		if s.inTemplate {
			s.stepTemplate()
		} else {
			s.stepArg()
		}
	}
	if s.argQuote != 0 {
		return nil, fmt.Errorf("unterminated %c quote in command", s.argQuote)
	}
	s.flush()
	return s.parts, nil
}

func (s *commandSplitter) flush() {
	if s.hasPart {
		s.parts = append(s.parts, s.part.String())
		s.part.Reset()
		s.hasPart = false
	}
}

func (s *commandSplitter) hasNext(r rune) bool {
	return s.pos+1 < len(s.runes) && s.runes[s.pos+1] == r
}

func (s *commandSplitter) consumeNext(r rune) bool {
	if s.pos < len(s.runes) && s.runes[s.pos] == r {
		s.part.WriteRune(r)
		s.pos++
		return true
	}
	return false
}

func (s *commandSplitter) stepTemplateQuote(ch rune) {
	if s.tmplQuote != '`' && ch == '\\' && !s.tmplEscape {
		s.tmplEscape = true
		return
	}
	if ch == s.tmplQuote && !s.tmplEscape {
		s.tmplQuote = 0
	}
	s.tmplEscape = false
}

func (s *commandSplitter) stepTemplate() {
	ch := s.runes[s.pos]
	s.part.WriteRune(ch)
	s.pos++
	switch {
	case s.inComment:
		if ch == '*' && s.consumeNext('/') {
			s.inComment = false
		}
	case s.tmplQuote != 0:
		s.stepTemplateQuote(ch)
	case ch == '/' && s.consumeNext('*'):
		s.inComment = true
	case ch == '"' || ch == '\'' || ch == '`':
		s.tmplQuote = ch
	case ch == '}' && s.consumeNext('}'):
		s.inTemplate = false
	}
}

func (s *commandSplitter) stepArg() {
	ch := s.runes[s.pos]
	if ch == '{' && s.hasNext('{') {
		s.inTemplate = true
		s.hasPart = true
		s.part.WriteString("{{")
		s.pos += 2
		return
	}
	if s.argQuote != 0 {
		if s.argQuote == '"' && ch == '\\' && (s.hasNext('"') || s.hasNext('\\')) {
			s.part.WriteRune(s.runes[s.pos+1])
			s.pos += 2
			return
		}
		if ch == s.argQuote {
			s.argQuote = 0
			s.pos++
			return
		}
		s.part.WriteRune(ch)
		s.pos++
		return
	}
	if ch == '"' || ch == '\'' {
		s.argQuote = ch
		s.hasPart = true
		s.pos++
		return
	}
	if unicode.IsSpace(ch) {
		s.flush()
		s.pos++
		return
	}
	s.hasPart = true
	s.part.WriteRune(ch)
	s.pos++
}

// isAcceptableExit checks whether exitCode is in the allowed list.
// An empty allowedCodes list defaults to allowing only exit code 0.
func isAcceptableExit(exitCode int, allowedCodes []int) bool {
	if len(allowedCodes) == 0 {
		return exitCode == 0
	}
	for _, code := range allowedCodes {
		if exitCode == code {
			return true
		}
	}
	return false
}
