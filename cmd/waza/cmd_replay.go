package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/snapshot"
	"github.com/spf13/cobra"
)

func newReplayCommand() *cobra.Command {
	var (
		mode      string
		bisectArg string
		jsonOut   bool
		strict    bool
	)
	cmd := &cobra.Command{
		Use:   "replay <snapshot.json>",
		Short: "Check a snapshot's offline consistency or compare two snapshots",
		Long: `Check the internal consistency of a task snapshot or compare its
captured tool_events tape with another snapshot. This does not reconstruct
workspace files, re-run graders, verify external state, or execute an agent.

Modes:
  model-replay  (default) Check event sequencing and stored grader
                score/pass consistency without contacting the engine; exits 0 when the
                snapshot is internally consistent.
  live          Unsupported; returns exit code 2.
                No live replay behavior or delivery date is promised.

Bisect:
  --bisect <other.json> compares only ordered tool names and arguments,
  including the number of calls. It reports the first divergent turn (or
  event position when turn boundaries are not tracked). With --json, match
  refers only to that comparison (comparison_scope: tool_names_and_arguments).

Exit codes:
  0  ordered tool names and arguments match / replay succeeded
  1  divergence detected (details in the summary or --json output)
  2  load / parse / snapshot IO / JSON output / unsupported or unknown mode error`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			snapPath := args[0]
			snap, err := snapshot.LoadSnapshotFile(snapPath)
			if err != nil {
				return exitErr(2, err)
			}

			if bisectArg != "" {
				other, err := snapshot.LoadSnapshotFile(bisectArg)
				if err != nil {
					return exitErr(2, err)
				}
				turn, result := snapshot.Bisect(snap, other)
				result.BaselinePath = snapPath
				result.ReplayedPath = bisectArg
				return renderBisectResult(cmd, result, jsonOut, turn)
			}

			switch snapshot.Mode(strings.ToLower(mode)) {
			case "", snapshot.ModeModelReplay:
				return runModelReplay(cmd, snap, snapPath, jsonOut, strict)
			case snapshot.ModeLive:
				return exitErr(2, fmt.Errorf("live mode is unsupported; use --mode model-replay"))
			default:
				return exitErr(2, fmt.Errorf("unknown --mode %q (expected model-replay or live)", mode))
			}
		},
	}
	cmd.Flags().StringVar(&mode, "mode", string(snapshot.ModeModelReplay), "Replay mode: model-replay (default) or live (unsupported; exits 2)")
	cmd.Flags().StringVar(&bisectArg, "bisect", "", "Path to a second snapshot whose ordered tool calls will be compared")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit machine-readable JSON to stdout instead of a human summary")
	cmd.Flags().BoolVar(&strict, "strict", true, "In model-replay mode, also re-check final status and grader outcomes")
	return cmd
}

// runModelReplay re-checks the snapshot's grader results without re-running
// the engine. It compares the snapshot's stored validations against the
// tool_events tape to surface internal inconsistencies (e.g. a snapshot
// claims a tool_calls grader passed but no matching tool_event exists).
func runModelReplay(cmd *cobra.Command, snap *snapshot.Snapshot, source string, jsonOut, strict bool) error {
	report := buildModelReplayReport(snap, strict)
	report.SourcePath = source
	if jsonOut {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return exitErr(2, err)
		}
	} else {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), renderModelReplayHuman(report))
	}
	if !report.Pass {
		return verdictErr(fmt.Errorf("replay diverged: %d issue(s)", len(report.Issues)))
	}
	return nil
}

func renderBisectResult(cmd *cobra.Command, result snapshot.CompareResult, jsonOut bool, firstDivergentTurn int) error {
	if jsonOut {
		payload := struct {
			snapshot.CompareResult
			ComparisonScope    string `json:"comparison_scope"`
			FirstDivergentTurn int    `json:"first_divergent_turn,omitempty"`
		}{
			CompareResult:      result,
			ComparisonScope:    "tool_names_and_arguments",
			FirstDivergentTurn: firstDivergentTurn,
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(payload); err != nil {
			return exitErr(2, err)
		}
	} else {
		var sb strings.Builder
		if result.Match {
			fmt.Fprintln(&sb, "OK ordered tool names and arguments match")
		} else {
			fmt.Fprintln(&sb, "DIVERGENCE in ordered tool names and arguments")
			if firstDivergentTurn > 0 {
				fmt.Fprintf(&sb, "first divergent turn: %d\n", firstDivergentTurn)
			}
			fmt.Fprintln(&sb, snapshot.SummariseDivergences(result))
		}
		_, _ = fmt.Fprint(cmd.OutOrStdout(), sb.String())
	}
	if !result.Match {
		return verdictErr(fmt.Errorf("ordered tool names and arguments diverge"))
	}
	return nil
}

// ModelReplayReport is the JSON/console payload for a model-replay run.
type ModelReplayReport struct {
	SourcePath string             `json:"source"`
	Mode       snapshot.Mode      `json:"mode"`
	Pass       bool               `json:"pass"`
	Status     string             `json:"status"`
	Issues     []ModelReplayIssue `json:"issues,omitempty"`
	ToolEvents int                `json:"tool_events"`
	Graders    int                `json:"graders"`
}

// ModelReplayIssue describes a single inconsistency found by model-replay.
type ModelReplayIssue struct {
	Kind    string `json:"kind"`
	Grader  string `json:"grader,omitempty"`
	Message string `json:"message"`
}

func buildModelReplayReport(snap *snapshot.Snapshot, strict bool) ModelReplayReport {
	r := ModelReplayReport{
		Mode:       snapshot.ModeModelReplay,
		Status:     string(snap.Result.Status),
		ToolEvents: len(snap.ToolEvents),
		Graders:    len(snap.Result.Validations),
		Pass:       true,
	}

	for _, issue := range modelReplaySequenceIssues(snap.ToolEvents) {
		r.Pass = false
		r.Issues = append(r.Issues, issue)
	}

	// Use only explicitly recorded final-validation fields. Do not infer
	// missing outcomes or compare operationally incomplete statuses.
	if strict {
		names := make([]string, 0, len(snap.Result.Validations))
		for name := range snap.Result.Validations {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			g := snap.Result.Validations[name]
			recordedPassed, hasRecordedPass := snap.RecordedValidationPass(name)
			recordedScore, hasRecordedScore := snap.RecordedValidationScore(name)
			if recordedPassed && hasRecordedPass && hasRecordedScore && g.Weight > 0 && recordedScore == 0 {
				r.Pass = false
				r.Issues = append(r.Issues, ModelReplayIssue{
					Kind:    "validation_inconsistency",
					Grader:  name,
					Message: "grader claims passed=true but score is 0",
				})
			}
			if snap.Result.Status == models.StatusPassed && hasRecordedPass && !recordedPassed {
				r.Pass = false
				r.Issues = append(r.Issues, ModelReplayIssue{
					Kind:    "status_inconsistency",
					Grader:  name,
					Message: "result status is passed but the recorded final validation failed",
				})
			}
		}
		if snap.Result.Status == models.StatusPassed {
			for _, checkpoint := range snap.Checkpoints {
				if checkpoint.Status != models.StatusFailed && checkpoint.Status != models.StatusError {
					continue
				}
				r.Pass = false
				r.Issues = append(r.Issues, ModelReplayIssue{
					Kind:    "status_inconsistency",
					Message: fmt.Sprintf("result status is passed but checkpoint after turn %d has status %q", checkpoint.AfterTurn, checkpoint.Status),
				})
			}
		}
	}

	return r
}

func modelReplaySequenceIssues(events []models.ToolEvent) []ModelReplayIssue {
	seen := make(map[int]int, len(events))
	issues := make([]ModelReplayIssue, 0)
	firstOutOfOrder := true
	previous := 0
	for i, event := range events {
		position := i + 1
		if firstPosition, ok := seen[event.Sequence]; ok {
			issues = append(issues, ModelReplayIssue{
				Kind:    "sequence_duplicate",
				Message: fmt.Sprintf("tool_events.sequence %d repeats at positions %d and %d", event.Sequence, firstPosition, position),
			})
		} else {
			seen[event.Sequence] = position
		}
		if i > 0 && event.Sequence < previous && firstOutOfOrder {
			issues = append(issues, ModelReplayIssue{
				Kind:    "sequence_order",
				Message: fmt.Sprintf("tool_events.sequence decreases at position %d (saw %d after %d)", position, event.Sequence, previous),
			})
			firstOutOfOrder = false
		}
		previous = event.Sequence
	}

	missing := 0
	firstMissing := 0
	for sequence := 1; sequence <= len(events); sequence++ {
		if _, ok := seen[sequence]; !ok {
			missing++
			if firstMissing == 0 {
				firstMissing = sequence
			}
		}
	}
	if missing > 0 {
		issues = append(issues, ModelReplayIssue{
			Kind:    "sequence_gap",
			Message: fmt.Sprintf("tool_events.sequence is missing %d expected value(s), starting with %d", missing, firstMissing),
		})
	}
	return issues
}

func renderModelReplayHuman(r ModelReplayReport) string {
	var sb strings.Builder
	if r.Pass {
		fmt.Fprintf(&sb, "OK model-replay: %s (%d tool_events, %d graders)\n", r.Status, r.ToolEvents, r.Graders)
	} else {
		fmt.Fprintf(&sb, "FAIL model-replay: %d issue(s)\n", len(r.Issues))
		for _, iss := range r.Issues {
			grader := iss.Grader
			if grader != "" {
				grader = " [" + grader + "]"
			}
			fmt.Fprintf(&sb, "  - %s%s: %s\n", iss.Kind, grader, iss.Message)
		}
	}
	if r.SourcePath != "" {
		fmt.Fprintf(&sb, "  source: %s\n", filepath.Clean(r.SourcePath))
	}
	return sb.String()
}

// exitErr wraps an error so the cobra wrapper exits with the requested
// code. main.go's run loop honors ExitCodeError and prints its message.
func exitErr(code int, err error) error {
	if err == nil {
		err = fmt.Errorf("exit %d", code)
	}
	return &ExitCodeError{Code: code, Err: err}
}

// verdictErr exits 1 for a completed divergence, which is not an error.
func verdictErr(err error) error {
	return &ExitCodeError{Code: 1, Err: err, Verdict: true}
}
