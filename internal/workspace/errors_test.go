package workspace

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestMarkedErrorsKeepTextAndMatchOnlyTheirSentinel(t *testing.T) {
	cause := errors.New("cause")
	skill := MarkSkillNotFound(cause)
	cwd := MarkCwdUnavailable(cause)
	if skill.Error() != "cause" || cwd.Error() != "cause" {
		t.Fatalf("marking changed the text: %q, %q", skill, cwd)
	}
	if !errors.Is(skill, ErrSkillNotFound) || errors.Is(skill, ErrCwdUnavailable) || !errors.Is(skill, cause) {
		t.Errorf("skill mark matches the wrong sentinels")
	}
	if !errors.Is(cwd, ErrCwdUnavailable) || errors.Is(cwd, ErrSkillNotFound) || !errors.Is(cwd, cause) {
		t.Errorf("cwd mark matches the wrong sentinels")
	}
}

func TestAbsMatchesFilepathAbs(t *testing.T) {
	for _, path := range []string{t.TempDir(), "relative", "."} {
		want, wantErr := filepath.Abs(path)
		got, err := Abs(path)
		if got != want || (err == nil) != (wantErr == nil) {
			t.Errorf("Abs(%q) = %q, %v; want %q, %v", path, got, err, want, wantErr)
		}
	}
}
