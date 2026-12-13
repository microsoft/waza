package execution

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/microsoft/waza/internal/models"
)

// The cause remains available to errors.Is/As, never to public diagnostic text.
type workspaceCaptureDiagnostic struct {
	message    string
	cause      error
	diagnostic models.InfrastructureDiagnostic
}

func (e *workspaceCaptureDiagnostic) Error() string { return e.message }
func (e *workspaceCaptureDiagnostic) Unwrap() error { return e.cause }

func captureLimitError(code models.InfrastructureDiagnosticCode, limit int64, message string) error {
	return &workspaceCaptureDiagnostic{message: message, diagnostic: models.InfrastructureDiagnostic{Code: code, Limit: limit}}
}

// CaptureDiagnostic projects typed capture failures without copying error text.
func CaptureDiagnostic(err error) *models.InfrastructureDiagnostic {
	var capture *workspaceCaptureDiagnostic
	if errors.As(err, &capture) && capture.diagnostic.Code != "" {
		safe := capture.diagnostic.Safe()
		return &safe
	}
	return &models.InfrastructureDiagnostic{Code: models.CaptureFailed}
}

func captureIOError(operation, path string, cause error) error {
	code := "io"
	switch {
	case errors.Is(cause, os.ErrNotExist):
		code = "not_found"
	case errors.Is(cause, os.ErrPermission):
		code = "permission"
	case errors.Is(cause, os.ErrClosed):
		code = "closed"
	}
	target := ""
	if path != "" {
		target = fmt.Sprintf(" %q", captureDiagnosticPath(path))
	}
	return &workspaceCaptureDiagnostic{
		message: fmt.Sprintf("[%s] %s%s failed; check workspace access and file stability", code, operation, target),
		cause:   cause,
	}
}

func captureDiagnosticPath(path string) string {
	if !filepath.IsLocal(path) {
		return "<workspace>"
	}
	if len(path) > 160 {
		path = path[:160] + "..."
	}
	return filepath.ToSlash(path)
}

const (
	maxWorkspaceCaptureFiles      = 10_000
	maxWorkspaceCaptureEntries    = 20_000
	maxWorkspaceCaptureFileBytes  = 16 << 20
	maxWorkspaceCaptureTotalBytes = 64 << 20
)

type workspaceCaptureLimits struct {
	maxFiles      int
	maxEntries    int
	maxFileBytes  int64
	maxTotalBytes int64
}

var defaultWorkspaceCaptureLimits = workspaceCaptureLimits{
	maxFiles:      maxWorkspaceCaptureFiles,
	maxEntries:    maxWorkspaceCaptureEntries,
	maxFileBytes:  maxWorkspaceCaptureFileBytes,
	maxTotalBytes: maxWorkspaceCaptureTotalBytes,
}

// captureWorkspaceFiles preserves bounded post-execution workspace state before
// session disconnect can restore files. It returns no files when capture is
// incomplete so graders never consume a success-shaped partial snapshot.
func captureWorkspaceFiles(dir string, preservePaths []string) (map[string][]byte, error) {
	return captureWorkspaceFilesWithLimits(dir, preservePaths, defaultWorkspaceCaptureLimits)
}

func captureWorkspaceFilesWithLimits(dir string, preservePaths []string, limits workspaceCaptureLimits) (map[string][]byte, error) {
	return captureWorkspace(dir, preservePaths, limits, true)
}

func precheckWorkspaceFiles(dir string, preservePaths []string) error {
	_, err := captureWorkspace(dir, preservePaths, defaultWorkspaceCaptureLimits, false)
	return err
}

type workspaceCaptureState struct {
	root       *os.Root
	limits     workspaceCaptureLimits
	retain     bool
	files      map[string][]byte
	totalBytes int64
}

func captureWorkspace(dir string, preservePaths []string, limits workspaceCaptureLimits, retain bool) (map[string][]byte, error) {
	if dir == "" {
		return nil, nil
	}
	if limits.maxFiles <= 0 || limits.maxEntries <= 0 || limits.maxFileBytes <= 0 || limits.maxTotalBytes <= 0 {
		return nil, fmt.Errorf("workspace capture requires positive file-count, traversal-entry, per-file, and total-byte limits")
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace capture incomplete: %w", captureIOError("open workspace root", "", err))
	}
	defer func() { _ = root.Close() }()

	capture := workspaceCaptureState{
		root: root, limits: limits, retain: retain, files: make(map[string][]byte),
	}
	for _, preserved := range preservePaths {
		path, rel, err := resolveWorkspaceCapturePath(dir, preserved)
		if err != nil {
			return nil, fmt.Errorf("workspace capture incomplete: %w", err)
		}
		if err := capture.captureFile(path, rel, true); err != nil {
			return nil, fmt.Errorf("workspace capture incomplete: %w", err)
		}
	}

	err = walkWorkspaceCapture(root, limits.maxEntries, func(path, rel string) error {
		return capture.captureFile(path, rel, false)
	})
	if err != nil {
		return nil, fmt.Errorf("workspace capture incomplete: %w", err)
	}
	if !retain {
		return nil, nil
	}
	return capture.files, nil
}

func (c *workspaceCaptureState) openFile(path, rel string, required bool) (*os.File, error) {
	info, err := c.root.Stat(path)
	if required && os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, captureIOError("inspect", rel, err)
	}
	if !info.Mode().IsRegular() {
		if required {
			return nil, fmt.Errorf("preserved path %q is not a regular file", captureDiagnosticPath(rel))
		}
		return nil, nil
	}
	file, err := openWorkspaceCaptureFile(c.root, path)
	if err != nil {
		if current, statErr := c.root.Stat(path); !required && statErr == nil && !current.Mode().IsRegular() {
			return nil, nil
		}
		return nil, captureIOError("open", rel, err)
	}
	return file, nil
}

func (c *workspaceCaptureState) captureFile(path, rel string, required bool) (captureErr error) {
	if _, ok := c.files[rel]; ok {
		return nil
	}
	file, err := c.openFile(path, rel, required)
	if err != nil || file == nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); captureErr == nil && closeErr != nil {
			captureErr = captureIOError("close", rel, closeErr)
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return captureIOError("inspect", rel, err)
	}
	if !info.Mode().IsRegular() {
		if required {
			return fmt.Errorf("preserved path %q is not a regular file", captureDiagnosticPath(rel))
		}
		return nil
	}
	if err := c.checkFileLimits(info, rel); err != nil {
		return err
	}
	return c.readFile(file, rel)
}

func (c *workspaceCaptureState) checkFileLimits(info os.FileInfo, rel string) error {
	if len(c.files) >= c.limits.maxFiles {
		return captureLimitError(models.CaptureFileCount, int64(c.limits.maxFiles), fmt.Sprintf("file count exceeds limit of %d before %q", c.limits.maxFiles, captureDiagnosticPath(rel)))
	}
	if info.Size() > c.limits.maxFileBytes {
		return captureLimitError(models.CaptureFileBytes, c.limits.maxFileBytes, fmt.Sprintf("file %q is %d bytes and exceeds per-file limit of %d bytes", captureDiagnosticPath(rel), info.Size(), c.limits.maxFileBytes))
	}
	if info.Size() > c.limits.maxTotalBytes-c.totalBytes {
		return captureLimitError(models.CaptureTotalBytes, c.limits.maxTotalBytes, fmt.Sprintf("capturing %q would exceed total limit of %d bytes", captureDiagnosticPath(rel), c.limits.maxTotalBytes))
	}
	return nil
}

func (c *workspaceCaptureState) readFile(file *os.File, rel string) error {
	readLimit := min(c.limits.maxFileBytes, c.limits.maxTotalBytes-c.totalBytes)
	content, size, exceeded, err := readWorkspaceCaptureFile(file, readLimit, c.retain)
	if err != nil {
		return captureIOError("read", rel, err)
	}
	if exceeded {
		if readLimit == c.limits.maxTotalBytes-c.totalBytes {
			return captureLimitError(models.CaptureTotalBytes, c.limits.maxTotalBytes, fmt.Sprintf("capturing %q would exceed total limit of %d bytes", captureDiagnosticPath(rel), c.limits.maxTotalBytes))
		}
		return captureLimitError(models.CaptureFileBytes, c.limits.maxFileBytes, fmt.Sprintf("file %q exceeds per-file limit of %d bytes", captureDiagnosticPath(rel), c.limits.maxFileBytes))
	}
	c.files[rel] = content
	c.totalBytes += size
	return nil
}

func resolveWorkspaceCapturePath(root, requested string) (string, string, error) {
	if filepath.IsAbs(requested) {
		return "", "", fmt.Errorf("preserved path must be relative to the workspace")
	}
	rel := filepath.Clean(requested)
	check, err := filepath.Rel(root, filepath.Join(root, rel))
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("preserved path escapes workspace; use a contained relative target")
	}
	return check, filepath.ToSlash(check), nil
}

func excludedWorkspaceCaptureDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", "node_modules":
		return true
	default:
		return false
	}
}

func walkWorkspaceCapture(root *os.Root, maxEntries int, captureFile func(path, rel string) error) error {
	directories := []string{"."}
	entriesSeen := 0
	for len(directories) > 0 {
		index := len(directories) - 1
		dirPath := directories[index]
		directories = directories[:index]

		dir, err := openWorkspaceCaptureFile(root, dirPath)
		if err != nil {
			return captureIOError("open directory", dirPath, err)
		}
		info, err := dir.Stat()
		if err != nil {
			_ = dir.Close()
			return captureIOError("inspect directory", dirPath, err)
		}
		if !info.IsDir() {
			_ = dir.Close()
			return fmt.Errorf("workspace directory %q changed during capture", captureDiagnosticPath(dirPath))
		}

		var walkErr error
		for {
			entries, readErr := dir.ReadDir(128)
			for _, entry := range entries {
				entriesSeen++
				if entriesSeen > maxEntries {
					walkErr = captureLimitError(models.CaptureEntryCount, int64(maxEntries), fmt.Sprintf("traversal entries exceed limit of %d", maxEntries))
					break
				}
				path := entry.Name()
				if dirPath != "." {
					path = filepath.Join(dirPath, entry.Name())
				}
				if entry.IsDir() {
					if !excludedWorkspaceCaptureDir(entry.Name()) {
						directories = append(directories, path)
					}
					continue
				}
				if entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				info, err := entry.Info()
				if err != nil {
					walkErr = captureIOError("inspect", path, err)
					break
				}
				if !info.Mode().IsRegular() {
					continue
				}
				if err := captureFile(path, filepath.ToSlash(path)); err != nil {
					walkErr = err
					break
				}
			}
			if walkErr != nil || readErr == io.EOF {
				break
			}
			if readErr != nil {
				walkErr = captureIOError("read directory", dirPath, readErr)
				break
			}
		}
		if closeErr := dir.Close(); walkErr == nil && closeErr != nil {
			walkErr = captureIOError("close directory", dirPath, closeErr)
		}
		if walkErr != nil {
			return walkErr
		}
	}
	return nil
}

func readWorkspaceCaptureFile(file *os.File, limit int64, retain bool) (content []byte, size int64, exceeded bool, err error) {
	reader := io.LimitReader(file, limit+1)
	if !retain {
		size, err = io.Copy(io.Discard, reader)
		return nil, size, size > limit, err
	}
	content, err = io.ReadAll(reader)
	if err != nil {
		return nil, 0, false, err
	}
	size = int64(len(content))
	if size > limit {
		return nil, size, true, nil
	}
	return content, size, false, nil
}
