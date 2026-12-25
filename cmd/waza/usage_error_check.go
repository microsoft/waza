package main

import (
	"errors"
	"io/fs"
	"strings"

	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

// errCheckInvalidOptions marks an invalid waza check option without changing
// the diagnostic text.
var errCheckInvalidOptions = errors.New("check options invalid")

var checkSentinelCodes = map[error]usagetelemetry.ErrorCode{
	errCheckInvalidOptions: usagetelemetry.ErrorCheckInvalidOptions,
}

func checkInvalidOptionsError(err error) error {
	return withSentinel(errCheckInvalidOptions, err)
}

// checkInputError codes a SKILL.md stat or read failure only when access was
// denied; other I/O failures stay unclassified.
func checkInputError(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return withErrorCode(usagetelemetry.ErrorCheckInputUnreadable, err)
	}
	return err
}

// checkOutputError marks a failed or short write of the encoded report.
// Encoding failures are not wrapped and stay unclassified.
type checkOutputError struct{ err error }

func (e *checkOutputError) Error() string { return e.err.Error() }
func (e *checkOutputError) Unwrap() error { return e.err }

// classifyCheckError admits only check_* codes, so a code another command's
// producer attached never classifies waza check.
func classifyCheckError(err error) usagetelemetry.ErrorCode {
	code := classifyErrorTree(err, checkErrorNodeCode)
	if !strings.HasPrefix(string(code), "check_") {
		return usagetelemetry.NoErrorCode
	}
	return code
}

// checkErrorNodeCode admits a node only by its own Is method, so a wrapper
// never classifies a cause it merely carries.
func checkErrorNodeCode(err error) (usagetelemetry.ErrorCode, bool) {
	switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifyErrorTree.
	case *sentinelError:
		return checkSentinelCodes[node.sentinel], true
	case *checkOutputError:
		return usagetelemetry.ErrorCheckOutputWriteFailed, true
	}
	if marker, ok := err.(interface{ Is(error) bool }); ok && marker.Is(skill.ErrInvalidSkill) {
		return usagetelemetry.ErrorCheckSkillInvalid, true
	}
	return usagetelemetry.NoErrorCode, false
}
