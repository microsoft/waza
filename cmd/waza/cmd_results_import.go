package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/harborimport"
	"github.com/spf13/cobra"
)

var newHarborJudgeEngine = func(modelID string) execution.AgentEngine {
	return execution.NewCopilotEngineBuilder(modelID, nil).Build()
}

type harborImportFlags struct {
	evalPath        string
	datasetDir      string
	output          string
	skipUnsupported bool
	judgeModel      string
	programsDir     string
}

func newResultsImportCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Import results produced by other evaluation harnesses",
		Long:  "Convert results produced by other evaluation harnesses into waza results JSON.",
	}
	cmd.AddCommand(newResultsImportHarborCommand())
	return cmd
}

func newResultsImportHarborCommand() *cobra.Command {
	flags := &harborImportFlags{}
	cmd := &cobra.Command{
		Use:   "harbor <job-dir>",
		Short: "Import a Harbor job directory as waza results",
		Long: `Convert a Harbor job directory into waza results JSON so Harbor runs work
with the dashboard, waza compare, and baselines.

Verifier rewards from each trial's result.json become grader results. Graders
that need the agent transcript (action_sequence, behavior, tool_constraint,
tool_calls, skill_invocation, text, json_schema, and prompt) run on the host
against the trial's ATIF trajectory. Grader configuration comes from --eval
or --dataset (the dataset written by waza export harbor); without either,
only verifier rewards are imported.

Graders that an imported trial cannot support, such as trigger graders,
prompt graders that continue the session, or behavior limits without the
usage evidence they need, are reported as unsupported. By default they make
the run an error; --skip-unsupported records them under
metadata.harbor.skipped_graders instead.

Program graders that the Harbor verifier did not score execute local commands,
so they run on the host only with --eval (relative paths resolve against the
eval directory) or --programs-dir. They receive the imported output on stdin
and the transcript context file, and an empty WAZA_WORKSPACE_DIR because
Harbor does not capture the agent workspace.

Examples:
  waza results import harbor jobs/2026-05-01__12-00-00 -o results/harbor.json
  waza results import harbor jobs/my-job --dataset harbor-dataset
  waza results import harbor jobs/my-job --dataset harbor-dataset --programs-dir evals/my-skill
  waza results import harbor jobs/my-job --eval eval.yaml --judge-model gpt-4o`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runResultsImportHarbor(cmd, args[0], flags)
		},
	}
	cmd.Flags().StringVar(&flags.evalPath, "eval", "", "Original eval.yaml that supplies grader configuration")
	cmd.Flags().StringVar(&flags.datasetDir, "dataset", "", "Exported Harbor dataset directory containing waza-export.json metadata")
	cmd.Flags().StringVarP(&flags.output, "output", "o", "", "Write results JSON to this file (default: stdout)")
	cmd.Flags().BoolVar(&flags.skipUnsupported, "skip-unsupported", false, "Record unsupported graders as skipped instead of failing the run")
	cmd.Flags().StringVar(&flags.judgeModel, "judge-model", "", "Model for prompt graders; enables host-side judging of imported output")
	cmd.Flags().StringVar(&flags.programsDir, "programs-dir", "", "Run program graders on the host, resolving relative commands and file arguments against this directory (default with --eval: the eval directory)")
	cmd.MarkFlagsMutuallyExclusive("eval", "dataset")
	return cmd
}

func runResultsImportHarbor(cmd *cobra.Command, jobDir string, flags *harborImportFlags) error {
	opts := harborimport.Options{
		JobDir:          jobDir,
		EvalPath:        flags.evalPath,
		DatasetDir:      flags.datasetDir,
		SkipUnsupported: flags.skipUnsupported,
		JudgeModel:      flags.judgeModel,
		ProgramsDir:     flags.programsDir,
	}
	if flags.judgeModel != "" {
		engine := newHarborJudgeEngine(flags.judgeModel)
		if err := engine.Initialize(cmd.Context()); err != nil {
			if isAuthError(err) {
				return fmt.Errorf("not authenticated — run \"copilot login\" first")
			}
			return fmt.Errorf("failed to connect to Copilot: %w", err)
		}
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = engine.Shutdown(shutdownCtx)
			_ = execution.ShutdownSharedClient(shutdownCtx)
		}()
		opts.JudgeExecutor = engine
	}

	res, err := harborimport.Import(cmd.Context(), opts)
	if err != nil {
		return err
	}
	for _, w := range res.Warnings {
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w); err != nil {
			return err
		}
	}

	if flags.output == "" {
		data, err := json.MarshalIndent(res.Outcome, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), string(data))
		return err
	}
	if err := saveOutcome(res.Outcome, flags.output); err != nil {
		return fmt.Errorf("writing results: %w", err)
	}
	s := res.Outcome.Digest
	_, err = fmt.Fprintf(cmd.ErrOrStderr(), "Imported %d Harbor task(s) to %s (%d passed, %d failed, %d errors)\n",
		s.TotalTests, flags.output, s.Succeeded, s.Failed, s.Errors)
	return err
}
