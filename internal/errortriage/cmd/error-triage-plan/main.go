// Command error-triage-plan prints the triage plan for a snapshot file and a
// `gh issue list` file without network access, before any agent or token runs.
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/microsoft/waza/internal/errortriage"
)

var errUsage = errors.New("usage: error-triage-plan -snapshot FILE -issues FILE")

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
	if flags.Parse(args) != nil || flags.NArg() != 0 || *snapshotPath == "" || *issuesPath == "" {
		return errUsage
	}
	body, err := readBounded(*snapshotPath, errortriage.MaxSnapshotBytes)
	if err != nil {
		return fmt.Errorf("reading snapshot: %w", err)
	}
	snapshot, err := errortriage.ParseSnapshot(body)
	if err != nil {
		return err
	}
	if body, err = readBounded(*issuesPath, errortriage.MaxIssueIndexBytes); err != nil {
		return fmt.Errorf("reading issue index: %w", err)
	}
	issues, err := errortriage.ParseIssueIndex(body)
	if err != nil {
		return err
	}
	plan, err := errortriage.BuildPlan(snapshot, issues)
	if err != nil {
		return err
	}
	out, err := errortriage.MarshalPlan(plan)
	if err != nil {
		return err
	}
	_, err = stdout.Write(out)
	return err
}

// readBounded reads one byte past limit so the parser's own size check
// rejects an oversized file instead of a silently truncated one.
func readBounded(path string, limit int) (data []byte, result error) {
	// Keep the operation and classified cause, not the file name a
	// *fs.PathError would print.
	defer func() {
		if pathErr := (*fs.PathError)(nil); errors.As(result, &pathErr) {
			result = fmt.Errorf("%s: %w", pathErr.Op, pathErr.Err)
		}
	}()
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { result = errors.Join(result, file.Close()) }()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, cmp.Or(err, errors.New("not a regular file"))
	}
	return io.ReadAll(io.LimitReader(file, int64(limit)+1))
}
