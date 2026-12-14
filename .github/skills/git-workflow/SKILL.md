---
name: "git-workflow"
description: "Waza branch, worktree, and stacked-PR workflow."
domain: "version-control"
confidence: "high"
source: "Waza AGENTS.md and repository merge requirements"
---

# Waza Git workflow

Use the assigned worktree and branch. Do not switch another checkout, create
another branch inside an app-managed session, or assume an upstream Squad
`dev`/npm promotion model applies to Waza.

- Establish the intended PR base from the assignment or session. For an explicit
  stack, target the dependency branch and merge dependencies first; otherwise
  follow the repository's selected base. Never guess a replacement after failure.
- Squad issue branches use `squad/{issue-number}-{kebab-case-slug}` where the
  host permits naming. App-managed branch naming remains host-owned.
- Keep independent parallel changes in separate worktrees. Stage explicit
  task-owned paths and inspect the staged diff before committing.
- Follow `AGENTS.md#required-review-and-completion-gates` and
  `.github/PR_REQUIREMENTS.md`. Preserve the PR template and distinguish closing
  references from tracking-only links.
- Waza main is squash-only. Refresh pushed history by merging the current base,
  never rebasing or force-pushing it. Preserve required checks and approvals.
- [Stack only real dependencies on verified pushed parents.](../../../docs/CI-CD-GUIDE.md#merge-lane-and-stacked-prs)
  Independent PRs remain independent; refresh and merge only through an admitted merge lane.
- For `.squad/` writes, use the `coordinator-source-of-truth` skill's per-file
  ownership rules; not all state is append-only, and merge drivers do not prove
  semantic consistency.
- Clean up merged worktrees through the owning host only after checking for
  uncommitted work, active tasks and automation. Preserve session history.

Release and preview procedures remain in `docs/RELEASE.md`; this skill grants
no merge, publication, branch-deletion or cleanup authorization.
