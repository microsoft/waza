package webapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/storage"
	"github.com/microsoft/waza/internal/utils"
	"github.com/stretchr/testify/require"
)

func labRefreshMux(t *testing.T, dir string, configured bool) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if configured {
		backend := storage.NewDashboardLocalStore(dir)
		RegisterRoutesWithStorage(mux, NewStorageAdapter(backend, "local"), &StorageConfig{Configured: true})
	} else {
		RegisterRoutes(mux, NewDashboardFileStore(dir))
	}
	return mux
}

func labRefreshRequest(t *testing.T, mux *http.ServeMux, path string, status int) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, status, rec.Code, rec.Body.String())
	return rec
}

func labRefreshRuns(t *testing.T, mux *http.ServeMux, path string) []RunSummary {
	t.Helper()
	rec := labRefreshRequest(t, mux, path, http.StatusOK)
	var runs []RunSummary
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &runs))
	return runs
}

func requireLabRefreshErrorPath(t *testing.T, rec *httptest.ResponseRecorder, path string) {
	t.Helper()
	var response ErrorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	require.Equal(t, http.StatusInternalServerError, response.Code)
	require.Contains(t, response.Error, strconv.Quote(path))
}

func TestLabRefreshErrorPathWireFormat(t *testing.T) {
	for name, path := range map[string]string{
		"unix":    "/results/cached.json",
		"windows": `C:\Users\RUNNER~1\results\cached.json`,
		"spaces":  `C:\saved results\cached.json`,
		"quoted":  `/results/"cached".json`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeError(rec, http.StatusInternalServerError, fmt.Sprintf("refreshing evaluation results: previously loaded results artifact %q is invalid", path))
			requireLabRefreshErrorPath(t, rec, path)
		})
	}
}

func labRefreshOutcome(id string, score float64) models.EvaluationOutcome {
	return models.EvaluationOutcome{
		RunID: id, BenchName: "refresh-eval", SkillTested: "refresh-skill",
		Timestamp: time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC),
		Digest:    models.OutcomeDigest{TotalTests: 1, WeightedScore: score},
		TestOutcomes: []models.TestOutcome{{
			TestID: "stable-task", Stats: &models.TestStats{AvgWeightedScore: score},
			Runs: []models.RunResult{{Prompt: utils.Ptr("Recorded original prompt")}},
		}},
		BaselineOutcome: &models.EvaluationOutcome{SchemaVersion: "1.4"},
	}
}

func TestLabCachedArtifactRefreshTransaction(t *testing.T) {
	corruptions := []struct {
		name, contents string
		directory      bool
	}{
		{name: "truncated", contents: "{"},
		{name: "no-result-shape", contents: "{}"},
		{name: "invalid-probe-version", contents: `{"eval_id":"cached","schemaVersion":1}`},
		{name: "invalid-decoded-score", contents: `{"eval_id":"cached","tasks":[{"stats":{"avg_weighted_score":"unfinished"}}]}`},
		{name: "unsupported-nested-version", contents: `{"eval_id":"cached","baseline_outcome":{"schemaVersion":"2.0"}}`},
		{name: "replaced-with-directory", directory: true},
	}
	for _, configured := range []bool{false, true} {
		backend := "file-store"
		if configured {
			backend = "configured-local-adapter"
		}
		for _, fallbackID := range []bool{false, true} {
			identity := "recorded-id"
			if fallbackID {
				identity = "path-id"
			}
			for _, corruption := range corruptions {
				t.Run(backend+"/"+identity+"/"+corruption.name, func(t *testing.T) {
					dir := t.TempDir()
					outcome := labRefreshOutcome("cached", 0.75)
					if fallbackID {
						outcome.RunID = ""
					}
					file := filepath.Join(dir, "cached.json")
					writeOutcomeFile(t, file, outcome)
					mux := labRefreshMux(t, dir, configured)
					require.Len(t, labRefreshRuns(t, mux, "/api/runs"), 1)
					before := labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String()
					summary := labRefreshRequest(t, mux, "/api/summary", http.StatusOK).Body.String()
					writeOutcomeFile(t, filepath.Join(dir, "new.json"), labRefreshOutcome("new", 0.5))
					if corruption.directory {
						require.NoError(t, os.Remove(file))
						require.NoError(t, os.Mkdir(file, 0o700))
					} else {
						require.NoError(t, os.WriteFile(file, []byte(corruption.contents), 0o600))
					}
					failed := labRefreshRequest(t, mux, "/api/v1/lab/runs", http.StatusInternalServerError)
					requireLabRefreshErrorPath(t, failed, file)
					require.JSONEq(t, before, labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String())
					require.JSONEq(t, summary, labRefreshRequest(t, mux, "/api/summary", http.StatusOK).Body.String())
					require.Len(t, labRefreshRuns(t, mux, "/api/runs"), 1)
					labRefreshRequest(t, mux, "/api/runs/new", http.StatusNotFound)
					if corruption.directory {
						require.NoError(t, os.Remove(file))
					}
					writeOutcomeFile(t, file, outcome)
					require.NoError(t, os.WriteFile(filepath.Join(dir, "malformed-new.json"), []byte("{"), 0o600))
					require.NoError(t, os.WriteFile(filepath.Join(dir, "unrelated.json"), []byte(`{"project":"settings"}`), 0o600))
					require.NoError(t, os.WriteFile(filepath.Join(dir, "invalid-new-result.json"), []byte(`{"eval_id":"bad","tasks":[{"stats":{"avg_weighted_score":"unfinished"}}]}`), 0o600))
					require.NoError(t, os.WriteFile(filepath.Join(dir, "unsupported-new-result.json"), []byte(`{"eval_id":"bad","baseline_outcome":{"schemaVersion":"2.0"}}`), 0o600))
					require.Len(t, labRefreshRuns(t, mux, "/api/v1/lab/runs"), 2)
					require.JSONEq(t, before, labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String())
					require.NoError(t, os.Remove(file))
					require.NoError(t, os.Remove(filepath.Join(dir, "new.json")))
					require.Empty(t, labRefreshRuns(t, mux, "/api/v1/lab/runs"))
					labRefreshRequest(t, mux, "/api/runs/cached", http.StatusNotFound)
					require.NoError(t, os.WriteFile(file, []byte("{"), 0o600))
					require.Empty(t, labRefreshRuns(t, mux, "/api/v1/lab/runs"), "intentional deletion removes prior path admission")
				})
			}

		}
	}
}

func TestClassicReadersRefreshArtifacts(t *testing.T) {
	for _, configured := range []bool{false, true} {
		for _, path := range []string{"/api/runs", "/api/summary"} {
			t.Run(strconv.FormatBool(configured)+path, func(t *testing.T) {
				dir := t.TempDir()
				mux := labRefreshMux(t, dir, configured)
				total := func() int {
					rec := labRefreshRequest(t, mux, path, http.StatusOK)
					if path == "/api/runs" {
						var runs []RunSummary
						require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &runs))
						return len(runs)
					}
					var summary SummaryResponse
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &summary))
					return summary.TotalRuns
				}
				require.Zero(t, total())
				file := filepath.Join(dir, "first.json")
				writeOutcomeFile(t, file, labRefreshOutcome("first", 0.75))
				require.Equal(t, 1, total())
				writeOutcomeFile(t, filepath.Join(dir, "second.json"), labRefreshOutcome("second", 0.5))
				require.Equal(t, 2, total())
				require.NoError(t, os.WriteFile(file, []byte("{"), 0o600))
				require.Equal(t, 2, total(), "a failed rescan keeps the last good snapshot")
				require.NoError(t, os.Remove(file))
				require.Equal(t, 1, total())
			})
		}
	}
}

func TestClassicReadersReportInitialLoadError(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(strconv.FormatBool(configured), func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "not-a-directory")
			require.NoError(t, os.WriteFile(file, nil, 0o600))
			mux := labRefreshMux(t, file, configured)
			labRefreshRequest(t, mux, "/api/runs", http.StatusInternalServerError)
			labRefreshRequest(t, mux, "/api/summary", http.StatusInternalServerError)
		})
	}
}

type refreshDuringReadStore struct {
	*storage.LocalStore
	afterList func()
}

func (s *refreshDuringReadStore) List(ctx context.Context, opts storage.ListOptions) ([]storage.ResultSummary, error) {
	results, err := s.LocalStore.List(ctx, opts)
	if hook := s.afterList; hook != nil {
		s.afterList = nil
		hook()
	}
	return results, err
}

func TestReadersKeepSnapshotDuringConcurrentRefresh(t *testing.T) {
	for _, path := range []string{"/api/runs", "/api/summary", "/api/v1/lab/runs"} {
		for _, change := range []string{"deleted", "replaced"} {
			t.Run(change+path, func(t *testing.T) {
				dir := t.TempDir()
				file := filepath.Join(dir, "first.json")
				writeOutcomeFile(t, file, labRefreshOutcome("first", 0.75))
				backend := &refreshDuringReadStore{LocalStore: storage.NewDashboardLocalStore(dir)}
				mux := http.NewServeMux()
				RegisterRoutesWithStorage(mux, NewStorageAdapter(backend, "local"), &StorageConfig{Configured: true})
				refreshed := false
				backend.afterList = func() {
					if change == "deleted" {
						require.NoError(t, os.Remove(file))
					} else {
						writeOutcomeFile(t, file, labRefreshOutcome("second", 0.5))
					}
					labRefreshRequest(t, mux, path, http.StatusOK)
					refreshed = true
				}
				body := labRefreshRequest(t, mux, path, http.StatusOK).Body.Bytes()
				require.True(t, refreshed)
				if path == "/api/summary" {
					var summary SummaryResponse
					require.NoError(t, json.Unmarshal(body, &summary))
					require.Equal(t, 1, summary.TotalRuns)
					require.Equal(t, 1, summary.TotalTasks)
				} else {
					var runs []RunSummary
					require.NoError(t, json.Unmarshal(body, &runs))
					require.Len(t, runs, 1)
					require.Equal(t, "first", runs[0].ID)
				}
				labRefreshRequest(t, mux, "/api/runs/first", http.StatusNotFound)
			})
		}
	}
}

type labRemoteSnapshotStore struct {
	storage.ResultStore
	lists, downloads int
}

func (s *labRemoteSnapshotStore) List(context.Context, storage.ListOptions) ([]storage.ResultSummary, error) {
	s.lists++
	return []storage.ResultSummary{{RunID: "remote"}}, nil
}

func (s *labRemoteSnapshotStore) Download(_ context.Context, id string) (*models.EvaluationOutcome, error) {
	s.downloads++
	outcome := labRefreshOutcome(id, 0.75)
	return &outcome, nil
}

func TestLabRemoteAdapterRefreshKeepsProviderSemantics(t *testing.T) {
	backend := &labRemoteSnapshotStore{}
	mux := http.NewServeMux()
	RegisterRoutesWithStorage(mux, NewStorageAdapter(backend, "azure-blob"), &StorageConfig{Configured: true, Provider: "azure-blob"})
	for i, path := range []string{"/api/runs", "/api/v1/lab/runs"} {
		list := labRefreshRuns(t, mux, path)
		require.Len(t, list, 1)
		require.Equal(t, "azure-blob", list[0].Source)
		require.Equal(t, i+1, backend.lists, "refresh does not add a remote listing")
		require.Equal(t, i+1, backend.downloads, "refresh does not add a remote download")
	}
}

func TestLabConfiguredLocalAdapterRefreshesArtifacts(t *testing.T) {
	for _, change := range []string{"new-file", "same-id-regrade", "intentional-deletion"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			outcome := labRefreshOutcome("cached", 0.75)
			file := filepath.Join(dir, "cached.json")
			writeOutcomeFile(t, file, outcome)
			mux := labRefreshMux(t, dir, true)
			require.Len(t, labRefreshRuns(t, mux, "/api/runs"), 1)
			before := labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String()
			switch change {
			case "new-file":
				writeOutcomeFile(t, filepath.Join(dir, "new.json"), labRefreshOutcome("new", 0.25))
				require.Len(t, labRefreshRuns(t, mux, "/api/v1/lab/runs"), 2)
				labRefreshRequest(t, mux, "/api/runs/new", http.StatusOK)
			case "same-id-regrade":
				outcome.Digest.WeightedScore = 0.25
				outcome.TestOutcomes[0].Stats.AvgWeightedScore = 0.25
				outcome.TestOutcomes[0].Runs[0].Prompt = utils.Ptr("Regraded recorded prompt")
				writeOutcomeFile(t, file, outcome)
				// Run detail stays cached until a run list or summary request rescans.
				require.JSONEq(t, before, labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String())
				list := labRefreshRuns(t, mux, "/api/v1/lab/runs")
				require.Len(t, list, 1)
				require.Equal(t, outcome.Timestamp, list[0].Timestamp)
				require.NotNil(t, list[0].WeightedScore)
				require.Equal(t, 0.25, *list[0].WeightedScore)
				rec := labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK)
				var detail RunDetail
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &detail))
				require.Equal(t, "cached", detail.ID)
				require.Equal(t, "local", detail.Source)
				require.Equal(t, 0.25, *detail.Tasks[0].WeightedScore)
				require.NotNil(t, detail.Tasks[0].Prompt)
				require.Equal(t, "Regraded recorded prompt", *detail.Tasks[0].Prompt)
			case "intentional-deletion":
				require.NoError(t, os.Remove(file))
				require.Empty(t, labRefreshRuns(t, mux, "/api/v1/lab/runs"))
				labRefreshRequest(t, mux, "/api/runs/cached", http.StatusNotFound)
			}
		})
	}
}

func TestLabMissingEmptyArchiveKeepsRefreshing(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(map[bool]string{false: "file-store", true: "configured-local-adapter"}[configured], func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "not-created")
			mux := labRefreshMux(t, dir, configured)
			for range 3 {
				require.Empty(t, labRefreshRuns(t, mux, "/api/v1/lab/runs"))
			}
			writeOutcomeFile(t, filepath.Join(dir, "known.json"), labRefreshOutcome("known", 0.5))
			require.Len(t, labRefreshRuns(t, mux, "/api/v1/lab/runs"), 1)
			require.NoError(t, os.Remove(filepath.Join(dir, "known.json")))
			require.NoError(t, os.Remove(dir))
			labRefreshRequest(t, mux, "/api/v1/lab/runs", http.StatusInternalServerError)
			labRefreshRequest(t, mux, "/api/runs/known", http.StatusOK)
		})
	}
}

func TestLabRefreshRecoversCallerMutatedTranscript(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(strconv.FormatBool(configured), func(t *testing.T) {
			dir := t.TempDir()
			data := []byte(`{"eval_id":"cached","skill":"recorded","summary":{"total_tests":1,"weighted_score":0},
							"tasks":[{"test_id":"task","stats":{"avg_weighted_score":0},
							"runs":[{"transcript":[{"type":"tool.execution_start","tool_name":"bash","tool_call_id":"call",
							"arguments":{"nested":[{"value":"recorded","null":null,"empty":[]}],"false":false,"zero":0}}]}]}]}`)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "cached.json"), data, 0o600))
			var store RunStore
			if configured {
				store = NewStorageAdapter(storage.NewDashboardLocalStore(dir), "local")
			} else {
				store = NewDashboardFileStore(dir)
			}
			mux := http.NewServeMux()
			RegisterRoutes(mux, store)
			before := labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String()
			detail, err := store.GetRun("cached")
			require.NoError(t, err)
			require.Len(t, detail.Tasks, 1)
			require.Len(t, detail.Tasks[0].Transcript, 1)
			args, ok := detail.Tasks[0].Transcript[0].Arguments.(map[string]any)
			require.True(t, ok)
			items, ok := args["nested"].([]any)
			require.True(t, ok)
			require.Len(t, items, 1)
			record, ok := items[0].(map[string]any)
			require.True(t, ok)
			record["value"] = "caller-mutated"
			mutated := labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String()
			require.Contains(t, mutated, "caller-mutated", "setup must exercise the production projection's shared nested data")
			for range 2 {
				runs := labRefreshRuns(t, mux, "/api/v1/lab/runs")
				require.Len(t, runs, 1)
				require.NotNil(t, runs[0].Skill)
				require.Equal(t, "recorded", *runs[0].Skill)
				require.NotNil(t, runs[0].WeightedScore)
				require.Zero(t, *runs[0].WeightedScore)
				require.JSONEq(t, before, labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String())
			}
		})
	}
}

func BenchmarkLabResultRefresh300(b *testing.B) {
	dir := b.TempDir()
	totalBytes := 0
	for i := range 300 {
		outcome := labRefreshOutcome("run-"+strconv.Itoa(i), 0.75)
		// Recorded task/run payloads exercise parse, summary projection, adapter
		// downloads, sorting and response encoding, not only the storage helper.
		outcome.TestOutcomes[0].Runs[0].Validations = map[string]models.GraderResults{
			"grader": {Name: "grader", Type: models.GraderKindText, Passed: true, Score: 1,
				Details: map[string]any{"nested": []any{map[string]any{"value": "recorded", "null": nil}}}},
		}
		data, err := json.Marshal(outcome)
		require.NoError(b, err)
		totalBytes += len(data)
		require.NoError(b, os.WriteFile(filepath.Join(dir, outcome.RunID+".json"), data, 0o600))
	}
	for _, configured := range []bool{false, true} {
		backend := "file-store"
		if configured {
			backend = "local-adapter"
		}
		for _, cached := range []bool{false, true} {
			mode := "uncached"
			if cached {
				mode = "dashboard-cache"
			}
			b.Run(backend+"/"+mode, func(b *testing.B) {
				var store RunStore
				if configured {
					local := storage.NewLocalStore(dir)
					if cached {
						local = storage.NewDashboardLocalStore(dir)
					}
					store = NewStorageAdapter(local, "local")
				} else {
					file := NewFileStore(dir)
					if cached {
						file = NewDashboardFileStore(dir)
					}
					store = file
				}
				mux := http.NewServeMux()
				RegisterRoutes(mux, store)
				poll := func() *httptest.ResponseRecorder {
					rec := httptest.NewRecorder()
					mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/lab/runs", nil))
					require.Equal(b, http.StatusOK, rec.Code)
					return rec
				}
				check := func(rec *httptest.ResponseRecorder) {
					var runs []RunSummary
					require.NoError(b, json.Unmarshal(rec.Body.Bytes(), &runs))
					require.Len(b, runs, 300)
				}
				check(poll())
				b.ReportAllocs()
				b.ResetTimer()
				var last *httptest.ResponseRecorder
				for range b.N {
					last = poll()
				}
				b.StopTimer()
				check(last)
				b.ReportMetric(300, "files/op")
				b.ReportMetric(float64(totalBytes), "artifact-bytes/op")
			})
		}
	}
}

func TestLabRefreshEvidenceBearingArtifacts(t *testing.T) {
	manifest := `{"version":"1.0","sha256":"291a3cecd450615b3f14df209e47565f668f0dad298eb69d746a30398353db42",
		"origin":{"eval_id":"cached","task_id":"task","run_number":1,"attempt_count":1,"prior_attempts":"none"},
		"runtime":{"waza_version":"","requested_engine":"","requested_model":"","execution_mode":"unknown",
		"dependency_mode":"unknown","requested_policy":"unknown","verified_enforcement":"unknown","go_version":"go1.26.4",
		"platform":"darwin/arm64","sdk_version":null,"effective_model_version":null,"no_skills":null,"native_skill_control":"unknown"},
		"redaction":{"policy":"default","match_count":0,"limitations":["Source digests do not preserve contents."]},
		"artifacts":[{"id":"workspace","kind":"workspace_state","availability":"not_requested","completeness":"unknown",
		"reason":"Workspace contents are not preserved by ordinary snapshots."}]`
	for _, configured := range []bool{false, true} {
		for _, unknown := range []bool{false, true} {
			t.Run(strconv.FormatBool(configured)+"/unknown="+strconv.FormatBool(unknown), func(t *testing.T) {
				evidence := manifest
				if unknown {
					evidence += `,"future_field":{"nested":"recorded"}`
				}
				evidence += `}`
				data := []byte(`{"eval_id":"cached","tasks":[{"test_id":"task","runs":[{"run_number":1,"attempts":1,"evidence":` + evidence + `}]}]}`)
				dir := t.TempDir()
				require.NoError(t, os.WriteFile(filepath.Join(dir, "cached.json"), data, 0o600))
				mux := labRefreshMux(t, dir, configured)
				require.Len(t, labRefreshRuns(t, mux, "/api/runs"), 1)
				before := labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String()
				var detail RunDetail
				require.NoError(t, json.Unmarshal([]byte(before), &detail))
				require.Len(t, detail.Tasks, 1)
				require.Len(t, detail.Tasks[0].EvidenceRuns, 1)
				for range 2 {
					require.Len(t, labRefreshRuns(t, mux, "/api/v1/lab/runs"), 1)
					require.JSONEq(t, before, labRefreshRequest(t, mux, "/api/runs/cached", http.StatusOK).Body.String())
				}
			})
		}
	}
}
