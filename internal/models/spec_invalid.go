package models

import "errors"

// ErrInvalidEvalSpec marks an eval spec rejected by YAML decoding or
// validation. Read failures and unavailable offline schema dependencies are
// not marked, so usage telemetry can tell a broken spec from an environment
// problem without reading error text.
var ErrInvalidEvalSpec = errors.New("invalid eval spec")

type invalidEvalSpecError struct{ err error }

// Error preserves the original diagnostic exactly; the mark is type-only.
func (e *invalidEvalSpecError) Error() string   { return e.err.Error() }
func (e *invalidEvalSpecError) Unwrap() []error { return []error{e.err, ErrInvalidEvalSpec} }

func invalidEvalSpec(err error) error {
	return &invalidEvalSpecError{err: err}
}
