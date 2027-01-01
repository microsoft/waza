package models

import (
	"encoding/json"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/microsoft/waza/internal/statistics"
)

// Status represents the outcome status of a test or run.
type Status string

const (
	StatusPassed  Status = "passed"
	StatusFailed  Status = "failed"
	StatusError   Status = "error"
	StatusSkipped Status = "skipped"
	// StatusNA is used in comparison reports when a task is not found in a result file.
	StatusNA Status = "n/a"
)

// Responder outcome values recorded on RunResult.Responder.Outcome.
const (
	ResponderOutcomeStopped      = "stopped"
	ResponderOutcomeAbstained    = "abstained"
	ResponderOutcomeCapExhausted = "cap_exhausted"
	ResponderOutcomeError        = "error"
)

// GraderKind identifies the type of grader (e.g. regex, file, code).
type GraderKind string

const (
	// NOTE: if you add more, make sure you add them to [AllGraderKinds], below.

	GraderKindInlineScript    GraderKind = "code"
	GraderKindPrompt          GraderKind = "prompt"
	GraderKindText            GraderKind = "text"
	GraderKindFile            GraderKind = "file"
	GraderKindJSONSchema      GraderKind = "json_schema"
	GraderKindProgram         GraderKind = "program"
	GraderKindBehavior        GraderKind = "behavior"
	GraderKindActionSequence  GraderKind = "action_sequence"
	GraderKindSkillInvocation GraderKind = "skill_invocation"
	GraderKindTrigger         GraderKind = "trigger"
	GraderKindDiff            GraderKind = "diff"
	GraderKindToolConstraint  GraderKind = "tool_constraint"
	GraderKindToolCalls       GraderKind = "tool_calls"
)

func AllGraderKinds() []string {
	names := []string{
		string(GraderKindInlineScript),
		string(GraderKindPrompt),
		string(GraderKindText),
		string(GraderKindFile),
		string(GraderKindJSONSchema),
		string(GraderKindProgram),
		string(GraderKindBehavior),
		string(GraderKindActionSequence),
		string(GraderKindSkillInvocation),
		string(GraderKindTrigger),
		string(GraderKindDiff),
		string(GraderKindToolConstraint),
		string(GraderKindToolCalls),
	}

	sort.Strings(names)
	return names
}

// ResponderInfo records the outcome of a responder-driven multi-turn run.
type ResponderInfo struct {
	// FollowupsSent is the number of responder answers sent to the agent.
	FollowupsSent int `json:"followups_sent"`
	// Outcome is one of: stopped, abstained, cap_exhausted, error.
	Outcome string `json:"outcome"`
	// Reason holds the responder's reason when Outcome == "abstained" or an
	// error message when Outcome == "error".
	Reason string `json:"reason,omitempty"`
}

// EvaluationOutcome represents the complete result of an evaluation run
type EvaluationOutcome struct {
	skillUnavailable bool

	SchemaVersion   string                   `json:"schemaVersion"`
	RunID           string                   `json:"eval_id"`
	SkillTested     string                   `json:"skill"`
	BenchName       string                   `json:"eval_name"`
	Timestamp       time.Time                `json:"timestamp"`
	Setup           OutcomeSetup             `json:"config"`
	Digest          OutcomeDigest            `json:"summary"`
	Measures        map[string]MeasureResult `json:"metrics"`
	TestOutcomes    []TestOutcome            `json:"tasks"`
	TriggerMetrics  *TriggerMetrics          `json:"trigger_metrics,omitempty"`
	TriggerResults  []TriggerResult          `json:"trigger_results,omitempty"`
	Metadata        map[string]any           `json:"metadata,omitempty"`
	IsBaseline      bool                     `json:"is_baseline,omitempty"`
	BaselineOutcome *EvaluationOutcome       `json:"baseline_outcome,omitempty"`
	// SkillImpactSummary aggregates paired baseline trials with equal task weight.
	SkillImpactSummary *SkillImpactTrialSummary `json:"skill_impact_summary,omitempty"`
	// EvaluationUsage is present for current evaluations, including cache-only
	// runs. Its sessions, not cached task diagnostics, define billing scope.
	EvaluationUsage *EvaluationUsage `json:"evaluation_usage,omitempty"`
	RegradeUsage    *EvaluationUsage `json:"regrade_usage,omitempty"`
}

type EvaluationUsage struct {
	Sessions []EvaluationSessionUsage `json:"sessions"`
}

type EvaluationSessionUsage struct {
	SessionID       string      `json:"session_id,omitempty"`
	Usage           *UsageStats `json:"usage,omitempty"`
	InitialUsage    *UsageStats `json:"initial_usage,omitempty"`
	UnknownBaseline bool        `json:"unknown_baseline,omitempty"`
	Cumulative      bool        `json:"cumulative,omitempty"`
	UsageRevision   uint64      `json:"usage_revision,omitempty"`
}

func (o EvaluationOutcome) MarshalJSON() ([]byte, error) {
	type alias EvaluationOutcome
	o = o.withoutPrivateJudgeDeclarations()
	if o.SchemaVersion == "" {
		o.SchemaVersion = CurrentResultSchemaVersion
	}
	var skill *string
	if o.HasSkillTested() {
		skill = &o.SkillTested
	}
	return json.Marshal(struct {
		alias
		Skill *string `json:"skill,omitempty"`
	}{alias(o), skill})
}

func (o EvaluationOutcome) withoutPrivateJudgeDeclarations() EvaluationOutcome {
	copied := false
	for taskIndex, task := range o.TestOutcomes {
		var runs []RunResult
		for runIndex, run := range task.Runs {
			if !slices.ContainsFunc(run.PromptJudging, func(observation PromptJudgeObservation) bool {
				return observation.EvidenceContext.NonSecretLiterals != nil
			}) {
				continue
			}
			// Retained observations must not republish old declarations or mutate
			// caller-owned results. Copy only collections that need sanitizing.
			if runs == nil {
				runs = slices.Clone(task.Runs)
			}
			observations := slices.Clone(run.PromptJudging)
			for i := range observations {
				observations[i].EvidenceContext.NonSecretLiterals = nil
			}
			runs[runIndex].PromptJudging = observations
		}
		if runs != nil {
			if !copied {
				o.TestOutcomes = slices.Clone(o.TestOutcomes)
				copied = true
			}
			o.TestOutcomes[taskIndex].Runs = runs
		}
	}
	return o
}

// HasSkillTested distinguishes a recorded blank string from unavailable legacy metadata.
func (o EvaluationOutcome) HasSkillTested() bool {
	return o.SkillTested != "" || !o.skillUnavailable
}

// ShallowCopy preserves recorded field presence and all outcome metadata.
// Callers must replace shared collections before modifying their contents.
func (o EvaluationOutcome) ShallowCopy() *EvaluationOutcome {
	return &o
}

type OutcomeSetup struct {
	RunsPerTest          int    `json:"runs_per_test"`
	ModelID              string `json:"model_id"`
	EngineType           string `json:"engine_type"`
	TimeoutSec           int    `json:"timeout_sec"`
	JudgeModel           string `json:"judge_model,omitempty"`
	ReasoningEffort      string `json:"reasoning_effort,omitempty"`
	JudgeReasoningEffort string `json:"judge_reasoning_effort,omitempty"`
}

type OutcomeDigest struct {
	weightedScoreDecoded  bool
	weightedScoreRecorded bool

	TotalTests     int          `json:"total_tests"`
	Succeeded      int          `json:"succeeded"`
	Failed         int          `json:"failed"`
	Errors         int          `json:"errors"`
	Skipped        int          `json:"skipped"`
	SuccessRate    float64      `json:"success_rate"`
	AggregateScore float64      `json:"aggregate_score"`
	WeightedScore  float64      `json:"weighted_score"`
	MinScore       float64      `json:"min_score"`
	MaxScore       float64      `json:"max_score"`
	StdDev         float64      `json:"std_dev"`
	DurationMs     int64        `json:"duration_ms"`
	Groups         []GroupStats `json:"groups,omitempty"`
	Usage          *UsageStats  `json:"usage,omitempty"`

	// Statistical summary populated when trials_per_task > 1
	Statistics *StatisticalSummary `json:"statistics,omitempty"`
}

// HasWeightedScore distinguishes recorded zero from omitted/null legacy fields.
// In-memory outcomes are writer data and have not passed through artifact decoding.
func (d OutcomeDigest) HasWeightedScore() bool {
	return !d.weightedScoreDecoded || d.weightedScoreRecorded
}

// EffectiveScore is the score derived views show: WeightedScore when it is
// recorded (HasWeightedScore), otherwise AggregateScore for legacy artifacts.
// A recorded zero stays zero, so saving and reloading cannot change it.
func (d OutcomeDigest) EffectiveScore() float64 {
	if d.HasWeightedScore() {
		return d.WeightedScore
	}
	return d.AggregateScore
}

func (d OutcomeDigest) MarshalJSON() ([]byte, error) {
	type alias OutcomeDigest
	var score *float64
	if d.HasWeightedScore() {
		score = &d.WeightedScore
	}
	return json.Marshal(struct {
		alias
		WeightedScore *float64 `json:"weighted_score,omitempty"`
	}{alias(d), score})
}

type MeasureResult struct {
	Identifier string         `json:"identifier"`
	Value      float64        `json:"value"`
	Threshold  float64        `json:"threshold"`
	Passed     bool           `json:"passed"`
	Weight     float64        `json:"weight"`
	Details    map[string]any `json:"details,omitempty"`
}

// TestOutcome represents the result of one test case
type TestOutcome struct {
	Cached      bool   `json:"cached,omitempty"`
	TestID      string `json:"test_id"`
	DisplayName string `json:"display_name"`
	Group       string `json:"group,omitempty"`
	// Golden mirrors TestCase.Golden so `waza gate` can identify
	// must-pass tasks directly from results.json without re-reading YAML.
	Golden      bool               `json:"golden,omitempty"`
	Status      Status             `json:"status"`
	Runs        []RunResult        `json:"runs"`
	Stats       *TestStats         `json:"stats,omitempty"`
	SkillImpact *SkillImpactMetric `json:"skill_impact,omitempty"`
}

// HasOperationalError checks task and trial status for recorded execution errors.
func (t TestOutcome) HasOperationalError() bool {
	return t.Status == StatusError || slices.ContainsFunc(t.Runs, func(r RunResult) bool {
		return r.Status == StatusError
	})
}

// DependencyMode records the configured mode for a declared dependency.
// It describes configuration, not proof that the dependency was invoked.
type DependencyMode struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Mode string `json:"mode"`
}

// GroupStats holds aggregate statistics for a group of test outcomes.
type GroupStats struct {
	Name     string  `json:"name"`
	Passed   int     `json:"passed"`
	Total    int     `json:"total"`
	AvgScore float64 `json:"avg_score"`
}

// SkillInvocation records a skill invoked during an agent session.
type SkillInvocation struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

// RunResult is the result of a single run/trial
type RunResult struct {
	JudgeEvidence *JudgeEvidence           `json:"judge_evidence,omitempty"`
	PromptJudging []PromptJudgeObservation `json:"prompt_judging,omitempty"`
	RunNumber     int                      `json:"run_number"`
	Attempts      int                      `json:"attempts"`
	// Prompt is the resolved initial task prompt for this run. It may be
	// recorded before execution starts when request setup fails. A non-nil
	// pointer to "" distinguishes an intentionally empty prompt from a legacy
	// result that never captured prompts (nil).
	Prompt *string `json:"prompt,omitempty"`
	// Status contains the overall status of the run.
	// NOTE: if Status == [StatusError], then [ErrorMsg] will be set to the
	// message from the error.
	Status     Status `json:"status"`
	DurationMs int64  `json:"duration_ms"`
	// DurationUnavailable distinguishes unmeasured time from a recorded zero.
	DurationUnavailable bool                     `json:"duration_unavailable,omitempty"`
	Validations         map[string]GraderResults `json:"validations"`
	// PartialValidations holds results from graders that completed before a
	// later grader stopped grading with an operational error. It is set only on
	// error runs, is incomplete evidence, and is never scored or counted toward
	// pass/fail; Validations stays empty for these runs. Optional additive
	// field written by results 1.9 writers (see issue #1114).
	PartialValidations       map[string]GraderResults  `json:"partial_validations,omitempty"`
	SessionDigest            SessionDigest             `json:"session_digest"`
	GraderSessions           []SessionDigest           `json:"grader_sessions,omitempty"`
	Transcript               []TranscriptEvent         `json:"transcript,omitempty"`
	FinalOutput              string                    `json:"final_output"`
	ErrorMsg                 string                    `json:"error_msg,omitempty"`
	InfrastructureDiagnostic *InfrastructureDiagnostic `json:"infrastructure_diagnostic,omitempty"`
	SkillInvocations         []SkillInvocation         `json:"skill_invocations,omitempty"`
	Usage                    *UsageStats               `json:"usage,omitempty"`
	WorkspaceDir             string                    `json:"workspace_dir,omitempty"`
	FailureArtifacts         *FailureArtifacts         `json:"failure_artifacts,omitempty"`
	Responder                *ResponderInfo            `json:"responder,omitempty"`
	// Checkpoints captures per-turn checkpoint grader results, one entry per
	// configured TestCase.Checkpoint that actually ran (i.e., turn index was
	// reached). Empty / omitted when the task defines no checkpoints.
	Checkpoints []CheckpointOutcome `json:"checkpoints,omitempty"`

	// ToolEvents is a normalized, replay-friendly record of every tool call
	// made during the run. Added in schema version 1.1 as an additive field
	// (see issue #366). The legacy SessionDigest.ToolCalls is preserved for
	// backward compatibility; new consumers should prefer ToolEvents.
	ToolEvents []ToolEvent `json:"tool_events,omitempty"`

	// HostLifecycle is ordered model-turn and host shell evidence projected
	// from structured native session events. Nil means unavailable.
	HostLifecycle *HostLifecycle `json:"host_lifecycle,omitempty"`
	// CommandInvocations records sanitized calls handled by declarative
	// command_mocks. Response output is intentionally excluded.
	CommandInvocations []CommandInvocation `json:"command_invocations,omitempty"`
	// UserInputRequests records native SDK user-input requests handled by
	// task-level user_input_responses, including fail-closed rejections.
	// Absent (nil) means no native callback was registered; [] means it was
	// registered and no question was asked.
	UserInputRequests *[]UserInputRecord `json:"user_input_requests,omitempty"`
	// DependencyModes records the configured mode for declared dependencies.
	// It describes configuration, not proof that a dependency was invoked.
	DependencyModes []DependencyMode `json:"dependency_modes,omitempty"`

	// SnapshotPath is the on-disk path of the self-contained snapshot.json
	// artifact for this run, as returned by snapshot.Writer.Write. It is
	// rooted at the --snapshot directory the user passed to `waza run` (so
	// it may be absolute, or relative to the working directory at run time,
	// depending on what the user supplied). Consumers that need a
	// results.json-relative path should compute it themselves with
	// filepath.Rel against the results.json directory. Empty when
	// `waza run --snapshot` was not used. Added in schema version 1.2 as
	// an additive field (see issue #367).
	SnapshotPath            string                   `json:"snapshot_path,omitempty"`
	Evidence                *EvidenceManifest        `json:"evidence,omitempty"`
	RequirementExplanations []RequirementExplanation `json:"requirement_explanations,omitempty"`
}

// CheckpointOutcome captures the results of a single TestCase.Checkpoint that
// ran during a multi-turn run. It mirrors the shape of the final-grader
// validations map so dashboards can present per-turn pass/fail uniformly.
type CheckpointOutcome struct {
	// AfterTurn echoes Checkpoint.AfterTurn so consumers can sort/group.
	AfterTurn int `json:"after_turn"`
	// Status is StatusPassed when every grader in this checkpoint passed,
	// StatusFailed when at least one grader failed.
	Status Status `json:"status"`
	// Validations maps grader identifier to result, identical to
	// RunResult.Validations.
	Validations map[string]GraderResults `json:"validations"`
	// PartialValidations holds checkpoint grader results that completed before
	// a later checkpoint grader errored. It is set only when Status is
	// StatusError, is never scored, and Validations then carries only the
	// synthetic _checkpoint_error entry. Optional additive field (#1114).
	PartialValidations map[string]GraderResults `json:"partial_validations,omitempty"`
	// Stopped is true when this checkpoint had `on_failure: stop` and at
	// least one grader failed, terminating the multi-turn loop after this
	// turn.
	Stopped bool `json:"stopped,omitempty"`
}

// FailureArtifacts captures diagnostic information when a run fails
type FailureArtifacts struct {
	StdErr        string            `json:"stderr,omitempty"`
	StdOut        string            `json:"stdout,omitempty"`
	ExitCode      int               `json:"exit_code,omitempty"`
	FailedGraders []string          `json:"failed_graders,omitempty"`
	ErrorPatterns []string          `json:"error_patterns,omitempty"`
	TriageSummary string            `json:"triage_summary,omitempty"`
	CapturedAt    time.Time         `json:"captured_at"`
	Context       map[string]string `json:"context,omitempty"`
}

type GraderResults struct {
	Name       string         `json:"identifier"`
	Type       GraderKind     `json:"type"`
	Score      float64        `json:"score"`
	Weight     float64        `json:"weight"`
	Passed     bool           `json:"passed"`
	Feedback   string         `json:"feedback"`
	Details    map[string]any `json:"details,omitempty"`
	DurationMs int64          `json:"duration_ms"`
}

type SessionDigest struct {
	ToolCallCount int         `json:"tool_call_count"`
	ToolsUsed     []string    `json:"tools_used"`
	ToolCalls     []ToolCall  `json:"tool_calls,omitempty"`
	Errors        []string    `json:"errors"`
	Usage         *UsageStats `json:"usage,omitempty"`
	SessionID     string      `json:"session_id,omitempty"`

	// ToolPolicyMode is the effective .agent.md `tools:` runtime policy
	// applied to this session: "unrestricted", "deny_all", or "allow_list".
	// Empty when no .agent.md tool policy was resolved for the run.
	ToolPolicyMode string `json:"tool_policy_mode,omitempty"`
	// ToolPolicyDenials records every tool-execution attempt denied by an
	// active tool policy across all turns of this session (initial,
	// follow-up, and responder-driven alike).
	ToolPolicyDenials []ToolPolicyDenial `json:"tool_policy_denials,omitempty"`
}

// ToolPolicyDenial records a single tool-execution attempt denied by an
// active .agent.md `tools:` runtime policy. Mirrors
// internal/execution.ToolPolicyDenial for serialization in results.json.
type ToolPolicyDenial struct {
	Tool   string `json:"tool"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

const (
	// UsageProviderCustom indicates request counters came from a BYOK/custom provider.
	UsageProviderCustom = "custom"

	// UsageProviderMixed indicates aggregate usage spans different provider routes.
	UsageProviderMixed = "mixed"
)

// UsageStats holds token and premium request usage data from a Copilot SDK session.
//
// Provider is empty for the default Copilot MaaS path. When it is "custom",
// PremiumRequests should be read as custom-provider request count rather than
// GitHub Copilot premium billing. ProviderHost may contain a sanitized host
// from the custom provider base URL; it intentionally omits scheme, path, query,
// and credentials.
type UsageStats struct {
	Turns            int     `json:"turns"`
	InputTokens      int     `json:"input_tokens"`
	OutputTokens     int     `json:"output_tokens"`
	CacheReadTokens  int     `json:"cache_read_tokens"`
	CacheWriteTokens int     `json:"cache_write_tokens"`
	PremiumRequests  float64 `json:"premium_requests"`
	// AICredits is the final GitHub Copilot AI-credit total reported by the
	// Copilot SDK for the session (nano-AI units converted with
	// [AICreditsFromNanoAIU]). It is nil when the SDK or bundled runtime did not
	// report a final credit total — for example artifacts produced by older
	// runtimes, or custom providers — and consumers must render that as an
	// explicit unavailable state rather than a computed estimate.
	AICredits    *float64              `json:"ai_credits,omitempty"`
	Provider     string                `json:"provider,omitempty"`
	ProviderHost string                `json:"provider_host,omitempty"`
	ModelMetrics map[string]ModelUsage `json:"model_metrics,omitempty"`
}

// NanoAIUPerCredit is the number of nano-AI units in one GitHub Copilot AI credit.
const NanoAIUPerCredit = 1e9

// AICreditsFromNanoAIU converts a nano-AI-unit total reported by the Copilot SDK
// into AI credits.
func AICreditsFromNanoAIU(nanoAIU float64) float64 {
	return nanoAIU / NanoAIUPerCredit
}

// IsZero returns true if no usage data has been recorded.
func (u *UsageStats) IsZero() bool {
	return u.InputTokens == 0 && u.OutputTokens == 0 &&
		u.CacheReadTokens == 0 && u.CacheWriteTokens == 0 &&
		u.PremiumRequests == 0 && u.Turns == 0 && u.AICredits == nil
}

// ModelUsage holds per-model token and request usage.
type ModelUsage struct {
	InputTokens      int     `json:"input_tokens"`
	OutputTokens     int     `json:"output_tokens"`
	CacheReadTokens  int     `json:"cache_read_tokens"`
	CacheWriteTokens int     `json:"cache_write_tokens"`
	RequestCount     float64 `json:"request_count"`
	RequestCost      float64 `json:"request_cost"`
	// AICredits is the final AI-credit total the Copilot SDK attributed to this
	// model, or nil when the SDK did not report one.
	AICredits *float64 `json:"ai_credits,omitempty"`
}

// AggregateUsageStats sums usage across multiple UsageStats (e.g. across runs).
// Provider metadata is preserved when all aggregated stats share the same route.
// If usage spans multiple provider routes, Provider is set to "mixed" so
// consumers avoid labeling the aggregate as purely Copilot premium or BYOK.
func AggregateUsageStats(stats []*UsageStats) *UsageStats {
	agg := &UsageStats{
		ModelMetrics: make(map[string]ModelUsage),
	}
	var provider string
	var providerHost string
	providerSet := false
	providerConsistent := true
	creditsComplete := len(stats) > 0
	modelAttributionComplete := true
	modelCreditsMissing := make(map[string]bool)
	for _, s := range stats {
		if s == nil {
			creditsComplete = false
			modelAttributionComplete = false
			continue
		}
		if len(s.ModelMetrics) == 0 {
			modelAttributionComplete = false
		}
		if !providerSet {
			provider = s.Provider
			providerHost = s.ProviderHost
			providerSet = true
		} else if provider != s.Provider || providerHost != s.ProviderHost {
			providerConsistent = false
		}
		agg.Turns += s.Turns
		agg.InputTokens += s.InputTokens
		agg.OutputTokens += s.OutputTokens
		agg.CacheReadTokens += s.CacheReadTokens
		agg.CacheWriteTokens += s.CacheWriteTokens
		agg.PremiumRequests += s.PremiumRequests
		if s.AICredits != nil {
			total := *s.AICredits
			if agg.AICredits != nil {
				total += *agg.AICredits
			}
			agg.AICredits = &total
		} else {
			creditsComplete = false
		}
		for model, mu := range s.ModelMetrics {
			existing := agg.ModelMetrics[model]
			existing.InputTokens += mu.InputTokens
			existing.OutputTokens += mu.OutputTokens
			existing.CacheReadTokens += mu.CacheReadTokens
			existing.CacheWriteTokens += mu.CacheWriteTokens
			existing.RequestCount += mu.RequestCount
			existing.RequestCost += mu.RequestCost
			if mu.AICredits != nil {
				total := *mu.AICredits
				if existing.AICredits != nil {
					total += *existing.AICredits
				}
				existing.AICredits = &total
			} else {
				modelCreditsMissing[model] = true
			}
			agg.ModelMetrics[model] = existing
		}
	}
	if !creditsComplete {
		agg.AICredits = nil
	}
	for model, mu := range agg.ModelMetrics {
		if modelCreditsMissing[model] || !modelAttributionComplete {
			mu.AICredits = nil
			agg.ModelMetrics[model] = mu
		}
	}
	if agg.IsZero() && len(agg.ModelMetrics) == 0 {
		return nil
	}
	if providerConsistent {
		agg.Provider = provider
		agg.ProviderHost = providerHost
	} else {
		agg.Provider = UsageProviderMixed
	}
	return agg
}

type TestStats struct {
	weightedScoreDecoded  bool
	weightedScoreRecorded bool

	PassRate         float64 `json:"pass_rate"`
	FlakinessPercent float64 `json:"flakiness_percent"`
	PassedRuns       int     `json:"passed_runs"`
	FailedRuns       int     `json:"failed_runs"`
	ErrorRuns        int     `json:"error_runs"`
	TotalRuns        int     `json:"total_runs"`
	AvgScore         float64 `json:"avg_score"`
	AvgWeightedScore float64 `json:"avg_weighted_score"`
	MinScore         float64 `json:"min_score"`
	MaxScore         float64 `json:"max_score"`
	StdDevScore      float64 `json:"std_dev_score"`
	ScoreVariance    float64 `json:"score_variance"`
	CI95Lo           float64 `json:"ci95_lo"`
	CI95Hi           float64 `json:"ci95_hi"`
	Flaky            bool    `json:"flaky"`
	AvgDurationMs    int64   `json:"avg_duration_ms"`

	// Bootstrap confidence interval over weighted scores (populated when trials > 1)
	BootstrapCI *statistics.ConfidenceInterval `json:"bootstrap_ci,omitempty"`
	// Wilson 95% interval on PassRate over this task's trials (populated when trials > 1)
	PassRateCI *statistics.ConfidenceInterval `json:"pass_rate_ci,omitempty"`

	// Deprecated: no longer populated. It tested whether a CI on the task's own
	// 0–1 score excluded zero, which compares an absolute score with zero instead
	// of testing a difference, so it was not a significance test. Kept so older
	// results files load without unknown-field warnings.
	IsSignificant *bool `json:"is_significant,omitempty"`
}

// HasAvgWeightedScore reports whether decoded task statistics recorded a score.
func (s TestStats) HasAvgWeightedScore() bool {
	return !s.weightedScoreDecoded || s.weightedScoreRecorded
}

// EffectiveScore is AvgWeightedScore when recorded (HasAvgWeightedScore),
// otherwise AvgScore for legacy artifacts; see OutcomeDigest.EffectiveScore.
func (s TestStats) EffectiveScore() float64 {
	if s.HasAvgWeightedScore() {
		return s.AvgWeightedScore
	}
	return s.AvgScore
}

// ScoreBasis names the score family one cross-artifact comparison uses.
type ScoreBasis string

const (
	ScoreBasisWeighted   ScoreBasis = "weighted"
	ScoreBasisUnweighted ScoreBasis = "unweighted"
)

// CommonScoreBasis is weighted only when every outcome records weighted_score
// and every task with stats records avg_weighted_score, so one comparison never
// mixes weighted and unweighted values.
func CommonScoreBasis(outcomes ...*EvaluationOutcome) ScoreBasis {
	for _, o := range outcomes {
		if o == nil {
			continue
		}
		if !o.Digest.HasWeightedScore() {
			return ScoreBasisUnweighted
		}
		for _, t := range o.TestOutcomes {
			if t.Stats != nil && !t.Stats.HasAvgWeightedScore() {
				return ScoreBasisUnweighted
			}
		}
	}
	return ScoreBasisWeighted
}

// ScoreOn returns the digest score on basis.
func (d OutcomeDigest) ScoreOn(basis ScoreBasis) float64 {
	if basis == ScoreBasisWeighted {
		return d.EffectiveScore()
	}
	return d.AggregateScore
}

// ScoreOn returns the task score on basis.
func (s TestStats) ScoreOn(basis ScoreBasis) float64 {
	if basis == ScoreBasisWeighted {
		return s.EffectiveScore()
	}
	return s.AvgScore
}

// ScoreSpread is the minimum, maximum and population standard deviation of
// a set of scores.
type ScoreSpread struct {
	Min, Max, StdDev float64
}

func spreadOf(scores []float64) ScoreSpread {
	spread := ScoreSpread{Min: scores[0], Max: scores[0], StdDev: ComputeStdDev(scores)}
	for _, s := range scores[1:] {
		spread.Min = min(spread.Min, s)
		spread.Max = max(spread.Max, s)
	}
	return spread
}

// EffectiveScoreSpread is the spread of the task's run scores on the basis of
// Stats.EffectiveScore. Persisted min/max/std are unweighted, so a weighted
// spread is recomputed from the runs and is unavailable unless every recorded
// run (total_runs) is present.
func (t *TestOutcome) EffectiveScoreSpread() (ScoreSpread, bool) {
	if t.Stats == nil {
		return ScoreSpread{}, false
	}
	if !t.Stats.HasAvgWeightedScore() {
		return ScoreSpread{t.Stats.MinScore, t.Stats.MaxScore, t.Stats.StdDevScore}, true
	}
	if len(t.Runs) == 0 || len(t.Runs) != t.Stats.TotalRuns {
		return ScoreSpread{}, false
	}
	scores := make([]float64, len(t.Runs))
	for i := range t.Runs {
		scores[i] = t.Runs[i].ComputeWeightedRunScore()
	}
	return spreadOf(scores), true
}

// weightedTaskScore is the task's weighted mean score: the recorded
// avg_weighted_score, or the mean weighted run score of a legacy task without
// stats. scored is false for a task with neither stats nor runs; ok is false
// when stats lack a recorded weighted mean.
func (t *TestOutcome) weightedTaskScore() (score float64, scored, ok bool) {
	if t.Stats != nil {
		return t.Stats.AvgWeightedScore, true, t.Stats.HasAvgWeightedScore()
	}
	if len(t.Runs) == 0 {
		return 0, false, true
	}
	for i := range t.Runs {
		score += t.Runs[i].ComputeWeightedRunScore()
	}
	return score / float64(len(t.Runs)), true, true
}

// EffectiveScoreSpread is the spread of per-task effective scores, counting
// tasks without a score as 0 like the persisted digest spread. A weighted
// spread is unavailable unless every recorded task (total_tests) is present
// and each task's stats record a weighted mean.
func (o *EvaluationOutcome) EffectiveScoreSpread() (ScoreSpread, bool) {
	if !o.Digest.HasWeightedScore() {
		return ScoreSpread{o.Digest.MinScore, o.Digest.MaxScore, o.Digest.StdDev}, true
	}
	if len(o.TestOutcomes) == 0 || len(o.TestOutcomes) != o.Digest.TotalTests {
		return ScoreSpread{}, false
	}
	scores := make([]float64, len(o.TestOutcomes))
	for i := range o.TestOutcomes {
		score, _, ok := o.TestOutcomes[i].weightedTaskScore()
		if !ok {
			return ScoreSpread{}, false
		}
		scores[i] = score
	}
	return spreadOf(scores), true
}

// EffectiveGroupScores maps each digest group to the mean effective score of
// its scored tasks, computed in one pass like the persisted (unweighted)
// groups[].avg_score. A group is absent unless all of its recorded tasks
// (total) are present and their stats record weighted means.
func (o *EvaluationOutcome) EffectiveGroupScores() map[string]float64 {
	scores := make(map[string]float64, len(o.Digest.Groups))
	if !o.Digest.HasWeightedScore() {
		for _, g := range o.Digest.Groups {
			scores[g.Name] = g.AvgScore
		}
		return scores
	}
	type groupTotal struct {
		sum          float64
		tasks, count int
		unavailable  bool
	}
	totals := make(map[string]*groupTotal, len(o.Digest.Groups))
	for i := range o.TestOutcomes {
		to := &o.TestOutcomes[i]
		total := totals[to.Group]
		if total == nil {
			total = &groupTotal{}
			totals[to.Group] = total
		}
		score, scored, ok := to.weightedTaskScore()
		total.tasks++
		total.unavailable = total.unavailable || !ok
		if scored {
			total.sum += score
			total.count++
		}
	}
	for _, g := range o.Digest.Groups {
		total := totals[g.Name]
		if total == nil || total.unavailable || total.tasks != g.Total {
			continue
		}
		score := 0.0
		if total.count > 0 {
			score = total.sum / float64(total.count)
		}
		scores[g.Name] = score
	}
	return scores
}

func (s TestStats) MarshalJSON() ([]byte, error) {
	type alias TestStats
	var score *float64
	if s.HasAvgWeightedScore() {
		score = &s.AvgWeightedScore
	}
	return json.Marshal(struct {
		alias
		AvgWeightedScore *float64 `json:"avg_weighted_score,omitempty"`
	}{alias(s), score})
}

// StatisticalSummary holds aggregate statistical data for the digest when trials > 1.
type StatisticalSummary struct {
	BootstrapCI *statistics.ConfidenceInterval `json:"bootstrap_ci,omitempty"`
	// Wilson 95% interval on SuccessRate, counting each task as one sample.
	SuccessRateCI *statistics.ConfidenceInterval `json:"success_rate_ci,omitempty"`
	// PassHatK[k-1] is the τ-bench pass^k: the chance that k fresh trials of a
	// task all pass, averaged over tasks. k runs up to the fewest trials of any task.
	PassHatK []float64 `json:"pass_hat_k,omitempty"`
	// PassAtK[k-1] is the Chen et al. pass@k: the chance that at least one of k
	// fresh trials of a task passes, averaged over tasks. Same range as PassHatK.
	PassAtK        []float64 `json:"pass_at_k,omitempty"`
	NormalizedGain *float64  `json:"normalized_gain,omitempty"`

	// Deprecated: no longer populated (see TestStats.IsSignificant). A pointer
	// so older artifacts round-trip a stored false.
	IsSignificant *bool `json:"is_significant,omitempty"`
}

// SkillImpactMetric represents A/B comparison for a single task
type SkillImpactMetric struct {
	PassRateWithSkills float64         `json:"pass_rate_with_skills"`
	PassRateBaseline   float64         `json:"pass_rate_baseline"`
	Delta              float64         `json:"delta"`
	PercentChange      float64         `json:"percent_change"`
	Pairwise           *PairwiseResult `json:"pairwise,omitempty"`
	// PairwiseSummary aggregates the observed pairwise judgments for the task.
	// Absent when the task has no pairwise prompt graders or no judgments.
	PairwiseSummary *PairwiseSummary `json:"pairwise_summary,omitempty"`
	// Trials pairs run N of each arm. Absent in results written before #1169.
	Trials *SkillImpactTrials `json:"trials,omitempty"`
}

// Skill-impact pair states. Only complete pairs contribute quality evidence.
const (
	PairComplete   = "complete"
	PairIncomplete = "incomplete"
	PairError      = "error"
	PairMismatched = "mismatched"
)

// SkillImpactTrials holds a task's paired trials and their summary.
type SkillImpactTrials struct {
	Pairs   []SkillImpactPair       `json:"pairs"`
	Summary SkillImpactTrialSummary `json:"summary"`
}

// SkillImpactPair is keyed by task test_id and run_number; evidence stays in runs.
type SkillImpactPair struct {
	RunNumber       int          `json:"run_number"`
	State           string       `json:"state"`
	Reason          string       `json:"reason,omitempty"`
	CandidateStatus Status       `json:"candidate_status,omitempty"`
	BaselineStatus  Status       `json:"baseline_status,omitempty"`
	Quality         *PairQuality `json:"quality,omitempty"`
	// Efficiency compares actor-session measurements of a complete pair (#1170).
	Efficiency *PairEfficiency `json:"efficiency,omitempty"`
}

// PairEfficiency holds comparable measures and why each other measure is unavailable.
type PairEfficiency struct {
	Measures    map[string]MeasureDelta `json:"measures,omitempty"`
	Unavailable map[string]string       `json:"unavailable,omitempty"`
}

// MeasureDelta omits RelativeDelta when the baseline value is zero.
type MeasureDelta struct {
	Candidate     float64  `json:"candidate"`
	Baseline      float64  `json:"baseline"`
	Delta         float64  `json:"delta"`
	RelativeDelta *float64 `json:"relative_delta,omitempty"`
}

// PairQuality is a complete pair's pass/fail contrast and weighted-score delta.
type PairQuality struct {
	Outcome        string  `json:"outcome"`
	CandidateScore float64 `json:"candidate_score"`
	BaselineScore  float64 `json:"baseline_score"`
	ScoreDelta     float64 `json:"score_delta"`
}

// SkillImpactTrialSummary counts pairs; absent quality is never reported as zero.
type SkillImpactTrialSummary struct {
	Tasks              int                   `json:"tasks,omitempty"`
	PlannedPairs       int                   `json:"planned_pairs"`
	CompletePairs      int                   `json:"complete_pairs"`
	IncompletePairs    int                   `json:"incomplete_pairs"`
	ErrorPairs         int                   `json:"error_pairs"`
	MismatchedPairs    int                   `json:"mismatched_pairs"`
	Quality            *PairedQualitySummary `json:"quality,omitempty"`
	QualityUnavailable string                `json:"quality_unavailable,omitempty"`
	// Efficiency summarizes complete pairs' efficiency deltas (#1170).
	Efficiency *PairedEfficiencySummary `json:"efficiency,omitempty"`
}

// PairedEfficiencySummary lists measures that no pair could compare in Unavailable.
type PairedEfficiencySummary struct {
	Measures    map[string]PairedMeasureSummary `json:"measures,omitempty"`
	Unavailable []string                        `json:"unavailable,omitempty"`
}

// PairedMeasureSummary is descriptive; DeltaStdDev is omitted below two samples
// and RelativeMeanDelta when the baseline mean is zero.
type PairedMeasureSummary struct {
	Unit              string   `json:"unit"`
	Source            string   `json:"source"`
	Pairs             int      `json:"pairs"`
	Unavailable       int      `json:"unavailable"`
	CandidateMean     float64  `json:"candidate_mean"`
	BaselineMean      float64  `json:"baseline_mean"`
	MeanDelta         float64  `json:"mean_delta"`
	DeltaStdDev       *float64 `json:"delta_std_dev,omitempty"`
	RelativeMeanDelta *float64 `json:"relative_mean_delta,omitempty"`
}

// PairedQualitySummary is descriptive; the sample SD is omitted below two samples.
type PairedQualitySummary struct {
	Wins              int      `json:"wins"`
	Ties              int      `json:"ties"`
	Losses            int      `json:"losses"`
	CandidatePassRate float64  `json:"candidate_pass_rate"`
	BaselinePassRate  float64  `json:"baseline_pass_rate"`
	MeanScoreDelta    float64  `json:"mean_score_delta"`
	ScoreDeltaStdDev  *float64 `json:"score_delta_std_dev,omitempty"`
	LowSample         bool     `json:"low_sample"`
}

// PairwiseSummary counts the relative verdicts of pairwise prompt graders
// across a task's runs. Preference is (skill_wins - baseline_wins) / judgments.
type PairwiseSummary struct {
	SkillWins    int     `json:"skill_wins"`
	Ties         int     `json:"ties"`
	BaselineWins int     `json:"baseline_wins"`
	Inconsistent int     `json:"inconsistent"`
	Judgments    int     `json:"judgments"`
	Preference   float64 `json:"preference"`
}

// BaselineImpactSummary is the overall verdict of a baseline comparison.
type BaselineImpactSummary struct {
	// Score is positive when skills improved results, zero when neutral, and
	// negative when skills regressed results.
	Score float64
	// Pairwise reports whether relative pairwise judgments determined Score.
	Pairwise     bool
	SkillWins    int
	Ties         int
	BaselineWins int
	Inconsistent int
}

// BaselineImpact computes the overall baseline-comparison verdict. Without
// pairwise judgments it is the success-rate difference between the runs. With
// pairwise judgments, absolute pass rates are not comparable (the baseline pass
// cannot evaluate relative graders), so the score is the mean per-task signal:
// the pairwise preference for judged tasks and the pass-rate delta otherwise.
func BaselineImpact(withSkills, baseline *EvaluationOutcome) BaselineImpactSummary {
	var summary BaselineImpactSummary
	if withSkills == nil || baseline == nil {
		return summary
	}
	var total float64
	var tasks int
	for i := range withSkills.TestOutcomes {
		impact := withSkills.TestOutcomes[i].SkillImpact
		if impact == nil {
			continue
		}
		tasks++
		if p := impact.PairwiseSummary; p != nil && (p.Judgments > 0 || p.Inconsistent > 0) {
			summary.Pairwise = true
			summary.SkillWins += p.SkillWins
			summary.Ties += p.Ties
			summary.BaselineWins += p.BaselineWins
			summary.Inconsistent += p.Inconsistent
			if p.Judgments > 0 {
				total += p.Preference
			}
			continue
		}
		total += impact.Delta
	}
	if !summary.Pairwise {
		summary.Score = withSkills.Digest.SuccessRate - baseline.Digest.SuccessRate
		return summary
	}
	summary.Score = total / float64(tasks)
	return summary
}

// PairwiseResult captures the outcome of a pairwise LLM judge comparison.
type PairwiseResult struct {
	Winner             string `json:"winner"`    // "baseline", "skill", "tie", or "inconsistent"
	Magnitude          string `json:"magnitude"` // "much-better", "slightly-better", "equal", etc.
	Reasoning          string `json:"reasoning"`
	PositionConsistent bool   `json:"position_consistent"` // true if result held after position swap
}

// ComputeRunScore calculates the average score across all validations (unweighted, for backward compat)
func (r *RunResult) ComputeRunScore() float64 {
	if len(r.Validations) == 0 {
		return 0.0
	}
	total := 0.0
	for _, v := range r.Validations {
		total += v.Score
	}
	return total / float64(len(r.Validations))
}

// ComputeWeightedRunScore calculates the weighted composite score (0.0–1.0)
// using each grader's Weight field. If all weights are zero, falls back to simple average.
func (r *RunResult) ComputeWeightedRunScore() float64 {
	if len(r.Validations) == 0 {
		return 0.0
	}
	totalWeight := 0.0
	weightedSum := 0.0
	for _, v := range r.Validations {
		w := v.Weight
		if w <= 0 {
			w = 1.0
		}
		weightedSum += v.Score * w
		totalWeight += w
	}
	if totalWeight == 0 {
		return 0.0
	}
	return weightedSum / totalWeight
}

// AllValidationsPassed checks if all validations passed
func (r *RunResult) AllValidationsPassed() bool {
	for _, v := range r.Validations {
		if !v.Passed {
			return false
		}
	}
	return true
}

// ComputeStdDev returns the population standard deviation for a slice of float64 values.
func ComputeStdDev(values []float64) float64 {
	n := len(values)
	if n == 0 {
		return 0.0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	mean := sum / float64(n)
	variance := 0.0
	for _, v := range values {
		diff := v - mean
		variance += diff * diff
	}
	return math.Sqrt(variance / float64(n))
}
