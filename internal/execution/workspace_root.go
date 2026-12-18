package execution

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// ownedWorkspaceParent is shared by workspaces allocated beneath one canonical
// parent. Keeping the parent handle open preserves directory identity while
// avoiding one retained descriptor per trial.
type ownedWorkspaceParent struct {
	path string
	// identity binds the cached handle to the directory admitted at path.
	identity os.FileInfo
	mu       sync.RWMutex
	refMu    sync.Mutex
	refs     int
	root     *os.Root
}

// workspaceParentPool owns the parent descriptors used by one engine.
type workspaceParentPool struct {
	mu      sync.Mutex
	parents map[string]*ownedWorkspaceParent
	// retired keeps superseded handles open until their existing workspaces clean up.
	retired  []*ownedWorkspaceParent
	closed   bool
	closeErr error
}

// ownedWorkspace retains allocation identity without retaining a child handle.
// Cleanup therefore remains bound to the directory it allocated even when a
// pathname component is renamed and replaced.
type ownedWorkspace struct {
	path     string
	name     string
	parent   *ownedWorkspaceParent
	identity os.FileInfo
	release  sync.Once
	// beforeRemoveChild lets tests interleave a competing entry after cleanup
	// closes the owned child and before the final identity check.
	beforeRemoveChild func()
}

var (
	errOwnedWorkspaceMissing            = errors.New("owned workspace is already absent")
	errWorkspaceOwnershipMismatch       = errors.New("workspace ownership mismatch")
	errWorkspaceParentPoolAlreadyClosed = errors.New("workspace parent pool is closed")
)

// ValidateWorkspaceRoot resolves a configured workspace parent without creating
// it. An empty value preserves the operating system temporary-directory mode.
func ValidateWorkspaceRoot(root string) (string, error) {
	if root == "" {
		return "", nil
	}
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("workspace root must not be whitespace-only")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolving workspace root %q: %w", root, err)
	}
	info, err := os.Stat(abs)
	switch {
	case err == nil && !info.IsDir():
		return "", fmt.Errorf("workspace root %q is not a directory", abs)
	case err == nil:
		return abs, nil
	case os.IsNotExist(err):
		return abs, nil
	default:
		return "", fmt.Errorf("checking workspace root %q: %w", abs, err)
	}
}

// EnsureWorkspaceRoot validates the configured parent and creates it lazily
// when a run actually needs a private temporary child workspace.
func EnsureWorkspaceRoot(root string) (string, error) {
	abs, err := ValidateWorkspaceRoot(root)
	if err != nil || abs == "" {
		return abs, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", fmt.Errorf("creating workspace root %q: %w", abs, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("checking workspace root %q after creation: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace root %q is not a directory", abs)
	}
	return abs, nil
}

func allocateOwnedWorkspace(pool *workspaceParentPool, workspaceRoot, prefix string) (workspaceResult *ownedWorkspace, result error) {
	parentDir, err := EnsureWorkspaceRoot(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("preparing workspace root: %w", err)
	}
	return allocateOwnedWorkspaceInParent(pool, parentDir, prefix)
}

// AllocateOwnedTempDir creates a temporary child under an existing parent and
// returns handle-bound cleanup. An empty parent uses the operating system's
// temporary directory; a non-empty parent is never created by this function.
func AllocateOwnedTempDir(parentDir, pattern string) (path string, cleanup func() error, err error) {
	var pool workspaceParentPool
	workspace, err := allocateOwnedWorkspaceInParent(&pool, parentDir, pattern)
	if err != nil {
		return "", nil, errors.Join(err, pool.Close())
	}
	return workspace.Path(), func() error {
		return errors.Join(workspace.Cleanup(), workspace.Preserve(), pool.Close())
	}, nil
}

// allocateOwnedWorkspaceInParent allocates beneath an admitted parent without
// creating it, so validation probes and execution share the same ownership path.
func allocateOwnedWorkspaceInParent(pool *workspaceParentPool, parentDir, prefix string) (workspaceResult *ownedWorkspace, result error) {
	var err error
	if parentDir == "" {
		parentDir = os.TempDir()
	}
	parentDir, err = canonicalWorkspaceParent(parentDir)
	if err != nil {
		return nil, err
	}
	name, err := randomOwnedWorkspaceName(prefix)
	if err != nil {
		return nil, err
	}
	parent, err := pool.get(parentDir)
	if err != nil {
		return nil, fmt.Errorf("creating private workspace %s: %w", filepath.Join(parentDir, name), err)
	}
	allocated := false
	defer func() {
		if !allocated {
			result = errors.Join(result, parent.release())
		}
	}()
	root := parent.root

	for {
		if err := root.Mkdir(name, 0o700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				name, err = randomOwnedWorkspaceName(prefix)
				if err != nil {
					return nil, err
				}
				continue
			}
			return nil, fmt.Errorf("creating private workspace: %w", err)
		}

		workspace := &ownedWorkspace{
			path:   filepath.Join(parentDir, name),
			name:   name,
			parent: parent,
		}
		childRoot, err := root.OpenRoot(name)
		if err != nil {
			return nil, fmt.Errorf("opening private workspace (retained at %s): %w", workspace.path, err)
		}
		workspace.identity, err = childRoot.Stat(".")
		closeErr := childRoot.Close()
		if err != nil {
			return nil, errors.Join(fmt.Errorf("identifying private workspace (retained at %s): %w", workspace.path, err), closeErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("closing private workspace %s: %w", workspace.path, closeErr)
		}
		allocated = true
		return workspace, nil
	}
}

// randomOwnedWorkspaceName creates the exclusive-child candidate used in both
// allocation and compatibility diagnostics when the parent cannot be opened.
func randomOwnedWorkspaceName(prefix string) (string, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generating workspace name: %w", err)
	}
	return prefix + strconv.FormatUint(binary.LittleEndian.Uint64(random[:]), 10), nil
}

func (p *workspaceParentPool) get(path string) (*ownedWorkspaceParent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errWorkspaceParentPoolAlreadyClosed
	}
	if parent := p.parents[path]; parent != nil {
		info, err := os.Stat(path)
		if err == nil && os.SameFile(info, parent.identity) {
			if parent.acquire() {
				return parent, nil
			}
			return nil, fmt.Errorf("acquiring workspace root %q: parent handle is closed", path)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("checking workspace root %q identity: %w", path, err)
		}
		p.retired = append(p.retired, parent)
		delete(p.parents, path)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("opening workspace root %q: %w", path, err)
	}
	identity, err := root.Stat(".")
	if err != nil {
		return nil, errors.Join(fmt.Errorf("identifying workspace root %q: %w", path, err), root.Close())
	}
	if p.parents == nil {
		p.parents = make(map[string]*ownedWorkspaceParent)
	}
	parent := &ownedWorkspaceParent{path: path, identity: identity, root: root, refs: 1}
	p.parents[path] = parent
	if !parent.acquire() {
		delete(p.parents, path)
		return nil, errors.Join(fmt.Errorf("acquiring workspace root %q: parent handle is closed", path), root.Close())
	}
	return parent, nil
}

// acquire retains the parent handle for one pool or workspace owner.
func (p *ownedWorkspaceParent) acquire() bool {
	p.refMu.Lock()
	defer p.refMu.Unlock()
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.root == nil {
		return false
	}
	p.refs++
	return true
}

// release drops one owner and closes the parent after its final owner leaves.
func (p *ownedWorkspaceParent) release() error {
	p.refMu.Lock()
	defer p.refMu.Unlock()
	p.refs--
	if p.refs != 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.root == nil {
		return nil
	}
	err := p.root.Close()
	p.root = nil
	return err
}

func (p *workspaceParentPool) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return p.closeErr
	}
	p.closed = true
	var errs []error
	for _, parent := range p.parents {
		if err := parent.release(); err != nil {
			errs = append(errs, fmt.Errorf("closing workspace root %s: %w", parent.path, err))
		}
	}
	for _, parent := range p.retired {
		if err := parent.release(); err != nil {
			errs = append(errs, fmt.Errorf("closing workspace root %s: %w", parent.path, err))
		}
	}
	p.closeErr = errors.Join(errs...)
	return p.closeErr
}

func canonicalWorkspaceParent(path string) (string, error) {
	canonical, err := filepath.EvalSymlinks(path)
	if err == nil {
		return canonical, nil
	}
	abs, absErr := filepath.Abs(path)
	if absErr != nil {
		return "", fmt.Errorf("resolving workspace root %q: %w", path, errors.Join(err, absErr))
	}
	return abs, nil
}

// Path returns the path presented to execution code for the owned workspace.
func (w *ownedWorkspace) Path() string {
	if w == nil {
		return ""
	}
	return w.path
}

// Preserve releases this workspace's ownership reference while leaving the
// directory in place. The shared parent closes after its remaining owners leave.
func (w *ownedWorkspace) Preserve() error {
	if w == nil {
		return nil
	}
	return w.releaseParent()
}

// Cleanup uses the retained parent handle and verifies child identity before
// emptying and removing the owned directory. A replacement with a different file
// identity present during the final check is retained, but because Cleanup holds
// FileInfo rather than an open child handle, it does not protect against file
// identity (inode) reuse. A same-UID process can still replace the leaf between
// that check and os.Root.Remove: Remove can unlink a regular file or symlink,
// or remove an empty directory, but refuses a non-empty directory.
func (w *ownedWorkspace) Cleanup() (result error) {
	if w == nil || w.parent == nil {
		return nil
	}
	defer func() {
		if result == nil || errors.Is(result, errWorkspaceOwnershipMismatch) {
			result = errors.Join(result, w.releaseParent())
		}
	}()

	parentRoot, closeParent, err := w.openParentRoot()
	if err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, closeParent())
	}()
	owned, err := w.ownsCleanupChild(parentRoot)
	if err != nil {
		return err
	}
	if !owned {
		return nil
	}
	childRoot, err := parentRoot.OpenRoot(w.name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("opening workspace cleanup directory %s: %w", w.path, err)
	}
	if err := w.emptyOwnedChild(childRoot); err != nil {
		return err
	}
	if w.beforeRemoveChild != nil {
		w.beforeRemoveChild()
	}

	return w.removeOwnedChild(parentRoot)
}

// CleanupAndRelease performs cleanup and relinquishes ownership even when
// cleanup fails, for callers that will not retain the workspace for retry.
func (w *ownedWorkspace) CleanupAndRelease() error {
	return errors.Join(w.Cleanup(), w.Preserve())
}

// ownsCleanupChild performs the first identity check before any cleanup
// operation follows a child pathname.
func (w *ownedWorkspace) ownsCleanupChild(parentRoot *os.Root) (bool, error) {
	info, err := parentRoot.Lstat(w.name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("checking workspace directory identity %s: %w", w.path, err)
	case !info.IsDir() || !os.SameFile(info, w.identity):
		return false, fmt.Errorf("%w: workspace directory replaced; residue retained at %s", errWorkspaceOwnershipMismatch, w.path)
	default:
		return true, nil
	}
}

// removeOwnedChild rechecks identity after the child handle closes because
// Windows cannot remove an open directory.
func (w *ownedWorkspace) removeOwnedChild(parentRoot *os.Root) error {
	stillOwned, err := w.ownsChild(parentRoot)
	switch {
	case errors.Is(err, errOwnedWorkspaceMissing):
		return nil
	case err != nil:
		return err
	case !stillOwned:
		return fmt.Errorf("%w: workspace directory replaced during cleanup; residue retained at %s", errWorkspaceOwnershipMismatch, w.path)
	}
	if err := parentRoot.Remove(w.name); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("removing workspace directory %s: %w", w.path, err)
	}
	return nil
}

func (w *ownedWorkspace) emptyOwnedChild(childRoot *os.Root) error {
	info, statErr := childRoot.Stat(".")
	owned := statErr == nil && info.IsDir() && os.SameFile(info, w.identity)
	if !owned {
		closeErr := childRoot.Close()
		return errors.Join(
			fmt.Errorf("%w: workspace directory identity changed; residue retained at %s", errWorkspaceOwnershipMismatch, w.path),
			statErr,
			closeErr,
		)
	}

	cleanupErr := w.removeContents(childRoot)
	closeErr := childRoot.Close()
	if closeErr != nil {
		closeErr = fmt.Errorf("closing workspace directory %s: %w", w.path, closeErr)
	}
	if err := errors.Join(cleanupErr, closeErr); err != nil {
		return err
	}
	return nil
}

// MatchesPath reports whether both the workspace child and its configured
// parent pathname still identify the directories retained by this ownership
// record.
func (w *ownedWorkspace) MatchesPath() bool {
	if w == nil || w.parent == nil {
		return false
	}
	parentInfo, err := os.Stat(w.parent.path)
	if err != nil || w.parent.identity == nil || !os.SameFile(parentInfo, w.parent.identity) {
		return false
	}
	info, err := os.Lstat(w.path)
	return err == nil && info.IsDir() && os.SameFile(info, w.identity)
}

func (w *ownedWorkspace) releaseParent() (err error) {
	w.release.Do(func() {
		err = w.parent.release()
		w.parent = nil
	})
	return err
}

func (w *ownedWorkspace) openParentRoot() (*os.Root, func() error, error) {
	w.parent.mu.RLock()
	if w.parent.root != nil {
		return w.parent.root, func() error {
			w.parent.mu.RUnlock()
			return nil
		}, nil
	}
	w.parent.mu.RUnlock()
	return nil, nil, fmt.Errorf("workspace root %q is closed while workspace remains owned", w.parent.path)
}

// removeContents clears entries through the retained child handle before the
// handle is closed for platform-compatible leaf removal.
func (w *ownedWorkspace) removeContents(root *os.Root) error {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return fmt.Errorf("reading workspace cleanup directory %s: %w", w.path, err)
	}
	var errs []error
	for _, entry := range entries {
		if err := root.RemoveAll(entry.Name()); err != nil {
			errs = append(errs, fmt.Errorf("cleaning workspace residue %s: %w", filepath.Join(w.path, entry.Name()), err))
		}
	}
	return errors.Join(errs...)
}

func (w *ownedWorkspace) ownsChild(parentRoot *os.Root) (bool, error) {
	info, err := parentRoot.Lstat(w.name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, errOwnedWorkspaceMissing
		}
		return false, fmt.Errorf("checking workspace directory identity %s: %w", w.path, err)
	}
	return info.IsDir() && os.SameFile(info, w.identity), nil
}
