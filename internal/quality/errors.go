package quality

import "errors"

// Failure kinds a SkillError or JudgeResponseError matches with errors.Is.
var (
	ErrSkillUnavailable     = errors.New("skill unavailable")
	ErrSkillInvalid         = errors.New("skill invalid")
	ErrJudgeResponseInvalid = errors.New("judge response invalid")
)

// SkillError marks a SKILL.md that could not be located or read, or, when
// Invalid is set, whose frontmatter could not be parsed. It never changes the
// error text or what the error wraps.
type SkillError struct {
	Invalid bool
	Err     error
}

func (e *SkillError) Error() string { return e.Err.Error() }
func (e *SkillError) Unwrap() error { return e.Err }

// Is matches ErrSkillInvalid when Invalid is set, and ErrSkillUnavailable otherwise.
func (e *SkillError) Is(target error) bool {
	if e.Invalid {
		return target == ErrSkillInvalid
	}
	return target == ErrSkillUnavailable
}

// JudgeResponseError marks a judge answer that was missing or empty, held no JSON, held
// invalid JSON or failed rubric validation. A validation failure still
// returns the parsed response alongside it.
type JudgeResponseError struct {
	Err error
}

func (e *JudgeResponseError) Error() string        { return e.Err.Error() }
func (e *JudgeResponseError) Unwrap() error        { return e.Err }
func (e *JudgeResponseError) Is(target error) bool { return target == ErrJudgeResponseInvalid }
