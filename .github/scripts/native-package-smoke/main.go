// Command native-package-smoke executes exact distributed Waza packages on
// native runners and turns the results into platform evidence (#905).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const receiptSchema = "waza.native-package-smoke/2"
const statusSchema = "waza.native-package-smoke-status/1"

// Every check a native receipt must report as passed.
var requiredChecks = []string{"native-host", "artifact-digest", "binary-target", "version", "help", "mock-run", "embedded-dashboard"}

type receipt struct {
	Schema          string   `json:"schema"`
	Kind            string   `json:"kind"`
	Target          string   `json:"target"`
	Artifact        string   `json:"artifact"`
	SHA256          string   `json:"sha256"`
	RunID           string   `json:"run_id"`
	RunAttempt      int      `json:"run_attempt"`
	SourceSHA       string   `json:"source_sha"`
	Revision        string   `json:"revision"`
	Version         string   `json:"version"`
	Runner          string   `json:"runner"`
	Checks          []string `json:"checks"`
	DashboardAssets int      `json:"dashboard_assets"`
	Seconds         float64  `json:"seconds"`
}

type receiptStatus struct {
	Schema     string `json:"schema"`
	Kind       string `json:"kind"`
	Target     string `json:"target"`
	RunID      string `json:"run_id"`
	RunAttempt int    `json:"run_attempt"`
	Status     string `json:"status"`
}

func receiptName(kind string, p platform) string {
	return "native-smoke-" + kind + "-" + p.OS + "-" + p.Arch + ".json"
}

func receiptArtifactName(kind, runID string, attempt, jobIndex int) string {
	return fmt.Sprintf("native-smoke-%s-%s-%d-%d", kind, runID, attempt, jobIndex)
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "native-package-smoke:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) (resultErr error) {
	if len(args) == 0 {
		return fmt.Errorf("usage: native-package-smoke cli|extension|go-tests|evidence [flags]")
	}
	switch args[0] {
	case "cli", "extension":
		return runSmoke(ctx, args[0], args[1:], stdout)
	case "go-tests":
		flags := flag.NewFlagSet("go-tests", flag.ContinueOnError)
		input := flags.String("input", "", "go test -json output")
		required := flags.String("require", "", "comma-separated top-level tests that must pass")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *input == "" || *required == "" {
			return fmt.Errorf("go-tests requires -input and -require")
		}
		f, err := os.Open(*input)
		if err != nil {
			return err
		}
		defer closeResource(f, &resultErr)
		return requireGoTests(f, strings.Split(*required, ","), stdout)
	case "evidence":
		flags := flag.NewFlagSet("evidence", flag.ContinueOnError)
		dir := flags.String("dir", "", "directory of downloaded receipts")
		sourceSHA := flags.String("source-sha", "", "exact source commit")
		revision := flags.String("revision", "", "commit the packages were built from (default -source-sha)")
		version := flags.String("version", "", "package version")
		runID := flags.String("run-id", "", "exact GitHub Actions run ID")
		runAttempt := flags.Int("run-attempt", 0, "current GitHub Actions run attempt")
		jobsFile := flags.String("jobs-file", "", "authoritative per-attempt native job results from the GitHub API")
		summary := flags.String("summary", "", "markdown summary file to append to")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *dir == "" || *sourceSHA == "" || *version == "" || *runID == "" || *runAttempt < 1 || *jobsFile == "" {
			return fmt.Errorf("evidence requires -dir, -source-sha, -version, -run-id, positive -run-attempt and -jobs-file")
		}
		if *revision == "" {
			*revision = *sourceSHA
		}
		jobs, err := readJobAttempts(*jobsFile)
		if err != nil {
			return err
		}
		table, err := collectEvidence(*dir, *sourceSHA, *revision, *version, *runID, *runAttempt, jobs)
		_, writeErr := fmt.Fprint(stdout, table)
		if *summary != "" {
			err = errors.Join(err, appendFile(*summary, table))
		}
		return errors.Join(err, writeErr)
	}
	return fmt.Errorf("unknown subcommand %q", args[0])
}

func runSmoke(ctx context.Context, kind string, args []string, stdout io.Writer) (resultErr error) {
	flags := flag.NewFlagSet(kind, flag.ContinueOnError)
	dir := flags.String("dir", "", "downloaded artifact directory")
	target := flags.String("target", "", "distribution target os/arch")
	sourceSHA := flags.String("source-sha", "", "exact source commit checked out for fixtures")
	revision := flags.String("revision", "", "commit the packages were built from (default -source-sha)")
	version := flags.String("version", "", "expected version")
	repo := flags.String("repo", ".", "checkout of the exact source")
	receiptDir := flags.String("receipt-dir", "", "receipt output directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *target == "" || *sourceSHA == "" || *version == "" || *receiptDir == "" {
		return fmt.Errorf("%s requires -dir, -target, -source-sha, -version and -receipt-dir", kind)
	}
	if *revision == "" {
		*revision = *sourceSHA
	}
	p, err := findPlatform(*target)
	if err != nil {
		return err
	}
	if p.Evidence != evidenceNative || kind == "extension" && !p.Extension {
		return fmt.Errorf("%s %s is not a native smoke target", kind, p.target())
	}
	runID := os.Getenv("GITHUB_RUN_ID")
	runAttempt, parseErr := strconv.Atoi(os.Getenv("GITHUB_RUN_ATTEMPT"))
	if runID == "" || parseErr != nil || runAttempt < 1 {
		return fmt.Errorf("native smoke requires GITHUB_RUN_ID and a positive GITHUB_RUN_ATTEMPT")
	}
	repoDir, err := filepath.Abs(*repo)
	if err != nil {
		return err
	}
	started := time.Now()
	result := receipt{Schema: receiptSchema, Kind: kind, Target: p.target(), RunID: runID, RunAttempt: runAttempt, SourceSHA: *sourceSHA, Revision: *revision, Version: *version, Runner: os.Getenv("RUNNER_NAME")}
	var outputErr error
	defer func() { resultErr = errors.Join(resultErr, outputErr) }()
	pass := func(check string) {
		result.Checks = append(result.Checks, check)
		_, err := fmt.Fprintf(stdout, "PASS %s %s %s\n", kind, p.target(), check)
		outputErr = errors.Join(outputErr, err)
	}
	if err := requireNativeHost(p, currentHost()); err != nil {
		return err
	}
	pass("native-host")
	work, err := os.MkdirTemp("", "waza-native-smoke-")
	if err != nil {
		return err
	}
	defer func() {
		if work != "" {
			removeWorkspace(work, &resultErr, os.RemoveAll)
		}
	}()
	var binary string
	if kind == "cli" {
		binary, result.SHA256, err = verifyCLIArtifact(*dir, p, *revision)
		result.Artifact = cliBinaryName(p)
		if err == nil {
			// Artifact download drops the executable bit; run a private copy.
			binary, err = copyExecutable(binary, filepath.Join(work, cliBinaryName(p)))
		}
	} else {
		var archive string
		archive, result.SHA256, err = verifyExtensionProvenance(*dir, p, *revision)
		result.Artifact = extensionArchiveName(p)
		if err == nil {
			var manifest []byte
			if manifest, err = os.ReadFile(filepath.Join(repoDir, "extension.yaml")); err == nil {
				binary, err = extractExtension(archive, p, manifest, *version, work)
			}
		}
	}
	if err != nil {
		return err
	}
	pass("artifact-digest")
	if err := verifyBinary(binary, p, *revision); err != nil {
		return err
	}
	pass("binary-target")
	if err := checkVersion(ctx, work, binary, *version); err != nil {
		return err
	}
	pass("version")
	if err := checkHelp(ctx, work, binary); err != nil {
		return err
	}
	pass("help")
	if err := checkMock(ctx, repoDir, filepath.Join(repoDir, ".github", "scripts", "release_integration_test.sh"), binary); err != nil {
		return err
	}
	pass("mock-run")
	if result.DashboardAssets, err = checkDashboard(ctx, binary); err != nil {
		return err
	}
	pass("embedded-dashboard")
	result.Seconds = time.Since(started).Round(time.Second).Seconds()
	err = publishSmokeReceipt(work, *receiptDir, result, outputErr, os.RemoveAll)
	outputErr = nil
	work = ""
	return err
}

func publishSmokeReceipt(work, receiptDir string, result receipt, outputErr error, remove func(string) error) error {
	var cleanupErr error
	removeWorkspace(work, &cleanupErr, remove)
	if err := errors.Join(outputErr, cleanupErr); err != nil {
		return fmt.Errorf("finalize smoke checks: %w", err)
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(receiptDir, 0o755); err != nil {
		return err
	}
	p, err := findPlatform(result.Target)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(receiptDir, receiptName(result.Kind, p)), append(data, '\n'), 0o644)
}

func copyExecutable(from, to string) (string, error) {
	data, err := os.ReadFile(from)
	if err != nil {
		return "", err
	}
	return to, os.WriteFile(to, data, 0o755)
}

func appendFile(path, text string) (resultErr error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer closeResource(f, &resultErr)
	_, err = f.WriteString(text)
	return err
}
