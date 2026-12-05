package webapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/runnercontract"
	"github.com/microsoft/waza/internal/runnerterminal"
	"github.com/microsoft/waza/internal/runnerunit"
	"github.com/stretchr/testify/require"
)

func TestRunnerNegotiationTransport(t *testing.T) {
	mux := http.NewServeMux()
	RegisterRunnerRoutes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	valid := `{"schema_version":"1.0","versions":["1.0"],"required_capabilities":[],"optional_capabilities":[]}`
	for _, tc := range []struct {
		name, media, body string
		status            int
	}{
		{"valid", "application/json", valid, http.StatusOK},
		{"charset", "application/json; charset=utf-8", valid, http.StatusOK},
		{"invalid-json", "application/json", `{`, http.StatusOK},
		{"missing-media", "", valid, http.StatusUnsupportedMediaType},
		{"wrong-media", "text/plain", valid, http.StatusUnsupportedMediaType},
		{"oversized", "application/json", strings.Repeat(" ", runnercontract.MaxRequestBytes+1), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, err := server.Client().Post(server.URL+"/api/v1/runner/negotiate", tc.media, strings.NewReader(tc.body))
			require.NoError(t, err)
			defer func() { require.NoError(t, response.Body.Close()) }()
			require.Equal(t, tc.status, response.StatusCode)
			var body runnercontract.Response
			require.NoError(t, json.NewDecoder(response.Body).Decode(&body))
			if tc.name == "valid" || tc.name == "charset" {
				require.Equal(t, "compatible", body.Status)
			} else {
				require.Equal(t, "invalid_request", body.Status)
				require.Empty(t, body.Negotiation.Selected)
			}
		})
	}
	response, err := server.Client().Get(server.URL + "/api/v1/runner/capabilities")
	require.NoError(t, err)
	defer func() { require.NoError(t, response.Body.Close()) }()
	var advertisement runnercontract.Advertisement
	require.NoError(t, json.NewDecoder(response.Body).Decode(&advertisement))
	require.Equal(t, runnercontract.Capabilities(), advertisement)
}

func TestRunnerNegotiationPartialUploadIsBounded(t *testing.T) {
	mux := http.NewServeMux()
	RegisterRunnerRoutes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(8*time.Second)))
	_, err = fmt.Fprint(conn, "POST /api/v1/runner/negotiate HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 100\r\nConnection: close\r\n\r\n{")
	require.NoError(t, err)
	response, err := io.ReadAll(conn)
	require.NoError(t, err)
	require.Contains(t, string(response), "400 Bad Request")
	require.Contains(t, string(response), `"status":"invalid_request"`)
	require.NotContains(t, string(response), `"status":"compatible"`)
}

func TestRunnerNegotiationNoDeadlineSupportFailsClosed(t *testing.T) {
	mux := http.NewServeMux()
	RegisterRunnerRoutes(mux)
	for _, media := range []string{"", "text/plain", "application/json"} {
		t.Run(media, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/negotiate", bytes.NewBufferString("{}"))
			request.Header.Set("Content-Type", media)
			recorder := httptest.NewRecorder()
			mux.ServeHTTP(recorder, request)
			require.Equal(t, http.StatusInternalServerError, recorder.Code)
			require.Contains(t, recorder.Body.String(), "setting negotiation read deadline")
		})
	}

}

func TestRunnerUnitNoDeadlineSupportFailsClosedBeforeFactory(t *testing.T) {
	mux := http.NewServeMux()
	factories := 0
	RegisterRunnerRoutesWithService(mux, runnerunit.NewService(func(models.Config) (execution.AgentEngine, error) {
		factories++
		return execution.NewMockEngine("mock"), nil
	}))
	for _, action := range []string{"validate", "run"} {
		for _, media := range []string{"", "text/plain", "application/json; charset", "application/json"} {
			t.Run(action+"/"+media, func(t *testing.T) {
				request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/"+action, bytes.NewBufferString("{}"))
				request.Header.Set("Content-Type", media)
				recorder := httptest.NewRecorder()
				writer := &runnerUnsupportedReadDeadline{ResponseRecorder: recorder}
				mux.ServeHTTP(writer, request)
				require.Equal(t, http.StatusInternalServerError, recorder.Code)
				require.Equal(t, 1, writer.reads, "read deadline setup precedes every media-type check")
				if action == "run" {
					envelope, err := runnerterminal.Validate(recorder.Body.Bytes(), nil)
					require.NoError(t, err)
					require.Equal(t, runnerterminal.InfrastructureFailure, envelope.Outcome)
					require.Equal(t, 2, envelope.ExitCode)
					require.Equal(t, "input", envelope.FailureBoundary)
					require.Zero(t, envelope.EngineCalls)
					require.Nil(t, envelope.Identity)
					require.Nil(t, envelope.Observation)
					require.Len(t, envelope.Diagnostics, 1)
					require.Contains(t, envelope.Diagnostics[0].Message, "setting runner read deadline: feature not supported")
					require.Equal(t, "close", recorder.Header().Get("Connection"))
					require.Equal(t, 1, bytes.Count(recorder.Body.Bytes(), []byte{'\n'}))
				} else {
					require.JSONEq(t, `{"code":500,"error":"setting runner read deadline: feature not supported"}`, recorder.Body.String())
				}
				require.Zero(t, factories)
			})
		}
	}
}

type runnerUnsupportedReadDeadline struct {
	*httptest.ResponseRecorder
	reads int
}

func (w *runnerUnsupportedReadDeadline) SetReadDeadline(time.Time) error {
	w.reads++
	return http.ErrNotSupported
}

func (w *runnerUnsupportedReadDeadline) SetWriteDeadline(time.Time) error { return nil }
