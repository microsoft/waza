package execution

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func collectModelTelemetry(t *testing.T) func() []map[string]any {
	t.Helper()
	return collectModelTelemetryAt(t, filepath.Join(t.TempDir(), "telemetry.json"))
}

func collectModelTelemetryAt(t *testing.T, settingsPath string) func() []map[string]any {
	t.Helper()
	var mu sync.Mutex
	var bodies [][]byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(usagetelemetry.OverrideActivationForTesting(server.URL, server.Client(), true, false))
	usagetelemetry.Start(usagetelemetry.Resolve(usagetelemetry.Inputs{
		Getenv: func(string) string { return "" }, SettingsPath: settingsPath,
		WorkDir: t.TempDir(),
	}), "1.2.3")
	t.Cleanup(func() { usagetelemetry.Shutdown(0) })
	return func() []map[string]any {
		usagetelemetry.Shutdown(5 * time.Second)
		mu.Lock()
		defer mu.Unlock()
		events := make([]map[string]any, 0, len(bodies))
		for _, body := range bodies {
			require.NoError(t, usagetelemetry.ValidateEvent(body))
			var event map[string]any
			require.NoError(t, json.Unmarshal(body, &event))
			events = append(events, event)
		}
		return events
	}
}

func TestCopilotModelTelemetryObservedRolesAcrossResume(t *testing.T) {
	events := collectModelTelemetry(t)
	ctrl := gomock.NewController(t)
	client := newClientMock(ctrl)
	session := newSessionMock(ctrl)
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(session, nil)
	client.EXPECT().ResumeSessionWithOptions(gomock.Any(), "session-models", gomock.Any()).Return(session, nil).Times(3)
	client.EXPECT().DeleteSession(gomock.Any(), "session-models")
	session.EXPECT().SessionID().Return("session-models").Times(4)
	session.EXPECT().Disconnect().Times(4)
	var handlers []copilot.SessionEventHandler
	session.EXPECT().On(gomock.Any()).DoAndReturn(func(h copilot.SessionEventHandler) func() {
		handlers = append(handlers, h)
		return func() {}
	}).AnyTimes()
	models := []string{"", "gpt-4.1", "claude-sonnet-4.5", "gpt-4o"}
	call := 0
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
			for _, handler := range handlers {
				handler(copilot.SessionEvent{Data: &copilot.SessionShutdownData{
					ModelMetrics: map[string]copilot.ShutdownModelMetric{"gpt-5.2": {}},
				}})
				if call > 0 {
					handler(copilot.SessionEvent{Data: &copilot.AssistantUsageData{Model: models[call]}})
				}
			}
			call++
			if call == 4 {
				return nil, errors.New("failure after observed usage")
			}
			return nil, nil
		}).Times(4)
	engine := NewCopilotEngineBuilder("gpt-5.4", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	roles := []string{usagetelemetry.ModelRoleActor, usagetelemetry.ModelRoleActor, usagetelemetry.ModelRoleJudge, usagetelemetry.ModelRoleResponder}
	for i, role := range roles {
		req := &ExecutionRequest{Message: "hello", NoSkills: true, SkipWorkspaceCapture: true}
		if i > 0 {
			req.SessionID = "session-models"
		}
		response, err := engine.Execute(usagetelemetry.WithModelRole(t.Context(), role), req)
		require.NoError(t, err)
		require.NotNil(t, response)
		if i == 3 {
			require.Contains(t, response.ErrorMsg, "failure after observed usage")
			require.False(t, response.Success)
		}
		require.Equal(t, "gpt-5.4", response.ModelID, "configured model is deliberately different from observations")
	}
	require.NoError(t, engine.Shutdown(t.Context()))
	got := events()
	require.Len(t, got, 3, "configured-only execution and historical snapshots do not report model usage")
	for i, event := range got {
		require.Equal(t, models[i+1], event["model"])
		require.Equal(t, roles[i+1], event["model_role"], "old session callbacks must not misattribute resumed usage")
	}
}

func TestEvidenceJudgeModelTelemetryUsesLiveEventsOnly(t *testing.T) {
	events := collectModelTelemetry(t)
	evidenceJudgeTestProvider(t)
	executor, _ := evidenceJudgeTestExecutor(t, evidenceJudgeTestPlan{
		shutdown: &copilot.SessionShutdownData{ModelMetrics: map[string]copilot.ShutdownModelMetric{"gpt-5.2": {}}},
		send: func(_ context.Context, cfg *copilot.CreateSessionOptions) error {
			cfg.Events.OnEvent(copilot.SessionEvent{Data: &copilot.AssistantUsageData{Model: "gpt-4.1"}})
			evidenceJudgeInvokeGrade(t, cfg)
			return nil
		},
	})
	response, err := executor.Execute(t.Context(), evidenceJudgeTestRequest())
	require.NoError(t, err)
	require.True(t, response.Success)
	got := events()
	require.Len(t, got, 1)
	require.Equal(t, "gpt-4.1", got[0]["model"])
	require.Equal(t, "judge", got[0]["model_role"])
}

func TestMockExecutionDoesNotReportModelUsage(t *testing.T) {
	events := collectModelTelemetry(t)
	engine := NewMockEngine("gpt-4.1")
	require.NoError(t, engine.Initialize(t.Context()))
	response, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "hello", NoSkills: true})
	require.NoError(t, err)
	require.Equal(t, "gpt-4.1", response.ModelID)
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Empty(t, events())
}

func TestCopilotModelTelemetryCallbackDoesNotWaitForInstallationID(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "telemetry.json")
	events := collectModelTelemetryAt(t, settingsPath)
	lock := settingsPath + ".lock"
	require.NoError(t, os.WriteFile(lock, nil, 0o600), "another process holds the settings lock")
	ctrl := gomock.NewController(t)
	client := newClientMock(ctrl)
	session := newSessionMock(ctrl)
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(session, nil)
	client.EXPECT().DeleteSession(gomock.Any(), "session-contended")
	session.EXPECT().SessionID().Return("session-contended").AnyTimes()
	session.EXPECT().Disconnect()
	var handlers []copilot.SessionEventHandler
	session.EXPECT().On(gomock.Any()).DoAndReturn(func(h copilot.SessionEventHandler) func() {
		handlers = append(handlers, h)
		return func() {}
	}).AnyTimes()
	var slowest time.Duration
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
			for _, model := range []string{"gpt-4.1", "gpt-4o", "gpt-4.1"} {
				for _, handler := range handlers {
					start := time.Now()
					handler(copilot.SessionEvent{Data: &copilot.AssistantUsageData{Model: model}})
					slowest = max(slowest, time.Since(start))
				}
			}
			require.NoError(t, os.Remove(lock), "release before the worker's lock wait expires")
			return nil, nil
		})
	engine := NewCopilotEngineBuilder("gpt-5.4", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	_, err := engine.Execute(usagetelemetry.WithModelRole(t.Context(), usagetelemetry.ModelRoleActor),
		&ExecutionRequest{Message: "hello", NoSkills: true, SkipWorkspaceCapture: true})
	require.NoError(t, err)
	require.Less(t, slowest, 100*time.Millisecond, "callbacks must not wait on the 500ms settings lock")
	require.NoError(t, engine.Shutdown(t.Context()))
	got := events()
	models := map[any]bool{}
	for _, event := range got {
		require.Equal(t, usagetelemetry.ModelRoleActor, event["model_role"])
		models[event["model"]] = true
	}
	require.Len(t, got, 2, "pairs handed off under contention are delivered once after the lock is released")
	require.True(t, models["gpt-4.1"] && models["gpt-4o"])
}
