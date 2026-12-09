---
# Waza-specific companion to the pinned upstream Go Fan source.
# It intentionally replaces the upstream Serena import with read-only text
# inspection and version-specific evidence requirements.
tools:
  bash:
    - cat go.mod
    - cat go.sum
    - find cmd/waza internal -type f -name "*.go"
    - grep -R -n --include="*.go"
    - grep -n
    - sed -n
---

## Waza Go evidence contract

- Separate observations, upstream facts, interpretation, and recommendation.
- Cite Waza evidence as `path:line`; cite dependencies by exact module path,
  selected version, release/tag, and access date.
- Compare actual call sites in `cmd/waza/` and `internal/` with version-specific
  upstream APIs. Do not use generic best-practice prose as a substitute.
- Read dependency metadata through the declared GitHub tool. Do not run
  `go list`, `go mod download`, tests, builds, or dependency installation.
- Identify the routing owner from `.squad/routing.md`, then verify the
  applicable charter through the common Waza context. If that evidence is
  absent at runtime, report the gap and avoid guessing ownership.
- Reject or qualify claims when the current Go directive, API, minimum Go
  version, peer dependency, or compatibility matrix is not satisfied.
- Prefer `noop` when the evidence supports no concrete follow-up.
- Never suggest writes, publishing, review, merge, release, or settings mutation
  as an effect of this workflow.

