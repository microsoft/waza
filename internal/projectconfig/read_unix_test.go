//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package projectconfig

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLoadRejectsFIFOWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "config.fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fifo, filepath.Join(dir, ".waza.yaml")); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Load(dir)
		done <- err
	}()
	select {
	case err := <-done:
		var loadErr *LoadError
		if !errors.As(err, &loadErr) || !errors.Is(err, errNotRegularFile) {
			t.Fatalf("Load() error = %v, want non-regular LoadError", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load blocked on a FIFO .waza.yaml")
	}
}

func TestLoadRejectsDanglingSymlinkWithoutAncestorFallback(t *testing.T) {
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, ".waza.yaml"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "child")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing.yaml"), filepath.Join(dir, ".waza.yaml")); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	var loadErr *LoadError
	if !errors.As(err, &loadErr) || !errors.Is(err, errNotRegularFile) {
		t.Fatalf("Load() error = %v, want non-regular LoadError", err)
	}
}
