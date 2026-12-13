---
on:
  schedule:
    - cron: weekly on thursday around 15:00
  workflow_dispatch:
  skip-if-match: 'is:issue is:open "gh-aw-workflow-id: functional-pragmatist" in:body'

permissions:
  contents: read
  issues: read
  pull-requests: read
  copilot-requests: write

network:
  allowed:
    - github

imports:
  - uses: shared/issue-report-only.md
    with:
      labels:
        - type:enhancement
        - type:infrastructure
        - go
        - squad:linus
      title-prefix: "[functional-pragmatist] "
  - shared/reporting.md
  - shared/waza-continuous-improvement.md
  - shared/waza-go-source-analysis.md

description: "Weekly read-only review of concrete, idiomatic Go simplification opportunities"
emoji: 🔄
engine:
  id: copilot
  bare: true
  model-provider: github
model-routing: false
name: Functional Pragmatist
strict: true
timeout-minutes: 30
max-turns: 18

observability:
  otlp: false

jobs:
  agent:
    timeout-minutes: 30
  detection:
    timeout-minutes: 10

source: github/gh-aw/.github/workflows/functional-enhancer.md@76e616912995a1c563702517489fae7737ef7e4c
source-sha: "76e616912995a1c563702517489fae7737ef7e4c"
---

# Functional Pragmatist - Idiomatic Go review

Report a narrow Go clarity, testability, or state-safety improvement when a
small functional technique is genuinely clearer than the existing idiomatic Go.
This is not a broad functional-programming migration.

## Search for evidence

Focus on non-test production code under `cmd/waza/` and `internal/`. Consider
only opportunities where all of the following are true:

1. There is an observed risk, duplicated state transition, hidden dependency, or
   calculation mixed with effects at a specific location.
2. A smaller, idiomatic alternative has a concrete benefit: simpler control
   flow, safer initialization, a pure calculation boundary, or explicit
   dependency passing.
3. Existing callers and Waza behavior remain compatible, and the nearest tests
   or a proposed read-only reproducer establish the behavioral boundary.
4. A direct Go loop, local mutation, composite literal, or existing helper is
   not already clearer.

Reject cosmetic rewrites, whole-directory conversions, generic map/filter/reduce
helpers, functional-options changes without repeated optional configuration,
concurrency redesigns without a measured lifecycle problem, and any change
made only to resemble functional programming. Do not run Go tools, tests,
linters, builds, installations, or evaluators.

## Issue contract

If no evidence-backed opportunity survives, emit `noop`. Otherwise create at
most one issue with stable title `Idiomatic Go review: <package>/<concern>` and:

- Exact `path:line` evidence, current control/data flow, and affected callers.
- The specific Go improvement and why it is clearer or safer, with a small
  illustrative before/after diff.
- The smallest read-only reproducer or invariant that a future implementation
  must preserve.
- Testable acceptance criteria and an explicit non-cosmetic rationale.
- Stable fingerprint:
  `functional-pragmatist/<package>/<function-or-type>/<evidence-key>`.
- Routed owner, limitations, and report-only non-goals.

