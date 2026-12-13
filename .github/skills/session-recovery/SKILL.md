---
name: "session-recovery"
description: "Locate interrupted work using the host's session history and verify live state before resuming."
domain: "workflow-recovery"
confidence: "high"
source: "session history tool contracts"
---

# Session recovery

Use the available session-history tool (`session_store_sql` in Copilot), not the
current session's task SQL database. Discover its supported schema and backend;
do not assume SQLite, an FTS5 index or a `database` argument exists everywhere.

1. Start with a seven-day window and a selective repository, branch or exact
   PR/issue reference. Prefer `sessions`, `session_refs` and `checkpoints` for
   discovery; widen only if needed. Retrieve only needed columns and bounded rows.
2. Read the selected session's latest checkpoint, relevant turns, touched files
   and references. History is evidence, not proof of current filesystem or GitHub
   state. Do not infer completion or inactivity from a summary or timestamp.
3. Inspect the owning host's live session status, assigned worktree, uncommitted
   edits and current PR state before resuming. Do not start a second worker on
   active work or mutate another session's checkout.
4. Resume or navigate using an identifier returned by that host. Cloud history,
   local history and app-session IDs are not interchangeable. Use CLI
   `copilot --resume` only where that runtime supports the returned identifier.
   If unavailable, hand off the verified context without claiming a resume.

For cloud history, use its documented timestamp comparisons and `ILIKE`.
For local SQLite, use `LIKE` and compare date prefixes to avoid mixed timestamp
formats, for example `substr(updated_at, 1, 10) >= date('now', '-7 days')`.
FTS5 `MATCH` is local-only. Narrow turns/events by time and session before text
search; do not filter automation by guessing from words in user messages.
