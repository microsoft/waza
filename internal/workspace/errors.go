package workspace

import (
	"errors"
	"os"
	"path/filepath"
)

// ErrSkillNotFound marks a named skill that the workspace does not contain.
var ErrSkillNotFound = errors.New("skill not found")

// ErrCwdUnavailable marks a working directory that could not be read.
var ErrCwdUnavailable = errors.New("working directory unavailable")

// markedError attaches a failure-kind sentinel without changing the text.
type markedError struct{ sentinel, err error }

func (e *markedError) Error() string        { return e.err.Error() }
func (e *markedError) Unwrap() error        { return e.err }
func (e *markedError) Is(target error) bool { return target == e.sentinel }

// MarkSkillNotFound marks err as a named-skill miss.
func MarkSkillNotFound(err error) error {
	return &markedError{sentinel: ErrSkillNotFound, err: err}
}

// MarkCwdUnavailable marks err as a working-directory failure.
func MarkCwdUnavailable(err error) error {
	return &markedError{sentinel: ErrCwdUnavailable, err: err}
}

// Getwd is os.Getwd with its failure marked ErrCwdUnavailable.
func Getwd() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", MarkCwdUnavailable(err)
	}
	return wd, nil
}

// Abs is filepath.Abs. A relative path whose working directory cannot be read
// fails with the os.Getwd error marked ErrCwdUnavailable; any other failure
// stays unmarked.
func Abs(path string) (string, error) {
	if !filepath.IsAbs(path) {
		if _, err := Getwd(); err != nil {
			return "", err
		}
	}
	return filepath.Abs(path)
}
