package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type failingResource struct {
	io.Reader
	err error
}

func (r failingResource) Close() error              { return r.err }
func (r failingResource) Write([]byte) (int, error) { return 0, r.err }

type responseTransport struct{ body io.ReadCloser }

func (r responseTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: r.body, Header: http.Header{"Content-Type": {"text/html"}}}, nil
}

func removeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestResourceErrorsRetainClassification(t *testing.T) {
	primary := &json.SyntaxError{Offset: 7}
	cleanup := &os.PathError{Op: "close", Path: "receipt", Err: os.ErrPermission}
	err := fmt.Errorf("decode: %w", primary)
	closeResource(failingResource{err: cleanup}, &err)
	var syntax *json.SyntaxError
	var pathErr *os.PathError
	if !errors.As(err, &syntax) || syntax != primary || !errors.As(err, &pathErr) || pathErr != cleanup {
		t.Fatalf("primary and cleanup classifications lost: %v", err)
	}
	err = nil
	closeResource(failingResource{err: cleanup}, &err)
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("successful work must still fail on close: %v", err)
	}
	client := &http.Client{Transport: responseTransport{body: failingResource{Reader: strings.NewReader("document"), err: cleanup}}}
	if _, err := fetch(t.Context(), client, "http://dashboard/", "text/html"); !errors.As(err, &pathErr) {
		t.Fatalf("fetch must propagate close error: %v", err)
	}
	client.Transport = responseTransport{body: failingResource{Reader: strings.NewReader("healthy"), err: cleanup}}
	if err := waitHealthy(t.Context(), client, "http://dashboard", make(chan error)); !errors.As(err, &pathErr) {
		t.Fatalf("health check must propagate close error: %v", err)
	}
}

func TestDashboardExitRetainsClassification(t *testing.T) {
	exit := &exec.ExitError{}
	exited := make(chan error, 1)
	exited <- fmt.Errorf("process: %w", exit)
	err := waitHealthy(context.Background(), &http.Client{}, "", exited)
	var actual *exec.ExitError
	if !errors.As(err, &actual) || actual != exit {
		t.Fatalf("dashboard exit classification lost: %v", err)
	}
}

func TestRequiredTestOutputFailure(t *testing.T) {
	want := &os.PathError{Op: "write", Path: "summary", Err: os.ErrPermission}
	events := `{"Action":"pass","Package":"example","Test":"TestRequired"}` + "\n"
	err := requireGoTests(strings.NewReader(events), []string{"TestRequired"}, failingResource{err: want})
	var actual *os.PathError
	if !errors.As(err, &actual) || actual != want {
		t.Fatalf("required test reporting must fail on writer error: %v", err)
	}
}

func TestReceiptConclusion(t *testing.T) {
	dir := t.TempDir()
	canonical, err := os.ReadFile(filepath.Join("testdata", "canonical-job-status.json"))
	if err != nil {
		t.Fatal(err)
	}
	artifact := receiptArtifact{kind: "cli", runID: testRunID, attempt: testAttempt}
	for _, value := range []string{"canonical", "canceled", "FAILURE", "", "skipped", "success ", "neutral"} {
		t.Run(value, func(t *testing.T) {
			data := canonical
			if value != "canonical" {
				var status receiptStatus
				if err := json.Unmarshal(canonical, &status); err != nil {
					t.Fatal(err)
				}
				status.Status = value
				var err error
				data, err = json.Marshal(status)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "status.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := readReceiptArtifact(dir, artifact, testSHA, testRevision, testVersion)
			if (err == nil) != (value == "canonical") {
				t.Fatalf("conclusion %q acceptance error: %v", value, err)
			}
		})
	}
}

func TestReceiptDecodeClassification(t *testing.T) {
	dir := t.TempDir()
	artifact := receiptArtifact{kind: "cli", runID: testRunID, attempt: testAttempt}
	if err := os.WriteFile(filepath.Join(dir, "status.json"), []byte("{invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := readReceiptArtifact(dir, artifact, testSHA, testRevision, testVersion)
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("status syntax classification lost: %v", err)
	}
	path := filepath.Join(dir, "receipt.json")
	if err := os.WriteFile(path, []byte("{invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = readReceipt(path, "cli", platforms[0], testSHA, testRevision, testVersion, testRunID, testAttempt)
	if !errors.As(err, &syntax) {
		t.Fatalf("receipt syntax classification lost: %v", err)
	}
}

func TestWorkspaceCleanupReportsFailure(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "owned")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	removeWorkspace(work, &err, os.RemoveAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatalf("owned workspace remains: %v", err)
	}
	err = &json.SyntaxError{Offset: 1}
	removeWorkspace(work, &err, func(path string) error {
		return &os.PathError{Op: "remove", Path: path, Err: os.ErrPermission}
	})
	var syntax *json.SyntaxError
	var pathErr *os.PathError
	if !errors.As(err, &syntax) || !errors.As(err, &pathErr) || !strings.Contains(err.Error(), work) {
		t.Fatalf("cleanup must retain primary failure and residue path: %v", err)
	}
}

func TestSmokeReceiptPublicationWaitsForCleanupAndOutput(t *testing.T) {
	for _, failure := range []string{"none", "output", "cleanup"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			work := filepath.Join(dir, "work")
			if err := os.Mkdir(work, 0o700); err != nil {
				t.Fatal(err)
			}
			var outputErr error
			remove := os.RemoveAll
			if failure == "output" {
				outputErr = os.ErrPermission
			}
			if failure == "cleanup" {
				remove = func(path string) error {
					return &os.PathError{Op: "remove", Path: path, Err: os.ErrPermission}
				}
			}
			result := receipt{Kind: "cli", Target: "linux/amd64", Checks: requiredChecks}
			out := filepath.Join(dir, "receipts")
			err := publishSmokeReceipt(work, out, result, outputErr, remove)
			if (err == nil) != (failure == "none") {
				t.Fatalf("publication failure %s: %v", failure, err)
			}
			if failure != "none" {
				if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
					t.Fatalf("failed finalization must not publish receipts: %v", statErr)
				}
				return
			}
			p, err := findPlatform(result.Target)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(out, receiptName(result.Kind, p))); err != nil {
				t.Fatalf("successful finalization must publish receipt: %v", err)
			}
			if _, err := os.Stat(work); !os.IsNotExist(err) {
				t.Fatalf("workspace must be removed before publishing: %v", err)
			}
		})
	}
}
