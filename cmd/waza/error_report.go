package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/spf13/cobra"
)

const (
	reportIssueURL   = "https://github.com/microsoft/waza/issues/new"
	unclassifiedHint = "If the error message does not point to your input or setup, report it at " + reportIssueURL
	commandLineHint  = "Check the command, its arguments and its flags with waza help <command>."
)

// failureContext carries what runMain knows about a failure beyond the error.
type failureContext struct {
	code     usagetelemetry.ErrorCode
	annotate bool
	usage    *cliUsageError
	// commandLine marks unknown commands, flags or arguments: the user's input.
	commandLine bool
}

// annotatedCommand reports whether a command's failures get a fault line.
// The runner protocol and hidden helpers keep their exact stderr contracts.
func annotatedCommand(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Hidden || strings.HasPrefix(c.Name(), "__") {
			return false
		}
		if c.HasParent() && !c.Parent().HasParent() && c.Name() == "runner" {
			return false
		}
	}
	return true
}

// isVerdict reports a completed negative result. Like reportExitWith, an
// ExitCodeError decides first; otherwise a TestFailureError that exits 1.
func isVerdict(err error, exit int) bool {
	if exitErr, ok := errors.AsType[*ExitCodeError](err); ok {
		return exitErr.Verdict
	}
	_, testFailure := errors.AsType[*TestFailureError](err)
	return testFailure && exit == ExitTestFailed
}

// verdictFreeCode drops the error code of a verdict, which is not an error.
func verdictFreeCode(code usagetelemetry.ErrorCode, err error, exit int) usagetelemetry.ErrorCode {
	if isVerdict(err, exit) {
		return usagetelemetry.NoErrorCode
	}
	return code
}

// faultApplies excludes completed verdicts, cancellations and deadlines other
// than a task's own timeout, which the turn ledger recorded as its only cause.
func faultApplies(err error, exit int) bool {
	_, taskTimeout := errors.AsType[*orchestration.TrialTimeoutError](err)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) && !taskTimeout {
		return false
	}
	return !isVerdict(err, exit)
}

// commandLineFailure reports a Cobra parse, dispatch or argument error. An
// ExitCodeError returned before the run function is the command's own choice.
func commandLineFailure(err error, entered bool) bool {
	_, chosen := errors.AsType[*ExitCodeError](err)
	return err != nil && !entered && !chosen
}

// failureLine reports an unclassified command-line failure as a setup problem.
func failureLine(fc failureContext) string {
	if fc.commandLine && fc.code == usagetelemetry.NoErrorCode {
		return "waza: command-line problem, not a waza bug. " + commandLineHint
	}
	return faultLineWithHint(fc.code, fc.usage)
}

// faultLine is the one line printed after the error message.
func faultLine(code usagetelemetry.ErrorCode) string {
	return faultLineWithHint(code, nil)
}

func faultLineWithHint(code usagetelemetry.ErrorCode, usage *cliUsageError) string {
	spec, ok := usagetelemetry.LookupError(code)
	if !ok {
		return "waza: this error is not classified yet, so it counts as a possible waza bug. " + unclassifiedHint
	}
	if usage != nil {
		spec.Hint = usage.hint(spec.Hint)
	}
	switch spec.Fault {
	case usagetelemetry.FaultUser:
		return fmt.Sprintf("waza: setup problem (%s), not a waza bug. %s", code, spec.Hint)
	case usagetelemetry.FaultExternal:
		return fmt.Sprintf("waza: %s failure (%s), not a waza bug. %s", spec.Service, code, spec.Hint)
	}
	return fmt.Sprintf("waza: this looks like a waza bug (%s). %s Report it at %s", code, spec.Hint, reportIssueURL)
}

// writeFailure prints the message and, when it applies, the fault line.
func writeFailure(diagnostics io.Writer, err error, message string, exit int, fc failureContext) {
	applies := fc.annotate && faultApplies(err, exit)
	if writeJSONFailure(diagnostics, message, exit, fc, applies) {
		return
	}
	_, _ = fmt.Fprintln(diagnostics, message)
	if applies {
		_, _ = fmt.Fprintln(diagnostics, failureLine(fc))
	}
}
