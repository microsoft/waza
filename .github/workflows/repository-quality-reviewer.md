---
on:
  schedule:
    - cron: weekly on friday around 17:00
  workflow_dispatch:
  skip-if-match: 'is:issue is:open "gh-aw-workflow-id: repository-quality-reviewer" in:body'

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
        - quality
        - automated-analysis
        - type:infrastructure
        - squad:virgil
      title-prefix: "[repository-quality] "
  - shared/reporting.md
  - shared/waza-continuous-improvement.md
  - shared/waza-quality-analysis.md

description: "Weekly evidence-first review of one cross-cutting Waza quality standard"
emoji: 🔎
engine:
  id: copilot
  bare: true
  model-provider: github
model-routing: false
name: Repository Quality Reviewer
strict: true
timeout-minutes: 30
max-turns: 20

observability:
  otlp: false

jobs:
  agent:
    timeout-minutes: 30
  detection:
    timeout-minutes: 10

source: githubnext/agentics/workflows/repository-quality-improver.md@81c7fc3067c6907b3674b03be40435c3f1db89dd
source-sha: "81c7fc3067c6907b3674b03be40435c3f1db89dd"
---

# Repository Quality Reviewer

Review one cross-cutting Waza standard for a concrete, untracked gap. Adapt the
upstream focus-area idea, but prefer a small verified reproducer over a broad
repository report.

## Select and assess one focus

1. Use the ISO week to select one focus deterministically from the imported
   Waza quality list: wire contracts, effective configuration, offline purity,
   reproducer completeness, workflow reproducibility/security, or docs/examples.
2. Search existing issues and pull requests for the workflow prefix, focus,
   affected locations, and stable finding fingerprint.
3. Inspect at least the primary implementation and one related consumer or
   enforcement surface. Corroborate the claim with `AGENTS.md`, a schema, a
   contract test, a workflow receipt, or another authoritative local artifact.
4. Record observed facts and a copyable read-only reproducer. Do not turn a
   count, file absence, TODO, naming difference, or generic best practice into a
   defect without an actual Waza consequence.

If the selected focus has no actionable gap, emit `noop`; do not switch to
another focus merely to create an issue. Never run tests, builds, installs,
formatters, linters, or paid checks.

## Issue contract

When one verified, untracked gap survives, create at most one issue with stable
title `Repository quality: <focus>: <bounded-gap>` and:

- The selected focus, exact `path:line` evidence from the implementation and
  corroborating surface, and the Waza standard or contract involved.
- A smallest-scope reproducer, observed consequence, and alternative
  explanations that were checked.
- A focused recommendation and acceptance criteria. Do not present a blanket
  repository score or unsupported security/performance/coverage conclusion.
- Stable fingerprint:
  `repository-quality-reviewer/<focus>/<affected-surface>/<evidence-key>`.
- Routed owner, limitations, and report-only non-goals.

