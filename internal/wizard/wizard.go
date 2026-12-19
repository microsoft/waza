package wizard

import (
	"fmt"
	"io"
	"os"
	"strings"
	"text/template"

	"github.com/charmbracelet/huh"
	"github.com/microsoft/waza/internal/scaffold"
	"golang.org/x/term"
)

// SkillSpec holds all fields collected during the interactive wizard.
type SkillSpec struct {
	Name         string
	Description  string
	Triggers     []string
	AntiTriggers []string
}

const skillMDTemplate = `---
name: {{ .Name }}
description: >
  {{ .Description }}
---

# {{ .Name }}

{{ .Description }}

## Usage

**USE FOR:**
{{- range .Triggers }}
- {{ . }}
{{- end }}

**DO NOT USE FOR:**
{{- range .AntiTriggers }}
- {{ . }}
{{- end }}
`

// RunSkillWizard runs an interactive huh form to collect skill metadata.
// If initialName is non-empty, it pre-populates the name field.
// validateName checks the entered name; the caller decides which names are
// acceptable, e.g. existing skills that predate the current naming rules.
func RunSkillWizard(in io.Reader, out io.Writer, initialName string, validateName func(string) error) (*SkillSpec, error) {
	var (
		name            = initialName
		description     string
		triggersRaw     string
		antiTriggersRaw string
	)

	form := huh.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Skill name").
				Description("A kebab-case name for your skill").
				Placeholder("my-skill").
				Value(&name).
				Validate(func(s string) error {
					return validateName(strings.TrimSpace(s))
				}),
			huh.NewInput().
				Title("Description").
				Description("What does this skill do?").
				Placeholder("Describe your skill").
				Value(&description).
				Validate(func(s string) error {
					if strings.TrimSpace(s) == "" {
						return fmt.Errorf("description is required")
					}
					return nil
				}),
			huh.NewInput().
				Title("Trigger phrases").
				Description("Comma-separated phrases that should activate this skill").
				Placeholder("deploy app, create resource").
				Value(&triggersRaw),
			huh.NewInput().
				Title("Anti-trigger phrases").
				Description("Comma-separated phrases that should NOT activate this skill").
				Placeholder("unrelated task, wrong domain").
				Value(&antiTriggersRaw),
		),
	).
		WithInput(in).
		WithOutput(out)

	// Use accessible mode for non-TTY input (e.g., tests, piped input).
	if f, ok := in.(*os.File); !ok || !term.IsTerminal(int(f.Fd())) {
		form = form.WithAccessible(true)
	}

	if err := form.Run(); err != nil {
		return nil, fmt.Errorf("wizard failed: %w", err)
	}

	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if err := scaffold.ValidateName(name); err != nil {
		return nil, fmt.Errorf("invalid skill name: %w", err)
	}
	if description == "" {
		return nil, fmt.Errorf("description is required")
	}

	return &SkillSpec{
		Name:         name,
		Description:  description,
		Triggers:     splitAndTrim(triggersRaw),
		AntiTriggers: splitAndTrim(antiTriggersRaw),
	}, nil
}

// GenerateSkillMD renders a SKILL.md from the given spec.
func GenerateSkillMD(spec *SkillSpec) (string, error) {
	tmpl, err := template.New("skillmd").Parse(skillMDTemplate)
	if err != nil {
		return "", fmt.Errorf("failed to parse template: %w", err)
	}

	var buf strings.Builder
	if err := tmpl.Execute(&buf, spec); err != nil {
		return "", fmt.Errorf("failed to render template: %w", err)
	}
	return buf.String(), nil
}

func splitAndTrim(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var result []string
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
