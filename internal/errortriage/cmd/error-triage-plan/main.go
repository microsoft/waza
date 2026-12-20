// Command error-triage-plan prints the triage plan for a snapshot file and a
// `gh issue list` file without network access, before any agent or token runs.
// With -decision it prints the publisher's verdict on a gh-aw agent output
// file instead: the recomputed proposal to file, or why none is filed.
package main

import (
	"cmp"
	jsonv2 "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/microsoft/waza/internal/errortriage"
	"github.com/microsoft/waza/internal/rootedfile"
)

var (
	errUsage      = errors.New("usage: error-triage-plan -snapshot FILE -issues FILE [-decision FILE]")
	errNotRegular = errors.New("not a regular file")
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error-triage-plan:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("error-triage-plan", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	snapshotPath := flags.String("snapshot", "", "")
	issuesPath := flags.String("issues", "", "")
	decisionPath := flags.String("decision", "", "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *snapshotPath == "" || *issuesPath == "" {
		return errUsage
	}
	// An explicitly empty -decision asks for a verdict, not the plan.
	decides := false
	flags.Visit(func(f *flag.Flag) { decides = decides || f.Name == "decision" })
	if decides && *decisionPath == "" {
		return errUsage
	}
	plan, err := buildPlan(*snapshotPath, *issuesPath)
	if err != nil {
		return err
	}
	out, err := errortriage.MarshalPlan(plan)
	if err == nil && decides {
		out, err = decide(plan, *decisionPath)
	}
	if err != nil {
		return err
	}
	_, err = stdout.Write(out)
	return err
}

func buildPlan(snapshotPath, issuesPath string) (errortriage.Plan, error) {
	body, err := readBounded(snapshotPath, errortriage.MaxSnapshotBytes)
	if err != nil {
		return errortriage.Plan{}, fmt.Errorf("reading snapshot: %w", err)
	}
	snapshot, err := errortriage.ParseSnapshot(body)
	if err != nil {
		return errortriage.Plan{}, err
	}
	if body, err = readBounded(issuesPath, errortriage.MaxIssueIndexBytes); err != nil {
		return errortriage.Plan{}, fmt.Errorf("reading issue index: %w", err)
	}
	issues, err := errortriage.ParseIssueIndex(body)
	if err != nil {
		return errortriage.Plan{}, err
	}
	return errortriage.BuildPlan(snapshot, issues)
}

// decide runs only after the plan passed MarshalPlan, so the publisher never
// files from a plan the agent could not have been shown.
func decide(plan errortriage.Plan, path string) ([]byte, error) {
	body, err := readBounded(path, errortriage.MaxAgentOutputBytes)
	if err != nil {
		return nil, fmt.Errorf("reading agent output: %w", err)
	}
	proposal, outcome, err := errortriage.Approve(plan, body)
	if err != nil {
		return nil, err
	}
	out, err := jsonv2.Marshal(struct {
		Outcome  string                `json:"outcome"`
		Proposal *errortriage.Proposal `json:"proposal,omitempty"`
	}{outcome, proposal})
	return append(out, '\n'), err
}

// readBounded reads one byte past limit so the parser's own size check
// rejects an oversized file instead of a silently truncated one.
func readBounded(path string, limit int) (data []byte, result error) {
	// Keep only the classified cause: a *fs.PathError prints the file name,
	// and its operation differs by platform.
	defer func() {
		if pathErr := (*fs.PathError)(nil); errors.As(result, &pathErr) {
			result = pathErr.Err
		}
	}()
	// A plain open blocks on a FIFO with no writer before the regular-file
	// check runs. On Windows, rootedfile rejects non-regular files with its
	// own text, so map that back to this command's fixed message.
	file, err := rootedfile.OpenPath(path)
	if pathErr := (*fs.PathError)(nil); err != nil && !errors.As(err, &pathErr) {
		return nil, errNotRegular
	} else if err != nil {
		return nil, err
	}
	defer func() { result = errors.Join(result, file.Close()) }()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, cmp.Or(err, errNotRegular)
	}
	return io.ReadAll(io.LimitReader(file, int64(limit)+1))
}
