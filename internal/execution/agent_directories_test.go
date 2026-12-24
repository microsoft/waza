package execution

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestCopilotAgentDirectoriesReachedCreateAndResumeOptions(t *testing.T) {
	for _, sessionID := range []string{"", "existing-session"} {
		t.Run("session="+sessionID, func(t *testing.T) {
			root := t.TempDir()
			source := filepath.Join(root, "spec")
			require.NoError(t, os.Mkdir(source, 0o755))
			agentA := filepath.Join(source, "agents")
			agentB := filepath.Join(root, "other")

			ctrl := gomock.NewController(t)
			client := newClientMock(ctrl)
			session := newSessionMock(ctrl)
			session.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
			session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
			session.EXPECT().SessionID().Return("existing-session")
			session.EXPECT().Disconnect()
			client.EXPECT().DeleteSession(gomock.Any(), "existing-session")

			capture := func(dirs []string) {
				require.Equal(t, []string{agentA, agentB}, dirs)
				for _, dir := range dirs {
					require.True(t, filepath.IsAbs(dir))
				}
			}
			if sessionID == "" {
				client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, options *copilot.CreateSessionOptions) (CopilotSession, error) {
						capture(options.Agents.Directories)
						require.Empty(t, options.Skills.Directories)
						require.NotNil(t, options.Skills.Enabled)
						require.False(t, *options.Skills.Enabled)
						return session, nil
					})
			} else {
				client.EXPECT().ResumeSessionWithOptions(gomock.Any(), sessionID, gomock.Any()).DoAndReturn(
					func(_ context.Context, _ string, options *copilot.ResumeSessionOptions) (CopilotSession, error) {
						capture(options.Agents.Directories)
						return session, nil
					})
			}

			engine := NewCopilotEngineBuilder("model", &CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()

			_, err := engine.Execute(t.Context(), &ExecutionRequest{
				Message: "hello", SessionID: sessionID, SourceDir: source, AgentPaths: []string{"agents", agentA, agentB},
				NoSkills: true, WorkspaceDir: t.TempDir(),
			})
			require.NoError(t, err)
		})
	}
}

func TestCopilotAgentDirectoriesNilAndExplicitEmptyResume(t *testing.T) {
	engine := &CopilotEngine{}
	for _, tt := range []struct {
		name      string
		sessionID string
		paths     []string
		wantNil   bool
	}{
		{name: "create omitted", wantNil: true},
		{name: "resume omitted", sessionID: "session", wantNil: true},
		{name: "resume explicit empty", sessionID: "session", paths: []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dirs, err := engine.getAgentDirs("relative-source", &ExecutionRequest{SessionID: tt.sessionID, AgentPaths: tt.paths})
			require.NoError(t, err)
			if tt.wantNil {
				require.Nil(t, dirs)
			} else {
				require.NotNil(t, dirs)
				require.Empty(t, dirs)
			}
		})
	}
}

func TestCopilotAgentDirectoriesResolveRelativeSourceAbsolutely(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	engine := &CopilotEngine{}
	dirs, err := engine.getAgentDirs(filepath.Join("relative", "spec"), &ExecutionRequest{
		AgentPaths: []string{filepath.Join("agents", "..", "custom")},
	})
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(root, "relative", "spec", "custom")}, dirs)
}

func TestCopilotAgentDirectoriesRejectSDKTrimmedPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows path handling does not preserve trailing directory spaces")
	}

	root := t.TempDir()
	plain := filepath.Join(root, "agents")
	space := plain + " "
	require.NoError(t, os.Mkdir(plain, 0o755))
	require.NoError(t, os.Mkdir(space, 0o755))

	engine := &CopilotEngine{}
	_, err := engine.getAgentDirs(root, &ExecutionRequest{AgentPaths: []string{"agents "}})
	require.ErrorContains(t, err, "leading or trailing whitespace")

	_, err = engine.getAgentDirs(space, &ExecutionRequest{AgentPaths: []string{"."}})
	require.ErrorContains(t, err, "leading or trailing whitespace")

	_, err = engine.getAgentDirs(root, &ExecutionRequest{
		AgentPaths: []string{space + string(filepath.Separator) + "."},
	})
	require.ErrorContains(t, err, "leading or trailing whitespace")
}

func TestCopilotSkillDirectoriesNormalizeSDKTrimmedPaths(t *testing.T) {
	engine := &CopilotEngine{}
	cwd := t.TempDir()
	plain := filepath.Join(t.TempDir(), "skills")

	dirs := engine.getSkillDirs(cwd, &ExecutionRequest{
		SkillPaths: []string{" " + plain + " ", "", "\t"},
	})

	require.Equal(t, []string{cwd, plain}, dirs)

	// #1674: the SDK sees the eval directory too, after cwd and skill paths.
	evalDir := t.TempDir()
	dirs = engine.getSkillDirs(cwd, &ExecutionRequest{SkillPaths: []string{plain, cwd}, EvalDir: evalDir})
	require.Equal(t, []string{cwd, plain, evalDir}, dirs)
}
