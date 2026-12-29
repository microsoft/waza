package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/microsoft/waza/cmd/waza/dev"
	"github.com/microsoft/waza/cmd/waza/tokens"
	"github.com/microsoft/waza/internal/executionisolation"
	"github.com/microsoft/waza/internal/manifestaggregate"
	"github.com/microsoft/waza/internal/usagetelemetry"
	versionpkg "github.com/microsoft/waza/internal/version"
	"github.com/spf13/cobra"
)

var version = "dev"

func newRootCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "waza",
		Short: "Waza - CLI tool for evaluating agent workflows and skills",
		Long: `Waza is a command-line tool for evaluating agent workflows, skills and custom agents.

It provides tools to run benchmarks, validate agent behavior, and measure
performance against predefined test cases.`,
		Version:      version,
		SilenceUsage: true,
		// reportExit alone prints errors, so none print twice (#1648).
		SilenceErrors: true,
	}

	logLevel := &slog.LevelVar{}
	logLevel.Set(slog.LevelInfo)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)

	debugLogging := cmd.PersistentFlags().Bool("debug", false, "Enable debug logging")
	noUpdateCheck := cmd.PersistentFlags().Bool("no-update-check", false, "Disable automatic update check")
	// Honored by the usage telemetry policy, which scans argv before Cobra runs.
	cmd.PersistentFlags().Bool(usagetelemetry.NoFlagName, false, "Disable product usage telemetry for this invocation and its child processes")

	var checker *versionpkg.Checker
	cmd.PersistentPreRun = func(cmd *cobra.Command, args []string) {
		if *debugLogging {
			logLevel.Set(slog.LevelDebug)
		}
		if shouldRunUpdateCheck(cmd, *noUpdateCheck) {
			checker = versionpkg.NewChecker(version)
			checker.Run(context.Background())
		}
	}
	cmd.PersistentPostRun = func(cmd *cobra.Command, args []string) {
		if checker != nil {
			versionpkg.PrintNotice(checker.Result(), "")
		}
	}

	// Add subcommands
	cmd.AddCommand(newRunCommand())
	cmd.AddCommand(newPreflightCommand())
	cmd.AddCommand(newInitCommand())
	cmd.AddCommand(newGetCommand())
	cmd.AddCommand(tokens.NewCommand())
	cmd.AddCommand(newCompareCommand())
	cmd.AddCommand(newComparePlanCommand())
	cmd.AddCommand(newCompareAssurancePlanCommand())
	cmd.AddCommand(newCompareCollectCommand())
	cmd.AddCommand(newGateCommand())
	cmd.AddCommand(newCoverageCommand())
	cmd.AddCommand(dev.NewCommand())
	cmd.AddCommand(newGradeCommand())
	cmd.AddCommand(newExportCommand())
	cmd.AddCommand(newAssureCommand())
	cmd.AddCommand(newMetadataCommand(cmd))
	cmd.AddCommand(newCheckCommand())
	cmd.AddCommand(newSuggestCommand())
	cmd.AddCommand(newCacheCommand())
	cmd.AddCommand(newNewCommand())
	cmd.AddCommand(newSessionCommand())
	cmd.AddCommand(newServeCommand())
	cmd.AddCommand(newResultsCommand())
	cmd.AddCommand(newModelsCommand())
	cmd.AddCommand(newQualityCommand())
	cmd.AddCommand(newUpdateCommand())
	cmd.AddCommand(newSpecCommand())
	cmd.AddCommand(newMigrateCommand())
	cmd.AddCommand(newMCPMockCommand())
	cmd.AddCommand(newCommandMockCommand())
	cmd.AddCommand(newReplayCommand())
	cmd.AddCommand(newAdversarialCommand())
	cmd.AddCommand(newRegistryCommand())
	cmd.AddCommand(newRunnerCommand())
	cmd.AddCommand(newIsolationCommand())
	cmd.AddCommand(newOptimizeCommand())
	cmd.AddCommand(newArtifactCommand())
	cmd.AddCommand(newAggregateCommand())
	cmd.AddCommand(newInteropCommand())
	cmd.AddCommand(newTelemetryCommand())

	return cmd
}

// execute runs the CLI and reports the resolved command and whether its run
// function was entered, so argument and setup failures are distinguishable.
func execute(diagnostics io.Writer, args []string) (*cobra.Command, bool, error) {
	rootCmd := newRootCommand()
	rootCmd.SetErr(diagnostics)
	rootCmd.SetArgs(args)
	helpError := configureCommandHelp(rootCmd)
	rootCmd.InitDefaultCompletionCmd(args...)
	rootCmd.SetFlagErrorFunc(classifyFlagError)
	rootMiss, err := checkLeadingFlags(rootCmd, args)
	if err != nil {
		return rootCmd, false, err
	}
	markUsageValidators(rootCmd)
	entered := false
	markCommandEntry(rootCmd, &entered)
	cmd, err := rootCmd.ExecuteC()
	if rootMiss && cmd == rootCmd && err != nil {
		return cmd, entered, usageError(cmd, usagetelemetry.ErrorCLIUnknownCommand, err)
	}
	if err == nil {
		err = helpError()
	}
	return cmd, entered, err
}

func markCommandEntry(cmd *cobra.Command, entered *bool) {
	if runE := cmd.RunE; runE != nil {
		cmd.RunE = func(c *cobra.Command, args []string) error {
			*entered = true
			return runE(c, args)
		}
	} else if run := cmd.Run; run != nil {
		cmd.Run = func(c *cobra.Command, args []string) {
			*entered = true
			run(c, args)
		}
	}
	for _, child := range cmd.Commands() {
		markCommandEntry(child, entered)
	}
}

// collectableCommand excludes telemetry management, help, shell completion,
// and hidden internal helpers from usage collection.
func collectableCommand(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Hidden || strings.HasPrefix(c.Name(), "__") {
			return false
		}
		if c.HasParent() && !c.Parent().HasParent() {
			switch c.Name() {
			case "telemetry", "help", "completion":
				return false
			}
		}
	}
	return true
}

// commandName returns the canonical command path without the root name. It
// never includes arguments or flag values.
func commandName(cmd *cobra.Command) string {
	if cmd == nil || !cmd.HasParent() {
		return ""
	}
	return strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
}

func commandOutcome(err error, code int, entered bool) string {
	switch {
	case err == nil:
		return usagetelemetry.CommandSuccess
	case errors.Is(err, context.Canceled):
		return usagetelemetry.CommandCancelled
	case !entered:
		return usagetelemetry.CommandSetupError
	case isVerdict(err, code):
		return usagetelemetry.CommandTestFailed
	}
	return usagetelemetry.CommandRuntimeError
}

// commandErrorClassifiers maps each command with its own taxonomy classifier.
var commandErrorClassifiers = map[string]func(error) usagetelemetry.ErrorCode{
	"run":             withProjectConfigCode(usagetelemetry.ErrorRunConfigInvalid, classifyRunError),
	"quality":         withProjectConfigCode(usagetelemetry.ErrorQualityConfigInvalid, classifyQualityError),
	"grade":           classifyGradeError,
	"adversarial":     withProjectConfigCode(usagetelemetry.ErrorAdversarialProjectConfigInvalid, classifyAdversarialError),
	"new eval":        classifyNewEvalError,
	"check":           withProjectConfigCode(usagetelemetry.ErrorCheckConfigInvalid, classifyCheckError),
	"spec verify":     classifySpecError,
	"coverage":        withProjectConfigCode(usagetelemetry.ErrorCoverageConfigInvalid, classifyCoverageError),
	"init":            withProjectConfigCode(usagetelemetry.ErrorInitConfigInvalid, nil),
	"registry search": withProjectConfigCode(usagetelemetry.ErrorRegistrySearchConfigInvalid, nil),
	"results list":    withProjectConfigCode(usagetelemetry.ErrorResultsConfigInvalid, nil),
	"results compare": withProjectConfigCode(usagetelemetry.ErrorResultsConfigInvalid, nil),
}

// commandErrorCode classifies a command failure only by its exact command and
// a sentinel or typed error; every other failure stays unclassified.
func commandErrorCode(command string, err error, entered bool) usagetelemetry.ErrorCode {
	if err == nil || errors.Is(err, context.Canceled) {
		return usagetelemetry.NoErrorCode
	}
	if !entered {
		if usage, ok := errors.AsType[*cliUsageError](err); ok {
			return usage.code
		}
		return usagetelemetry.NoErrorCode
	}
	switch {
	case command == "aggregate" && errors.Is(err, manifestaggregate.ErrInvalid):
		return usagetelemetry.ErrorAggregateInvalidInput
	case command == "isolation preflight" && errors.Is(err, executionisolation.ErrInvalid):
		return usagetelemetry.ErrorIsolationInvalidInput
	case strings.HasPrefix(command, "tokens "):
		return classifyTokensError(command, err)
	}
	if classify, ok := commandErrorClassifiers[command]; ok {
		return classify(err)
	}
	return usagetelemetry.NoErrorCode
}

// updateCheckExemptCommands lists commands whose subtree never starts the
// automatic update check.
var updateCheckExemptCommands = []string{
	"update", "telemetry", "preflight", "compare-plan", "compare-assurance-plan",
	"compare-collect", "assure", "runner", "interop", "aggregate", "replay",
}

func shouldRunUpdateCheck(cmd *cobra.Command, noUpdateCheck bool) bool {
	if noUpdateCheck || os.Getenv("WAZA_NO_UPDATE_CHECK") != "" {
		return false
	}
	for c := cmd; c != nil; c = c.Parent() {
		if slices.Contains(updateCheckExemptCommands, c.Name()) {
			return false
		}
	}
	for _, name := range []string{"release-policy", "collection-dir", "assurance-contract",
		"runner-compat",
		"baseline-eval", "candidate-eval", "baseline-context-dir", "candidate-context-dir",
		"baseline-references", "candidate-references", "baseline-review", "candidate-review",
		"baseline-accept-review-source", "candidate-accept-review-source"} {
		if flag := cmd.Flags().Lookup(name); flag != nil && flag.Changed {
			return false
		}
	}
	return true
}
