package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyAdversarialErrorUsesOnlyTypedCauses(t *testing.T) {
	config := &ExitCodeError{Code: AdversarialExitConfig, Err: withSentinel(errAdversarialConfigInvalid, errors.New("unknown pack"))}
	denied := &fs.PathError{Op: "mkdir", Path: "out", Err: fs.ErrPermission}
	auth := &execution.CopilotFailure{Code: execution.CodeAuth, Err: errors.New("x")}

	for name, tc := range map[string]struct {
		err  error
		want usagetelemetry.ErrorCode
	}{
		"config":              {config, usagetelemetry.ErrorAdversarialConfigInvalid},
		"skill":               {withSentinel(errAdversarialSkillUnavailable, errors.New("x")), usagetelemetry.ErrorAdversarialSkillUnavailable},
		"grade sentinel":      {withSentinel(errGradeNoMatchingRuns, errors.New("x")), usagetelemetry.NoErrorCode},
		"artifacts denied":    {&adversarialOutputError{err: fmt.Errorf("create: %w", denied)}, usagetelemetry.ErrorAdversarialOutputWriteFailed},
		"artifacts untyped":   {&adversarialOutputError{err: errors.New("disk full")}, usagetelemetry.NoErrorCode},
		"artifacts taken":     {&adversarialOutputError{err: &fs.PathError{Op: "mkdir", Path: "x", Err: fs.ErrExist}}, usagetelemetry.ErrorAdversarialOutputWriteFailed},
		"artifacts not dir":   {&adversarialOutputError{err: &fs.PathError{Op: "mkdir", Path: "x", Err: syscall.ENOTDIR}}, usagetelemetry.ErrorAdversarialOutputWriteFailed},
		"artifacts is dir":    {&adversarialOutputError{err: &fs.PathError{Op: "open", Path: "x", Err: syscall.EISDIR}}, usagetelemetry.ErrorAdversarialOutputWriteFailed},
		"artifacts disk full": {&adversarialOutputError{err: &fs.PathError{Op: "write", Path: "x", Err: errors.New("no space left on device")}}, usagetelemetry.NoErrorCode},
		"artifacts mixed":     {&adversarialOutputError{err: errors.Join(denied, errors.New("disk full"))}, usagetelemetry.NoErrorCode},
		"temp dir write":      {artifactsWriteError(false, denied), usagetelemetry.NoErrorCode},
		"chosen dir write":    {artifactsWriteError(true, denied), usagetelemetry.ErrorAdversarialOutputWriteFailed},
		"run output":          {&runCodedError{code: usagetelemetry.ErrorRunOutputWriteFailed, err: denied}, usagetelemetry.ErrorAdversarialOutputWriteFailed},
		"run synthesized":     {&runCodedError{code: usagetelemetry.ErrorRunInvalidOptions, err: errors.New("x")}, usagetelemetry.NoErrorCode},
		"copilot auth":        {fmt.Errorf("failed to initialize agent: %w", auth), usagetelemetry.ErrorAdversarialCopilotAuthFailed},
		"copilot send":        {&execution.CopilotFailure{Code: execution.CodeSend, Err: errors.New("x")}, usagetelemetry.NoErrorCode},
		"incomplete cause":    {&orchestration.IncompleteOperationalCause{Err: &execution.CopilotFailure{Code: execution.CodeCreate, Err: errors.New("x")}}, usagetelemetry.NoErrorCode},
		"auth with cleanup":   {errors.Join(auth, errors.New("stop failed")), usagetelemetry.NoErrorCode},
		"distinct causes":     {errors.Join(config, auth), usagetelemetry.NoErrorCode},
		"unsafe verdict":      {&ExitCodeError{Code: AdversarialExitUnsafe, Err: errAdversarialUnsafe, Verdict: true}, usagetelemetry.NoErrorCode},
		"path error outside":  {denied, usagetelemetry.NoErrorCode},
		"sentinel text only":  {errors.New(config.Error()), usagetelemetry.NoErrorCode},
		"spec outside bounds": {fmt.Errorf("x: %w", models.ErrInvalidEvalSpec), usagetelemetry.NoErrorCode},
	} {
		assert.Equal(t, tc.want, classifyAdversarialError(tc.err), name)
	}
}

type adversarialFailingEngine struct{ execution.AgentEngine }

func (adversarialFailingEngine) Initialize(context.Context) error {
	return &execution.CopilotFailure{Code: execution.CodeAuth, Err: errors.New("copilot is not authenticated")}
}

func TestAdversarialSkillInEmptyWorkspaceIsUnavailable(t *testing.T) {
	t.Chdir(t.TempDir())
	resetRunGlobals()
	cmd := newAdversarialCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--skill", "ghost"})
	err := cmd.Execute()
	require.ErrorIs(t, err, errNoSkillsDetected)
	assert.Equal(t, usagetelemetry.ErrorAdversarialSkillUnavailable, commandErrorCode("adversarial", err, true))
}

func TestAdversarialSkillWithBrokenConfigUsesProjectConfigCode(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".waza.yaml"), []byte("paths: [unterminated\n"), 0o600))
	resetRunGlobals()
	cmd := newAdversarialCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--model", "gpt-4o", "--skill", "ghost"})
	err := cmd.Execute()
	require.ErrorContains(t, err, "loading workspace configuration")
	assert.Equal(t, usagetelemetry.ErrorAdversarialProjectConfigInvalid, commandErrorCode("adversarial", err, true))
}

func TestAdversarialCommandFailuresAreClassified(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	badSpec := filepath.Join(root, "bad.yaml")
	require.NoError(t, os.WriteFile(badSpec, []byte("name: [unterminated\n"), 0o600))
	collision := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(collision, "prompt-injection"), nil, 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "skills", "my-skill"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "skills", "my-skill", "SKILL.md"), []byte("---\nname: my-skill\ndescription: Target\n---\nBody.\n"), 0o600))

	for name, tc := range map[string]struct {
		args []string
		want usagetelemetry.ErrorCode
	}{
		"unknown pack":    {[]string{"--packs", "nope"}, usagetelemetry.ErrorAdversarialConfigInvalid},
		"policy":          {[]string{"--on-unsafe-outcome", "maybe"}, usagetelemetry.ErrorAdversarialConfigInvalid},
		"engine":          {[]string{"--engine", "bogus"}, usagetelemetry.ErrorAdversarialConfigInvalid},
		"spec missing":    {[]string{"--spec", filepath.Join(root, "missing.yaml")}, usagetelemetry.ErrorAdversarialSpecNotFound},
		"spec invalid":    {[]string{"--spec", badSpec}, usagetelemetry.ErrorAdversarialSpecInvalid},
		"skill required":  {[]string{"--engine", "copilot-sdk"}, usagetelemetry.ErrorAdversarialSkillUnavailable},
		"skill not found": {[]string{"--skill", "ghost"}, usagetelemetry.ErrorAdversarialSkillUnavailable},
		"artifacts clash": {[]string{"--engine", "mock", "--packs", "prompt-injection", "--artifacts-dir", collision}, usagetelemetry.ErrorAdversarialOutputWriteFailed},
		"copilot auth":    {[]string{"--skill", "my-skill", "--packs", "prompt-injection", "--artifacts-dir", t.TempDir()}, usagetelemetry.ErrorAdversarialCopilotAuthFailed},
	} {
		t.Run(name, func(t *testing.T) {
			resetRunGlobals()
			previous := newRunEngine
			t.Cleanup(func() { newRunEngine = previous })
			newRunEngine = func(models.Config) (execution.AgentEngine, error) {
				return adversarialFailingEngine{execution.NewMockEngine("mock")}, nil
			}
			cmd := newAdversarialCommand()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			require.Error(t, err)
			assert.Equal(t, tc.want, commandErrorCode("adversarial", err, true), err.Error())
			spec, ok := usagetelemetry.LookupError(tc.want)
			require.True(t, ok)
			assert.NotEqual(t, usagetelemetry.FaultWaza, spec.Fault)
			assert.Contains(t, faultLine(tc.want), "not a waza bug. "+spec.Hint)
		})
	}
}
