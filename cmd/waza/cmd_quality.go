package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/quality"
	"github.com/spf13/cobra"
)

var newQualityEngine = func(modelID string) execution.AgentEngine {
	return execution.NewCopilotEngineBuilder(modelID, nil).Build()
}

type qualityFlags struct {
	model  string
	format string
	rubric string
}

func newQualityCommand() *cobra.Command {
	flags := &qualityFlags{
		model:  resolveDefaultActorModel(nil),
		format: "table",
	}

	cmd := &cobra.Command{
		Use:   "quality <skill-path>",
		Short: "Evaluate skill content quality with an LLM judge",
		Long: `Analyze a SKILL.md using an LLM-as-Judge to score quality across dimensions:
clarity, completeness, trigger precision, scope coverage, and anti-patterns.

Each dimension is scored 1-5 with specific feedback. Requires Copilot authentication.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("model") {
				projectCfg, err := loadProjectConfig(".")
				if err != nil {
					return err
				}
				flags.model = resolveDefaultActorModel(projectCfg)
			}
			return runQualityCommand(cmd, args[0], flags)
		},
		SilenceErrors: true,
	}

	cmd.Flags().StringVar(&flags.model, "model", flags.model, "Model to use as judge (uses project defaults when unset)")
	cmd.Flags().StringVar(&flags.format, "format", "table", "Output format: table|json")
	cmd.Flags().StringVar(&flags.rubric, "rubric", "", "Path to custom rubric file (reserved for future use)")

	return cmd
}

func runQualityCommand(cmd *cobra.Command, skillPath string, flags *qualityFlags) error {
	if flags.format != "table" && flags.format != "json" {
		return withSentinel(errQualityInvalidOptions, fmt.Errorf("invalid format %q: must be table or json", flags.format))
	}

	if flags.rubric != "" {
		return withSentinel(errQualityInvalidOptions, fmt.Errorf("custom rubric files are not yet supported (coming soon)"))
	}

	skillInput, err := quality.LoadSkill(skillPath)
	if err != nil {
		return err
	}

	engine := newQualityEngine(flags.model)

	if err := engine.Initialize(cmd.Context()); err != nil {
		if failure, ok := errors.AsType[*execution.CopilotFailure](err); ok && failure.Code == execution.CodeAuth {
			return &qualityAuthError{err: err}
		}
		return fmt.Errorf("failed to connect to Copilot: %w", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	defer func() {
		_ = engine.Shutdown(shutdownCtx)
		_ = execution.ShutdownSharedClient(shutdownCtx)
	}()

	resp, err := quality.JudgeSkill(cmd.Context(), engine, skillInput, quality.JudgeOptions{})
	if err != nil {
		// A response that parsed but failed rubric validation is still shown.
		if _, partial := errors.AsType[*quality.JudgeResponseError](err); partial && resp != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s\n\n", err) //nolint:errcheck // best-effort warning on stderr; a failed write is not actionable
			return outputQualityReport(cmd, resp, flags.format)
		}
		return err
	}

	return outputQualityReport(cmd, resp, flags.format)
}

func outputQualityReport(cmd *cobra.Command, resp *quality.JudgeResponse, format string) error {
	w := cmd.OutOrStdout()

	switch format {
	case "json":
		output, err := quality.FormatJSON(resp)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, output) //nolint:errcheck // best-effort CLI output; a failed write to the stream is not actionable
	default:
		fmt.Fprint(w, quality.FormatTable(resp)) //nolint:errcheck // best-effort CLI output; a failed write to the stream is not actionable
	}

	return nil
}
