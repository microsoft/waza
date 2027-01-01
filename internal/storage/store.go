// Package storage defines the ResultStore interface for persisting and
// retrieving evaluation outcomes. Implementations include a local filesystem
// adapter and an Azure Blob Storage adapter.
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/projectconfig"
)

// ErrNotFound is returned when a requested run ID does not exist.
var ErrNotFound = errors.New("result not found")

// ResultStore abstracts how evaluation outcomes are persisted and queried.
// All methods accept a context.Context for cancellation and deadline support,
// which is required for cloud-backed implementations.
type ResultStore interface {
	// Upload persists an evaluation outcome.
	Upload(ctx context.Context, outcome *models.EvaluationOutcome) error
	// List returns summaries matching the given options.
	List(ctx context.Context, opts ListOptions) ([]ResultSummary, error)
	// Download retrieves a single evaluation outcome by run ID.
	Download(ctx context.Context, runID string) (*models.EvaluationOutcome, error)
	// Compare downloads two runs and produces a comparison report.
	Compare(ctx context.Context, runID1, runID2 string) (*ComparisonReport, error)
}

// ResultsRefresher optionally refreshes a local result snapshot transactionally.
// Remote stores need not implement this capability.
type ResultsRefresher interface {
	Reload() error
}

// ListedResultDownloader optionally loads a listed result using its known path,
// avoiding another lookup by run ID in remote stores.
type ListedResultDownloader interface {
	DownloadListedResult(context.Context, ResultSummary) (*models.EvaluationOutcome, error)
}

// DownloadListedResult uses a store's direct path support when available.
func DownloadListedResult(ctx context.Context, store ResultStore, result ResultSummary) (*models.EvaluationOutcome, error) {
	if direct, ok := store.(ListedResultDownloader); ok {
		return direct.DownloadListedResult(ctx, result)
	}
	return store.Download(ctx, result.RunID)
}

// ListOptions controls filtering and pagination for List.
type ListOptions struct {
	Skill string
	Model string
	Since time.Time
	Limit int
}

// ResultSummary is a lightweight representation of a stored evaluation run,
// suitable for listing without loading the full outcome.
type ResultSummary struct {
	skillUnavailable bool
	outcome          *models.EvaluationOutcome

	RunID     string    `json:"run_id"`
	Skill     string    `json:"skill"`
	Model     string    `json:"model"`
	Timestamp time.Time `json:"timestamp"`
	PassRate  float64   `json:"pass_rate"`
	BlobPath  string    `json:"blob_path"`
}

// HasSkill distinguishes recorded blanks from unavailable artifact metadata.
func (s ResultSummary) HasSkill() bool {
	return s.Skill != "" || !s.skillUnavailable
}

func (s ResultSummary) MarshalJSON() ([]byte, error) {
	type alias ResultSummary
	var skill *string
	if s.HasSkill() {
		skill = &s.Skill
	}
	return json.Marshal(struct {
		alias
		Skill *string `json:"skill,omitempty"`
	}{alias(s), skill})
}

// ComparisonReport holds the result of comparing two evaluation runs.
// Score1, Score2 and ScoreDelta share ScoreBasis: weighted only when both
// runs recorded weighted suite and task scores (models.CommonScoreBasis).
type ComparisonReport struct {
	Run1       ResultSummary
	Run2       ResultSummary
	PassDelta  float64
	ScoreBasis models.ScoreBasis
	Score1     float64
	Score2     float64
	ScoreDelta float64
	Metrics    map[string]MetricDelta
}

// newComparisonReport builds the report shared by every store's Compare.
func newComparisonReport(o1, o2 *models.EvaluationOutcome, s1, s2 ResultSummary) *ComparisonReport {
	basis := models.CommonScoreBasis(o1, o2)
	score1, score2 := o1.Digest.ScoreOn(basis), o2.Digest.ScoreOn(basis)
	return &ComparisonReport{
		Run1:       s1,
		Run2:       s2,
		PassDelta:  s2.PassRate - s1.PassRate,
		ScoreBasis: basis,
		Score1:     score1,
		Score2:     score2,
		ScoreDelta: score2 - score1,
		Metrics:    buildMetricDeltas(o1, o2),
	}
}

// MetricDelta captures the difference for a single metric between two runs.
type MetricDelta struct {
	Name   string
	Value1 float64
	Value2 float64
	Delta  float64
}

// NewStore creates a ResultStore based on project configuration.
// If storage is configured with provider "azure-blob" and enabled, it returns
// an AzureBlobStore using DefaultAzureCredential.
// Otherwise it returns a LocalStore backed by localDir.
func NewStore(cfg *projectconfig.StorageConfig, localDir string) (ResultStore, error) {
	if cfg != nil && cfg.Enabled && cfg.Provider == "azure-blob" {
		return NewAzureBlobStore(context.Background(), cfg.AccountName, cfg.ContainerName)
	}
	return NewLocalStore(localDir), nil
}

// buildMetricDeltas computes per-metric deltas between two outcomes.
// Used by both LocalStore and AzureBlobStore in their Compare methods.
func buildMetricDeltas(o1, o2 *models.EvaluationOutcome) map[string]MetricDelta {
	deltas := make(map[string]MetricDelta)

	// Collect all metric names from both runs.
	names := make(map[string]struct{})
	for k := range o1.Measures {
		names[k] = struct{}{}
	}
	for k := range o2.Measures {
		names[k] = struct{}{}
	}

	for name := range names {
		v1 := o1.Measures[name].Value
		v2 := o2.Measures[name].Value
		deltas[name] = MetricDelta{
			Name:   name,
			Value1: v1,
			Value2: v2,
			Delta:  math.Round((v2-v1)*1000) / 1000,
		}
	}

	return deltas
}
