package tokens

import (
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/microsoft/waza/internal/checks"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

// Sentinels mark waza tokens failures without changing their text.
var (
	errTokensInvalidOptions = errors.New("tokens options invalid")
	errCompareNotGit        = errors.New("tokens compare outside a git repository")
)

var tokensSentinelCodes = map[error]usagetelemetry.ErrorCode{
	errTokensInvalidOptions: usagetelemetry.ErrorTokensInvalidOptions,
	errCompareNotGit:        usagetelemetry.ErrorTokensCompareNotGit,
}

// sentinelError attaches a failure-kind sentinel without changing the text.
type sentinelError struct{ sentinel, err error }

func (e *sentinelError) Error() string        { return e.err.Error() }
func (e *sentinelError) Unwrap() error        { return e.err }
func (e *sentinelError) Is(target error) bool { return target == e.sentinel }

func invalidOptions(err error) error {
	return &sentinelError{sentinel: errTokensInvalidOptions, err: err}
}

// tokensOutputError marks a failed or short write of a rendered report.
type tokensOutputError struct{ err error }

func (e *tokensOutputError) Error() string { return e.err.Error() }
func (e *tokensOutputError) Unwrap() error { return e.err }

// configInvalidError marks a .waza.yaml that cannot be parsed or validated.
type configInvalidError struct{ err error }

func (e *configInvalidError) Error() string { return e.err.Error() }
func (e *configInvalidError) Unwrap() error { return e.err }

// inputBoundary names where a tokensInputError failed, so each code is
// admitted only from its own boundary.
type inputBoundary int

const (
	boundaryPathArg inputBoundary = iota + 1
	boundaryFileRead
	boundaryLimits
)

// tokensInputError marks a failed path argument stat, skill file read or
// token limits load; its typed cause picks the code, and any other cause
// stays uncoded.
type tokensInputError struct {
	err      error
	boundary inputBoundary
}

func (e *tokensInputError) Error() string { return e.err.Error() }
func (e *tokensInputError) Unwrap() error { return e.err }

func (e *tokensInputError) code() usagetelemetry.ErrorCode {
	switch {
	case e.boundary == boundaryLimits && errors.Is(e.err, checks.ErrInvalidLimitsConfig):
		return usagetelemetry.ErrorTokensLimitsConfigInvalid
	case e.boundary == boundaryFileRead && errors.Is(e.err, fs.ErrPermission):
		return usagetelemetry.ErrorTokensInputUnreadable
	case e.boundary == boundaryPathArg && errors.Is(e.err, fs.ErrNotExist):
		return usagetelemetry.ErrorTokensPathNotFound
	}
	return usagetelemetry.NoErrorCode
}

// isConfigInvalid reports whether err stops a batch run at a malformed .waza.yaml.
func isConfigInvalid(err error) bool {
	var cfgErr *configInvalidError
	return errors.As(err, &cfgErr)
}

// ErrorNodeCode classifies one tokens error node by type, never by text.
func ErrorNodeCode(err error) (code usagetelemetry.ErrorCode, terminal bool) {
	switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; the caller walks the tree.
	case *sentinelError:
		return tokensSentinelCodes[node.sentinel], true
	case *tokensOutputError:
		return usagetelemetry.ErrorTokensOutputWriteFailed, true
	case *configInvalidError:
		return usagetelemetry.ErrorTokensConfigInvalid, true
	case *tokensInputError:
		return node.code(), true
	}
	return usagetelemetry.NoErrorCode, false
}

// outputWriter codes failed and short report writes; an encoding failure
// never reaches the writer, so it stays unclassified.
type outputWriter struct{ w io.Writer }

func (o outputWriter) Write(p []byte) (int, error) {
	n, err := o.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return n, &tokensOutputError{err: err}
	}
	return n, nil
}

// writeReport writes a rendered report, coding a failed or short write.
func writeReport(w io.Writer, report string) error {
	if _, err := io.WriteString(outputWriter{w: w}, report); err != nil {
		return fmt.Errorf("writing output: %w", err)
	}
	return nil
}
