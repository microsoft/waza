package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireSpecCode(t *testing.T, err error, code usagetelemetry.ErrorCode, fault usagetelemetry.Fault, hint string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, code, commandErrorCode("spec verify", err, true))
	spec, ok := usagetelemetry.LookupError(code)
	require.True(t, ok)
	assert.Equal(t, fault, spec.Fault)
	assert.Equal(t, hint, spec.Hint)
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", err, true), "codes are per command")
}

func runSpecVerifyForTest(t *testing.T, args ...string) error {
	t.Helper()
	cmd := newSpecVerifyCommand()
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs(args)
	return cmd.Execute()
}

// With taxonomy 1.3 on, a spec verify input failure is sent as schema 1.5
// without changing output or exit status; by default it stays 1.0.
func TestUsageTelemetry_SpecVerifyInputErrorsUseSchema15OnlyWhenEnabled(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	root := t.TempDir()
	skillPath, _ := writeSpecVerifyFixture(t, root, true)
	secret := filepath.Join(root, "secret-missing")
	noModel := filepath.Join(root, "no-model.yaml")
	require.NoError(t, os.WriteFile(noModel, []byte("name: no-model\n"), 0o644))
	for name, tc := range map[string]struct {
		args []string
		code string
	}{
		"bad format":     {[]string{skillPath, "--format", "secret"}, "spec_invalid_options"},
		"bad threshold":  {[]string{skillPath, "--threshold", "0"}, "spec_invalid_options"},
		"missing skill":  {[]string{secret}, "spec_skill_not_found"},
		"missing --eval": {[]string{skillPath, "--eval", secret}, "spec_eval_not_found"},
		"no judge model": {[]string{skillPath, noModel, "--semantic"}, "spec_judge_model_missing"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"--no-update-check", "spec", "verify"}, tc.args...)
			off := invokeCLI(t, args...)
			restore := usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)
			defer restore()

			shipped := invokeCLI(t, args...)
			assert.Equal(t, off, shipped)
			command := commandCompletedEvent(t, collector.take())
			assert.Equal(t, "1.0", command["schema_version"], "taxonomy 1.3 is inert by default")
			assert.NotContains(t, command, "error_code")

			defer usagetelemetry.OverrideErrorTaxonomy13ForTesting(true)()
			on := invokeCLI(t, args...)
			assert.Equal(t, off, on)
			assert.Equal(t, ExitError, on.code)
			command = commandCompletedEvent(t, collector.take())
			assert.Equal(t, "1.5", command["schema_version"])
			assert.Equal(t, "spec verify", command["command"])
			assert.Equal(t, "runtime_error", command["outcome"])
			assert.Equal(t, tc.code, command["error_code"])
			assert.Equal(t, "input", command["error_stage"])
			body, err := json.Marshal(command)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "secret")
		})
	}
}

func TestSpecVerifySkillAndEvalLookupCodes(t *testing.T) {
	root := t.TempDir()
	notSkill := filepath.Join(root, "README.md")
	require.NoError(t, os.WriteFile(notSkill, []byte("x"), 0o644))
	err := runSpecVerifyForTest(t, notSkill)
	assert.EqualError(t, err, "expected SKILL.md or skill directory, got "+notSkill)
	skillHint := "Pass a SKILL.md file or a skill directory, or run from a skill directory."
	requireSpecCode(t, err, usagetelemetry.ErrorSpecSkillNotFound, usagetelemetry.FaultUser, skillHint)

	empty := filepath.Join(root, "empty")
	require.NoError(t, os.Mkdir(empty, 0o755))
	err = runSpecVerifyForTest(t, empty)
	assert.EqualError(t, err, "no SKILL.md found under "+empty)
	requireSpecCode(t, err, usagetelemetry.ErrorSpecSkillNotFound, usagetelemetry.FaultUser, skillHint)

	many := filepath.Join(root, "many")
	writeCheckSkill(t, filepath.Join(many, "a"), "---\nname: a\n---\n")
	writeCheckSkill(t, filepath.Join(many, "b"), "---\nname: b\n---\n")
	err = runSpecVerifyForTest(t, many)
	assert.Contains(t, err.Error(), "multiple SKILL.md files found under ")
	requireSpecCode(t, err, usagetelemetry.ErrorSpecSkillAmbiguous, usagetelemetry.FaultUser,
		"Pass `--skill` with one skill directory, or run from inside a skill directory.")

	lone := filepath.Join(root, "lone")
	writeCheckSkill(t, lone, "---\nname: lone\n---\n")
	err = runSpecVerifyForTest(t, lone)
	assert.Contains(t, err.Error(), "no eval.yaml found for ")
	requireSpecCode(t, err, usagetelemetry.ErrorSpecEvalNotFound, usagetelemetry.FaultUser,
		"Pass `--eval` with the eval.yaml path, or add eval.yaml beside SKILL.md or under `evals/<skill>/`.")
}

func TestSpecVerifyJudgeModelMissingIsCoded(t *testing.T) {
	root := t.TempDir()
	skillPath, _ := writeSpecVerifyFixture(t, root, true)
	evalPath := filepath.Join(root, "no-model.yaml")
	require.NoError(t, os.WriteFile(evalPath, []byte("name: no-model\n"), 0o644))
	err := runSpecVerifyForTest(t, skillPath, evalPath, "--semantic")
	assert.EqualError(t, err, "--semantic requires --judge-model or config.judge_model/config.model in eval.yaml")
	requireSpecCode(t, err, usagetelemetry.ErrorSpecJudgeModelMissing, usagetelemetry.FaultUser,
		"Pass `--judge-model`, or set `config.judge_model` or `config.model` in eval.yaml.")
}

func TestSpecVerifyOutputWriteFailureIsCoded(t *testing.T) {
	skillPath, evalPath := writeSpecVerifyFixture(t, t.TempDir(), true)
	cmd := newSpecVerifyCommand()
	cmd.SetOut(failingWriter{})
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{skillPath, evalPath, "--format", "json"})
	err := cmd.Execute()
	assert.EqualError(t, err, "pipe closed")
	requireSpecCode(t, err, usagetelemetry.ErrorSpecOutputWriteFailed, usagetelemetry.FaultUser,
		"Check that the output pipe or redirect target is still open and writable.")
}

func TestSpecVerifyShortWriteIsCoded(t *testing.T) {
	_, err := specOutputWriter{w: shortWriter{}}.Write([]byte("report"))
	assert.ErrorIs(t, err, io.ErrShortWrite)
	assert.Equal(t, usagetelemetry.ErrorSpecOutputWriteFailed, commandErrorCode("spec verify", err, true))
}

func TestSpecVerifyCopilotFailuresAreCoded(t *testing.T) {
	expected := map[execution.DiagnosticCode]usagetelemetry.ErrorCode{
		execution.CodeProvider: usagetelemetry.ErrorSpecCopilotProviderFailed,
		execution.CodeStart:    usagetelemetry.ErrorSpecCopilotStartFailed,
		execution.CodeAuth:     usagetelemetry.ErrorSpecCopilotAuthFailed,
		execution.CodeCreate:   usagetelemetry.ErrorSpecCopilotSessionCreateFailed,
	}
	require.Equal(t, expected, specCopilotFailureCodes)
	for code, want := range expected {
		failure := &execution.CopilotFailure{Code: code, Err: errors.New("boom")}
		wrapped := fmt.Errorf("semantic match for R1 against task t1: %w", failure)
		got := commandErrorCode("spec verify", wrapped, true)
		require.Equal(t, want, got)
		spec, ok := usagetelemetry.LookupError(want)
		require.True(t, ok)
		assert.Equal(t, usagetelemetry.FaultUser == spec.Fault, code == execution.CodeProvider, "only provider settings are user-resolvable")
		assert.NotEmpty(t, spec.Hint)
	}
	send := &execution.CopilotFailure{Code: execution.CodeSend, Err: errors.New("boom")}
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("spec verify", send, true), "unlisted Copilot codes stay uncoded")
}

func TestSpecVerifyErrorCodesRejectMixedAndTextualCauses(t *testing.T) {
	invalid := specInvalidOptionsError(errors.New("x"))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("spec verify", errors.Join(invalid, errors.New("other")), true))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("spec verify", invalid, false), "setup errors stay uncoded")
	assert.Equal(t, usagetelemetry.NoErrorCode,
		commandErrorCode("spec verify", errors.New(errSpecJudgeModelMissing.Error()), true), "text is never read")
	assert.Equal(t, usagetelemetry.NoErrorCode,
		commandErrorCode("spec verify", specSkillStatError(errors.New("i/o"), errors.New("invalid skill path")), true),
		"only a missing path is coded")
}
