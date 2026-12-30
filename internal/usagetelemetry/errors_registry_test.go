package usagetelemetry

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEveryRegisteredErrorHasFaultAndHint(t *testing.T) {
	specs := RegisteredErrors()
	require.NotEmpty(t, specs)
	for _, spec := range specs {
		require.NoError(t, validateErrorSpec(spec), spec.Code)
		looked, ok := LookupError(spec.Code)
		require.True(t, ok)
		assert.Equal(t, spec, looked)
	}
	_, ok := LookupError(NoErrorCode)
	assert.False(t, ok, "an unclassified failure has no entry")
}

func TestRegisterErrorsRejectsIncompleteEntries(t *testing.T) {
	valid := ErrorSpec{Code: "test_only_code", Stage: "input", Taxonomy: "1.2", Schema: "1.4", Fault: FaultUser, Hint: "Fix it."}
	for name, mutate := range map[string]func(*ErrorSpec){
		"no fault":             func(s *ErrorSpec) { s.Fault = "" },
		"unknown fault":        func(s *ErrorSpec) { s.Fault = "operator" },
		"no hint":              func(s *ErrorSpec) { s.Hint = "" },
		"multi-line hint":      func(s *ErrorSpec) { s.Hint = "Fix it.\nThen retry." },
		"two-sentence hint":    func(s *ErrorSpec) { s.Hint = "Fix it. Then retry." },
		"external no service":  func(s *ErrorSpec) { s.Fault = FaultExternal },
		"service on user code": func(s *ErrorSpec) { s.Service = "GitHub Copilot" },
		"no stage":             func(s *ErrorSpec) { s.Stage = "" },
		"duplicate":            func(s *ErrorSpec) { s.Code = ErrorRunSpecInvalid },
	} {
		t.Run(name, func(t *testing.T) {
			spec := valid
			mutate(&spec)
			before := len(errorRegistry)
			assert.Panics(t, func() { registerErrors(spec) })
			assert.Len(t, errorRegistry, before)
		})
	}
	restore := RegisterErrorForTesting(valid)
	_, ok := LookupError(valid.Code)
	assert.True(t, ok, "the valid control registers")
	restore()
}
