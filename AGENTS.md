# Agent Instructions for waza Repository

## Overview

This repository contains `waza`, a CLI for testing and evaluating agent workflows,
custom agents, and skills with repeatable scenarios, graders, evidence, and CI
integration. The CLI and backend are implemented in Go at the repository root;
`web/` contains the React dashboard and `site/` contains the documentation site.
Runner contracts, artifact publication, and execution telemetry are part of the
current product surface.

When making changes, follow these guidelines to maintain consistency and quality.

## Squad Team

See [Meet the Squad](meet-the-squad.md) for current owners, the pinned Squad
tooling, and upgrade/verification procedures. `.squad/team.md` and
`.squad/routing.md` define the active team; `.squad/governance.md` defines bounded
collaboration and independent review. Persisted Fusion/MAI role assignments live
in `.squad/config.json`.

Implement work directly: do not invoke the Squad agent or role-play Squad
charters. Use at most one general-purpose subagent, with a stated goal, success
criteria, exact files, and a 30-minute budget (45 minutes maximum); if it has not
handed off by 45 minutes, take over and never reuse it. Every PR gets exactly one
independent agent-run code review from a different model family than the author,
in addition to any reviews the repository ruleset requires (Copilot pull request
review does not count as that review): a MAI-authored PR gets a `gpt-6*`
reviewer, a Fusion-authored PR gets `mai-code-2`, and any other author gets
Fusion (`hydrafusion`), then `mai-code-2`. Count the review only when the author's and reviewer's actual model families are confirmed to differ; if either is routed and unconfirmed, use the next option. Never use the author's model, and record the author and reviewer models in the PR. Do not
retry unrelated task, tool, permission, test, or execution errors. Historical
model directives are superseded.

## Project Tracking

**Keep issues and tracking up to date:**
- **Active feature tracker:** [#657 - Trustworthy regression testing](https://github.com/microsoft/waza/issues/657)
- **Delivery tracker:** [#866 - Roadmap delivery tracker](https://github.com/microsoft/waza/issues/866)
- **Historical platform roadmap:** [#8](https://github.com/microsoft/waza/issues/8) (closed)
- **PRD:** [docs/PRD.md](docs/PRD.md)
- When completing work, update the relevant GitHub issue
- Reference issue numbers in commit messages (e.g., `feat: Add tokens command #47`)

## Review-derived Engineering Standards

These standards come from the last 150 merged PRs reviewed on 2026-10-15
(merged 2026-07-27 through 2026-10-15): 106 dependency PRs and 44 other PRs,
including 310 review threads and the review bodies and conversation comments.
The links below identify representative feedback, not a claim that every
suggestion was accepted or every merged PR was defect-free. Check the final
disposition and current implementation before reusing a proposed fix.

### Preserve wire contracts and field presence

- Treat Go loaders, eval/task JSON Schemas, preflight, result writers, API DTOs,
  TypeScript guards, exports, and documentation as separate consumers. Update
  every affected consumer, including task/checkpoint graders and regrading.
- Distinguish omitted, null, empty, explicit zero/false, and populated values
  wherever the contract does. Preserve that distinction through copies and
  read/regrade/write cycles; do not repair invalid types into valid defaults.
  For strict identity-bearing profiles, validate original wire types, duplicate
  keys/aliases, Unicode, and numeric precision before lossy decoding.
- Keep legacy reader defaults separate from new writer versions. Eval, result,
  snapshot, and sidecar versions are independent; task YAML has no independent
  version negotiation. Do not apply a new strict profile to unrelated historical
  payloads or tighten an intentionally tolerant loader without a reviewed
  compatibility decision.

Sources: [nested grader/schema parity](https://github.com/microsoft/waza/pull/573#pullrequestreview-5237174677),
[presence lost during regrade](https://github.com/microsoft/waza/pull/652#discussion_r4266695291),
[legacy admission regression](https://github.com/microsoft/waza/pull/666#discussion_r4236249110).

### Resolve effective configuration once, then use it consistently

- Reuse shared resolution and validation instead of adding command-specific
  copies. Run, grade, preflight, trigger, migration, and API discovery must agree
  on the supported filenames, spec-relative paths, task overrides, filtered
  skills, and original CSV row identities. Honor configured file/glob settings.
- Resolve agent selection and policy from the same effective paths as execution.
  Preserve explicit disable/deny-all behavior, source-qualified tool namespaces,
  and per-run policy across initial/resumed/follow-up turns; do not leak mutable
  policy between tasks or baseline passes.
- When adding behavior-affecting configuration, audit `internal/cache/cache.go`.
  Hash the relevant effective configuration/content, including interacting flags,
  or explicitly bypass incompatible cached results. Test both cache-key changes
  and actual request/session propagation.

Sources: [run/grade CSV divergence](https://github.com/microsoft/waza/pull/671#discussion_r4252290593),
[effective skill selection](https://github.com/microsoft/waza/pull/670#discussion_r4262603609),
[cache invalidation](https://github.com/microsoft/waza/pull/627#discussion_r4122534791),
[policy namespaces](https://github.com/microsoft/waza/pull/596#discussion_r4096082837).

### Report only observed, complete evidence

- Missing scores, credits, provenance, or observations are unavailable, not zero
  or success. Preserve explicit recorded zero. Keep mock, authored, cached, and
  live evidence distinguishable; a digest or configured mock does not prove
  execution, reconstruction, dependency isolation, or real-world assurance.
- Use authoritative final SDK usage, not token-price estimates. Count each
  session once, distinguish cumulative snapshots from deltas, include discarded
  retries/judges/responders, and exclude cached historical billing from the new
  evaluation. Incomplete inputs must not become authoritative partial totals;
  offline regrading must preserve execution billing.
- Bind evidence to its actual eval/task/run/attempt, including cache-source
  lineage, before presenting it or invoking graders. A syntactically valid
  reference is not verified content. Withhold invalid claims explicitly and
  retain metadata-only/unverified labels when content cannot be checked.
- Preserve numeric precision in serialized results and CSV; presentation rounding
  must not change stored values or statistical decisions. Refresh related
  summaries/details consistently so one view cannot mix old and new evidence.
  On reload failure, clear obsolete success data or explicitly label it stale.

Sources: [incomplete credit totals](https://github.com/microsoft/waza/pull/632#discussion_r4146599574),
[cumulative usage](https://github.com/microsoft/waza/pull/632#discussion_r4186242485),
[precision in CSV](https://github.com/microsoft/waza/pull/632#discussion_r4146766118),
[evidence binding](https://github.com/microsoft/waza/pull/672#discussion_r4273301346).

### Keep offline validation pure and failures explicit

- Offline/static paths must not invoke runtime constructors that read ambient
  project configuration, fetch external schema references, launch processes, or
  call models. Reuse the offline parsers, `graders.ValidateConfig`, and
  `internal/schemaloader` rather than the default JSON Schema loader.
- Do not mutate caller-owned nested configuration while compiling/defaulting.
  Test offline paths with file/network/process sentinels and unchanged-input
  controls, rather than assuming an offline flag proves isolation.
- Inspect independent declarations even when one prerequisite is unresolved.
  Retain invalid and unresolved diagnostics; an external-reference denial must
  not mask another invalid configuration or turn it into a passing preflight.
  Validate only evidence consumed by the selected grader.
- Propagate errors with context and preserve cause classification. A permission
  denial, mock-finalization failure, cancellation, or publication error must
  agree with the final success flag, status, exit policy, and saved artifact;
  an error string attached to an otherwise successful result is insufficient.

Sources: [hidden constructor I/O](https://github.com/microsoft/waza/pull/666#discussion_r4234415065),
[validator input mutation](https://github.com/microsoft/waza/pull/666#discussion_r4234334808),
[invalid-error precedence](https://github.com/microsoft/waza/pull/671#discussion_r4263654272),
[failure status](https://github.com/microsoft/waza/pull/635#discussion_r4167750297).

### Make filesystem and lifecycle guarantees match the implementation

- Use `filepath.Rel`/appropriate locality checks, not string prefixes, and apply
  each field's existing native-platform path contract. For confined reads/writes,
  retain rooted directory/file handles through the operation; checking a path
  and reopening it later does not prevent symlink or replacement races.
- No-overwrite creation requires exclusive leaf creation and appropriate parent
  admission. Cleanup may remove only verified invocation-owned entries, never
  competing replacements. Test write/close/unlink failures and report locatable
  sensitive residue rather than claiming successful cleanup.
- State the exact supported guarantee: exclusive creation is not a whole-scaffold
  transaction; `os.Rename` is not a universal atomic/durable publication contract;
  file identity or size alone does not prove stable content. Document partial
  output and unsupported platforms when stronger guarantees are out of scope.
- Keep cancellation, active-request bookkeeping, resource release, and final
  usage capture ordered and bounded. Use deterministic barriers/fault injection
  to test races and late failures, not sleeps alone.

Sources: [checked-path reopening](https://github.com/microsoft/waza/pull/668#discussion_r4235735682),
[parent-path escape](https://github.com/microsoft/waza/pull/670#discussion_r4250512652),
[unsafe cleanup ownership](https://github.com/microsoft/waza/pull/666#discussion_r4284754024),
[late cancellation](https://github.com/microsoft/waza/pull/667#discussion_r4272285506).

### Review dependency upgrades as integration changes

- Check upstream tagged contracts/advisories, peer and engine requirements,
  coordinated module families, and CI/container/deploy runtime versions. Migrate
  affected callers in the same change; do not hide incompatibility with casts,
  weakened tests, or an unrelated dependency downgrade.
- Keep manifests and lockfiles synchronized using the package manager. Preserve
  the existing version-range strategy unless changing it is deliberate. SDK
  updates also require checking the embedded CLI version, generated platform
  bundles/companions/licenses, and non-billing startup/protocol coverage.
- For releases, verify version files, extension/registry metadata, changelog,
  release notes, and comparison links all describe the same actual release.

Sources: [major API break](https://github.com/microsoft/waza/pull/684#discussion_r4252093562),
[runtime and peer requirements](https://github.com/microsoft/waza/pull/603#discussion_r4052816070),
[embedded SDK/runtime mismatch](https://github.com/microsoft/waza/pull/609#discussion_r4052815169),
[coordinated modules](https://github.com/microsoft/waza/pull/566#discussion_r3886209518),
[stale release metadata](https://github.com/microsoft/waza/pull/527#discussion_r3787431986).

### Preserve measured performance characteristics

- Optimize the production lifecycle at representative scale. Retain focused Go
  benchmarks with `-benchmem`; include construction, refresh, or serialization
  when production repeats that work. For dashboard changes, measure the relevant
  production bundle, DOM, or browser path. Compare against current `main` with
  interleaved runs rather than relying on a reusable-object microbenchmark alone.
- Scope caches and compiled state to the smallest real lifecycle: a grading pass,
  immutable assurance case, dashboard snapshot/refresh, or one staging call.
  Bound entries by admitted input/configuration, cache only validated successes,
  and replace refresh state transactionally. Use content identity when file
  metadata is insufficient; do not expose cached pointers/slices mutably or leak
  state between tasks, runs, or workspaces.
- Make expensive work lazy only through an explicit path whose callers do not
  consume the omitted result, such as metadata-only skill parsing, per-schema
  validation, or non-home route loading. Preserve general API behavior, wire
  field presence, ordering, errors, ownership checks, and accessibility. For
  large histories or captures, reduce repeated copies, per-item serialization,
  and DOM growth without dropping source data.

Sources: [production-lifecycle regex benchmark](https://github.com/microsoft/waza/pull/849),
[transactional dashboard projections](https://github.com/microsoft/waza/pull/858),
[explicit metadata-only parsing](https://github.com/microsoft/waza/pull/843),
[bounded trend-chart DOM](https://github.com/microsoft/waza/pull/856),
[owned capture buffers](https://github.com/microsoft/waza/pull/833).

## Building and Testing

> **Requires Go 1.27.5 or later**, matching `go.mod`. Go 1.27 language features and standard library APIs are safe to use. If you want to rely on features or stdlib additions introduced after Go 1.27, first bump the `go` version in `go.mod` to that minimum version.

The ordinary `cmd/waza` tests and `go test ./...` also require **Node.js 22.18+
or 24+** on `PATH`. The interoperability conformance test executes the retained
upstream TypeScript assertion oracle using Node's type stripping; it needs no
npm packages or inference. Missing Node is a test failure, not a skipped oracle.

```bash
# From the repository root, using Bash (Git Bash on Windows)
make build
```

`make build`, `make test`, `make install`, and `bash build.sh` install the locked
dashboard dependencies on a clean checkout. Later local runs reuse
`web/node_modules` until `web/package.json` or `web/package-lock.json` changes.
Use `make web-deps-force` to recover from a stale or corrupt dependency tree.
CI and release workflows continue to run `npm ci` explicitly on clean checkouts.

Direct `go build`, `go vet`, and `go test` commands do not build embedded dashboard
assets: run `make build-web` first when those assets are missing or stale. Use
genuine dashboard builds for asset tests and delivery, not compilation stubs.

`web/dist/index.html` is tracked; its hashed assets are ignored. Inspect the
generated diff after a build. Deliver matching physical assets for dashboard
changes; for unrelated builds, restore only your own generated changes to their
pre-build bytes. Preserve existing edits and never force-add ignored bundles.

Before staging explicit paths, inspect `git status --short`, `git diff --stat`,
and `git diff --check`. Do not stage dependency directories or tooling scratch
such as `.impeccable/`; remove only task-owned scratch, not pre-existing work.

### Offline Go checks

Before Go tests, reuse the same rejecting Copilot runtime guard as CI. This
subshell disables live-test opt-ins without changing the parent shell, proves
the guard can launch, and fails if a test attempts to use the runtime:

```bash
(
  set -euo pipefail
  offline_dir="$(mktemp -d)"
  trap 'rm -rf -- "$offline_dir"' EXIT
  runner_os=""
  if [ "$(go env GOHOSTOS)" = windows ]; then
    runner_os=Windows
  fi
  offline_env="$(RUNNER_TEMP="$offline_dir" RUNNER_OS="$runner_os" bash .github/scripts/go_offline_env.sh)"
  while IFS= read -r setting; do
    export "$setting"
  done <<< "$offline_env"

  make test
  if [ -e "$COPILOT_CLI_PATH.invoked" ]; then
    echo "Offline tests attempted to launch the Copilot runtime." >&2
    exit 1
  fi
)
```

`make test` builds the dashboard before running Go tests. For focused tests or
other Go checks from the matrix below, prepare assets with `make build-web` and
replace `make test` inside this guarded block with the applicable commands.
The compatibility corpus also requires Git and a working `python3` or `python`.
Intentional live evaluations are separate, explicitly authorized work, not an
offline validation step.

### Regression evidence and required checks

Test the public path that carries the changed behavior, not only its helper:
CLI input to saved JSON, orchestration to captured SDK session configuration,
or persisted artifacts through the actual API to the UI. Handwritten browser
fixtures must also have producer/API contract coverage; do not use a mocked
response that production cannot emit. Assert the actual downloaded CSV/JSON,
row-scoped values, rendered navigation, and relevant failure status.

Use known-good, deliberately bad, and alternative-valid controls. Assert setup
actually changed the intended input and that the test inspected at least one
row/event. Cover absent/null/empty/zero, nested scopes, repeated calls,
initial/resumed sessions, configured paths, and LF/CRLF where relevant. Exact
output checks need anchored whole-value matchers and near-miss negatives.
Compatibility requires an independent frozen oracle, not two outputs from the
same changed implementation; preserve historical fixtures and normalize only
documented volatile fields.

Sources: [helper-only coverage](https://github.com/microsoft/waza/pull/627#discussion_r4122534702),
[impossible API fixture](https://github.com/microsoft/waza/pull/652#pullrequestreview-5512674815),
[independent compatibility oracle](https://github.com/microsoft/waza/pull/669#discussion_r4234045201),
[vacuous assertion](https://github.com/microsoft/waza/pull/394#discussion_r3496954092),
[LF/CRLF setup failure](https://github.com/microsoft/waza/pull/669#issuecomment-6088610941).

Format only changed Go files with `gofmt -w` before running checks. Run focused
tests while iterating, then the applicable completion gates:

| Change | Required checks |
|---|---|
| Instruction-only prose (`AGENTS.md`, Copilot instructions) | `git diff --check`; verify referenced paths, commands, and consistency between both instruction files. No Go/frontend build is required. |
| Go code | `go vet ./...`, `NO_COLOR=1 go test ./...`, `make lint`; add `-race -count=1` coverage for affected concurrency/lifecycle packages. |
| Existing workflow, loader, grader, result, or billing behavior | `NO_COLOR=1 make test-compat` in addition to the Go checks; see [the compatibility contract](docs/COMPATIBILITY.md). |
| Dashboard | From `web/`: `npm run lint`, `npm run build`, `npx --no-install playwright test --project=chromium --retries=0`. |
| Published site | From `site/`: `npm run build`, `npm run test:e2e -- --project=chromium --retries=0`. |
| Documentation examples | Build the current CLI with `make build`, then run `npm --prefix site run test:examples` with `WAZA_BIN` set to the absolute built executable path; follow the offline example job in [site CI](.github/workflows/site-ci.yml). |
| CI/workflow | Exercise changed filters, environment, failure branches, and test discovery; verify new specs actually run rather than trusting a green skipped job. Declare explicit workflow `permissions` and per-job `timeout-minutes` when adding/changing workflows. |
| Dependencies/releases | Run affected Go/site/dashboard gates and verify generated assets and version/changelog metadata agree with the actual diff. |

A missing tool, skipped test family, or unexecuted step is not a passing check.
`make lint` uses the fail-closed `.github/scripts/lint.sh` entrypoint, including
configuration verification with the exact-version-gated binary's embedded
schema and the complexity ratchet; it requires `RUNNER_TEMP` to name an existing
scratch directory. Preserve that validation when changing lint tooling.
Offline gates must explicitly disable live-test opt-ins
and prove that the chosen runtimes work. `ENABLE_COPILOT_TESTS=false` alone does
not prevent ordinary SDK execution; use the [offline Go setup](#offline-go-checks).
Never claim native Windows coverage from cross-compilation or Unix tests.

## CI/CD

Repository protection/rulesets are authoritative for required checks and
approvals. Read the active rules with
`gh api repos/microsoft/waza/rules/branches/main`; do not assume workflow display
names are the required status contexts. Go validation is defined in
the single `.github/workflows/go-ci.yml`; preserve required native-platform tests
and lint. It covers PRs to every base and pushes to `main`, `develop`, `dev`, and
`insider`; do not reintroduce a duplicate Squad PR validation workflow.
Superseded PR runs are cancelled per workflow/event/ref, not release publication.

PR applicability is computed from the tested merge and both parents by
[the completeness plan](.github/workflows/pr-completeness-plan.yml), which
selects the applicable validation families. [Completeness admission](.github/workflows/pr-completeness-admission.yml)
requires source-bound receipts from the same workflow run and attempt.
Preserve this wiring when changing CI: an unrelated green job, a stale receipt,
or a skipped applicable family is not evidence that the current PR is complete.
Go CI also runs on `merge_group` (`checks_requested`): a queued group always
runs the full tier and reports `Lint`, `ubuntu-latest`, `windows-latest` and
`completeness / PR completeness` on the queue head, with a run-scoped
concurrency group so one group never cancels another. PR pushes without
`ci:full-suite` use the interim fast tier (lint, builds and affected-package
tests), which cannot satisfy the required contexts on its own.
`Lint` keeps its required name; platform and completeness results use suffixed
names that cannot satisfy their required contexts. On PRs, a head labeled
`ci:full-suite` runs the full sharded suite and reports those required names;
adding the label to an open PR starts that run on its current head.

The [independent review check pilot](docs/CI-CD-GUIDE.md#independent-review-check-pilot-planned)
is not active until its App checks are verified on both the PR test-merge
commit and the synthetic queue head. Keep native human ownership of
CI-privileged paths. The pilot requires changing the App to checks-only
write access; it must not approve, push or merge, and no reviewer receives
its key. Do not drop the general approval and last-push requirements before
the coordinator verifies the rollout.

When changing sharding or release wiring, preserve exhaustive, exactly-once
selection, same-run receipts and source restoration, atomic coverage, rejecting
runtime checks, native Windows execution, and failure on missing, skipped or
cancelled validation. Refresh timing inputs only from complete successful runs,
retaining run, attempt and source commit. The workflows and their executable
controls are authoritative for topology and artifact formats:

- `bash .github/scripts/go_test_shard_test.sh`
- `bash .github/scripts/go_remaining_shard_test.sh`
- `go test -count=1 ./.github/scripts` (inside the offline Go setup)
- `bash .github/scripts/release_gate_test.sh`

Keep fixed mock-integration admission strict: complete offline preflight and
fresh saved results, consistent statuses and scores, no runtime/evaluation
errors, skips or cached tasks. Exit 1 alone cannot distinguish grader failure
from task/runtime failure. Never weaken the evidence checks or runtime guard
to accept it. Offline harness results are not live agent-quality evidence.

The Go lint job uses `.github/scripts/lint.sh` to require configuration
validation with the exact-version-gated binary's embedded schema before running lint.
It explicitly checks the root-module `./...` and `./.github/scripts/...` package
union, including tests, on Linux/amd64 and Windows/amd64 without revision filters
or diagnostic caps. Exact gocyclo
admission and shrink-only baseline maintenance are documented in
[the contributor lint procedure](docs/CI-CD-GUIDE.md#full-tree-lint-and-shrinking-complexity-debt).
When upgrading golangci-lint, update the workflow version and the script's
version check together; there is no separate schema pin.
Run `make complexity` before pushing Go changes; after reducing complexity,
regenerate the baseline with the shrink-only `make complexity-shrink`.

### Repeated failures become checks

Every repeated CI or review failure gets a deterministic lint, test or check
that would have caught it, delivered with its fix or in a linked follow-up.
"Repeated" means the same failure class seen twice, across PRs, heads, shards or
reviews. Fixing the instance alone is not done.

- Choose the cheapest check that fails before review or the full suite: a
  linter setting (also update the pinned contract in
  `internal/lintbaseline/config.go`), a rule in
  `.github/scripts/review_rules_test.go`,
  `.github/scripts/review_script_rules_test.go` or
  `.github/scripts/review_api_rules_test.go`, a focused regression test, a
  workflow contract test, or a fast-tier step.
- Name the check in the fix PR and link it from the failure's issue. For
  infrastructure or flaky failures, the check can be a bounded retry or
  diagnostic guard, provided a test proves it is wired in.
- For recurring regressions it admits (failures tied to a changed line), CI
  Doctor applies `ci:prevention-check` and adds a required `Prevention check`
  section; do not close such an issue until that section names a merged check.
  Failures without a changed line, such as module-proxy stream errors, never
  get that label; add their check directly, as
  [#1385](https://github.com/microsoft/waza/issues/1385) does with a bounded
  module-download retry.
- Record mechanized review findings in
  [Review findings mechanized](docs/CI-CD-GUIDE.md#review-findings-mechanized).

### PR size and stacking

The default PR size is **400 changed lines or fewer** (additions plus
deletions). Generated files (gh-aw `*.lock.yml`, `web/dist/`), dependency
lockfiles (`package-lock.json`, `go.sum` and similar) and golden/fixture data
(`testdata/`, `fixtures/`, `golden/`, `*.golden`) are excluded; source code in
those directories (`.go`, `.ts`, `.js`, `.sh`, `.py`, `.html`, `.sql` and
similar) still counts,
and a rename counts unless both paths are excluded. Larger work ships as a stack of layers, each
independently reviewable and passing CI:

1. Branch layer N from layer N-1's pushed branch and target that parent branch
   (layer 1 targets `main`). Add a `stack: N/M` line to each PR body and link
   the other layers.
2. Land bottom-up. After a lower layer merges, retarget the next layer to the
   new base and refresh it by merging that base normally; never rebase or
   force-push pushed history.

Work that genuinely cannot be split instead carries a `size:large: <reason>`
line. The non-required `PR size` workflow (`.github/scripts/pr-size.cjs`)
applies these rules and fails, with guidance, above the limit when neither
marker is present. A marker must be a whole line (up to three leading spaces)
outside fenced code blocks and outside HTML comments that begin a line, such as
the PR template's examples; inline code and mid-line comments are not parsed.
It also fails, regardless of markers, when GitHub cannot list every changed
file (over 3,000 files). The check runs the PR's own copy of the script, so it
is self-attested guidance; run the checker from the base commit before ever
making it required.
The release planner (`waza-planner.md`) sizes each ready issue at design time
and, above the limit, records the ordered stack layers in one comment on the
issue. It keeps unsplittable work not ready until the issue's scope is split;
`size:large` is a justified PR exception, not automatic planner readiness.

## Releasing

[docs/RELEASE.md](docs/RELEASE.md) is the authoritative release procedure.
The `azd-publish` skill prepares metadata only; it does not replace the
qualification, tagging, publication, and verification gates in that procedure.
Perform the every-release beginner-deck check in [`.docs/README.md`](.docs/README.md).
The learning-material handoff is nonblocking and may be split into
authorized linked PRs, but the handoff must record the exact generator merge
SHA and state that a source-only PR did not regenerate the `.pptx`.

Before qualification, settle the milestone and backlog, approve the release
tracker with `release:ready`, then make the dated release-metadata change the
exact commit intended for the tag; tag admission requires the approval that the
candidate run's readiness receipt recorded, or an admin or maintainer override
on the tracker for that commit and scope (see docs/RELEASE.md). Keep
`version.txt`, `extension.yaml`, changelog, README, release pages, samples,
documentation tests, and e2e expectations consistent. Use the same full
40-character source frontier in the changelog and release article; preserve
historical inspection dates. Keep draft/pending labels out of shared navigation.

`web/dist/index.html` and its favicon must match a clean dashboard build for
the release source. Web dependency changes can stale the tracked entrypoint and
fail exact-source qualification. If stale, rebuild with the locked dependencies
using `npm ci && npm run build` in `web/` with Node 22 as in release CI. Review
and land the generated tracked output, validate the PR in CI, and let release
qualification verify the clean-source match. Never hand-write hashed asset names.

Before dispatching Release Qualification, verify that the committed
`version.txt` and `extension.yaml` agree. The manual path in
`.github/workflows/release-qualification.yml` takes only `candidate_sha` and
reads the candidate version from that commit's `version.txt`; there is no
separate manual version to update. Dispatch for the exact current `main` SHA, or,
after `main` moves on, for the release-metadata commit from a pinned
`release-candidate/vX.Y.Z` branch (see
[candidate qualification](docs/RELEASE.md#candidate-qualification-without-publication)),
and tag only that qualified commit; `release.yml` tag admission refuses any other.
Evidence covers only that commit: changing the
candidate's source, or newer release metadata on `main`, requires a new candidate.
Inspect each publisher and its artifacts independently: a failed overall
workflow can follow successful external publication. For policy-denied
registry-sync PR creation, follow the run/attempt-bound handoff artifact while
the separate Registry sync PR job waits; preserve its exact head/body and use
an authorized account, never credentials in Actions. Timeout or API/identity
failure remains a failed release. Retry only the verifier after inspection,
not publication. See [the handoff procedure](docs/RELEASE.md#policy-restricted-registry-sync-handoff).
Before any retry, inspect existing
tags, releases, registry state, and artifacts; do not assume a rerun is safe.
If native smoke was skipped, dispatch native-platform evidence separately and
describe a same-source rebuild as such, not as testing the published bytes.
Update registry-version guidance with the registry entry, and relabel the
release article only after publication is verified. Record source/tag SHA,
asset details, and relevant run IDs. The Pages publication gate and its trigger
conditions are documented in [docs/RELEASE.md](docs/RELEASE.md).

Main is squash-only; required checks must pass on the current PR head. PR
pushes without `ci:full-suite` run the fast tier; at merge-lane admission the
lane adds the label, which starts the full suite on the current head without
a push (see
[the fast tier guide](docs/CI-CD-GUIDE.md#fast-pr-tier-and-the-full-suite-at-merge-lane-admission)).
Once the native merge queue is live on `main`, sessions enqueue an approved PR
whose head is green on the full tier (still promoted with `ci:full-suite`)
using `gh pr merge <n> --auto`, instead of merging after a base refresh; the
queue's full-tier run on the merge-group head gates the merge (see
[the merge queue guide](docs/CI-CD-GUIDE.md#native-merge-queue)). Do not use
`--admin` to skip the queue.
Do not merge the base into a ready PR only to refresh it outside the lane.
Refresh a stacked PR by merging the current base normally.
Never rebase or force-push pushed history. Forward lag between the
payload base and the base GitHub merged is accepted automatically, except on a
retarget, which must test its new base exactly. A remaining
"Merge parents do not match event base and head" error means a wrong head
parent or a tested base that does not descend from the event base; refresh the
head rather than weakening admission.

On Windows, if documentation tests fail only on CRLF input, rerun them from an
LF `git archive` export before attributing the failure to the source. Use
`git -c core.longpaths=true status` to avoid path-length artifacts. If the
configured npm feed cannot restore locked packages, report site/dashboard
builds and Playwright as not run locally and rely on required CI; do not claim
unexecuted checks passed.

## Fixture Isolation

Keep task workspaces isolated: copy fixtures into a fresh temporary workspace
for each task, never modify the original `--context-dir`, and release the
workspace after execution.

CLI tests additionally allocate their temporary storage outside project ancestry,
even when `TMPDIR` points into a checkout. Their `TestMain` fails closed if the
canonical fixture path inherits `skills/`, `.waza.yaml`, or `.git`. Tests that
exercise default discovery must also change into their fixture directory.
Remove any fixture allocated with `os.MkdirTemp` through
`internal/testutil/fixturedir.RemoveAll`, which keeps `t.TempDir`'s tolerance
for transient external Windows holders (enforced by a review rule).
`ENABLE_COPILOT_TESTS=false` only disables explicitly gated integration tests;
it does not disable the production SDK execution path. Deterministic CLI gates
must also use an absolute, verified `COPILOT_CLI_PATH` that rejects runtime launch.

For MCP process-test failures, distinguish CLI build time, OS process creation,
and protocol exchange/shutdown time. Record elapsed phases and context state
before cleanup; label invocation setup as `setup_elapsed` and context observed
immediately after `Start` returns as `post_start_ctx_err`. Inspect output buffers
only after `Wait` joins their copy
goroutines. An empty-stderr exit or a test's total duration does not establish a
protocol failure. Retain fresh production-CLI execution and existing deadlines
while diagnosing startup delays; a diagnostic-only pass is not a root-cause fix.
Compiled adapter admission controls record the same setup, process-start, wait,
and context phases while retaining their 15-second invocation deadline and
existing exit assertions.

## Documentation Requirements

**Use Mermaid for all diagrams** in markdown files (docs, design docs, plans). No ASCII art diagrams.

Update directly affected documentation, examples, tests and telemetry with the
change. Update `docs/PRD.md` for scope changes and this file for process changes.
Use the [required checks](#regression-evidence-and-required-checks) for validation;
do not rebuild unrelated surfaces for instruction-only prose.

| Change Type | Required Doc Updates |
|---|---|
| New CLI command or flag | README.md Commands section, `site/` CLI reference, docs/GUIDE.md |
| Changed CLI behavior | README.md, `site/` guides, docs/GUIDE.md, affected tutorials |
| New/changed dashboard view | `site/` dashboard guide, regenerate screenshots, docs/DEMO-GUIDE.md |
| Changed eval YAML schema | README.md YAML section, `site/` eval-yaml reference, example files |
| New grader | README.md "Available Grader Types" section, `site/` graders page, docs/GUIDE.md |
| New sensei/dev feature | `site/` sensei guide, README.md |
| New data in results JSON | Check if dashboard (`web/`) needs a new view, column, or chart to surface it |

New CLI commands and flags also need
`site/src/content/docs/reference/cli.mdx`. Update the relevant tracker and verify
deployed documentation after merge; close issues only when their scope is complete.

### Screenshot Maintenance

When dashboard UI changes, regenerate screenshots:
```bash
cd web && npm run refresh:docs-media
cd ../site && npm run refresh:docs-media
```
These explicit media-refresh commands save screenshots to `docs/images/` and
`site/public/images/`. Routine browser discovery excludes screenshot-only specs,
rather than emitting skipped results that fail strict execution receipts. Mixed
specs retain their assertions without updating tracked media.

Verify every referenced screenshot destination, including its `site/public/`
copy where used, against the current UI and fixture. Keep the tracked dashboard
entrypoint and its actual embedded hashed assets from the same build; compile
stubs are not evidence of a working dashboard. Do not force-add ignored bundles
or describe old screenshots as regenerated.

Validate copied documentation examples through the real schemas/loaders and
check commands against actual `--help`, exit policies, and configured filenames.
New site pages need sidebar entries and links that preserve the configured
`/waza` base; test rendered navigation, not just successful HTML generation.
Keep detailed workflows canonical and link to them rather than duplicating
instructions across README, guides, and agent files.

Sources: [invalid copied YAML](https://github.com/microsoft/waza/pull/672#discussion_r4249063333),
[deployed-base link](https://github.com/microsoft/waza/pull/666#discussion_r4236175862),
[wrong screenshot destination](https://github.com/microsoft/waza/pull/632#discussion_r4146731214),
[duplicated guidance](https://github.com/microsoft/waza/pull/633#discussion_r4168690483).

## Code Ownership and Review

### CODEOWNERS File

The [.github/CODEOWNERS](.github/CODEOWNERS) file is the source of truth for
reviewer assignment. Read it instead of maintaining another owner list here.

### Required review and completion gates

- [ ] Review the full final diff, including inherited/stacked changes. Preserve
  `.github/PULL_REQUEST_TEMPLATE.md`; make scope, dependencies, implemented
  public surfaces, known limitations, and validation match what will merge.
- [ ] Record exact commands and results with the tested commit/tree and platform.
  Distinguish local results, parent-head evidence, skipped/blocked checks, and
  actual current-head CI. Do not relabel infrastructure failures or stale
  generated output as success.
- [ ] Read all paginated review bodies, conversation comments, and inline threads,
  including **Previously missed** and suppressed findings. Zero open threads,
  a green summary, or an earlier approval does not prove there are no findings.
- [ ] Give each substantive finding a disposition: verified fix with regression
  evidence, demonstrated non-reproduction, or an explicitly agreed scope
  deferral with limitations/follow-up recorded. Reply in the original thread;
  do not resolve a finding merely because the PR is old, merged, or green.
- [ ] After the last source/base update, refresh affected checks, generated
  artifacts, and review evidence. Inspect actual test execution/skips, especially
  Windows behavior and newly added browser specs. Fix new findings even when
  older checks passed; do not weaken assertions or retry unchanged code to
  conceal a product failure.
- [ ] Obtain the independent approvals and required checks enforced by the
  repository. An author's comment is not self-approval; workflow-start approval
  is not code review. Do not bypass protection or use admin merge without
  explicit user authorization, and never treat approval override as permission
  to waive failing checks or unfinished work.

Sources: [summary-only blockers despite zero threads](https://github.com/microsoft/waza/pull/671#issuecomment-6156624122),
[stale PR scope](https://github.com/microsoft/waza/pull/666#discussion_r4235635705),
[workflow approval distinction](https://github.com/microsoft/waza/pull/648#discussion_r4185388508),
[final-head evidence and author review](https://github.com/microsoft/waza/pull/672#pullrequestreview-5525720515).

### Branch Protection

Read the active rules described under CI/CD before handing off a PR to `main`.
Honor required checks, code-owner/independent approvals, stale-review dismissal,
and thread resolution. Auto-merge is not a substitute for these requirements
and must not be enabled without the user's request.

## Commit Messages

Use conventional commits:
- `feat:` New feature
- `fix:` Bug fix
- `docs:` Documentation only
- `ci:` CI/CD changes
- `chore:` Maintenance tasks
- `refactor:` Code restructuring

**Reference issues:** `feat: Add tokens command #47`
