package specverify

import "errors"

// InputError marks a failure to read or admit SKILL.md, eval.yaml, the task
// files or the tasks_from dataset, so usage telemetry can tell input failures
// from judge failures without reading text. It never changes the text.
type InputError struct{ Err error }

func (e *InputError) Error() string { return e.Err.Error() }
func (e *InputError) Unwrap() error { return e.Err }

var (
	// ErrNoTasks marks an eval whose task globs matched no files.
	ErrNoTasks = errors.New("no task files matched")
	// ErrDatasetInvalid marks a tasks_from dataset that cannot be loaded,
	// has an invalid range or is not a CSV file.
	ErrDatasetInvalid = errors.New("invalid tasks_from dataset")
)

type markedError struct{ err, mark error }

func (e *markedError) Error() string   { return e.err.Error() }
func (e *markedError) Unwrap() []error { return []error{e.err, e.mark} }
