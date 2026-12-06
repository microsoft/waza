package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAncestorResultRetainsWrappedExitClassification(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	for path, content := range map[string]string{first: "first", second: "second"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exit := exec.CommandContext(t.Context(), "git", "diff", "--no-index", first, second).Run()
	var exitErr *exec.ExitError
	if !errors.As(exit, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("fixture must produce exit 1: %v", exit)
	}
	if ok, err := ancestorResult(fmt.Errorf("command: %w", exit)); ok || err != nil {
		t.Fatalf("wrapped exit 1 must remain a non-ancestor, not a runtime failure: %t, %v", ok, err)
	}
	exit = exec.CommandContext(t.Context(), "git", "diff", "--invalid-waza-argument").Run()
	if !errors.As(exit, &exitErr) || exitErr.ExitCode() == 1 {
		t.Fatalf("fixture must produce a different terminal failure: %v", exit)
	}
	ok, err := ancestorResult(fmt.Errorf("command: %w", exit))
	var retained *exec.ExitError
	if ok || !errors.As(err, &retained) || retained != exitErr {
		t.Fatalf("other wrapped terminal failures must retain classification: %t, %v", ok, err)
	}
	if ok, err := ancestorResult(nil); !ok || err != nil {
		t.Fatalf("successful ancestor command rejected: %t, %v", ok, err)
	}
}

func validVerification() verificationContext {
	return verificationContext{
		EventName:      "workflow_dispatch",
		Repository:     "microsoft/waza",
		Ref:            "refs/heads/main",
		EventSHA:       "0123456789abcdef0123456789abcdef01234567",
		SourceSHA:      "0123456789abcdef0123456789abcdef01234567",
		ImageDigest:    "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		CheckoutSHA:    "0123456789abcdef0123456789abcdef01234567",
		CurrentMainSHA: "0123456789abcdef0123456789abcdef01234567",
		SourceOnMain:   true,
	}
}

func TestValidateVerification(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*verificationContext)
	}{
		{name: "accept exact public digest and main source"},
		{name: "reject non-dispatch", mutate: func(value *verificationContext) {
			value.EventName = "push"
		}},
		{name: "reject other repository", mutate: func(value *verificationContext) {
			value.Repository = "fork/waza"
		}},
		{name: "reject non-main ref", mutate: func(value *verificationContext) {
			value.Ref = "refs/heads/feature"
		}},
		{name: "reject abbreviated source SHA", mutate: func(value *verificationContext) {
			value.SourceSHA = "0123456"
		}},
		{name: "reject event and checkout mismatch", mutate: func(value *verificationContext) {
			value.CheckoutSHA = "1123456789abcdef0123456789abcdef01234567"
		}},
		{name: "reject stale workflow source", mutate: func(value *verificationContext) {
			value.CurrentMainSHA = "1123456789abcdef0123456789abcdef01234567"
		}},
		{name: "reject source outside current main", mutate: func(value *verificationContext) {
			value.SourceOnMain = false
		}},
		{name: "reject tagged reference instead of immutable digest", mutate: func(value *verificationContext) {
			value.ImageDigest = "candidate-latest"
		}},
		{name: "reject uppercase digest", mutate: func(value *verificationContext) {
			value.ImageDigest = "sha256:0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			value := validVerification()
			if test.mutate != nil {
				test.mutate(&value)
			}
			err := validateVerification(value)
			if test.mutate == nil && err != nil {
				t.Fatalf("valid inputs rejected: %v", err)
			}
			if test.mutate != nil && err == nil {
				t.Fatal("invalid inputs were accepted")
			}
		})
	}
}
