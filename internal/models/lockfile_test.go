package models

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

const (
	testLockCommitA = "0123456789abcdef0123456789abcdef01234567"
	testLockCommitB = "abcdef0123456789abcdef0123456789abcdef01"
	testLockDigestA = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testLockDigestB = "sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
)

func TestLockfileReadWriteRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LockfileName)
	lock := NewLockfile()
	lock.UpsertGrader(LockfileGrader{
		Ref:    "github.com/waza-evals/fact#factuality@v1.0.0",
		Commit: testLockCommitA,
		Digest: testLockDigestA,
		URL:    "https://github.com/waza-evals/fact.git",
	})

	if err := WriteLockfile(path, lock); err != nil {
		t.Fatalf("WriteLockfile() error = %v", err)
	}

	loaded, err := LoadLockfile(path)
	if err != nil {
		t.Fatalf("LoadLockfile() error = %v", err)
	}
	entry, ok := loaded.Grader("github.com/waza-evals/fact#factuality@v1.0.0")
	if !ok {
		t.Fatalf("expected lock entry")
	}
	if entry.Commit != testLockCommitA {
		t.Fatalf("Commit = %q", entry.Commit)
	}
	if entry.Digest != testLockDigestA {
		t.Fatalf("Digest = %q", entry.Digest)
	}
	if entry.URL != "https://github.com/waza-evals/fact.git" {
		t.Fatalf("URL = %q", entry.URL)
	}
}

func TestLoadLockfileRejectsDuplicateRefs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LockfileName)
	data := []byte(`schema_version: 1
graders:
  - ref: github.com/waza-evals/fact#factuality@v1.0.0
    commit: 0123456789abcdef0123456789abcdef01234567
    digest: sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
    url: https://github.com/waza-evals/fact.git
  - ref: github.com/waza-evals/fact#factuality@v1.0.0
    commit: abcdef0123456789abcdef0123456789abcdef01
    digest: sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789
    url: https://github.com/waza-evals/fact.git
`)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write lockfile: %v", err)
	}
	if _, err := LoadLockfile(path); err == nil {
		t.Fatalf("expected duplicate ref error")
	}
}

func TestLockfileGraderConcurrentLookups(t *testing.T) {
	entry := LockfileGrader{Ref: "github.com/waza-evals/fact#factuality@v1.0.0", Commit: testLockCommitA}
	other := LockfileGrader{Ref: "github.com/waza-evals/other#grader@v1.0.0", Commit: testLockCommitB}
	lock := &Lockfile{SchemaVersion: 1, Graders: []LockfileGrader{entry, other}}

	var readers sync.WaitGroup
	start := make(chan struct{})
	for range 2 {
		readers.Go(func() {
			<-start
			if got, ok := lock.Grader(entry.Ref); !ok || got != entry {
				t.Errorf("Grader(%q) = (%+v, %t), want (%+v, true)", entry.Ref, got, ok, entry)
			}
			if got, ok := lock.Grader("missing"); ok || got != (LockfileGrader{}) {
				t.Errorf("Grader(missing) = (%+v, %t), want zero value and false", got, ok)
			}
		})
	}
	close(start)
	readers.Wait()
}

func TestLockfileGraderAndUpsertUseLastDuplicate(t *testing.T) {
	first := LockfileGrader{Ref: "github.com/waza-evals/fact#factuality@v1.0.0", Commit: testLockCommitA}
	last := first
	last.Commit = testLockCommitB
	other := LockfileGrader{Ref: "github.com/waza-evals/other#grader@v1.0.0"}
	lock := &Lockfile{SchemaVersion: 1, Graders: []LockfileGrader{first, last, other}}

	if got, ok := lock.Grader(first.Ref); !ok || got != last {
		t.Fatalf("Grader(%q) = (%+v, %t), want (%+v, true)", first.Ref, got, ok, last)
	}
	replacement := last
	replacement.Trusted = true
	lock.UpsertGrader(replacement)
	added := LockfileGrader{Ref: "github.com/waza-evals/new#grader@v1.0.0"}
	lock.UpsertGrader(added)

	want := []LockfileGrader{first, replacement, other, added}
	if !slices.Equal(lock.Graders, want) {
		t.Fatalf("Graders after upserts = %+v, want %+v", lock.Graders, want)
	}
	if got, ok := lock.Grader(first.Ref); !ok || got != replacement {
		t.Fatalf("Grader(%q) after upserts = (%+v, %t), want (%+v, true)", first.Ref, got, ok, replacement)
	}
}

func TestWriteLockfilePreservesLookupAfterSorting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LockfileName)
	lock := NewLockfile()
	lock.UpsertGrader(LockfileGrader{
		Ref:    "github.com/waza-evals/z#grader@v1.0.0",
		Commit: testLockCommitB,
		Digest: testLockDigestB,
		URL:    "https://github.com/waza-evals/z.git",
	})
	lock.UpsertGrader(LockfileGrader{
		Ref:    "github.com/waza-evals/a#grader@v1.0.0",
		Commit: testLockCommitA,
		Digest: testLockDigestA,
		URL:    "https://github.com/waza-evals/a.git",
	})

	if err := WriteLockfile(path, lock); err != nil {
		t.Fatalf("WriteLockfile() error = %v", err)
	}
	entry, ok := lock.Grader("github.com/waza-evals/a#grader@v1.0.0")
	if !ok {
		t.Fatalf("expected sorted lock entry lookup")
	}
	if entry.Commit != testLockCommitA {
		t.Fatalf("Commit = %q, want %s", entry.Commit, testLockCommitA)
	}
}

func TestLoadLockfileRejectsInvalidCommitAndDigest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LockfileName)
	data := []byte(`schema_version: 1
graders:
  - ref: github.com/waza-evals/fact#factuality@v1.0.0
    commit: ../outside
    digest: sha256:abc
    url: https://github.com/waza-evals/fact.git
`)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write lockfile: %v", err)
	}
	if _, err := LoadLockfile(path); err == nil {
		t.Fatalf("expected invalid commit error")
	}
}
