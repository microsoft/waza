---
on:
  schedule:
    - cron: weekly on tuesday around 13:00
  workflow_dispatch:
  skip-if-match: 'is:issue is:open "gh-aw-workflow-id: typist" in:body'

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
        - type:bug
        - type:infrastructure
        - web
      title-prefix: "[typist] "
  - shared/reporting.md
  - shared/waza-continuous-improvement.md
  - shared/waza-typescript-analysis.md

description: "Weekly read-only type-contract review of Waza's authored TypeScript"
emoji: ✍️
engine:
  id: copilot
  bare: true
  model-provider: github
model: router
name: Typist
strict: true
timeout-minutes: 25
max-turns: 18

observability:
  otlp: false

jobs:
  agent:
    timeout-minutes: 25
  detection:
    timeout-minutes: 10

source: github/gh-aw/.github/workflows/typist.md@32b2b84e9ce772a62704655e0992fab5e6d76e74
source-sha: "32b2b84e9ce772a62704655e0992fab5e6d76e74"
---

# Typist - Waza TypeScript contract review

Adapt the upstream type-safety audit to Waza's real TypeScript surfaces:
`web/src/`, `web/e2e/`, `site/src/`, and `site/e2e/`. Do not generalize to
unrelated files or imply that every dynamic boundary must become statically
closed.

## Budget

`max-turns: 18` caps this run at 18 model invocations, including the
duplicate search and the terminal output. The cap is not extended.

- Use `view` and the declared shell commands, such as `cat`, `find`, `grep`,
  and `sed -n`. Undeclared commands such as `python3`, `node`, `jq`, and `npm`
  are denied: never try or retry them.
- Batch independent reads into one invocation.
- Consider at most three candidates and trace at most one in depth.
- Run the duplicate search once, for the chosen candidate only.
- By the 12th invocation, stop exploring and emit exactly one terminal output:
  `create_issue` only with complete evidence, otherwise `noop`.

## Analysis

1. Inventory authored `.ts` and `.tsx` files in the scoped trees and read their
   nearest TypeScript/React/Astro/Playwright configuration.
2. Search for duplicate or drifting wire shapes, unguarded `any`, repeated
   assertions at a boundary, missing discriminants, and values represented
   inconsistently across producer, consumer, and fixtures.
3. For each candidate, trace the type to a concrete source of truth: Go DTO or
   schema, JSON fixture, generated static data, API adapter, or explicit local
   contract. Check all material occurrences and the nearest tests.
4. Reject candidates where `unknown` is safely narrowed, a cast belongs to a
   controlled fixture, the types are intentionally different views, or the
   concern is configuration-only and already enforced.
5. Rank only by concrete contract risk, fix scope, and existing test evidence.

Do not run `tsc`, ESLint, Playwright, npm, a build, or any repository test.
Read-only source analysis is the only validation performed here.

## Issue contract

If no verified, untracked issue survives, emit `noop`. Otherwise create at most
one issue with stable title `Type contract review: <surface>` and:

- The exact `path:line` definitions and consumers, including the source of
  truth and every material mismatch.
- The current and intended type/guard shape in a small illustrative diff.
- The observable risk and a copyable static reproducer or trace.
- A bounded acceptance criterion, including which existing test family should
  protect the contract.
- Stable fingerprint:
  `typist/<surface>/<source-type>/<consumer-type>/<evidence-key>`.
- The affected area, evidence limitations, and report-only non-goals.

