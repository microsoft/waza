package tokens

import (
	"io"

	"github.com/microsoft/waza/internal/usagetelemetry"
)

// CodedError marks a waza tokens failure at a typed boundary with the
// taxonomy 1.3 code it is constructed for. It never changes the text.
type CodedError struct {
	Code usagetelemetry.ErrorCode
	Err  error
}

func (e *CodedError) Error() string { return e.Err.Error() }
func (e *CodedError) Unwrap() error { return e.Err }

func invalidOptions(err error) error {
	return &CodedError{Code: usagetelemetry.ErrorTokensInvalidOptions, Err: err}
}

func outputFailed(err error) error {
	return &CodedError{Code: usagetelemetry.ErrorTokensOutputWriteFailed, Err: err}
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
