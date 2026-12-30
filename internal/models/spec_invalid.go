package models

import (
	"errors"
	"io/fs"

	"github.com/microsoft/waza/internal/schemaloader"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ErrInvalidEvalSpec marks an eval spec rejected by YAML decoding or
// validation. Failures to load a referenced resource are not marked, so usage
// telemetry can tell a broken spec from an environment problem without
// reading error text.
var ErrInvalidEvalSpec = errors.New("invalid eval spec")

type invalidEvalSpecError struct{ err error }

// Error preserves the original diagnostic exactly; the mark is type-only.
func (e *invalidEvalSpecError) Error() string   { return e.err.Error() }
func (e *invalidEvalSpecError) Unwrap() []error { return []error{e.err, ErrInvalidEvalSpec} }

// ErrInvalidTestCase marks a task file rejected by YAML decoding or
// validation when loaded from a path. Like ErrInvalidEvalSpec, it never marks
// a failure to load a referenced resource.
var ErrInvalidTestCase = errors.New("invalid test case")

type invalidTestCaseError struct{ err error }

func (e *invalidTestCaseError) Error() string   { return e.err.Error() }
func (e *invalidTestCaseError) Unwrap() []error { return []error{e.err, ErrInvalidTestCase} }

func invalidTestCase(err error) error {
	if referencedResourceFailure(err) {
		return err
	}
	return &invalidTestCaseError{err: err}
}

func invalidEvalSpec(err error) error {
	if err == nil || referencedResourceFailure(err) {
		return err
	}
	return &invalidEvalSpecError{err: err}
}

// referencedResourceFailure reports an unloadable schema or file referenced by
// the spec. LoadURLError hides its cause from Unwrap, so any LoadURLError,
// whatever its cause, counts as a dependency failure.
func referencedResourceFailure(err error) bool {
	var load *jsonschema.LoadURLError
	var path *fs.PathError
	return errors.As(err, &load) || errors.As(err, &path) || errors.Is(err, schemaloader.ErrExternalReference)
}
