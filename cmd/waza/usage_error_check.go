package main

import (
	"fmt"

	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/internal/workspace"
)

// checkSkillMissingError reports a waza check directory without SKILL.md.
type checkSkillMissingError struct{ dir string }

func (e *checkSkillMissingError) Error() string {
	return fmt.Sprintf("no SKILL.md found in %s", e.dir)
}

// classifyCheckError applies the single-cause rule of classifyRunError to
// waza check failures.
func classifyCheckError(err error) usagetelemetry.ErrorCode {
	return classifySingleCause(err, checkErrorNodeCode)
}

// checkErrorNodeCode admits a node only by its exact type or its own Is
// method, so a wrapper never classifies a cause it merely carries.
func checkErrorNodeCode(err error) (usagetelemetry.ErrorCode, bool) {
	if _, ok := err.(*checkSkillMissingError); ok { //nolint:errorlint // Exact per-node inspection; see classifySingleCause.
		return usagetelemetry.ErrorCheckSkillNotFound, true
	}
	marker, ok := err.(interface{ Is(error) bool })
	switch {
	case ok && marker.Is(workspace.ErrSkillNotFound):
		return usagetelemetry.ErrorCheckSkillNotFound, true
	case ok && marker.Is(skill.ErrInvalidSkill):
		return usagetelemetry.ErrorCheckSkillInvalid, true
	}
	return usagetelemetry.NoErrorCode, false
}
