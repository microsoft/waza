package tokens

import (
	"errors"
	"fmt"
	"io"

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

func compareNotGit(err error) error {
	return &sentinelError{sentinel: errCompareNotGit, err: err}
}

// tokensOutputError marks a failed or short write of a rendered report.
type tokensOutputError struct{ err error }

func (e *tokensOutputError) Error() string { return e.err.Error() }
func (e *tokensOutputError) Unwrap() error { return e.err }

func outputFailed(err error) error {
	return &tokensOutputError{err: err}
}

// ErrorNodeCode classifies one node of a waza tokens error tree. terminal
// reports that the node decides its subtree. It never reads text.
func ErrorNodeCode(err error) (code usagetelemetry.ErrorCode, terminal bool) {
	switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; the caller walks the tree.
	case *sentinelError:
		return tokensSentinelCodes[node.sentinel], true
	case *tokensOutputError:
		return usagetelemetry.ErrorTokensOutputWriteFailed, true
	}
	return usagetelemetry.NoErrorCode, false
}

// outputWriter codes failed writes of an encoded report, so an encoding
// failure, which never reaches the writer, stays unclassified. A short write
// counts as a failure.
type outputWriter struct{ w io.Writer }

func (o outputWriter) Write(p []byte) (int, error) {
	n, err := o.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return n, outputFailed(err)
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
