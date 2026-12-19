---
on:
  schedule:
    - cron: daily around 7:00 on weekdays
  workflow_dispatch:
  skip-if-match: 'is:issue is:open "gh-aw-workflow-id: go-fan" in:body'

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
        - dependencies
        - type:infrastructure
        - ci-cd
      title-prefix: "[go-fan] "
  - shared/reporting.md
  - shared/waza-continuous-improvement.md
  - shared/waza-go-source-analysis.md

description: "Weekday evidence-first review of one direct Go dependency used by Waza"
emoji: 🐹
engine:
  id: copilot
  bare: true
  model-provider: github
model: router
name: Go Fan
strict: true
timeout-minutes: 30
max-turns: 40

observability:
  otlp: false

jobs:
  agent:
    timeout-minutes: 30
  detection:
    timeout-minutes: 10

source: github/gh-aw/.github/workflows/go-fan.md@cf672387375df3cb6eeb545f5debc5904d9bd6c4
source-sha: "cf672387375df3cb6eeb545f5debc5904d9bd6c4"
---

# Go Fan - Weekday Waza dependency review

Review one direct Go dependency at a time. Produce at most one issue, and only
when version-specific upstream evidence identifies a concrete Waza improvement.
Never mutate repository state or run repository tests.

## Keep upstream reads within the declared shell permissions

Use literal endpoints in plain `gh api --method GET` commands through the
guarded GitHub tool. Use `--jq` to select or decode fields in the response;
compare and sort the returned values during analysis, not in a shell pipeline.
Do not wrap upstream GETs in pipelines, loops, variable or command substitutions,
or scripts. The only compound form is a serial, GET-only `&&` chain for
repository metadata; make selected-module evidence reads standalone.

## Finish within the invocation budget

`max-turns` caps model invocations for the whole run, including the router's
model selection and the final safe output; an exhausted budget fails the run
without a report.

- Batch independent local reads (`grep`, `view`, `cat`) in one turn. Upstream
  `gh api` reads stay serial as described above.
- Resolve the latest stable tag in one read that filters and sorts numerically
  in `--jq`, for example
  `gh api --method GET 'repos/OWNER/REPO/git/matching-refs/tags/MODULE_PREFIXv' --jq '[.[].ref | ltrimstr("refs/tags/MODULE_PREFIXv") | select(test("^[0-9]+[.][0-9]+[.][0-9]+$"))] | sort_by(split(".") | map(tonumber)) | .[-1]'`.
- Read a large file such as a changelog once, in one bounded slice covering
  Waza's version through the latest version.
- Once Waza's call sites are cited, stop exploring local files; Waza's own
  documentation is not upstream evidence.
- Do not repeat a read that already succeeded, and do not retry a filtered or
  denied read.
- As soon as the evidence supports a conclusion, or required verification
  cannot proceed, emit exactly one terminal safe output: `create_issue`,
  `noop`, or `report_incomplete`. Never end the run without one.

## Select one direct dependency

1. Read `go.mod` and extract only direct requirements. Exclude `// indirect`.
2. Search the existing `[go-fan]` issues and pull requests. Treat recent closed
   issues as the round-robin history and select the first eligible module not
   covered by an open or recent report. A human rejection remains negative
   evidence; do not retry the same finding without new counter-evidence.
3. Resolve the upstream repository for each direct GitHub-hosted dependency.
   Keep every direct module as a separate rotation candidate, including modules
   in a Go monorepo. Deduplicate only repository metadata REST reads, so a
   shared upstream repository is read once. Through the declared guarded GitHub
   tool, issue exactly one read at a time:
   `gh api --method GET repos/OWNER/REPO --jq '{full_name,pushed_at}'`.
   Multiple serial read-only `gh api --method GET ...` commands may be chained
   with `&&` in the same ordinary tool call or command; the next GET starts only
   after the prior command succeeds, and the first failure stops the chain.
   This remains one read at a time, not parallel or concurrent `gh` fan-out. Do
   not use GraphQL. The declared guard and tool still decide permissions. Never
   use a failed call as unavailable metadata: stop the chain and report the
   failure as described below.
4. Assign the shared repository's successful `pushed_at` to each mapped module.
   Sort `MODULES` by `pushed_at` descending, then module path ascending. If a
   successful REST response genuinely omits `pushed_at`, preserve the existing
   module-path fallback ordering only for modules mapped to that response. Do
   not collapse modules that share a repository.
5. From that stable order, select the first module not reported during the
   preceding 30 days. If none is eligible, emit `noop`.

## Analyze actual Waza use

For the selected module:

1. Record the exact Waza version and active `go` directive.
2. Find every production import and material call site under `cmd/waza/` and
   `internal/`. Cite each one as `path:line`; count observed sites rather than
   estimating.
3. Through the declared guarded GitHub tool, use sequential read-only REST GETs
   for version-specific release, tag, and content evidence. Bind source and
   documentation citations to an immutable tag or commit revision. Match the
   exact Go module tag, prefix, and version, and retain prerelease filtering;
   a Go monorepo's root `releases/latest` may belong to a different module.
   For example, list candidate tags with a standalone
   `gh api --method GET 'repos/OWNER/REPO/git/matching-refs/tags/MODULE_PREFIXv' --jq '.[].ref'`.
   Compare stable major, minor, and patch numbers numerically; a lexical tail
   is not evidence of the latest version. For a permitted contents response,
   decode with `--jq '.content | @base64d'` rather than an external decoder.
   A filtered, empty, or otherwise unusable required response is not evidence.
4. Compare the exact version Waza uses with version-specific upstream API,
   release, migration, Go-version, peer-dependency, and changelog evidence.
5. On an actual permission denial, transport failure, or unavailable required
   verification, stop and call `report_incomplete` with concrete evidence:
   the attempted command or endpoint, repository, and observed error. Do not
   retry a denied call, bypass the proxy, invent a successful noop, or silently
   skip required evidence. This includes the first failure in an `&&` chain;
   identify the failed GET and do not continue with later reads.
6. Apply the imported Waza Go evidence contract.

Reject claims about vulnerabilities, breakage, deprecations, performance,
behavior, or compatibility unless the immutable upstream evidence establishes
them. Do not run `go list`, `go mod`, a build, an installer, a test, or an eval.

## Issue contract

Create exactly one issue only when the evidence supports a focused follow-up.
Use the stable title `Go dependency review: <module-path>` and include:

- A version table with exact Waza version, latest verified version, Go
  directive, release date, and supported upgrade path.
- A call-site table with `path:line`, API used, and observed purpose.
- Immutable upstream links, access date, and a copyable read-only reproducer.
- The affected area (for example `go`, `ci-cd`, or `area:cli`).
- An illustrative unified diff only when useful. Do not create a patch.
- Stable fingerprint:
  `go-fan/<module-path>/<exact-current-version>/<evidence-key>`.
- Validation limitations and non-goals: this run does not mutate, review, merge,
  release, publish, alter settings, or authorize dependency updates.

