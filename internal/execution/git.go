// Package execution: git resource materialization for the per-task workspace.
//
// Git resources let task authors check out a clean copy of a local git
// repository into the workspace before the agent runs. This is useful when
// developing skills that live inside the same repo whose code they need to
// reason about (e.g. azure-sdk-for-rust): rather than hand-crafting
// fixtures, the task can point at the local clone and get an isolated
// checkout for each run.
//
// Currently only the "worktree" strategy is supported. It uses `git
// worktree add --detach` against the local source repo, which is cheap
// (shares the same .git object store) and does not require network
// access. Additional strategies (HTTPS clone, ssh, submodules) can be
// added later behind the same GitResource interface.
package execution

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/microsoft/waza/internal/models"
)

// gitRollbackTimeout bounds cleanup after worktree creation without allowing
// cancellation of materialization to strand the newly registered checkout.
const gitRollbackTimeout = 10 * time.Second

const gitWorktreeOwnerMarker = "waza-worktree-owner"

type worktreeOperationGate struct {
	dir   os.FileInfo
	token chan struct{}
	users int
}

var worktreeOperations = struct {
	sync.Mutex
	active []*worktreeOperationGate
}{}

// Git can inspect another registration while it is still being created or
// removed. Coordinate Waza operations sharing that metadata, not whole tasks.
func lockWorktreeOperations(ctx context.Context, commonDir string, identity os.FileInfo) (func(), error) {
	worktreeOperations.Lock()
	index := slices.IndexFunc(worktreeOperations.active, func(gate *worktreeOperationGate) bool {
		return os.SameFile(gate.dir, identity)
	})
	var gate *worktreeOperationGate
	if index < 0 {
		gate = &worktreeOperationGate{dir: identity, token: make(chan struct{}, 1)}
		worktreeOperations.active = append(worktreeOperations.active, gate)
	} else {
		gate = worktreeOperations.active[index]
	}
	gate.users++
	worktreeOperations.Unlock()

	releaseRef := func() {
		worktreeOperations.Lock()
		defer worktreeOperations.Unlock()
		gate.users--
		if gate.users == 0 {
			index := slices.Index(worktreeOperations.active, gate)
			worktreeOperations.active = slices.Delete(worktreeOperations.active, index, index+1)
		}
	}
	select {
	case gate.token <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-gate.token
			releaseRef()
			return nil, fmt.Errorf("waiting for git worktree operations in %q: %w", commonDir, err)
		}
		return func() {
			<-gate.token
			releaseRef()
		}, nil
	case <-ctx.Done():
		releaseRef()
		return nil, fmt.Errorf("waiting for git worktree operations in %q: %w", commonDir, ctx.Err())
	}
}

// GitResource represents a materialized git resource that must be cleaned
// up when the engine shuts down. Implementations are returned from
// CloneGitResources.
type GitResource interface {
	// Cleanup removes the materialized resource (e.g. `git worktree
	// remove`). It is safe to call multiple times; subsequent calls are
	// no-ops.
	Cleanup(ctx context.Context) error
}

// CloneGitResources materializes each git resource into workspaceDir and
// returns handles that the caller is responsible for cleaning up via
// Cleanup(). If any resource fails to materialize, previously created
// resources in this call are cleaned up before returning the error.
//
// The caller must use Cleanup before independently removing workspaceDir.
// Engine-owned workspaces can instead remove the workspace through their
// handle and then prune Git bookkeeping without touching a pathname that may
// have been replaced.
func CloneGitResources(ctx context.Context, resources []models.GitResource, workspaceDir string, owners ...*ownedWorkspace) ([]GitResource, error) {
	if len(resources) == 0 {
		return nil, nil
	}

	if workspaceDir == "" {
		return nil, fmt.Errorf("workspace is not set")
	}
	cleanWorkspace := filepath.Clean(workspaceDir)
	var owner *ownedWorkspace
	if len(owners) > 0 {
		owner = owners[0]
	}

	created := make([]GitResource, 0, len(resources))
	for i := range resources {
		res := resources[i]
		if err := res.Validate(); err != nil {
			return nil, rollbackGitResources(ctx, created, owner, fmt.Errorf("git resource %d: %w", i, err))
		}

		target, err := resolveDest(cleanWorkspace, res.Dest)
		if err != nil {
			return nil, rollbackGitResources(ctx, created, owner, fmt.Errorf("git resource %d: %w", i, err))
		}

		switch res.Type {
		case models.GitResourceTypeWorktree:
			wt, err := gitWorktreeAdd(ctx, res.Source, res.Commit, target, owner)
			if err != nil {
				return nil, rollbackGitResources(
					ctx,
					created,
					owner,
					fmt.Errorf("git resource %d (worktree from %s): %w", i, res.Source, err),
				)
			}
			created = append(created, wt)
		default:
			return nil, rollbackGitResources(
				ctx,
				created,
				owner,
				fmt.Errorf("git resource %d: unsupported type %q", i, res.Type),
			)
		}
	}

	return created, nil
}

// resolveDest joins dest under workspaceDir and verifies it stays inside
// the workspace. dest must be non-empty for the worktree strategy because
// `git worktree add` requires the target path to NOT already exist, and
// the workspace directory has already been created by the engine before
// CloneGitResources is called.
func resolveDest(workspaceDir, dest string) (string, error) {
	if dest == "" {
		return "", fmt.Errorf("dest is required (worktree target must not exist; the workspace root has already been created)")
	}
	// filepath.IsAbs returns false for paths like "/foo" on Windows (rooted but
	// not fully qualified). Reject any path that starts with a separator too.
	if filepath.IsAbs(dest) || strings.HasPrefix(dest, "/") || strings.HasPrefix(dest, `\`) {
		return "", fmt.Errorf("dest %q must be a relative path", dest)
	}
	if containsTraversalSegment(dest) {
		return "", fmt.Errorf("dest %q must not contain '..' segments", dest)
	}
	resolved := filepath.Clean(filepath.Join(workspaceDir, dest))
	rel, err := filepath.Rel(workspaceDir, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("dest %q escapes the workspace", dest)
	}
	return resolved, nil
}

// containsTraversalSegment reports whether the slash- or os-separator-
// delimited path contains any `..` component (e.g. "foo/../bar", "../x",
// "x/.."). filepath.Clean would normalize these away before
// filepath.Rel-based checks could see them, so we look at the raw input.
func containsTraversalSegment(p string) bool {
	// Normalize separators so we catch both styles on every OS.
	parts := strings.FieldsFunc(p, func(r rune) bool {
		return r == '/' || r == filepath.Separator
	})
	for _, seg := range parts {
		if seg == ".." {
			return true
		}
	}
	return false
}

// gitWorktree wraps a `git worktree add` materialization so it can be
// cleaned up with `git worktree remove`.
type gitWorktree struct {
	sourceDir      string
	commonDir      string
	commonIdentity os.FileInfo
	target         string
	// targetIdentity binds pathname-based cleanup to the checkout created here.
	targetIdentity os.FileInfo
	// adminDir identifies the one metadata directory owned by this worktree.
	adminDir string
	// ownerToken binds cleanup to the registration whose metadata this handle created.
	ownerToken string
	cleaned    bool
}

// gitWorktreeAdd runs `git worktree add --detach <target> [commit]` against
// the source repository. Using `--detach` lets us check out branch names
// (e.g. "main") without conflicting with the same branch already being
// checked out in the source repo.
func gitWorktreeAdd(ctx context.Context, sourceDir, commit, target string, owner *ownedWorkspace) (*gitWorktree, error) {
	if sourceDir == "" {
		return nil, fmt.Errorf("source is required")
	}
	absSource, err := filepath.Abs(sourceDir)
	if err != nil {
		return nil, fmt.Errorf("resolving source path: %w", err)
	}

	commonDir, err := gitCommonDir(ctx, absSource)
	if err != nil {
		return nil, err
	}
	identity, err := directoryIdentity(commonDir)
	if err != nil {
		return nil, fmt.Errorf("identifying source git common directory %q: %w", commonDir, err)
	}
	unlock, err := lockWorktreeOperations(ctx, commonDir, identity)
	if err != nil {
		return nil, err
	}
	defer unlock()

	args := []string{"worktree", "add", "--detach", target}
	if commit != "" {
		args = append(args, commit)
	}

	if _, err := runGit(ctx, absSource, args...); err != nil {
		return nil, fmt.Errorf("git worktree add failed: %w", err)
	}

	worktree := &gitWorktree{sourceDir: absSource, commonDir: commonDir, commonIdentity: identity, target: target}
	adminErr := worktree.recordAdminDir()
	worktree.targetIdentity, err = os.Lstat(target)
	if err != nil {
		adminErr = errors.Join(fmt.Errorf("identifying git worktree target %q: %w", target, err), adminErr)
	}
	if adminErr != nil {
		return nil, rollbackGitWorktreeAdd(ctx, worktree, owner, adminErr)
	}
	return worktree, nil
}

// rollbackGitWorktreeAdd unregisters a newly created checkout with a cleanup
// context that survives cancellation. The caller still holds the add gate.
func rollbackGitWorktreeAdd(ctx context.Context, worktree *gitWorktree, owner *ownedWorkspace, cause error) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitRollbackTimeout)
	defer cancel()

	var rollbackErr error
	switch {
	case worktree.MatchesTarget() && (owner == nil || owner.MatchesPath()):
		rollbackErr = worktree.cleanup(cleanupCtx)
	case worktree.adminDir != "":
		rollbackErr = worktree.cleanupMetadata()
	default:
		rollbackErr = fmt.Errorf("git worktree target ownership changed during rollback")
	}
	return errors.Join(cause, rollbackErr)
}

// MatchesTarget reports whether the checkout path still identifies the
// directory materialized by git worktree add.
func (g *gitWorktree) MatchesTarget() bool {
	if g == nil || g.targetIdentity == nil {
		return false
	}
	info, err := os.Lstat(g.target)
	return err == nil && info.IsDir() && os.SameFile(info, g.targetIdentity)
}

func gitCommonDir(ctx context.Context, source string) (string, error) {
	commonOutput, err := runGit(ctx, source, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("resolving source git common directory: %w", err)
	}
	commonDir := strings.TrimRight(commonOutput, "\r\n")
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(source, commonDir)
	}
	canonical, err := filepath.EvalSymlinks(commonDir)
	if err != nil {
		return "", fmt.Errorf("resolving source git common directory %q: %w", commonDir, err)
	}
	return canonical, nil
}

func directoryIdentity(path string) (os.FileInfo, error) {
	// Stat the open handle so SameFile need not reopen a pathname on Windows.
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, statErr := dir.Stat()
	if err := errors.Join(statErr, dir.Close()); err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a directory", path)
	}
	return info, nil
}

// recordAdminDir captures and validates the metadata created by git worktree add.
func (g *gitWorktree) recordAdminDir() error {
	metadataRoot := filepath.Join(g.commonDir, "worktrees")

	gitFile, err := os.ReadFile(filepath.Join(g.target, ".git"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("reading worktree administrative reference: %w", err)
		}
		adminDir, findErr := g.findAdminDirByBacklink(metadataRoot)
		if findErr != nil {
			return errors.Join(
				fmt.Errorf("reading worktree administrative reference: %w", err),
				findErr,
			)
		}
		// Recover the registration for metadata-only rollback, but preserve
		// the missing .git error so an unverified directory is never admitted.
		return errors.Join(
			fmt.Errorf("reading worktree administrative reference: %w", err),
			g.recordAdminRegistration(adminDir),
		)
	}
	const prefix = "gitdir:"
	line := strings.TrimSpace(string(gitFile))
	if !strings.HasPrefix(line, prefix) {
		return fmt.Errorf("worktree administrative reference %q has unexpected format", filepath.Join(g.target, ".git"))
	}
	adminDir := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if !filepath.IsAbs(adminDir) {
		adminDir = filepath.Join(g.target, adminDir)
	}
	adminDir = filepath.Clean(adminDir)
	rel, err := filepath.Rel(metadataRoot, adminDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.Contains(rel, string(filepath.Separator)) {
		return fmt.Errorf("worktree administrative directory %q is not a direct child of %q", adminDir, metadataRoot)
	}
	return g.recordAdminRegistration(adminDir)
}

// findAdminDirByBacklink recovers a registration after workspace materialization
// removed the target before its .git file could be recorded.
func (g *gitWorktree) findAdminDirByBacklink(metadataRoot string) (string, error) {
	entries, err := os.ReadDir(metadataRoot)
	if err != nil {
		return "", fmt.Errorf("listing git worktree administrative directories: %w", err)
	}
	expected, err := canonicalWorktreeBacklink(filepath.Join(g.target, ".git"))
	if err != nil {
		return "", fmt.Errorf("resolving git worktree target backlink: %w", err)
	}

	var match string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		adminDir := filepath.Join(metadataRoot, entry.Name())
		gitdirPath := filepath.Join(adminDir, "gitdir")
		content, err := os.ReadFile(gitdirPath)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("reading git worktree backlink %q: %w", gitdirPath, err)
		}
		backlink := strings.TrimSpace(string(content))
		if !filepath.IsAbs(backlink) {
			backlink = filepath.Join(adminDir, backlink)
		}
		backlink, err = canonicalWorktreeBacklink(backlink)
		if err != nil {
			return "", fmt.Errorf("resolving git worktree backlink %q: %w", gitdirPath, err)
		}
		if backlink != expected {
			continue
		}
		if match != "" {
			return "", fmt.Errorf("multiple git worktree administrative directories refer to %q", g.target)
		}
		match = adminDir
	}
	if match == "" {
		return "", fmt.Errorf("git worktree administrative directory for %q was not found", g.target)
	}
	return match, nil
}

// recordAdminRegistration records a random ownership marker because filesystem
// identities can be reused after Git prunes a registration.
func (g *gitWorktree) recordAdminRegistration(adminDir string) error {
	info, err := os.Lstat(adminDir)
	if err != nil {
		return fmt.Errorf("checking worktree administrative directory %q: %w", adminDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("worktree administrative directory %q is not a directory", adminDir)
	}

	gitdirPath := filepath.Join(adminDir, "gitdir")
	gitdirInfo, err := os.Lstat(gitdirPath)
	if err != nil {
		return fmt.Errorf("checking worktree administrative backlink %q: %w", gitdirPath, err)
	}
	if gitdirInfo.IsDir() {
		return fmt.Errorf("worktree administrative backlink %q is a directory", gitdirPath)
	}

	// A 256-bit token makes accidental marker collision negligible while
	// remaining independent of reusable directory and file identities.
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return fmt.Errorf("generating worktree ownership token: %w", err)
	}
	ownerToken := hex.EncodeToString(tokenBytes)
	markerPath := filepath.Join(adminDir, gitWorktreeOwnerMarker)
	marker, err := os.OpenFile(markerPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("creating worktree ownership marker %q: %w", markerPath, err)
	}
	_, writeErr := marker.WriteString(ownerToken)
	closeErr := marker.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("writing worktree ownership marker %q: %w", markerPath, err)
	}

	g.adminDir = adminDir
	g.ownerToken = ownerToken
	return nil
}

func (g *gitWorktree) Cleanup(ctx context.Context) error {
	if g == nil {
		return nil
	}
	unlock, err := lockWorktreeOperations(ctx, g.commonDir, g.commonIdentity)
	if err != nil {
		return fmt.Errorf("cleaning git worktree %q: %w", g.target, err)
	}
	defer unlock()
	return g.cleanup(ctx)
}

func (g *gitWorktree) cleanup(ctx context.Context) error {
	if g.cleaned {
		return nil
	}
	if g.adminDir != "" {
		owns, err := g.ownsAdminRegistration()
		if err != nil {
			return err
		}
		if !owns {
			g.cleaned = true
			return nil
		}
		matches, err := g.matchesTargetBacklink()
		if err != nil {
			return err
		}
		if !matches {
			g.cleaned = true
			return nil
		}
		targetInfo, err := os.Lstat(g.target)
		if errors.Is(err, fs.ErrNotExist) {
			return g.cleanupMetadata()
		}
		if err != nil {
			return fmt.Errorf("checking git worktree target %q: %w", g.target, err)
		}
		if !targetInfo.IsDir() || !os.SameFile(targetInfo, g.targetIdentity) {
			return g.cleanupMetadata()
		}
	} else if !g.MatchesTarget() {
		return g.cleanupMetadata()
	}

	// --force handles the case where the worktree has uncommitted changes
	// or git considers the target locked for any reason.
	if _, err := runGit(ctx, g.sourceDir, "worktree", "remove", "--force", g.target); err != nil {
		// Leave cleaned=false so callers (and re-entrant cleanup paths)
		// can retry on transient git failures instead of leaking the
		// worktree silently.
		return fmt.Errorf("git worktree remove failed: %w", err)
	}
	g.cleaned = true
	return nil
}

// CleanupAfterWorkspaceRemoval unregisters only this worktree after handle-rooted
// cleanup removed it. It deliberately never passes target to git or prunes the
// repository, because either operation could affect unrelated worktrees.
func (g *gitWorktree) CleanupAfterWorkspaceRemoval(ctx context.Context) error {
	return g.CleanupMetadata(ctx)
}

// CleanupMetadata removes only metadata whose backlink still identifies this checkout.
// The marker check protects pruned-and-recreated registrations without locking
// adminDir on Windows. A same-UID replacement between verification and removal
// remains outside portable pathname removal guarantees.
func (g *gitWorktree) CleanupMetadata(ctx context.Context) error {
	if g == nil {
		return nil
	}
	unlock, err := lockWorktreeOperations(ctx, g.commonDir, g.commonIdentity)
	if err != nil {
		return fmt.Errorf("unregistering git worktree %q: %w", g.adminDir, err)
	}
	defer unlock()
	return g.cleanupMetadata()
}

func (g *gitWorktree) cleanupMetadata() error {
	if g.cleaned {
		return nil
	}
	if g.adminDir == "" || g.commonDir == "" {
		return fmt.Errorf("git worktree administrative directory was not recorded")
	}
	rel, err := filepath.Rel(filepath.Join(g.commonDir, "worktrees"), g.adminDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.Contains(rel, string(filepath.Separator)) {
		return fmt.Errorf("refusing to unregister git worktree administrative directory %q", g.adminDir)
	}
	owns, err := g.ownsAdminRegistration()
	if err != nil {
		return err
	}
	if !owns {
		g.cleaned = true
		return nil
	}
	matches, err := g.matchesTargetBacklink()
	if err != nil {
		return err
	}
	if !matches {
		g.cleaned = true
		return nil
	}
	if err := os.RemoveAll(g.adminDir); err != nil {
		return fmt.Errorf("removing git worktree administrative directory %q: %w", g.adminDir, err)
	}
	g.cleaned = true
	return nil
}

// ownsAdminRegistration verifies the random marker in the Git administrative
// directory, which remains distinct when Git recreates a pruned registration.
func (g *gitWorktree) ownsAdminRegistration() (bool, error) {
	if g.ownerToken == "" {
		return false, fmt.Errorf("git worktree ownership token was not recorded")
	}
	markerPath := filepath.Join(g.adminDir, gitWorktreeOwnerMarker)
	marker, err := os.ReadFile(markerPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading worktree ownership marker %q: %w", markerPath, err)
	}
	return string(marker) == g.ownerToken, nil
}

// matchesTargetBacklink verifies that reused administrative metadata still
// refers to the checkout path captured for this resource.
func (g *gitWorktree) matchesTargetBacklink() (bool, error) {
	gitdir, err := os.ReadFile(filepath.Join(g.adminDir, "gitdir"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading git worktree backlink %q: %w", filepath.Join(g.adminDir, "gitdir"), err)
	}
	backlink := strings.TrimSpace(string(gitdir))
	if !filepath.IsAbs(backlink) {
		backlink = filepath.Join(g.adminDir, backlink)
	}
	expected := filepath.Join(g.target, ".git")
	backlink, err = canonicalWorktreeBacklink(backlink)
	if err != nil {
		return false, fmt.Errorf("resolving git worktree backlink %q: %w", strings.TrimSpace(string(gitdir)), err)
	}
	expected, err = canonicalWorktreeBacklink(expected)
	if err != nil {
		return false, fmt.Errorf("resolving git worktree target backlink %q: %w", expected, err)
	}
	return backlink == expected, nil
}

func canonicalWorktreeBacklink(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	existing, rest := abs, ""
	for {
		if canonical, err := filepath.EvalSymlinks(existing); err == nil {
			return filepath.Clean(filepath.Join(canonical, rest)), nil
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
}

// runGit executes a git command and returns its stdout on success, or an
// error including the trimmed stderr text on failure.
func runGit(ctx context.Context, repoDir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repoDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", msg)
	}
	return stdout.String(), nil
}

// rollbackGitResources combines the materialization failure with any failures
// encountered while unregistering resources from the partial batch.
func rollbackGitResources(ctx context.Context, resources []GitResource, owner *ownedWorkspace, cause error) error {
	return errors.Join(cause, cleanupAll(ctx, resources, owner))
}

// cleanupAll gives partial materializations a bounded cancellation-independent
// cleanup attempt so a canceled request cannot strand earlier worktrees.
func cleanupAll(ctx context.Context, resources []GitResource, owner *ownedWorkspace) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitRollbackTimeout)
	defer cancel()

	var cleanupErrors []error
	for _, r := range resources {
		if err := cleanupGitResourceForWorkspace(cleanupCtx, r, owner); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("cleaning partial git resource: %w", err))
		}
	}
	return errors.Join(cleanupErrors...)
}
