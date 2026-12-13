package scripts

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func prepareReleaseEvidenceStep(t *testing.T, dir, run string) string {
	t.Helper()
	if !strings.Contains(run, "release_evidence_tar.sh") {
		return run
	}
	requireReleaseEvidenceTarSupport(t)
	scriptsDir := filepath.Join(dir, ".github", "scripts")
	if err := os.MkdirAll(scriptsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	archiveScript, err := os.ReadFile("release_evidence_tar.sh")
	if err != nil {
		t.Fatal(err)
	}
	writeReleaseFile(t, filepath.Join(scriptsDir, "release_evidence_tar.sh"), archiveScript)
	return "git() { test \"$1\" = log; printf '%s\\n' 1700000000; }\nexport -f git\n" + run
}

func TestReleaseEvidenceTarReproducible(t *testing.T) {
	requireReleaseEvidenceTarSupport(t)
	epoch := int64(1_700_000_000)
	first := writeReleaseEvidenceTree(t, time.Unix(epoch+1000, 0))
	second := copyReleaseEvidenceTree(t, first, time.Unix(epoch+2000, 0))
	changed := copyReleaseEvidenceTree(t, first, time.Unix(epoch+3000, 0))
	changedFile := filepath.Join(changed, "nested", "payload.txt")
	writeReleaseFile(t, changedFile, []byte("different payload\n"))

	outputs := []string{
		filepath.Join(t.TempDir(), "first.tar.gz"),
		filepath.Join(t.TempDir(), "second.tar.gz"),
		filepath.Join(t.TempDir(), "changed.tar.gz"),
	}
	for i, source := range []string{first, second, changed} {
		runReleaseEvidenceTar(t, source, outputs[i], epoch)
	}
	firstDigest := releaseEvidenceSHA256(t, outputs[0])
	if secondDigest := releaseEvidenceSHA256(t, outputs[1]); secondDigest != firstDigest {
		t.Fatalf("identical content with different mtimes produced %x, want %x", secondDigest, firstDigest)
	}
	if changedDigest := releaseEvidenceSHA256(t, outputs[2]); changedDigest == firstDigest {
		t.Fatal("content change did not change the evidence archive digest")
	}

	assertReleaseEvidenceHeaders(t, outputs[0], epoch)
}

func assertReleaseEvidenceHeaders(t *testing.T, path string, epoch int64) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := gzipReader.Close(); err != nil {
			t.Error(err)
		}
	})
	if gzipReader.Name != "" {
		t.Fatalf("gzip Name = %q, want empty", gzipReader.Name)
	}
	if !gzipReader.ModTime.IsZero() {
		t.Fatalf("gzip ModTime = %s, want zero", gzipReader.ModTime)
	}

	tarReader := tar.NewReader(gzipReader)
	var names []string
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, header.Name)
		if header.Uid != 0 || header.Gid != 0 {
			t.Fatalf("%s owner = %d:%d, want 0:0", header.Name, header.Uid, header.Gid)
		}
		if got := header.ModTime.Unix(); got != epoch {
			t.Fatalf("%s ModTime = %d, want %d", header.Name, got, epoch)
		}
	}
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	if !slices.Equal(names, sorted) {
		t.Fatalf("tar entries are not sorted: %q", names)
	}
}

func TestReleaseEvidenceTarValidation(t *testing.T) {
	valid := t.TempDir()
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"missing-arguments", nil},
		{"negative-epoch", []string{valid, filepath.Join(t.TempDir(), "out.tar.gz"), "-1"}},
		{"nonnumeric-epoch", []string{valid, filepath.Join(t.TempDir(), "out.tar.gz"), "later"}},
		{"missing-source", []string{filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "out.tar.gz"), "0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", append([]string{"release_evidence_tar.sh"}, tc.args...)...)
			output, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("invalid arguments succeeded:\n%s", output)
			}
		})
	}
}

func requireReleaseEvidenceTarSupport(t *testing.T) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", `tar --sort=name -cf /dev/null --files-from /dev/null`)
	output, err := cmd.CombinedOutput()
	if err == nil {
		return
	}
	reason := fmt.Sprintf("GNU tar --sort is unavailable: %v: %s", err, output)
	if runtime.GOOS == "linux" {
		t.Fatal(reason)
	}
	t.Skip("release evidence reproducibility test skipped: " + reason)
}

func writeReleaseEvidenceTree(t *testing.T, mtime time.Time) string {
	t.Helper()
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	writeReleaseFile(t, filepath.Join(root, "alpha.txt"), []byte("shared alpha\n"))
	writeReleaseFile(t, filepath.Join(root, "nested", "payload.txt"), []byte("shared payload\n"))
	for _, path := range []string{filepath.Join(root, "alpha.txt"), filepath.Join(nested, "payload.txt"), nested, root} {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func copyReleaseEvidenceTree(t *testing.T, source string, mtime time.Time) string {
	t.Helper()
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, relative := range []string{"alpha.txt", filepath.Join("nested", "payload.txt")} {
		content, err := os.ReadFile(filepath.Join(source, relative))
		if err != nil {
			t.Fatal(err)
		}
		writeReleaseFile(t, filepath.Join(root, relative), content)
	}
	for _, path := range []string{filepath.Join(root, "alpha.txt"), filepath.Join(nested, "payload.txt"), nested, root} {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func runReleaseEvidenceTar(t *testing.T, source, output string, epoch int64) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", "release_evidence_tar.sh", source, output, fmt.Sprint(epoch))
	if actual, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("release evidence archive: %v\n%s", err, actual)
	}
}

func releaseEvidenceSHA256(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(content)
}
