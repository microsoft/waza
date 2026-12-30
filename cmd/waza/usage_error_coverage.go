package main

import (
	"errors"
	"io"
	"io/fs"
	"strings"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/internal/workspace"
)

// Sentinels mark waza coverage failures without changing their text.
var (
	errCoverageInvalidOptions = errors.New("coverage options invalid")
	errCoverageRootNotDir     = errors.New("coverage root is not a directory")
	errCoverageNoSkills       = errors.New("coverage found no skills")
)

var coverageSentinelCodes = map[error]usagetelemetry.ErrorCode{
	errCoverageInvalidOptions: usagetelemetry.ErrorCoverageInvalidOptions,
	errCoverageRootNotDir:     usagetelemetry.ErrorCoverageRootInvalid,
	errCoverageNoSkills:       usagetelemetry.ErrorCoverageNoSkills,
}

// coverageRootStatError codes a missing root; other stat failures stay
// unclassified.
func coverageRootStatError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return withErrorCode(usagetelemetry.ErrorCoverageRootInvalid, err)
	}
	return err
}

// coverageWalkError codes a skill or eval directory walk failure only when
// access was denied; other walk failures stay unclassified.
func coverageWalkError(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return withErrorCode(usagetelemetry.ErrorCoverageInputUnreadable, err)
	}
	return err
}

// coverageOutputError marks a failed or short write of the rendered report.
type coverageOutputError struct{ err error }

func (e *coverageOutputError) Error() string { return e.err.Error() }
func (e *coverageOutputError) Unwrap() error { return e.err }

// coverageOutputWriter marks failed writes of the rendered report, so an
// encoding failure, which never reaches the writer, stays unclassified.
type coverageOutputWriter struct{ w io.Writer }

func (o coverageOutputWriter) Write(p []byte) (int, error) {
	n, err := o.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return n, &coverageOutputError{err: err}
	}
	return n, nil
}

// classifyCoverageError admits only coverage_* codes, so a code another
// command's producer attached never classifies waza coverage.
func classifyCoverageError(err error) usagetelemetry.ErrorCode {
	code := classifyErrorTree(err, coverageErrorNodeCode)
	if !strings.HasPrefix(string(code), "coverage_") {
		return usagetelemetry.NoErrorCode
	}
	return code
}

func coverageErrorNodeCode(err error) (usagetelemetry.ErrorCode, bool) {
	switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifyErrorTree.
	case *sentinelError:
		return coverageSentinelCodes[node.sentinel], true
	case *coverageOutputError:
		return usagetelemetry.ErrorCoverageOutputWriteFailed, true
	}
	return workspaceNodeCode(err, map[error]usagetelemetry.ErrorCode{
		workspace.ErrCwdUnavailable: usagetelemetry.ErrorCoverageCwdUnavailable,
	})
}
