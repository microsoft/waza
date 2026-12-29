package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type cliUsageError struct {
	err        error
	code       usagetelemetry.ErrorCode
	path       string
	suggestion string
	message    string
}

func (e *cliUsageError) Error() string {
	if e.message != "" {
		return e.message
	}
	return e.err.Error()
}

func (e *cliUsageError) Unwrap() error { return e.err }

func usageError(cmd *cobra.Command, code usagetelemetry.ErrorCode, err error) *cliUsageError {
	return &cliUsageError{err: err, code: code, path: cmd.CommandPath()}
}

func (e *cliUsageError) hint(static string) string {
	help := "`" + e.path + " --help`"
	hint := strings.Replace(static, "the command with --help", help, 1)
	hint = strings.Replace(hint, "`waza --help`", help, 1)
	if e.suggestion != "" {
		hint += " Did you mean " + e.suggestion + "?"
	}
	return hint
}

// preEntryErrorCode classifies a failure before the run function: a usage
// marker, or an Args sentinel matched only for the command that returns it.
func preEntryErrorCode(command string, err error) usagetelemetry.ErrorCode {
	if usage, ok := errors.AsType[*cliUsageError](err); ok {
		return usage.code
	}
	switch {
	case command == "assure calibrate" && errors.Is(err, errCalibrationOutputUnsupported):
		return usagetelemetry.ErrorAssureCalibrateOutputUnsupported
	case command == "compare" && errors.Is(err, errAssessmentPositionalResults):
		return usagetelemetry.ErrorComparePolicyWithResultFiles
	}
	return usagetelemetry.NoErrorCode
}

func classifyFlagError(cmd *cobra.Command, err error) error {
	if !annotatedCommand(cmd) {
		return err
	}
	var unknown *pflag.NotExistError
	var syntax *pflag.InvalidSyntaxError
	var missing *pflag.ValueRequiredError
	var invalid *pflag.InvalidValueError
	switch {
	case errors.As(err, &unknown):
		marked := usageError(cmd, usagetelemetry.ErrorCLIUnknownFlag, err)
		if unknown.GetSpecifiedShortnames() != "" {
			marked.message = fmt.Sprintf("unknown shorthand flag: %q", unknown.GetSpecifiedName())
		} else {
			marked.suggestion = nearbyFlag(cmd.Flags(), unknown.GetSpecifiedName())
		}
		return marked
	case errors.As(err, &syntax):
		marked := usageError(cmd, usagetelemetry.ErrorCLIUnknownFlag, err)
		marked.message = "bad flag syntax"
		return marked
	case errors.As(err, &missing):
		return usageError(cmd, usagetelemetry.ErrorCLIInvalidFlagValue, err)
	case errors.As(err, &invalid):
		marked := usageError(cmd, usagetelemetry.ErrorCLIInvalidFlagValue, err)
		marked.message = invalidFlagMessage(invalid.GetFlag())
		return marked
	default:
		return err
	}
}

func invalidFlagMessage(flag *pflag.Flag) string {
	message := "invalid value for --" + flag.Name
	switch flag.Value.Type() {
	case "bool":
		return message + ": expected true or false"
	case "int", "int8", "int16", "int32", "int64", "count":
		return message + ": expected an integer"
	case "duration":
		return message + ": expected a duration with units (for example, 5s or 2m)"
	}
	return message
}

func nearbyFlag(flags *pflag.FlagSet, name string) string {
	match, count := "", 0
	flags.VisitAll(func(flag *pflag.Flag) {
		if !flag.Hidden && flag.Deprecated == "" && oneFlagEdit(name, flag.Name) {
			match, count = flag.Name, count+1
		}
	})
	if count == 1 {
		return "`--" + match + "`"
	}
	return ""
}

func oneFlagEdit(a, b string) bool {
	for len(a) != 0 && len(b) != 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	if len(a) < len(b) {
		a, b = b, a
	}
	switch len(a) - len(b) {
	case 0:
		if len(a) == 0 {
			return false
		}
		return a[1:] == b[1:] || len(a) > 1 && a[0] == b[1] && a[1] == b[0] && a[2:] == b[2:]
	case 1:
		return a[1:] == b
	}
	return false
}

func markUsageValidators(cmd *cobra.Command) {
	if cmd.Runnable() && annotatedCommand(cmd) {
		if validate := cmd.Args; validate != nil {
			cmd.Args = func(c *cobra.Command, args []string) error {
				return markArgumentError(c, validate(c, args))
			}
		}
		markFlagValidators(cmd)
	}
	for _, child := range cmd.Commands() {
		markUsageValidators(child)
	}
}

func markArgumentError(cmd *cobra.Command, err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if _, marked := errors.AsType[*cliUsageError](err); marked {
		return err
	}
	if _, chosen := errors.AsType[*ExitCodeError](err); chosen {
		return err
	}
	return usageError(cmd, usagetelemetry.ErrorCLIInvalidArguments, err)
}

func markFlagValidators(cmd *cobra.Command) {
	preRunE, preRun := cmd.PreRunE, cmd.PreRun
	cmd.PreRunE = func(c *cobra.Command, args []string) error {
		if preRunE != nil {
			if err := preRunE(c, args); err != nil {
				return err
			}
		} else if preRun != nil {
			preRun(c, args)
		}
		// These are Cobra's checks, in native order after all pre-run hooks.
		if err := c.ValidateRequiredFlags(); err != nil {
			return usageError(c, usagetelemetry.ErrorCLIMissingRequiredFlag, err)
		}
		if err := c.ValidateFlagGroups(); err != nil {
			return usageError(c, usagetelemetry.ErrorCLIInvalidFlagCombination, err)
		}
		return nil
	}
}
