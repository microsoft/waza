# CI/CD Integration Guide

This guide explains how to integrate waza evaluations into your CI/CD pipelines using GitHub Actions, Azure DevOps, and other platforms.

## Overview

Running waza evaluations in CI/CD allows you to:

- **Catch regressions** before merging pull requests
- **Benchmark skills** across multiple models in every PR
- **Track quality** metrics over time
- **Gate releases** on evaluation scores
- **Automate testing** without manual steps

## Waza repository native checks and stacked PRs

Changes larger than the 400-line default PR size ship as stacked layers; see
[PR size and stacking](../AGENTS.md#pr-size-and-stacking). The non-required
`pr-size.yml` workflow reports each PR's counted size and any `stack: N/M` or
`size:large` marker it finds. Its **Reject undeclared issue-closing keywords**
step checks the live PR body and commit messages for same-repository closing
references without a standalone `Fixes #N` declaration in the body (a bullet
containing only that declaration also counts). Body HTML comments are ignored;
backticks, indented code and unclosed `<!--` openers do not exempt references.
A PR with more than 250 commits fails the step because GitHub cannot list every
commit message. The job is not a required status check;
merge-time enforcement remains in the coordinator's merge gates.

Waza's single `go-ci.yml` workflow runs on pull requests targeting any base
branch, including feature branches used by stacked PRs. It retains the
`opened`, `synchronize`, and `reopened` activity types plus `edited` and
`labeled` (only a `ci:full-suite` label validates), without PR
branch or path filters. Push triggers cover `main`, `develop`, `dev`, and `insider`.
The former `squad-ci.yml` duplicated the same validation and has been removed.
Superseded PR runs are cancelled within the same workflow/event/ref. Push
validations use independent run-ID groups, so they neither serialize nor replace
pending push runs. Release publication is not cancelled by that PR policy.

Gate and aggregate jobs that must run after a dependency fails use a job-level
`!cancelled()` condition, never `always()`, in any workflow with
`cancel-in-progress` and in the local reusable workflows it calls. `always()`
jobs still start after the run is cancelled, so a superseded run keeps its
concurrency group and the new head's run stays pending (#1441).
`TestCancellableWorkflowJobsDoNotUseAlways` in
`.github/scripts/cancellable_job_conditions_test.go` enforces this. Step-level
`always()` receipt and upload steps are unaffected.

An `edited` event that changes the base (`github.event.changes.base`) is a full
validation run in the PR group, so retargeting a PR reruns the gate and cancels
the superseded run. Adding `ci:full-suite` to an open PR (a `labeled` event,
compared case-insensitively) is also a validation run in the PR group: it runs
the full tier on the unchanged head and cancels the in-flight fast run. A body-
or title-only edit, or adding any other label, uses its own run-ID group and
cannot cancel validation. Validation jobs are skipped on that run. Removing a
label (`unlabeled`) starts no run. GitHub records
the three original required validation jobs under their unevaluated conditional
name expressions, not the `PR metadata (<check> not selected)` strings declared
inside those expressions. These skipped entries are distinct from the required
contexts emitted by the separate carry-forward jobs below.

Branch rules evaluate required checks from the newest run of the workflow on
the PR head, so a skipped metadata run alone would hide the last push's results
and block merge. Each metadata-only run therefore re-reports the required
checks (`Lint`, `ubuntu-latest`, `windows-latest`, and
`completeness / PR completeness`) through
`.github/scripts/pr-metadata-carry-forward.cjs`:

- `PR metadata awaits validation` selects the most recently started validation
  run (or rerun attempt) of the same head SHA, ordered by `run_started_at`
  rather than run number, and waits until it finishes, up to 100 minutes.
  If eligible validation runs tie at the newest start time, selection fails
  closed because second-resolution timestamps cannot order their attempts.
  Metadata-only runs are excluded before checking for that ambiguity, and so
  are tied runs that completed as cancelled, such as the run concurrency
  cancels when a PR opens with a label. If exactly one tied run is left, it is
  the source; otherwise selection still fails closed.
- It downloads that run's newest unexpired source-bound completeness plan
  (`pr-completeness-plan-<run>-<attempt>`), resolved from the run's actual
  artifacts rather than job attempts: a partial rerun relabels retained jobs
  with the new attempt but keeps the original plan. A plan attempt above the
  run's latest attempt, a duplicate, or an expired newest plan fails. It attests that the plan names this
  repository, workflow, PR number, head SHA, base ref, and base SHA, and that the
  PR still has that head and base. A different PR that shares the head, or a
  base that advanced after validation, fails attestation.
- One `metadata-carry-forward` job per required check takes that check's name
  and mirrors that job's conclusion from the attested run only. A base retarget
  or a `ci:full-suite` label is a newer validation run, so later metadata
  events mirror its result.
- Failed, cancelled, skipped, missing, unattested, or unfinished validation
  fails the carried check. So does a head push, a base ref or base SHA change,
  or a closed PR. The script never reports success without a successful
  validation job of the same name in the attested run.

Each carried job writes a step-summary table and a notice or error annotation
naming the check, outcome, reason, and source run and job URLs. Use them to
trace a carried result to the validation that produced it.

This is an ordinary `pull_request` workflow with `contents: read` (the carry-forward
jobs add only `actions: read` and `pull-requests: read`), not
`pull_request_target` or release/dispatch workflows. The existing `Lint`,
`ubuntu-latest`, and `windows-latest` jobs, nine native Linux shards, exhaustive
test-selection/coverage verification, and exact-version-gated embedded-schema
lint checks remain required; enabling triggers is not evidence that native tests
passed.

After integrating a trigger fix into a stack, inspect actual runs on each final
PR head following a qualifying PR event. Existing runs are not retroactively
scheduled. Keep the stack and branch protection intact, and obtain current-head
native Linux/Windows results and independent approvals before merging.

The lint job runs the trigger regression test. Run it locally with
`go test -count=1 -v ./.github/scripts`; it checks default and feature-base
selection, excluded activity types, the union of prior push branches, and mutations of the
actual workflow sources. Shard and lint failure-handling checks use
`bash .github/scripts/go_test_shard_test.sh`,
`bash .github/scripts/go_remaining_shard_test.sh`, and
`bash .github/scripts/lint_test.sh`.

### Fast PR tier and the full suite at merge-lane admission

Before Windows Go tests start in either tier, the Linux **Fixture checkout
bytes** job checks the tested tree's Git index. All tracked files in a
`testdata/` directory must resolve to `eol=lf` (normally set with
`text eol=lf`) or `text` unset by `-text` for bytes Git must never normalize.
Use a directory or file rule rather than a repository-wide `testdata` default.
For byte-compared inputs outside `testdata/`, register the paths in
[the checker](../.github/scripts/check-fixture-eol.py) as well as in
`.gitattributes`. Stage the policy and fixtures, then run
`python3 .github/scripts/check-fixture-eol.py` locally.

PR pushes without `ci:full-suite` use
the interim fast tier; merge-lane admission selects the full sharded suite for
the merging head. The `WAZA_MERGE_QUEUE_ACTIVE` rollout gate in #1339 applies to the future
native queue, not this label-based path. PRs already labeled `ci:full-suite`,
merge groups, pushes and dispatches also run the full suite. Required contexts, strict
up-to-date status checks and review requirements are unchanged: a PR can merge
only after its exact merging head has a green full-suite run.

```mermaid
flowchart LR
  PR[PR head pushed] --> Fast[Fast tier: Lint, builds, affected tests]
  Fast --> Review[Approval and resolved threads]
  Review --> Admit[Lane admission: add ci:full-suite label]
  Admit --> Full[Full sharded suite on the same head]
  Full -->|required checks pass| Main[Merge to main]
```

The tier is chosen from the event payload and recorded in the source-bound plan:

| Event | Tier | Runs |
|---|---|---|
| `pull_request` without the `ci:full-suite` label | fast | `Lint`, Linux/Windows build and support checks, affected-package tests on both platforms, and the selected non-Go families |
| `pull_request` with `ci:full-suite` | full | `Lint`, Linux/Windows build and support checks, the native, remaining and Windows shards with exhaustive selection and coverage verification, and the selected non-Go families (affected-package tests do not run) |
| `merge_group` (`checks_requested`) | full | The same jobs as a `ci:full-suite` PR, planned against the queue head and its base, plus completeness admission |
| push, dispatch | full | `Lint`, both builds, and the native, remaining and Windows shards with coverage verification; Go CI's plan-selected family callers and completeness receipts run only for pull requests and merge groups |

Only the full tier reports the required names `ubuntu-latest`,
`windows-latest` and `completeness / PR completeness`. Fast-tier results use
distinct names: `ubuntu-latest (fast)`, `windows-latest (fast)` and
`completeness / PR completeness (fast)`, and the skipped full gates report as
`... (full suite at merge-lane admission)`. Because a skipped job counts as a
passing check and the newest run of a name wins, no fast or skipped job ever
uses a required platform or completeness name, so a fast-tier head shows those
contexts as expected and cannot merge. `Lint` is identical in both tiers. Metadata-only
carry-forward re-reports the suffixed names for a fast-tier source, and
completeness admission rejects a receipt from the other tier.

The tier is read from the event payload. Adding `ci:full-suite` is itself a
trigger: the `labeled` run validates the current head on the full tier and
reports the required names there, so lane admission needs no push (#1449).
When the label arrives with other labels, each label starts its own run; the
`ci:full-suite` run validates and the others carry results forward. The
coordinator verifies the plan's tier and exact head SHA rather than the live
label. Removing the label starts no run and returns later pushes to the fast
tier; already reported full-suite results stay on their head. A label added
with a workflow's `GITHUB_TOKEN` starts no run, so automation that adds
`ci:full-suite` must use a user or App token.

`.github/scripts/go_affected_packages.py` selects the affected packages
conservatively: changed Go packages and their reverse test dependencies; for
non-Go inputs, the owning or embedding package plus every package whose
sources name the file or a directory on its path; tests that build or run a
command (for example `go build ./cmd/waza`), which depend on that command's
whole closure; and every package (`./...`) for `go.mod`, `go.sum`, `go.work`,
`go.work.sum`, `Makefile`, `.gitattributes`, `.golangci.yml` or `.golangci.yaml`,
paths under `.github/workflows/`, `.github/scripts/go_*`,
`.github/scripts/complexity/` or `vendor/`, unresolved Go ownership, or a
`go list` error. Other `.github/` paths do not widen selection because Lint
runs those tests in every tier. Unreferenced paths can select no packages;
lint and both builds still gate them. An under-selection cannot merge untested code:
it surfaces as a failure in the admitted head's full run.

Declare directory walkers in `.github/scripts/go_read_roots.json`. A source
entry with only `walkers` records the fingerprint of its walker references
without changing default attribution. For a reviewed bound, add `roots`
(repository-relative paths, or `[]` for test-only walkers confined to temporary
files), `package` (a fingerprint of the Go files in the source directory), and
`evidence` explaining why **all** directory traversals in the source stay in
bounds. Review same-package callers too; keep repository-wide, externally
configurable, or ambiguous readers conservative. Non-traversal attribution
(Go ownership, imports, embeds, command consumers and source path references)
still applies. Unverifiable declarations never narrow selection.

Run `python -B .github/scripts/go_affected_packages.py --check-read-roots`
from the repository root. CI runs the same check; it reports the observed
fingerprint for missing or changed entries. Review the root and callers before
refreshing a fingerprint, and add positive and negative consumer controls.

Any edit to a Go file in a declaring source's directory changes its `package`
fingerprint. When every other part of the declaration still holds, the check
passes with a warning naming the source and its new fingerprint, and the
selector ignores that declaration's roots and attributes the source's reads
conservatively, as if it had no bound. That fallback only adds tests, so ordinary
package edits need no change to the owner-reviewed declarations file. Refresh
the fingerprint when you want the narrower selection back, after rechecking the
evidence against the edited package. Changed walkers and malformed or unsafe
declarations, including a malformed `package` value, still fail the check.

A docs-only pilot narrows this further. `.github/scripts/go_docs_only_classifier.py`
classifies the exact tested merge diff of a `pull_request`. The affected-tests
job then skips its Go package tests only when the classifier succeeds and
reports `docs-only`. That verdict requires every changed entry to be an
in-place 100644 edit of an allowlisted file, currently
`docs/EVIDENCE-STATES.md` and `docs/FEATURE-COVERAGE-2026-10-05-19.md`, with
prose-only old and new content. Any other path, mode, status or content, or a
classifier error, keeps the normal selection; Lint, both builds and the
documentation checks still run.

Merge groups and `ci:full-suite` heads never run this job, so they always run
the full suite. Widening the allowlist requires confirming that no Go source
reads the added file.

Both tiers accept forward lag between the payload base and the base GitHub
merged, and a retarget must test its new base exactly. The fast tier also
tolerates a live base that advanced past the tested merge, both in admission
and in metadata-only carry-forward. Full-tier admission requires the live base
to be the payload base or the tested base, and full-tier carry-forward requires
the edit event's live base to equal the recorded payload base. This is harmless
because fast names never satisfy required contexts. Source binding of the tested merge commit still
applies to both tiers.

### Native merge queue

Go CI subscribes to `merge_group` with `types: [checks_requested]`, so every
GitHub Actions required context reports on the queue head
(`gh-readonly-queue/main/pr-<n>-<base>`): `Lint`, `ubuntu-latest`,
`windows-latest` and `completeness / PR completeness`. The fast-tier predicate
requires a `pull_request` event, so a merge group always runs the full sharded
suite and never reports a suffixed name. Its concurrency group is scoped to the
run ID and never cancels, so one queued group cannot cancel another. PR and push
behavior are unchanged.

Completeness does not reuse the PR's earlier admission: the queue head is a new
commit. The merge group runs the same plan, receipts and admission in its own
run. The source binds the queue head and base SHAs, reads the PR number from the
queue ref, and requires the base to be an ancestor of the head instead of the
two-parent check. No PR API snapshot is admitted because the queue owns group
freshness. The lint complexity guard compares against the group's
`merge_group.base_sha`.

```mermaid
flowchart LR
  PR[Approved PR, fast tier green] --> Promote[Add ci:full-suite]
  Promote --> Head[Full tier green on PR head]
  Head --> Enqueue[gh pr merge --auto]
  Enqueue --> Group[merge_group checks_requested]
  Group --> Full[Full tier and completeness on queue head]
  Full -->|all required contexts pass| Main[Squash onto main]
  Full -->|any failure| Removed[Removed from queue]
```

`license/cla` comes from the `microsoft-github-policy-service` app, not Actions.
On 2026-12-16 it had reported a successful `license/cla` check on merge-group
commits in `microsoft/vscode` and `microsoft/semantic-kernel`. The first live
entry here must confirm it. Never self-post that context from a workflow.

Enqueuing still requires the PR rules: approval, resolved threads, the
other `pull_request` requirements and every required status check on the PR
head. Fast-tier heads never report `ubuntu-latest`, `windows-latest` or
`completeness / PR completeness`, so a PR must first be promoted by adding
`ci:full-suite`, which runs the full tier on its current head; the queue then revalidates the combined group. `gh pr merge <n> --auto` enables auto-merge, and
GitHub adds the PR to the queue once those requirements pass. The queue rule's merge
method applies, so no strategy flag is needed. `gh pr merge --admin` merges
directly and skips the queue's merge-group validation; do not use it. GitHub
documents bypass only as that direct merge, not as enqueuing a PR that lacks
approval. The `enqueuePullRequest` GraphQL mutation reports why an entry is refused.

Ruleset 15353552 has the `merge_queue` rule and strict up-to-date checks
disabled. Verify that the first queued group reports all five required
contexts before retiring the lane's base-refresh step. The `ci:full-suite`
promotion remains until the fast tier can satisfy PR-head required checks
without weakening the PR gate (the `WAZA_MERGE_QUEUE_ACTIVE` follow-up in
#1339).

#### Independent review check pilot (planned)

The [#1339](https://github.com/microsoft/waza/issues/1339) pilot replaces the
general approval with `independent-review`, pinned to App `6234645`
(`waza-review-pilot`). `GITHUB_TOKEN` would share the Actions identity with
other workflows; PR write access for the App would be unnecessary.

**Review and publication.** A read-only reviewer examines the immutable PR
diff and returns a structured verdict. Require a known author family and an
independent reviewer selected under [the repository's model policy](../AGENTS.md#squad-team),
with evidence of the actual reviewer model, family and any fallback. A
requested model or an `Auto` label alone is not evidence. Before activation,
add a separate non-model route: verify GitHub's Dependabot provenance or
require an authorized maintainer to attest human authorship for the exact
head. Both still get an independent pinned model review; an unknown agent
does not qualify. Review evidence binds the PR, head, base, run and attempt.
The default-branch publisher verifies the workflow identity, completed run
and attempt, and the workflow, prompt and imported review inputs at the exact
run source against the trusted default-branch versions. It reads the live PR
and refuses stale, ambiguous, malformed or blocking results. It treats PR
content and artifacts as data and never executes them. Prompt injection and
incorrect model verdicts remain possible; this is evidence of a separate
review, not proof of correctness.

**Evidence (v1).** A writer comments
`waza-review-author-v1 <head-sha> <model-id-or-human-or-dependabot>`. Both jobs
must verify it live. Posting a valid exact-head attestation triggers a new
review. Attest the effective author model. Fusion may route to any family,
including MAI, so a `hydrafusion` or `hydrafusion-max` attestation gets no
reviewer; MAI authors get `gpt-6.1-sol`. To replace a routed attestation,
delete it, then post the effective model. Until the current head has one writer
attestation of a model with an eligible reviewer, the PR job succeeds with an
"awaiting" notice and uploads no evidence, so no receipt is posted. It checks
attestation before waiting for GitHub's test merge, so conflicts or a slow
merge do not fail an unattested PR. Any attestation from a non-writer fails
the job, even beside a valid writer attestation, until a maintainer deletes
it. Malformed or conflicting attestations and a wrong-head triggering comment
also fail.
The reviewer fetches the target without checking it out. Its only input is
the test-merge patch with each changed function as context
(`--function-context`), so guards and early returns between hunks are
visible. Git reads attributes from the empty tree rather than the checkout,
so no repository content beyond the bound commits and the snapshot script
whose blob the publisher pins can change the patch bytes; runner state such
as the Git version is outside that pin. A whole-function patch over 96 KiB
falls back, with a notice, to the 3-line-context patch. If that is still over
96 KiB and the PR changes `package-lock.json`, `npm-shrinkwrap.json` or
`go.sum`, those files' hunks are replaced by a `waza-lockfile-summary-v1`
section built from the base and test-merge blobs. Each record is JSON: every
changed lockfile value, with conventional registry tarball URLs shown as
their host and integrity truncated. `!` records flag a non-conventional or
re-hosted resolved URL, missing integrity, an integrity change without a
version or URL change, a new install script, a file mode change, and a
changed `go.sum` hash for one module version. A patch still over 96 KiB, or a
lockfile that cannot be summarized (npm lockfile v1, an unrecognized or
duplicated `go.sum` line), fails the job with an `Independent review
oversize` error. That route is to split the PR into a
[stack](../AGENTS.md#pr-size-and-stacking) whose layers each fit; the admin
lane stays limited to CODEOWNERS paths. The published check for that attempt
still reads "No eligible verdict"; the run link shows the oversize error. The
reviewer rejects LFS pointer changes. Apart from generated decks (below), a
binary file may change only at a
regular non-executable path under `docs/images/`, `site/public/images/` or
`web/public/`, and only as a PNG, JPEG, GIF or WebP matching its extension
whose structure parses with nonempty image data and nothing after its end
marker; any other binary,
including SVG, symlinks and appended payloads, fails the job. The check does
not decode pixels: the guarantee is a well-formed raster with nothing
appended, and valid images can carry arbitrary bytes in ancillary chunks
anyway, so decoding would add parser surface without strengthening it.
Allowed images
are omitted from the patch and listed in a trailing `waza-binary-summary-v1`
section, one JSON record per file with its path, old and new blob IDs and
sizes (`null` for an absent side). A generated deck, a regular
non-executable `.docs/<name>.pptx`, is instead read as a zip and replaced by a
`waza-pptx-summary-v1` section ([#1847](https://github.com/microsoft/waza/issues/1847))
before that manifest. Its JSON records give the deck's old and new blob IDs and
sizes, each changed part with its sizes and kind, the added and removed
relationships of each changed relationship part (including the package's
`_rels/.rels`), and the removed and added tags (each with the text that
follows it) of a changed `[Content_Types].xml`, `ppt/presentation.xml` or
`docProps` part. Slides follow `p:sldIdLst` order: identical slides align
first, the rest pair by title text, and lines align only inside a pair. Each
changed, added or removed slide opens with a `slide` line giving its old and
new numbers, so an inserted slide is listed once and a line moved to another
slide is reported on both. Title, body and notes lines carry the paragraph's
level and bullet elements as marks. An `element` line names a hyperlink
(including an action-only link), a bullet outside a paragraph, a `p:cSld` or
`p:cNvPr` with attributes other than `id` (shape names, alternative text,
tooltips), or any element with an `r:` attribute, with every attribute except
`id`, `r:` values resolved to relationship type and target, and inside a
paragraph its code-point offset or its text run's start-end span. These lines
keep document order, so pointing a slide at another existing part or changing
a link's trigger, position or alternative text is reported; purely visual
formatting is not. Every presentation, slide, notes and relationship part the
summary reads must be one well-formed document whose tags nest and close in order, whose prefixes are bound in scope, and
which binds the DrawingML, PresentationML and relationships namespaces only to
`a`, `p` and `r`, judged from decoded attributes. A relationship part holds
only `Relationship` elements under a root that declares only the package
relationships namespace, with unique Ids and internal targets that exist in
the deck. A
new or changed part must be
a slide, notes or relationship part, `ppt/presentation.xml`,
`[Content_Types].xml`, `docProps/app.xml` or `docProps/core.xml`, or a verified
PNG, JPEG, GIF or WebP under `ppt/media/` or `docProps/thumbnail.*`; any other
added, changed or removed part, such as a layout, master, theme or chart,
fails the job, as does a changed slide or notes part that `p:sldIdLst` does
not reach on each side that has it, or a slide ID outside the presentation's one
`p:sldIdLst`. Encryption, ZIP64, comments, extra fields,
unsafe or duplicate part names (a byte-order mark stays part of a name),
inconsistent headers, more than 16 MiB decompressed, and XML with a DTD,
comment, CDATA, stray angle bracket, `hidden` or `show` attribute, dangling
reference, unbound prefix, noncanonical namespace binding, unmatched tag, or
non-whitespace text outside a text run also fail. A PR whose
only changes are binary,
including a deck, still
fails as empty. The verdict's source carries `reviewSha256`, the SHA-256 of
the complete diff for verdicts without findings. For verdicts with findings,
it also binds the ordered findings (without dispositions) and the exact cited
context sent to the confirmer. The publisher reconstructs the input from the
bound commits and rejects a verdict whose digest differs. An incomplete review and a
review with blocking findings are distinct nonpassing artifacts. The reviewer
accepts one tool-free response: a single answer message, or commentary chunks
of one API request ending in its final answer. See the
[v1 validator](../.github/independent-review/verdict-v1.cjs).

**Second-family confirmation ([#1694](https://github.com/microsoft/waza/issues/1694)).**
A MEDIUM or HIGH finding from one model family blocks only after a second
family confirms it. When the deciding reviewer returns findings, the first
available model in `gpt-6.1-sol`, `claude-haiku-5.5`, `mai-code-2`, skipping the
author's and the reviewer's families, receives the findings, the same diff,
and the regular UTF-8 files they cite from the exact test-merge commit
used for the diff. The reviewer gets no extra files. Context is limited
to 8 KiB of JSON per file and 81 KiB total. For oversized files, the
enclosing Git function context is included where it fits, using the
same test-merge line numbers as the findings.
Missing files, unavailable context, and omitted citations
are labeled rather than silently truncated. The confirmer treats all of
this as untrusted data and answers `confirmed` or `refuted` for each finding.
Its runtime model must equal the
requested model. Unavailable and unconfirmed confirmers are recorded, and the next
one is tried. A confirm reply must be the contracted JSON object, or exactly one
code fence, untagged or tagged `json`, holding it with nothing before or after.
Any other reply, including prose, text around the JSON, a repeated key and a
fenced review reply, is recorded as `invalid`, and the next confirmer is tried. Reviewer
candidates fall back the same way. If no candidate replies validly, the job fails
with an explicit error and writes no verdict. Each invalid reply logs one
fixed-format reason to stderr. For a reply that is not JSON it names the shape:
`empty`, `fenced block`, `text around JSON`, `truncated or malformed JSON` or
`prose`. The reply text itself is never logged.
verdict.json then keeps
`findings`, each with a `disposition`, and a `confirmer` chain recording the
second model. The verdict is `pass` only when every finding is `refuted`; the
publisher reports those findings as advisory in the check output. Any
`confirmed` finding, or no available confirmer (every finding `unverified`),
keeps the verdict `findings`, so the gate never weakens silently.

A wrong `refuted` passes a PR, while a missing answer only blocks it, so a
confirmer must answer correctly as well as in the right format. The Claude
confirmer was chosen from
[probe run 52887542391](https://github.com/microsoft/waza/actions/runs/52887542391)
([#1830](https://github.com/microsoft/waza/issues/1830)), which replayed recorded
confirm inputs in Actions with the unchanged prompt:

| Model | Valid JSON | Exactly one fence | Refuted a finding that was later fixed |
|---|---|---|---|
| `claude-sonnet-5.5` | 4 of 15 | 1 | 9 of 9 |
| `claude-haiku-5.5` | 5 of 7 | 2 | 2 of 7 |
| `claude-sonnet-5` | 4 of 7 | 1 | 4 of 6 |
| `gpt-6.2-sol` | 7 of 7 | 0 | 2 of 7 |

The last column counts every readable answer, including replies the contract
rejects; `claude-sonnet-5.5` answered three such findings three times each.
`claude-opus-5.5`, `claude-opus-5.6` and `claude-sonnet-5.6` were not available.
The samples are small, a later fix does not prove a finding was real, and the
probe had no known-false findings. A gpt author reviewed by `mai-code-2` has
`claude-haiku-5.5` as its only confirmer: `claude-sonnet-5.5` is deliberately not
a fallback, so an invalid reply leaves the findings `unverified` and blocking.
Probe a model the same way before adding it.

**Two commits, one required context.** Publish the PR result on its head SHA.
A December 17, 2026 probe found GitHub rejected test-merge-only checks and
accepted head checks; it also regenerated test merges with unchanged parents.
As with human approval, a push needs a new review but a base advance does not.
The recorded base is the test merge's first parent, which must be reachable
from `main` even when the PR API reports an older base SHA. The second parent
must be the PR head. The base is for audit; merge-group CI tests the
combination. The [maintainer dispatch](../.github/workflows/independent-review-dispatch.yml)
takes a PR number and its current head SHA on `main`; the dispatch name
binds even artifactless failures. Automatic PR runs produce evidence only.
The [dispatch publisher](../.github/independent-review/publish-pull.cjs) verifies
provenance and the v1 verdict, then updates the head check by attempt start time.

On `merge_group`, the [queue workflow](../.github/workflows/independent-review-queue.yml)
runs one job with no checkout, token permissions or model call, and its
completion triggers the
[queue publisher](../.github/independent-review/publish-queue.cjs). The
publisher trusts only the current attempt of that workflow on a
`gh-readonly-queue/main/pr-<n>-<base>` ref. It reads membership from the live GraphQL queue entries,
never from squash commits or run metadata. Starting at the group head, it
walks each entry's base back to live `main` and requires each squash commit's
only parent to be that base. For each member, the PR must still be open,
non-draft and on `main` at the queued head. Every App check on that head must
carry a v1 binding for that PR and head, and the newest by attempt start time
must pass. Its recorded base must be an ancestor of live `main`. Before writing, the publisher repeats the
evaluation. It writes `success` if nothing changed, or if the group only shrank
because earlier members merged: every missing member must be merged at its
queued head with its merge commit on live `main`, the first evaluation's base
must still be on `main`, and the remaining members, heads and receipts must be
unchanged and passing. Any other change writes `failure`. If `main` moves while
a plan fails, for example because a member merged mid-evaluation, the publisher
plans again, up to three attempts. It checks for a newer
attempt again just before writing and never overwrites one. All reads use `GITHUB_TOKEN`;
the App token only writes the check. The `queue` job in
`independent-review-publish.yml` runs this publisher.

**Human boundary.** CODEOWNERS covers workflows, local actions, CI scripts
(including release helpers), and external gate inputs such as the strict
JSON parser and triage helper. Keep review helpers, rubric inputs and new
transitive CI policy dependencies owned. Keep `require_code_owner_review=true`
when general approvals become zero. GitHub's [ruleset documentation](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets#require-a-pull-request-before-merging)
describes mandatory approval for owned paths. The controlled
[Haven-AI test](https://github.com/d-hinders/Haven-AI/issues/2705#issuecomment-5584774813)
observed a blocked owned-path PR without approval while unowned controls
merged without approval under the same zero-count rule. That's external
evidence, not a Waza rollout result. Verify both cases in Waza and ensure an
eligible second owner can approve those paths when the primary owner is the
author. If native owner enforcement does not hold, keep the current approval
requirement until an independently enforced, path-scoped human gate exists.

**Operator rollout.** Leave current rules in force while landing the code and
proving the pilot:

1. Change App `6234645` from `pull_requests: write` to `checks: write`, keeping
   `metadata: read`; grant nothing else. Open the selected-repository
   installation PR for `apps/microsoft/waza-review-pilot.yaml` in
   `microsoft/github-operations` with `repositories: [waza]` and
   `expected_permissions: "checks=write, metadata=read"`.
2. Set up the `independent-review` Actions environment with a deployment
   branch policy allowing only `main`. For pinned App `6234645`, store the key
   as `INDEPENDENT_REVIEW_APP_PRIVATE_KEY` in that environment. Without it the
   publisher logs a notice and writes no check. Use the job's
   `GITHUB_TOKEN` with `actions: read`, `contents: read`, `pull-requests: read`
   and `checks: read` for run, commit, PR and receipt lookups. The App
   installation token is scoped to `waza` and used only to write checks.
3. With current rules still in force, prove that valid PR and queue results
   come from App `6234645` on the right SHAs and that stale, mismatched and
   missing evidence never produces a passing check. With the App check on the head,
   verify all existing contexts and enqueue eligibility on the PR, then all
   contexts on single- and multi-member groups. Test base advance, retarget
   and new push. Record each run ID, check-run ID and SHA on
   [#1339](https://github.com/microsoft/waza/issues/1339).
4. In ruleset `15353552`, append the required check with
   `context: independent-review` and `integration_id: 6234645` without
   replacing existing checks. Review the existing `always` bypasses for
   repository roles and the named user: a bypass defeats both the review
   check and the queue. Remove or restrict routine bypasses before claiming
   the gate applies to all merges; any retained emergency bypass is an
   explicit exception. Set `required_approving_review_count` to `0` and
   `require_last_push_approval` to `false` only after the App check works on
   both targets. Keep native code-owner and thread-resolution enforcement.
   Verify an ordinary PR can enqueue without an approval, and an owned PR
   cannot enqueue until an eligible owner approves.

To roll back without blocking merges, restore the previous approval rules
and ownership scope with eligible owners, and remove the required App
context before disabling the publisher or uninstalling the App. Record the
rollback on [#1339](https://github.com/microsoft/waza/issues/1339).
If the key is compromised, revoke it first: until the
rule is restored missing App checks block. Revoking the key does not retract
checks already written: stop new enqueues, clear suspect entries and restore
the previous approval rules before resuming. A leaked key can falsify checks
in the installed repository; it cannot push, approve or merge.

### Dependency updates (Dependabot)

Dependabot opens one native Monday `waza-dependencies` multi-ecosystem rollup
each week for root Go, `.adc-sdk` Go, site npm, web npm, and GitHub Actions.
GitHub Actions retains a seven-day cooldown. Security updates remain separate
from that weekly rollup. These PRs use the normal read-only CI token: there is no
auto-merge, so failed bumps are repaired, independently reviewed, and merged
only under branch protection. The `.github/scripts/dependabot_config_test.go`
contract test enforces the configuration shape and manifest coverage.

npm lockfiles must record tarballs from `https://registry.npmjs.org/`. If you
regenerate a lockfile through an authenticated mirror, rewrite any mirror
`resolved` URLs to the public registry before committing (the `integrity` hashes
are unchanged, and `npm ci` in CI verifies them). Dependabot cannot authenticate
to a private mirror and fails every npm update that resolves to one;
`TestDependabotLockfilesUsePublicRegistry` rejects such lockfiles.

Step B, a hosted repair/rollup agent, would require a GitHub App token. It is not
configured by this change.

### Release-feedback learning loop

The read-only [`pr-feedback-reflection.yml`](../.github/workflows/pr-feedback-reflection.yml)
workflow collects merged-PR feedback for the preceding stable-tag range and
uploads a 90-day evidence artifact with its taxonomy snapshot. The release
worker builds the source-linked ledger and deterministic report from that
contract; workflow behavior, schema, and artifact details are documented in
[`docs/RELEASE.md`](RELEASE.md#merged-pr-feedback-reflection).

### Regression proof on fix PRs

[`regression-proof.yml`](../.github/workflows/regression-proof.yml), the
`regression-not-proven` taxonomy check, runs a `fix` PR's changed tests and
fixtures against the merge base and writes the verdict to the job summary:
`regression_proof.sh` for `*_test.go` (with the rejecting Copilot runtime) and
`regression_proof_node.sh` for `*.test.cjs` and `*.test.mjs`. Both exit 0 PROVEN
(a changed test fails without the fix), 1 NOT PROVEN or 2 INCONCLUSIVE. The job
stays report-only until two releases pass without a false NOT PROVEN ([#1450](https://github.com/microsoft/waza/issues/1450)).

### Hosted quality checks

The [site build](../.github/workflows/site-ci.yml) crawls built pages, internal
links, fragments, and images in the preview. It checks absolute
`https://microsoft.github.io/waza/` destinations against that same build, not
the deployed site. Other sites are not link-checked. Offline documentation
examples run separately against a freshly built CLI.

The [Go vulnerability scan](../.github/workflows/go-vulnerability-scan.yml)
runs weekly or by manual dispatch only on the exact, case-sensitive
`microsoft/waza` `refs/heads/main` ref. It reports known
vulnerabilities reachable by the Linux/amd64 source build with Waza's
`copilot_no_inprocess` tag. Dependabot security updates stay enabled: dependency
alerts and source reachability are different signals. The scan uses the public
Go vulnerability database and configured public package feeds; it has read-only
repository access and posts no issues, PRs, or artifacts. Inspect the Actions
log to distinguish findings from setup failures. This is not a required PR
check, an all-platform scan, or a scan of released binaries.

GitHub Copilot PR review is advisory. It does not replace a required approval
or establish [Squad review independence](../.squad/model-policy.md): the
author's actual model, permitted reviewer model, and reviewer identity must be
verified for the specific change.

### Required Go CI timeout budgets

`TestRequiredJobTimeoutBudgets` pins the job budgets behind the repository's
required Go CI contexts. These are execution budgets, not queue or end-to-end
workflow budgets. The external `license/cla` check has no job budget here.

| Workflow job IDs | Minutes |
|---|---:|
| `go-ci.yml`: `lint-platform` (each matrix worker), `lint`, `linux-gate`, `windows-gate`, `metadata-carry-forward` | 10 |
| `go-ci.yml`: `metadata-validation-wait` (includes waiting for validation) | 110 |
| `pr-completeness-admission.yml`: `admission` | 10 |

On December 16, 2026, 12 successful validation `Lint` jobs from the recent
Go CI PR runs took 6m27s–9m37s (nearest-rank p95: 9m37s). Metadata-only jobs
were excluded. In [run 49885374604, attempt 1](https://github.com/microsoft/waza/actions/runs/49885374604/attempts/1),
the controls took 5m08s and both lint targets printed success, but the job
was cancelled before its lint step could report success and upload a receipt.
The split gives the controls and each platform separate budgets; the old
combined-job p95 is not a measurement of the new jobs.

Both Go Lint jobs check out only the tested commit and its parents, without
tags or LFS objects. The checkout's three-minute cap bounds its built-in
retries; a 30-second Git HTTP low-speed cutoff makes stalled transfers
retryable. The platform workers fetch only the selected complexity base when
needed, with one bounded retry; the aggregate job keeps its tested-parent
receipt checks and bounds their history fallback separately. The
`TestGoLintUsesBoundedShallowCheckouts` check prevents regression to the
whole-repository checkout that stalled the merge queue in [#1755](https://github.com/microsoft/waza/issues/1755).

To revise a budget, use `gh run view <run-id> --attempt <n> --json jobs` on
recent comparable Actions attempts. Record the run IDs, attempt numbers and
selection criteria; compute p95 from successful `completedAt - startedAt`
durations, and inspect cancelled or timed-out jobs separately as censored
observations. Separate fast, full, metadata and merge-queue paths when they
exercise different jobs. Aim for at least 50% headroom over the observed p95
(rounded up to a whole minute), including normal setup and teardown. Split
independent work rather than simply raising a timeout when the critical path
is the problem. Update the workflow, this table and the test together.

### Full-tree lint and shrinking complexity debt

Go CI runs the Linux/amd64 and Windows/amd64 lint targets in parallel on Ubuntu
runners. The single required `Lint` job passes only if the entire matrix and
the lint shell and workflow controls succeed. Both matrix jobs must succeed
in the same workflow attempt; if lint needs a retry, rerun all jobs. `Lint`
still publishes the same source-bound completeness receipt for validation PRs.
Fast and full PR tiers both run lint; metadata-only edits and labels other than
`ci:full-suite` use the existing carry-forward checks.

`bash .github/scripts/lint.sh` requires the exact v2.16.0 binary to validate
the configuration with its embedded schema, checks the complexity ratchet, and
runs every enabled linter without revision filters or diagnostic caps on the
Linux/amd64 and Windows/amd64 build targets. This is cross-target analysis, not
native runtime testing. Set `RUNNER_TEMP` to an existing scratch directory
before invoking it locally. Other linter findings are never admitted by the
complexity baseline. golangci-lint upgrades update the workflow version and the
script version check together; there is no separate schema pin.

Before measurement or lint execution, configuration admission requires the
exact approved enabled-linter and formatter sets, linter settings, test scope,
and uncapped reporting settings. Ordering within these sets is immaterial.
Missing, extra, or duplicate members, exclusions, alternate defaults/disable
fields, unknown fields, YAML aliases/merges, and multiple documents fail closed.
Changing `.golangci.yml` therefore also requires reviewing its independent
coverage contract in `internal/lintbaseline/config.go`; embedded-schema
validity alone does not prove full-tree coverage.

The native package receipt reader preserves GitHub's canonical `cancelled`
conclusion; its one literal-scoped spelling exception does not admit other
spellings or statuses. Native smoke tooling propagates resource-close,
workspace-cleanup and reporting failures, and publishes a success receipt only
after reporting and workspace cleanup succeed.
`make lint` invokes this same entrypoint for both targets; CI passes either
`linux` or `windows` to select one. A direct `golangci-lint run` emits
the raw backlog and is not a substitute for exact baseline admission.

The baseline at `.github/complexity-baseline.json` uses the exact
`github.com/fzipp/gocyclo` v0.6.0 algorithm embedded in golangci-lint v2.16.0.
The existing `min-complexity: 15` setting reports **strictly greater than 15**,
not 15 itself. Identities are repository-relative file plus the upstream
receiver/function name, never line numbers. Generic receiver type arguments
are normalized by upstream; ambiguous identities fail rather than merging.
The root-module source union explicitly combines `./...` with
`./.github/scripts/...`, including workflow/release tests and the complexity
command that Go's ordinary wildcard omits. Tests are included and each distinct
admitted file is measured once. Both measurement and lint share this inventory;
nested modules, vendored packages, and installed `node_modules` dependencies
are excluded. Infrastructure controls also retain their separate execution gates.

To shrink debt, refactor the existing function, then run
`make complexity-shrink` (`go run ./.github/scripts/complexity shrink`). It
rewrites the baseline from current measurements only when no entry is added or
increased relative to either the current baseline or the Git base below;
otherwise it fails and leaves the file unchanged. Review the baseline diff:
still-high improvements must reduce their recorded complexity; removed or
at-most-15 functions must lose their entry. New over-threshold functions,
increases, duplicate/malformed entries, and stale values fail
`go test ./internal/lintbaseline` and the lint entrypoint. The `snapshot`
command only prints measurements; neither command authorizes growth.

Run `make complexity` before pushing any Go change. It runs the same exact
complexity check as each platform lint worker, including on fast-tier PR
pushes, without requiring golangci-lint. A stale or grown baseline fails
locally before CI.

The separate Git base guard rejects baseline additions or increases even if
source and snapshot change together. Local checks compare against the merge base
of `HEAD` and `origin/main`, so a branch cut before main lowered or removed an
entry is not charged for functions it never touched;
`WAZA_COMPLEXITY_BASE` can specify the actual selected base commit for a stack.
CI passes the authoritative PR base SHA, push-before SHA, freshly fetched main
for dispatch, or exact release source SHA, and retains the necessary history. Missing/unresolved base
evidence fails. The initial reviewed bootstrap is allowed only against
`ed7f940dd7364e7c4193a2745dac0eac1c5903a7` selected through `WAZA_COMPLEXITY_BASE`;
a later deletion cannot reactivate it, and a local merge base without the
baseline fails until the branch merges `origin/main`.
Run `go run ./.github/scripts/complexity check` to exercise both the current-tree
ratchet and this base guard. Release checks compare the already-landed source
baseline to itself; PR, push, and dispatch admission enforce shrink-only changes.

The nine native Linux shards use deterministic longest-first duration balancing.
`.github/scripts/go_test_shard_durations.tsv` records observed top-level
race/atomic durations and their source runs. Record run, attempt, and checkout
SHA for every sample; document any aggregation and apply it consistently rather
than cherry-picking runs. When independent cases are promoted from a parent,
use each case's disjoint child PASS span, never both parent and child durations.
Refresh from successful `main` push jobs when native tests split, the bundled
runtime changes, or observed shard balance regresses. The current table uses
the median of three complete native job sets from GitHub Actions, taking one
top-level PASS or SKIP duration per discovered name per run.
Timing history affects placement only: discovery still determines the complete
inventory. Unmeasured tests receive the median positive cost among discovered
tests, or one second if none exists. Known zero costs remain valid placements;
removed tests do not influence the fallback. Python 3 (provided by the
Ubuntu runner) computes the plan. Every shard still retains its 30-minute test
deadline, atomic coverage, full discovery inventory, and selected test names;
the aggregate gate verifies identical inventories and exactly-once selection.
Planner estimates and replayed assignments are diagnostics only; acceptance
depends on measured workflow runs.
Historically, the bundled CLI 1.0.112 payload raised the native total to about 6,400
seconds; four shards then averaged about 1,600 seconds against the
1,800-second deadline, so a runner only 13% slower timed out. Five shards kept
the planned maximum near 1,300 seconds, but the measured critical path stayed
near 25 minutes (run 49375768937: native shards took 1,027 to 1,507 seconds).
Nine shards now keep the planned maximum under 780 seconds without raising the
deadline or dropping tests. Add shards rather than relaxing the deadline when
measured totals grow again.
The planner places whole top-level tests, so a single long test bounds every
shard. Keep each native top-level test well under a ninth of the total; split
long table-driven tests into independently measured top-level groups of complete
cases (as the frozen 15c parity, observed-failure, and public-payload tests are)
rather than relying on subtests. Preserve every case once when regrouping.
Native source-currentness, late-failure, observed-failure, and public-payload
cases are now separate serial top-level tests; each retains its own fixture,
planning, collection, and assertions. Before the split, projections used
disjoint child PASS spans from main-push runs 44123339679 attempt 1
(`719c9326a7e72ad7237ff1f986476e3e80ab28de`) and 44137275613 attempt 1
(`fc993836f6ea06ac95fa970e5cc5cda103a3e45b`), before promotion. The first
sample's counterfactual was about 24:50; including the second sample gives
conservative projected spans of about 25:17 and 22:12 across the two observed
profiles. Both real runs missed #825's measured thresholds; projections are
placement diagnostics only, not acceptance evidence.
Independent subtests may also run with `t.Parallel()` when each owns isolated
files and process state, but the planner still treats their parent as one item.
Ordinary Go CI also runs the complete remaining package inventory in four
deterministic shards, and the complete Windows inventory (including the native
package) in four Windows shards (`go-windows-shards.yml`). Neither build job
executes the broad Go suite any more, so each test runs once per platform. The
planner (`go_remaining_shard_plan.py --profile linux|windows`) uses race/atomic
elapsed times recorded in `.github/scripts/go_remaining_package_durations.tsv`
and `.github/scripts/go_windows_package_durations.tsv`; an unmeasured package
receives the median measured package cost. Shards 0 and 1 split `cmd/waza`,
which alone took about 1,100 seconds, by top-level test: shard 0 runs the
measured heavy tests named in an anchored `-run` pattern and shard 1 runs every
other test with the same pattern as `-skip`, so the two pieces are disjoint and
exhaustive by construction. An unmeasured or newly added `cmd/waza` test always
lands in the `-skip` complement until its duration is recorded. Shards 2 and 3 run whole packages. Each worker
discovers only its own packages, executes its assignment with `-p=4`,
`-race`, `-covermode=atomic`, and the 30-minute deadline, and retains its
coverage, execution receipt, and shard-bound timing observation. The collector
accepts a skipped package only when it has no selected tests; skipped packages
with selected tests fail verification. Workers also retain the locked npm
package's Go sources. The merger downloads attempt-isolated artifacts and
selects the newest complete receipt with `execution_exit` equal to zero for
each shard. This allows a failed-job rerun to reuse successful shard evidence
from earlier attempts within the same workflow run and tested source. It
restores the source artifact for selected shard 0 before validating the
combined profile. Missing or failed workers, different inventories,
duplicate/missing package or test selections, disagreeing split-piece
inventories, invalid profiles, or mismatched run/source identities fail closed
(the `windows-latest` gate applies the same verifier with `--platform windows`);
the merger combines the four remaining
profiles into the one main profile, preserving nine native profiles plus one
remaining-suite profile for the final gate. The cost table is placement data,
not acceptance evidence. Downstream timing history validates all four worker
observations and their shard identities before admitting a successful sample.
Refresh package costs after material package, test,
or runner-topology changes using complete successful Linux remaining-test
executions; retain their run, attempt, and source commit, and do not use
canceled or incomplete test executions. The Windows job continues to run the
full suite. The Linux support job builds the real dashboard and explicitly
runs the embedded-bundle checks without allowing them to skip; remaining-test
workers use a minimal `web/dist` stub because their package tests run
independently.

Selected shards may come from different attempts only when their run ID and
tested source match. The collector verifies identical inventories,
exactly-once assignments, and valid coverage across all four selected
receipts. The merged coverage artifact is replaceable on retry so rerunning
its producer does not fail on an existing artifact name.

PR completeness receipts are also retained per workflow attempt. Before download,
admission paginates the same-run REST artifact inventory and selects the unique
newest attempt at or before the current attempt for each unit. Only selected
artifact IDs are downloaded, each into its own named directory; superseded blobs
are never fetched. Partial reruns retain older receipts for units not rerun.
Selected IDs, names and attempts are logged. Admission and its caller grant only
`actions: read` for artifact access, alongside their existing read scopes.
Malformed, cross-run, future-attempt, duplicate-newest and missing required
artifacts fail selection. For each unit, the newest receipt is authoritative;
a failed download or invalid newer receipt cannot fall back to an
older passing one.
Applicable Go receipt capture failures also fail the producer job. Admission
rejects that failed dependency even if a valid older receipt for the same
tested source remains available. Older same-source receipts remain valid for
untouched units in a partial rerun; admission does not require every receipt
to come from the current attempt.

For issue #825, acceptance remains three distinct successful main-push runs
after merge, each with native shard max/min `<= 1.25` and total Go CI
critical-path span `< 25 minutes`; a balanced plan or cost table cannot satisfy
either measurement.

The remaining-package tests include long, independent CLI tests. Mark expensive
top-level tests parallel only when they use isolated fixtures and do not mutate
process-wide environment, working directory, or shared state; keep tests that do
so sequential. Validate concurrency changes with the race-enabled CI suite.
Release validation retains a single remaining-package capture; the four-worker
package assignment applies to ordinary Go CI.
No tests, package inventory, per-package test parallelism, or native shard
selection are dropped to meet timing targets.

On Windows, if removal of the schema startup fixture's `waza.exe` fails with
a sharing violation ([#1282](https://github.com/microsoft/waza/issues/1282)),
the test logs candidate processes from Restart Manager. This is a snapshot,
not proof of lock ownership; an empty list does not rule out a transient lock.
Cleanup retries only that sharing violation, through
`internal/testutil/fixturedir.RemoveAll`, for up to 10 seconds. If the file is
still held, the test fails with the original error and the holder snapshot.

Release qualification runs remaining-package validation in parallel with the
native shards. The tag-triggered `Release` workflow waits for qualification
and publishes the platform binaries from that run's qualification evidence.
Failed, cancelled, skipped, or missing evidence must prevent publication.

Site change detection is a short prerequisite job. Site browser validation and
offline documentation examples then run independently. Dashboard Chromium tests
use two CI workers at file granularity; serial process-backed suites retain their
ordering, and all tests still run with zero retries in dashboard CI.

After locked dashboard dependencies are installed, CI parses the Playwright
sources with TypeScript without executing them. Keep subprocess options
statically resolvable and use `tripwireChildEnv()` for the child environment.
Only the dedicated runner startup test may select `startupRejectingChildEnv()`.
Run `node --test .github/scripts/ci-evidence-runtime-guard.test.cjs` from the
repository root to check the sources and regression cases. This guard checks
supported source forms; the hosted `no_launch` tripwire remains the runtime check.

The Docker dashboard build also consumes `examples/runner/unit.json`, the
captured request imported by Lab selection validation. Keep its explicit
`.dockerignore` admission, web-builder `COPY`, and Docker workflow path trigger
in sync. `go test -count=1 ./.github/scripts` checks these build inputs; an
actual Docker build is still required to verify container packaging.

### Review findings mechanized

Copilot reviews a PR once, when it is marked ready. A finding class that recurs
should become a deterministic check, so it fails locally instead of reaching
review. The table below comes from 699 Copilot inline comments on 115 PRs
updated from 2026-11-14 to 2026-12-14. Counts are approximate because each
comment was classified from its text.

Checks marked "lint" run through `make lint`. Rules marked "review rule" live in
`.github/scripts/review_rules_test.go`,
`.github/scripts/review_script_rules_test.go` and
`.github/scripts/review_api_rules_test.go`, and run with `go test ./.github/scripts`. Their
allowlists are shrink-only and key script findings by file and source line: a
fixed entry fails until it is removed, and a new finding fails even in an
allowlisted file.

For Go module downloads in workflows or Docker builds, use
`.github/scripts/go_mod_download.sh` ([#1385](https://github.com/microsoft/waza/issues/1385)).
It allows three attempts (2s and 4s delays) only when all diagnostics match
known transient HTTP transfer errors. It logs each attempt's diagnostics and
returns the original failure status for permanent or unrecognized errors.
`TestGoModDownloadCallSites` rejects raw downloads in workflow and Docker commands.

| Class | Count | Example PRs | Check |
|---|---|---|---|
| Swallowed error | 19 | #1316, #1278, #1271 | lint: `nilerr`. The existing deliberate skips carry `//nolint:nilerr` with a reason. |
| Context, cancellation and lifecycle ordering | 25 | #1278, #1180, #1171 | lint: `bodyclose` covers unclosed HTTP bodies. `contextcheck` and `noctx` have 33 and 19 existing findings that need context plumbing, so they are not enabled yet. |
| Truncated or unbounded input reported as complete | 15 | #1334, #1331, #1291 | review rule: every Go `bufio.Scanner` consumes `Err()` in its own function after its last scanning loop, with no earlier return and none after a failed `Scan()` without a check. Script GitHub list calls, including raw routes ending in a collection, must not be called directly: pass the uncalled method or route to `github.paginate`, since Octokit rejects a callback that makes the call itself. Unbounded `io.ReadAll` still has existing production calls and is not yet banned. |
| Credential redaction gap | 10 | #1331, #1307, #1180 | review rule: a source that redacts `gh[pousr]_` tokens must also redact `github_pat_`. Both Go redactors now do. |
| Case-sensitive identity | 5 | #1334, #1008, #997 | review rule: script SHA validators (regex literals, `RegExp` constructors and pattern strings, not comments) accept only lowercase hex, so inputs must be lowercased first. Script repository full-name comparisons, strict or loose, must be case-insensitive, except against a lowercase literal or a once-declared, unshadowed lowercase constant, since GitHub returns canonical names. |
| Fixed-date fixtures and wall-clock reads | 3 | #1332, #1022 | review rule: scripts read the clock (`Date.now()`, `new Date`, `Date()`) only as the default of a `now` parameter, including a destructured `{ now = ... }`, or for `toISOString()` stamps. |
| gh-aw permissions, trigger or timeout | 23 | #1336, #1331, #1330 | review rule: gh-aw sources declare `strict: true`, `timeout-minutes` and `permissions`. Existing `TestWorkflowSafetyDeclarations` covers hand-written workflows. |
| Sleep-based test synchronization | CI flake | runs 49692208777, 49603326573, 50394155955 | review rule: `internal/runnerunit` and `cmd/waza/cmd_runner_adapter*` tests wait on an observed event with a deadline instead of `time.Sleep` (aliases, dot imports and function values included). Existing sleeps that model engine work or journal aging are allowlisted by source line. |
| Windows fixture cleanup sharing violation | CI flake | #1282, runs 49844852875, 50204774502 | review rule: test packages that allocate fixtures with `os.MkdirTemp` remove them with `internal/testutil/fixturedir.RemoveAll`, never `os.RemoveAll`. The rule resolves aliases, dot imports and shadowing. Existing deliberate removal checks and product-created directories are allowlisted by source line. The helper waits up to 10s only for a Windows sharing violation, like `t.TempDir`, and reports a holder that outlasts the bound. |
| Timed first launch of a fresh Windows CLI | CI flake | #1516, runs 50225317552, 50413234994, 50449328629 | review rule `TestReviewRuleNativeWindowsTestsAdmitFreshCLIs`: a `cmd/waza/*_windows_test.go` function that reaches a `go build` exec, directly or through top-level helpers, must have a function on that path admit the built binary before any other use. The next reference to the `-o` binary or assigned result must be an argument of an `admitCompiledCLI` statement in a block enclosing the build. Admissions in a conditional or closure that does not also hold the build, and deferred or goroutine admissions, do not count. It does not check launches inside a builder before it returns, launches in portable files, or calls through function values. It resolves a build argument only from a literal, a constant, or a variable declared in the same function and never replaced except by appending to itself, following chains of these. The binary is the identifier after the last `-o`; an appended argument slice leaves it unresolved, which fails closed, and so does a `-o` binary referenced before the build other than where it is assigned. |
| `errors.Is`/`As`, function complexity, unused code, misspelling | 11 | #1154, #1086, #1333, #999 | lint: already enforced by `misspell`, `errorlint`, the gocyclo ratchet and `unused`. |
| Identity or dedup key collision | 15 | #1334, #1331, #1271 | Not mechanized: the right key is domain semantics. Add a near-duplicate fixture with the fix. |
| Docs, version or fixture drift | 97 | #1331, #1337, #1300 | Not mechanized generically: covered by contract tests, `test:examples` and release metadata checks. |
| Fail-open evidence, stale remote snapshots, source binding | 78 | #1334, #1332, #1331 | Not mechanized: requires per-validator negative controls; see [Regression evidence](../AGENTS.md#regression-evidence-and-required-checks). |
| Configuration divergence, cache keys, path containment, filesystem races | 84 | #1242, #1279, #1293 | Not mechanized here: governed by the shared resolvers, `internal/cache` and rooted file helpers in [AGENTS.md](../AGENTS.md#review-derived-engineering-standards). |
| Planner state machine, metrics, schema invariants, remaining classes | 314 | #1320, #1332, #1023 | Not mechanized: behavior-specific; each needs focused tests with the fix. |

When review finds a class twice, add the cheapest deterministic check here: a
golangci-lint setting, a review rule, or a test in an existing CI entry point.
Update this table in the same PR.

The eval configuration and Copilot log iterator panic tests first check the
source for an explicit nil guard. If the guard is missing, the test fails
without exercising the runtime nil fault implicated in
[golang/go#82978](https://github.com/golang/go/issues/82978).

Recurring CI failures are mechanized the same way. On 2026-12-16, anonymous
Docker Hub pulls of the default floating `moby/buildkit:buildx-stable-1`
builder were rate-limited (HTTP 429) and failed `Set up Docker Buildx` on four
unrelated PR runs, including #1383 and #1384. Every `docker/setup-buildx-action`
step now sets a digest-pinned `mirror.gcr.io/moby/buildkit` image and mirrors
`docker.io` pulls through `mirror.gcr.io`; `TestBuildxBuilderImagesPinned` in
`.github/scripts/buildx_pin_test.go` enforces this for every workflow. To bump
BuildKit, update all workflows to the same new version and index digest.

On native Windows, [#928](https://github.com/microsoft/waza/issues/928) tracks
slow pre-emission startup exhausting the full-undrained-stdout test's command
watchdog before the five-second production timer can expire. The test now
checks separate pre-emission and delivery-to-exit budgets; the combined
watchdog is cleanup-only. `TestRunnerTerminalPhaseLimits` accepts a late but
in-budget start and rejects each phase's overrun independently.
[#1516](https://github.com/microsoft/waza/issues/1516) found the slow start:
the first launch of a freshly built CLI stalled in `cmd.Start` for about 8 to 31
seconds on windows-latest, while relaunches took milliseconds. Antivirus
scanning is plausible but not confirmed by OS telemetry. Native timing tests
now run `admitCompiledCLI` once before any timed launch, under its own
two-minute bound; every phase budget is unchanged.

### Container Go caches

The `Dockerfile` reuses Go module and build caches through BuildKit cache mounts
(`waza-go-mod`, `waza-go-build`, #835). The mounts persist on the same builder,
not in exported layers, so the Docker build verifies that `/go/pkg/mod`,
`/root/.cache/go-build` and `/build` are absent from the runtime image.
`TestDockerRunnerBuildInputs`, `TestDockerGoCacheContract` and
`TestDockerRuntimeCacheProbe` check these inputs. The one-off #836 cache measurement harness was removed once #836
merged; its evidence stays on that PR (run 43475352771).

## Waza agentic planning

### CI Doctor

Waza CI Doctor follows completed failures from seven named Waza CI workflows.
The [native trigger](../.github/workflows/ci-doctor-trigger.yml) accepts any PR
head branch and pushes on `main`, and its only job calls the strict gh-aw
workflow. Deterministic admission then validates the authoritative source run
and limits publication to verified same-repository PR runs or pushes on `main`.
The routes are `Go Build and Test`, `Site Build`,
`Dashboard Build and Test`, `Docker Build and Verify`, `Evidence judge runtime
isolation`, `Offline Grader Assurance`, and `Repository Tools CI`.

Trusted tooling checks out the immutable `github.workflow_sha`. The model can
submit at most eight structured proposals to the compiler-supported
`ci_doctor_effect` safe job; the job reruns deterministic admission, fixed
target/routing validation, exact known-flake checks, candidate/diff validation,
and deduplication. Agent prose never selects an effect, target, label or body.
The handler can create one aggregate #1295 comment and up to eight unlabeled,
distinct-fingerprint issues, or one verified current-head PR refresh note.

The custom job retains up to 20 failed jobs, scans each downloaded log for late
failure windows before truncating its 96 KiB retained excerpt, and withholds
extraction for logs over 8 MiB. That cap is checked after the GitHub API returns
the complete log, so it bounds retained evidence, not download size or memory.
Retained evidence redacts credentials in log lines, diff paths and patches,
branch, job, step and runner-label names. A regression key must come from the
failed step's own log lines, attributed by step timestamps; lines in a second
shared with another step are excluded. Mixed cancelled/real-failure runs preserve real
candidates; cancelled-only runs and omitted failed jobs are summary-only.
Known flakes require a tracker entry and evidence matching the historical
test, runner OS, and failure symptom; a test-name match alone cannot post.

The agent has no GitHub tools or `gh` access (`tools.github: false`). It reads
the redacted `evidence.json` with gh-aw's default read-only shell helpers.
It first runs one allowlisted summary command whose trusted `jq` filter the
admission step writes beside the evidence. A contract test in
`.github/scripts/ci-doctor.test.cjs` fails if that filter or the prompt names
an evidence field that prepared evidence does not produce.
gh-aw v1.4.8 accepts job-level `timeout-minutes` only for its generated `agent`
and `detection` jobs. The `pre_activation`, `activation`, `conclusion` and custom
`ci_doctor_effect` jobs therefore rely on per-step timeouts where the source
declares them. Steps generated by the compiler, such as artifact downloads, use
the platform default. A stalled job could hold the serialized queue until the
platform limit.

[#1341](https://github.com/microsoft/waza/issues/1341) tracks the compiler
limitation. The [v1.4.14 schema](https://github.com/github/gh-aw/blob/v1.4.14/pkg/parser/schemas/main_workflow_schema.json)
still does not accept a timeout for a custom safe-output job, and its
[emitter](https://github.com/github/gh-aw/blob/v1.4.14/pkg/workflow/safe_jobs.go)
still injects the artifact download without a timeout. Do not edit the locks
by hand. `TestGHAWLockJobTimeouts` scans every workflow lock and rejects new
jobs without a literal timeout on the job or on every step. Its fixed
baseline lists the existing compiler omissions; remove entries as gh-aw
learns to bound those jobs.

GitHub `queue: max` queues runs per head SHA at the trigger; the reusable
workflow serializes across heads for deduplication. Each group can hold up to
100 pending runs without replacement. At full capacity additional runs are
cancelled by the platform. The custom
job persists a visible, attempt-independent `CI-Doctor-Key` field because safe
outputs strip HTML comments. It lists bounded comment/issue inventories before
each approved batch. This serializes the CI Doctor cross-head check/write path,
but is not a GitHub-global transactional uniqueness primitive.

gh-aw cannot validate/rewrite the normal agent output from a strict post-step,
so the custom safe job is the effect boundary. Manual, rejected, stale, fork,
cancelled-only, inconclusive, infrastructure, missing-dedup and incomplete
routes produce no write.

See [`.github/workflows/ci-doctor.md`](../.github/workflows/ci-doctor.md) for
the exact schema, fixed targets, queue bound and residual platform limits.

Compile source and lock together with
`gh aw compile ci-doctor --strict --no-check-update` using gh-aw v1.4.8.

Waza Issue Intake Triage and Waza Release Planner use Copilot with
`model: router`. Triage handles new and reopened issues and supports manual
review by issue number. It adds only allowed intake labels and hands changed
issues to the planner with an Actions dispatch. The planner accepts focused
dispatches and sweeps the repository daily. The planner runs one batch at a
time and queues up to 100 pending runs without replacing an earlier dispatch.
Focused batches can omit `releases` when there are no release summaries;
assigning a version still requires its summary. Agent jobs read; separate
threat-gated jobs validate proposals before writing. A malformed batch writes
nothing. The apply job skips a release or priority change that the agent marked
`verified: false`. It also skips one for an issue whose author lacks write access,
whatever the agent claimed, because that issue's title and body were withheld from
the agent. The job also ignores agent proposals to grant or remove `agent:ready`
on these issues. It checks the author itself, in sweeps and focused runs. A
trusted maintainer comment or a recorded decision does not lift these limits:
set the milestone and release and priority labels by hand, then apply
`agent:ready` after reviewing the issue. A skipped change must still be well
formed, including its release summary.
It is skipped along with a summary that would only have created a release or its
label and tracker for it. The rest of the batch applies, and the run summary and
plan tracker list the skipped change until its issue is reviewed again.

Before the planner agent starts, a deterministic step pages repository lists
into compact files under `/tmp/gh-aw/planning`. Sweeps keep a compact inventory
of every open issue and review at most eight implementation issues. Members of
open release milestones without current verification take up to six slots
first. Unlabeled issues above the rotation ceiling, without a `release:`
label, take the next slots. They follow a separate intake cursor, which is
stored as an optional third cursor number and resets whenever the ceiling changes,
so later sweeps reach later intake and a missed focused dispatch is recovered.
At least one slot stays available for the issue-number rotation, which wraps after
reaching the highest issue open when the cycle began. Selected evidence over 8,000 bytes
drops its comments, and that issue keeps its state unverified while the rotation
advances. The plan tracker records the cursor only after writes complete;
preview-only and failed batches do not advance it. The apply job compares a
same-attempt receipt against the live selection and requires exact cohort coverage.
Unreviewed issues are not verified `keep` entries. A release tracker records each
verified member with its `updated_at`, so agent verification survives rotation
only while that issue is unchanged.
With the same required labels and no blockers, a currently verified member can
count without `agent:ready` or a priority if GitHub shows a closing PR merged into
`microsoft/waza:main` and no open closing PR. Verification is current when it was
recorded at the member's live `updated_at`, or when the member was reviewed this
run, was unchanged when the run began, and afterwards holds exactly the planner's
own label, milestone and stack-plan writes. Every other comment must be unchanged
and must predate the run, and the stack-plan comment must still be the exact
revision this pass wrote.

For withheld members, the apply job instead checks GitHub issue history on
every pass. The current milestone, matching release label, and `agent:ready`
must each have been applied by a human who currently has repository write
access or higher. Readiness must follow both placement actions. A title or
body edit at or after approval, including in the same second, invalidates it;
comments and unrelated labels between checks do not. After an edit or a placement change,
a maintainer must review the issue and reapply `agent:ready`. Missing or
unreadable evidence leaves the member unverified without stopping the sweep.
Focused runs also withdraw stale readiness from unrelated approved trackers.
The usual release gates still apply: the first sweep records verification and
scope, and a later sweep can grant `release:ready` once the scope is stable.

When the open scope becomes empty, the planner records the prior members that
closed as completed in that milestone, even if another member moved out or was
not completed. A mixed departure withholds `release:ready` for that sweep.
The next full sweep may grant it after rechecking that the recorded members
are still completed in the same milestone. The open-scope allowlist stays empty.

The planner removes `release:ready` from a release tracker before it changes the
tracker's scope or verified markers, and adds it back only after writing them,
when the tracker is still ready. After writing new markers it also removes a
`release:ready` that another actor added while they changed, so when the run
succeeds the approval event follows the new markers. A failed first removal
leaves the approved markers unchanged. If a later step fails, the planner has
not approved the new markers, but a grant another actor made during the run can
remain until the tracker is re-approved.
A member the planner left untouched must keep its `updated_at`. Any other change
during the run withdraws it, and an explicit in-focus `not-ready` review withdraws a
recorded verification, even when gating scheduling later marks the issue ready.
A recorded verification also waives priority on a later pass that defers the
member's evidence. This does not add `agent:ready` to the issue or bypass
open release prerequisites, and apply rejects a `ready` proposal for such landed work.
A verified, unchanged member of an open release milestone without a `release:`
label receives that release's label. A focused batch may map an issue to a release
with an open tracker without a `releases` entry, and never replaces that
tracker's summary. Closure candidates outside the
cohort stay listed. Workflow gating issues still receive automatic scheduling
outside the cohort, without new readiness. A focused dispatch includes comments, closing PR links, and parsed
decision markers only for the target, with bounded context for other issues.
The apply job refreshes affected release trackers and reconciles live readiness
for those releases. This includes releases with members blocked by the target's
decision and trackers that already list the target's decision or held candidate.
Other issues' decision and held entries are carried forward for the next sweep,
without reading their history.
An invalid or unavailable target fails rather than falling back to a sweep.
Titles, branch names and text by authors without write access are withheld. The apply job
never writes a batch with `complete: false`, and rejects a complete batch whose
digest snapshot predates the run or that omits required issue coverage.
Outside the disputed workflow finding path, it accepts a closure candidate in
or proposed for an unpublished release only with a linked closing PR whose
merge commit is on `main` and no still-open closing PR.
Closure candidates are reported in the run summary, and in the plan tracker on
full passes. These checks also run when writes are disabled.

The apply job lists unapplied `ready` proposals and unposted decision briefs in
the run summary and planning trackers with their reasons. Dependencies must be
issue numbers; a pull request or unavailable dependency withholds readiness
for the affected proposal without stopping valid siblings. If a brief's issue
lacks `agent:needs-decision` or `agent:blocked`, the run summary shows the brief
for maintainer triage without posting a decision comment or adding a label.

The repository variable `WAZA_PLANNING_WRITES` must be exactly `true` for the
workflows to mutate Waza or dispatch another workflow. Leave it unset until
parity is verified and the owners coordinate cutover. Do not disable full
Release Delivery or Decision Review: they also own implementation,
publishing, promotion, follow-up, and telemetry outside these workflows.

The factory replaces legacy Squad delegation: **Waza Issue Intake Triage**
classifies intake, **Waza Planner** inventories open issues and evaluates
readiness, and the Project claims ready work. **Session watch** supervises
child sessions. Specialist-label routing and acknowledgments were
retired, as was promotion through `dev` and `preview`. Release Qualification
validates release candidates, and Release publishes from qualified tags.
The legacy label-enforcement and label-catalog workflows remain dispatch-only
pending the [planner migration](https://github.com/microsoft/waza/issues/1458).
Repository Tools CI is unchanged.

To attest a `/decide` command against an Actions-owned brief, dispatch
**Waza Decision Record** with the issue and original comment IDs. The job
requires an independently approved deployment review by `spboyer` on the
`waza-decision-attestation` GitHub environment, and validates the review
history before appending the record. An absent approval is not authorization.
The recorder rejects stale, edited, unoffered, out-of-order, and legacy
commands without writing.

A new `/decide` issue comment by `spboyer` also starts the workflow, so the
command no longer has to be dispatched by hand. Pull request comments, other
authors, and comments that do not start with `/decide ` are filtered before a
runner starts. Every run first executes a read-only **preflight** job that
re-reads the issue and reports the comment ID, brief revision, command kind
and a SHA-256 snapshot of the command and brief, without the comment's reason
text. The protected **record** job runs only after approval, re-reads live
state and refuses to write unless the snapshot still matches. A brief revised
or a command edited after preflight therefore needs a new command.
`needs-info` and `reject` are recorded but keep the decision labels.
Comments carrying a `squad-decision:v1` or `human-decision:v1` relay marker
are not direct commands: the recorder refuses them and holds later commands
on that revision, because no trusted receipt proves their origin.

Comment-triggered recording is off unless the repository variable
`WAZA_DECISION_COMMENT_WRITES` is exactly `true`. Without it, a comment runs
only the preflight and no approval is requested. `WAZA_PLANNING_WRITES` does
not turn it on, and manual dispatch behaves as before.

The Project's daily **Waza decision review** automation gives advisory
feedback on decision briefs. It is separate from the decision recorder.

### Cutover gates

Keep `WAZA_PLANNING_WRITES` unset until every gate is closed:

- **Environment protection:** an admin creates `waza-decision-attestation`
  with `spboyer` as required reviewer. Without it there is no approval record
  and the recorder fails closed.
- **Legacy briefs:** the Actions token cannot edit briefs authored by
  `@spboyer`, so the recorder rejects them. The current decision producer
  must keep handling them.
- **Producer receipts:** human or Squad choices acquired by the existing
  Decision Review producer are not ingested. That producer stays
  authoritative until a trusted receipt contract is integrated. The hosted
  recorder refuses relay-marked commands rather than treating them as direct.
- **Label attribution:** the recorder clears `agent:needs-decision` or
  `agent:blocked` only when a trusted marker binds the current label event to
  the brief. No producer emits that marker yet, so labels stay in place.
  Blockers that clear because another issue closed are not handled by the
  recorder at all.
- **Comment intake parity:** before setting `WAZA_DECISION_COMMENT_WRITES`,
  confirm a fixture comment's preflight run, its approval, and the recorded
  footer and labels on a disposable issue.
- **Planner parity:** compare planner proposals with current release
  planning, including version and milestone scope and readiness regression,
  before enabling writes.
- **Ownership:** Release Delivery and Decision Review remain enabled.

Compile changes to the Markdown sources with
`gh aw compile waza-triage waza-planner --strict` using
gh-aw v1.4.8, and keep the generated locks with their sources.

### Typist issue publication

Typist proposes at most one TypeScript finding and does not search GitHub
history itself. After threat detection, the publisher checks both issue and
pull request history (open and closed) for the finding's surface and
fingerprint. A matching or incomplete search leaves the run with no issue
and a warning. Only complete empty results permit a write. The search uses
GitHub's index, so it cannot detect unindexed or differently worded duplicates.

### Machine watchdog and CI coach

The report-only **Waza Machine Watchdog** and **Waza CI Coach** workflows add
bounded, deterministic evidence to agentic and CI operations. The watchdog
monitors only registered gh-aw `*.lock.yml` workflows plus
`waza-decide.yml` and `pr-feedback-reflection.yml`; it does not inspect or
diagnose ordinary CI failures. It reports stalled, failed, disabled, orphaned,
release, registry, review and idle-branch evidence, with links, fingerprint
dedupe, per-kind and total caps, and no issue titles, bodies, comments, logs or
commit messages in the digest. An `agent:blocked` or `agent:needs-decision`
issue idle for seven days is `decision-stalled` unless one of its native
`blocked_by` dependencies is open; such an issue is listed as dependency-blocked
instead, and a blocker mentioned only in prose does not count. The CI coach
instead uses successful
`go-ci.yml` push runs on `main` from the last 14 days, reports p50/p90/max
wall/job timing and runner-minutes, and names the job with the longest median
(dependencies are not measured, so it is not called the critical path). It
counts runs whose latest attempt failed or is a rerun without diagnosing them,
and requires at least five complete successful runs overall and five comparable
runs before flagging a shard group. CI Doctor retains ownership of CI failure
classification. Coach recommendations carry the digest's `evidence_id`; if a run
finishes while the agent works, the publisher withholds them rather than
attaching them to different evidence.

Both agents are read-only. A separate code-rendered safe job recomputes the
digest, verifies prior markers against the originating workflow run and makes
one `issues.create` call. With writes enabled, the watchdog leaves only its
newest open verified report open: after creating a report, and on runs that
create none, a separate scan of open reports (not limited to the 90-day marker
memory) finds every other bot-authored watchdog report whose marker and
originating run verify, and closes it with a `Superseded by #N.` comment and the
`not_planned` reason, so a later run repairs a partially failed close. Previews
close nothing, and a failed close fails the job after naming the current report.
`WAZA_WATCHDOG_WRITES` and `WAZA_CI_COACH_WRITES` must each be exactly `true`
to write; leave both unset during cutover review. Reports never label, rerun or
merge anything, and the coach never closes one.
Watchdog fingerprints deduplicate within the verified 90-day memory, while the
coach emits at most one report per ISO week. Release observation is limited to
a `release:ready` tracker that has not produced a GitHub release; hosted release
closeout still owns post-publication verification. API caps, missing evidence
and unresolved workflow state fail closed, including an 800-request budget for each of the digest and publish phases, so up to 1,600 per run (about 90 for the digest phase on the current repository); markers beyond the newest 50
verified reports are forgotten, which can only re-report, never suppress.

Limitations: local child sessions are invisible unless they push a branch or
open a pull request; run checks cover runs created in the lookback window, so
a rerun of an older run is not inspected; a workflow's schedule gap is the
largest gap across all its cron entries, and a schedule too rare to measure in
800 days (such as 29 February) or that sets a `timezone` is skipped rather than
failing the digest;
only same-repository PR heads hold a branch or count as the registry-sync PR;
a green PR counts as reviewed only after a non-dismissed human review of its
current head, and only a PR whose mergeability has resolved, is not behind or
conflicted, and has every required status context from the `main` branch rules
passing is reported as awaiting review; a change request is idle on the author
only while it targets the current head, since a push hands the PR back to the
reviewer; idle `squad/` branches are listed but idle `copilot/`
task branches are only counted; and the agent must call the publish job. A
skipped or failed publish job is itself reported by the next watchdog run, but a
digest step that fails the same way on every run (for example a new invalid cron
or an exceeded cap) is visible only as failed workflow runs, because gh-aw failure
issues are disabled.
The flake ledger proposed as C6 is left to [CI Doctor](#ci-doctor), whose
per-failure reports check known flakes against tracker evidence, so no separate
flake workflow is added.

Compile these sources with
`gh aw compile waza-triage waza-planner waza-watchdog waza-ci-coach --strict`
using gh-aw v1.4.8, and keep both new generated locks with their sources.

### Go Fan dependency reviews

[Go Fan](../.github/workflows/go-fan.md) reviews at most one eligible direct
Go dependency per run. The evidence collector records commit-pinned Go
pseudo-versions separately without looking up a tag or release for them.
If all supported direct modules are pseudo-version pins, the workflow reports
that nothing was reviewed. Tagged candidates still require complete review
history and exact-version upstream evidence.

### Living standup

[Waza Living Standup](../.github/workflows/waza-standup.md) runs at 15:00
America/New_York daily. Verify one hosted preview before setting
`WAZA_STANDUP_WRITES=true` to publish the dedicated bot comment on #963. The
workflow never edits the issue body. Retire the app writer after the first
verified write; unset the variable to stop writes.
Compile with `gh aw compile waza-standup --strict` using v1.4.8.

### Error triage

[Waza Error Triage](../.github/workflows/waza-error-triage.md) proposes at
most one issue per run, weekly or on manual dispatch, for a recurring user-error group. It stays off until
`WAZA_ERROR_GROUPS_URL` names the collector's snapshot. Verify a hosted preview
in the run summary before setting `WAZA_ERROR_TRIAGE_WRITES=true`; see
[Error triage plan 1.0 and workflow](USAGE-TELEMETRY.md#error-triage-plan-10-and-workflow).
Compile with `gh aw compile waza-error-triage --strict` using v1.4.8.
`TestErrorTriageLockKeepsTheAgentReadOnlyAndWritesGated` pins the compiled
lock's activation gate, permissions, agent launch scripts (by SHA-256) and tools in every job, safe outputs and their inputs,
and the issue-writing job's exact steps, action revisions and inputs, job settings and variables, so a gh-aw upgrade that changes them
fails until a reviewer updates the test.

## PR completeness gate

Issue #900 adds an **additive gate, not a replacement for native Go checks**.
`go-ci.yml` publishes a `completeness / PR completeness` check on full-tier
pull requests, and the `main` ruleset now requires it. Fast-tier runs report
`completeness / PR completeness (fast)` instead; see
[Fast PR tier and the full suite at merge-lane admission](#fast-pr-tier-and-the-full-suite-at-merge-lane-admission).

### Reusable plan/admission boundary

`pr-completeness-plan.yml` and `pr-completeness-admission.yml` expose the
same-run transport boundary without adding another runnable PR workflow. They
have only `workflow_call` triggers; `go-ci.yml` is their only ordinary-PR caller.

The plan job checks out the tested merge with both parents, invokes the existing
source/path interpreter, uploads only `plan.json`, and exports the attempt-bound
artifact name and small applicability flags. The admission job consumes that
artifact plus the caller's full `toJSON(needs)` dependency inventory. It downloads
individual same-run, same-attempt receipt artifacts without merging their
directories. The adapter rejects wrong filenames, extra files, ambiguous JSON,
artifact-name disagreements and non-regular leaves; the existing interpreter
rejects missing receipts and unsuccessful dependencies/required commands.
These are checks of the downloaded workflow evidence, not a race-resistant
filesystem confinement or independent attestation guarantee.

Only after assembling local evidence does admission read the current PR using
the job's read-only GitHub token (merge groups skip this snapshot because the
queue owns their freshness). `contents: read` permits checkout; admission
also declares `pull-requests: read` for this fresh snapshot. Other permissions
are none, existing workflow defaults are unchanged, and reusable calls cannot
raise the caller's permission ceiling. Tokens are never written to plans,
dependency inputs, receipts, results or summaries. A missing token or an API
permission denial fails admission rather than falling back to ambient credentials.
Both reusable checkouts explicitly disable credential persistence: subsequent
Git operations only read the local tested merge and its parents.
The production interpreter then independently
revalidates event/run/attempt identity, the tested merge and its full path list.
A completed evaluation writes `result.json` and a family-by-family summary,
including visible `not_applicable` scopes. A rejected evaluation retains its
diagnostics and exits nonzero. API, decoding or source-admission failure exits
nonzero without inventing a passing result; a result artifact may be unavailable.

The concrete caller controls execute the `run` commands extracted from these
production workflows against real local merge commits and downloaded-artifact
layouts, with a rejecting/offline PR API executable fixture. Authored successful
receipts in these controls prove the admission interface, **not** that any hosted
suite, native platform or browser actually ran.

Dashboard (`web-ci.yml`), site/examples (`site-ci.yml`) and Docker
(`docker-ci.yml`) now expose the same optional `pr_completeness_plan` receipt
interface as assurance, tools and runtime. It is inactive unless a caller passes
a plan; with a plan the dashboard bypasses its path filter, and site/examples use
the caller's plan-selected `site`/`examples` inputs instead of path filters.
Receipt capture still re-verifies applicability and fails closed for an
unselected family. Contract step ids reuse the existing workflow ids (`tests`, `ci_tests`,
`native_tests`) so evidence and receipts share one execution. Plan-mode runs use
a separate `-completeness` concurrency group so a
caller cannot cancel or be cancelled by a standalone run.

### Go caller wiring

On `pull_request` and `merge_group` events `go-ci.yml` runs `pr-scope` (the plan workflow), then:

- Every native Go job that runs in the selected tier records its tested
  checkout and captures a `go` receipt for its contract unit in an `always()`
  final step. In the full tier these are `Lint`, Linux, Windows support, the
  nine native shards, the four remaining and four Windows shards, and the
  `linux-gate` and `windows-gate` jobs that report the required `ubuntu-latest`
  and `windows-latest` checks. The fast tier replaces the shards with
  affected-package tests and reports suffixed gate names. Each job regenerates
  the deterministic plan locally; `go-native-shards.yml` captures receipts only
  when its caller passes `pr_completeness: true`.
- The `dashboard`, `documentation`, `assurance`, `container`, `tools` and
  `runtime` jobs call the auxiliary reusable workflows with the plan artifact
  only when the plan selects them; unselected families remain visible as
  `not_applicable`.
- `completeness` calls `pr-completeness-admission.yml` with `!cancelled()` and
  `toJSON(needs)` over every job above, so a failed, cancelled or missing
  producer fails the check.

`TestGoCompletenessReceiptWiring` rejects removed step ids, unguarded or
non-`always()` receipts, failure-masking capture steps, dropped dependencies
and unwired callers. Production-caller controls execute all six Go capture
blocks (including both build platforms), inject a capture error and verify
admission rejects the failed producer despite an older valid same-run receipt.
Successful capture and untouched-unit partial reruns remain passing controls.

The dashboard, site/examples, assurance, tools and runtime workflows no longer
have standalone `pull_request` triggers. Pull requests reach them only through
these plan-selected `go-ci.yml` callers, so each suite runs once per PR attempt
and now covers stacked PRs on any base. Their `push`, `workflow_dispatch` and
`workflow_call` entrypoints are unchanged. `docker-ci.yml` follows the same
rule: pull requests run container validation once, through the `container`
caller. Its path-filtered `push` trigger on `main` is unchanged.

Receipt capture stays fail-closed. GitHub may build the merge commit on a newer
base tip than the lazily updated payload `base.sha`. Discovery accepts that
forward lag only when the merge has exactly two parents, the second is the PR
head, and the payload base is an ancestor of the first parent (shallow
checkouts deepen a bounded 256 commits, otherwise fail). Changed paths come
from the base the merge actually tested; the recorded source keeps the payload
base, and admission accepts a live PR base equal to either. A retarget
(`edited` with a base change) must test its new base exactly, because the
checkout can still carry the merge built for the previous base. Lint's
complexity guard likewise compares against the merge's first parent, after
checking that the payload base is its ancestor. A wrong head parent, a
non-descending tested base, or a lagging retarget still fails with "Merge
parents do not match event base and head". An applicable
`Capture PR completeness receipt` failure fails its producer job and therefore
`PR completeness`, including when the same tested SHA has an older receipt.
Refresh the PR head for those failures; do not mask capture errors.
The upload step still runs only on `steps.receipt.outcome == 'success'` and
rejects missing files. Test failures inside the job continue to fail it.

The proposed ordinary-PR entrypoint is the existing Go workflow, with local
reusable calls to the existing auxiliary validators. This avoids cross-run
`needs` assumptions and duplicate ordinary-PR suites. Non-PR triggers remain
separate. The initial applicability matrix is subject to production-input and
full-diff review:

| Validation | Changed inputs |
|---|---|
| Go, lint, native Linux shards and Windows | Every ordinary PR: affected-package tests in the fast tier, and the native shards in the full tier. |
| Dashboard Chromium | Dashboard files, backend `cmd/`, `internal/`, schemas, root Go inputs, module versions, runner examples, and `.github/scripts/ci-evidence*` collectors. |
| Site Chromium | Site/docs, documented metadata, schemas, model/embedded-runtime inputs and frozen-reader fixtures; `Makefile`, web Playwright config, `package.json`, lockfile and screenshot specs read by documentation checks; registered serve flags in `cmd/waza/cmd_serve.go`; exact checked web/compatibility/interop and linked repository files; and `examples/` directory-existence dependencies. |
| Offline documentation examples | Site/docs/examples, backend/schema/module inputs, dashboard inputs, `Makefile`, and `examples/runner/unit.json` consumed by the production-CLI release example. |
| Offline Grader Assurance | Backend/schema/module inputs, assurance viewer and reader scripts, immutable `testdata/frozen-assurance-readers` custody inputs and their `.gitattributes` checkout-byte rules, grader docs and examples. |
| Docker image and native runner contracts | Container/context files, `.gitattributes` LFS checkout rules for embedded assets, backend/schema/module/root Go inputs, dashboard, runner examples and admitted native probe fixtures. |
| Repository tools on Linux and Windows | Squad state, skills/agent definitions, PR requirements, `.gitattributes`, and the planning, PR-feedback, regression-proof, machine watchdog, CI coach and automation-report tooling scripts. The job runs only the planning, PR-feedback, regression-proof, machine watchdog and CI coach tests; Squad tooling tests are retired with Squad automation. |
| Pinned judge runtime on Linux and macOS | Embedded runtime, execution/graders/judge evidence/models, their repository package dependency closure (including filesystem admission, snapshot readers, schema loading, events, config, skills/tokens and compiled test helpers), root schemas, modules and `.gitattributes`. |

Workflow and completeness-interpreter changes select the affected gate families.
The initial production documentation prebuild input trace observed 210 distinct
repository paths, not 210 content reads. Besides the three content inputs
`Makefile`, `web/playwright.config.ts` and `web/package-lock.json`, it found
existence/stat checks for `web/e2e/runner-negotiation.spec.ts`, linked
`.squad/model-policy.md`, `DEMO-SCRIPT.md`, `LICENSE`, `meet-the-squad.md`,
`internal/interop/testdata/agentv/PROVENANCE.md` and the runner compatibility
eval/task fixtures. These exact file inputs select site validation.
Eleven additional linked files and three directory targets are covered by the
existing containment-aware `examples/` root match. The root deliberately
over-selects descendant edits: the documentation checks consume directory
existence, not every descendant's content. Actual Git addition, deletion and
rename controls cover file leaves, including removal of a consumed directory's
last tracked leaf; a Git directory path is never fabricated.

That historical trace predates the serve-flag documentation guard. Its new
content input, `cmd/waza/cmd_serve.go`, selects site validation through an exact
leaf match; the guard's CLI reference and dashboard guide inputs are already
covered by `site/`. The incoming workflow and Go site-filter inventories retain
the same exact serve-source leaf. This integration traces the added declaration
and reader inputs, not a new complete prebuild-input census.

Instruction-only `AGENTS.md` edits retain the existing exemption from expensive
site browser suites. Documentation link checks also observe its
existence/type, so deletion or type replacement remains a known coverage gap
under this exemption. No status-aware wire extension or separate cheap job is
implemented here; this matrix does not claim unconditional coverage of all
210 observed inputs or a future base's input closure.
Explicit `not_applicable` is different from absent, failed or skipped evidence.

GoLint selection controls resolve declarative `GOFLAGS` with workflow, job and
step precedence, retaining original YAML node types. The effective value must
be omitted or a literal empty string; a higher-precedence literal empty value
may override a lower unsafe value. Nonempty flags and unprovable expressions
cannot establish execution of the full controls. Explicit
`continue-on-error: false` is valid; true or dynamic values are not.

The same ordinary execution helper resolves typed shell declarations from
workflow `defaults.run.shell`, job defaults and the selected step, in that order.
Omission preserves the runner's implicit Bash; an explicit higher-precedence
literal can override an unsafe lower value, while explicit empty/null values do
not fall back. Supported forms are `bash`, `bash -e {0}`,
`bash -e -o pipefail {0}` and
`bash --noprofile --norc -e -o pipefail {0}`. Other/custom shells, expressions,
non-string values and aliases cannot establish this Bash-only execution contract.
Shared ordinary offline checks apply the same resolution to their required
steps; argv-recorder and failure controls execute the resolved runner-shaped
script invocation rather than assuming a hard-coded shell.
This policy is scoped to the existing Bash-script callers, not generic Windows
PowerShell/CMD workflows. Linux omission keeps implicit Bash; these Windows
callers need their existing explicit Bash defaults rather than treating the
runner's implicit PowerShell as Bash. The intentionally Linux-only inventory
step is not shell-validated as Windows execution, and unrelated optional steps
do not acquire a new shell restriction.

The existing required Windows job also selects the hidden shell-control and
PowerShell build families explicitly, since ordinary `go test ./...` omits
`.github/scripts`. The Windows-only step runs
`TestCompletenessGoLintShellExecution`,
`TestOrdinaryShellOverridesAndDisabledPaths`, and
`TestPowerShellBuildNativeFree` (the native-free `build.ps1` regression, which
skips on other hosts) uncached and verbose with a
five-minute Go deadline, after Node and the rejecting runtime are ready.
Its Bash pipeline propagates command failures, normalizes only terminal CRLF,
and requires all three named top-level RUN/PASS records with no skipped controls.
The subsequent runtime-marker check covers this step too. The Linux job skips
this Windows-only step while its existing GoLint package selection remains
unchanged. Static selection regressions are not native Windows execution:
that evidence requires the current-head Windows job to actually run and pass
the selected families.

The ordinary source record binds the immutable event's PR head, base SHA/ref and
tested merge SHA, plus the actual caller workflow, workflow run and attempt.
Receipt capture reconstructs those fields from the runner event/environment and
compares them with the plan; it does not use the plan itself as proof of caller
identity. Both callable selection and receipt capture independently compare
the plan's complete path inventory with the actual tested merge. Changed paths come from the
complete NUL-delimited Git diff against that base, including old and new names
for renames. Discovery requires both merge parents; malformed or unavailable
source cannot become an empty path list. Every participating checkout needs
both merge parents, including receipt-producing jobs. A feature/stack base is valid and must
not be silently replaced with `main`.

Transfer the full plan as a same-run, attempt-qualified artifact. Only its
artifact name and small applicability flags belong in job outputs; the callable
`pr_completeness_plan` string identifies that artifact, not an embedded JSON
manifest. This avoids passing a potentially large changed-path inventory through
job-output or environment limits. Consumers must download from the current run
and validate the artifact's source and complete paths before selection.

Each applicable job must provide its initial checkout commit, final checked-out
SHA and successful command outcomes/conclusions. Matrix members are enumerated
individually, not collapsed into last-writer-wins outputs. Browser receipts
require actual nonempty Chromium results with zero retries: both the selected
project's configured retry limit and each result's recorded retry index must be
zero. Missing retry evidence is unavailable. These fields follow the repository's
[locked Playwright 1.64.1 JSON reporter](https://github.com/microsoft/playwright/blob/v1.64.1/packages/playwright/src/reporters/json.ts).
The one intentional
ordinary-dashboard skip is the actual-producer assurance case; that exact case
must pass in Offline Grader Assurance with its real exported reports. Receipt
capture retains required outcomes and case results, not unrelated action outputs
or browser logs. This is workflow-execution evidence, not independent attestation
or a performance/model-quality claim.

Site's `tests` step runs the full zero-retry Chromium suite and writes one
Playwright JSON report. Its outcome and report provide the site's browser
evidence; completeness does not infer separate command outcomes.

Final admission additionally requires a fresh PR API snapshot matching the
tested PR number, open state, repository, head SHA and base SHA/ref. Missing
API evidence or a head/base change during validation makes every scope
unavailable; independent command failures are still reported. The workflow
must fetch and check that snapshot immediately before evaluation. This is a
point-in-time check, not a guarantee that the PR cannot change afterward;
merge-time verification remains required.

The final `evaluate` CLI independently repeats the actual caller and tested
merge admission used by selection and receipt capture. A complete passing input
from another event, run, attempt or merge cannot supply ordinary completeness
success, and an omitted changed path is rejected. The exported pure `evaluate`
API remains offline; executing the CLI requires the runner event and checkout.

Body/title-only PR edits and labels other than `ci:full-suite` must use
**distinct check names and concurrency** and
must not publish ordinary completeness success or cancel active validation.
Base-retarget edits require new head/base/tested-merge validation. Pushes and
manual cold/performance observations must not create a skipped or successful
ordinary `PR completeness` context.

The retarget classifier follows the [pinned Octokit edited-event contract](https://github.com/octokit/webhooks/blob/aa80c24a3f55354465b8b1438d33dd5602956d0d/payload-schemas/api.github.com/pull_request/edited.schema.json):
both old base `ref.from` and `sha.from` are required. The current base ref must
differ; different branches at the same SHA remain valid. An arbitrary nonempty
change object is not retarget evidence, and unknown shapes fail closed. The
local event fixtures remain synthetic controls: schema verification does not
replace genuine retarget-event execution before adoption.

### Administrator migration plan

The `main` ruleset has adopted `completeness / PR completeness`. These steps
record that admission and apply again to any later change to the requirement.

1. Review the final source and applicability matrix, including the admitted
   Docker measurement interface and CI capture changes. Preserve `Lint`,
   `ubuntu-latest`, `windows-latest`, `license/cla`, native nine-profile coverage
   verification, source identity and current independent-review requirements.
2. Verify genuine current-head ordinary PR runs for production, documentation,
   unrelated-prose and feature-base cases. Inspect actual jobs, command outcomes,
   all matrix members and selected browser cases, not just the summary color.
   Verify base-retarget events refresh proof and body-only edits cannot replace
   it. Manual observation runs are not this admission cohort.
3. Exercise failures, missing dependencies/receipts, path omissions, failed
   detection, nested skips, retries and source/attempt/base mismatches through
   the production caller and actual workflow-source mutation controls. Confirm
   each prevents ordinary completeness success.
4. Re-read active branch rules and obtain explicit administrator authorization
   before changing the `PR completeness` requirement or its GitHub Actions
   source. Do not rename/remove legacy requirements or self-approve the change.
   This implementation does not write repository protection settings.
5. After any authorized change, recheck current heads and stacked-base behavior.
   Missing or pending checks block admission; do not treat a fallback, bypass or
   manually dispatched cohort as passing ordinary validation.

Bounded local controls use `node --test .github/scripts/pr-completeness.test.cjs`
with the repository's Node 22.18+ or 24+ runtime. Trigger-parser and offline
runtime import-closure controls use
`go test -count=1 ./.github/scripts -run '^Test(WorkflowTriggerTypedInputs|CompletenessRuntimeImportClosure)$'`.
The closure control parses the selected Linux AMD64 and macOS ARM64 source
imports with the workflow's race tag, including compiled execution test helpers
and excluding inactive build tags; it does not compile or execute either
platform's runtime probe.
`TestCompletenessProductionCLIControls` runs all 16 Node controls through the
Go test package already selected unconditionally by Linux GoLint. It requires
the full passing TAP inventory with zero failures, cancellations or skips;
missing Node is a failure. `TestCompletenessControlsSelectedByGoLint` rejects
omitted-package, echo-only, skipped-step and narrowed-test workflow mutations.
The Git fixture retains rename, deletion, stack and helper-omission coverage on
Windows; only its literal newline filename uses a portable alternative there.
No native Windows execution is claimed from local Unix controls.
These checks do not by themselves prove GitHub routing, native platforms, browser
execution or ruleset adoption.
## Prerequisites

- waza binary in your PATH (install with the script below)
- A skill repository with an `eval.yaml` file
- Credentials for LLM APIs (Copilot SDK, OpenAI, etc.) — usually stored as GitHub Actions secrets

## Installation in CI

The retained reusable workflows pin standalone Waza v0.41.0 and download
the release-owned installer and validator from that tag. Publish v0.41.0
before using them from another repository. Checks in the Waza repository build
the exact checkout with real dashboard assets instead of installing a mutable
release. The copied skills workflow keeps `eval/eval.yaml` for consumers; its
repository check uses `examples/code-explainer/eval.yaml` with the mock executor
and a verified rejecting Copilot runtime.

Workflow results must contain unique task IDs, valid trial records and the full
configured trial inventory for passed tasks. Summary counts and success rate
must agree with task statuses. Workflow success also requires every recorded
final and checkpoint grader to pass, no recorded grader evaluation errors, and
no failed or stopped checkpoint; task/run status alone is not sufficient.
Failed/skipped/error or contradictory artifacts remain available
for diagnostics, but cannot become a successful workflow output. An omitted
context override leaves fixture resolution to the eval spec; explicit context
and output paths are forwarded unchanged.

The automatic/reusable `waza-eval.yml` result artifact contains only the selected
JSON file, including explicitly chosen hidden names or directories. It copies
the exact regular file into a fresh staging directory, preserving its basename;
custom paths are not interpreted as upload patterns. Missing files, symlink
results, or staging failures fail the workflow instead of uploading stale paths.
Optional non-hidden transcripts are uploaded separately under `<artifact-name>-transcripts`;
an empty or hidden-only transcript selection is ignored.
transcripts cannot substitute for missing result evidence. The skills example's
dispatch input is empty by default so its resolver selects the correct repository
or consumer fixture path.

### GitHub Actions

```yaml
- name: Install waza
  run: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
```

### Azure DevOps Pipelines

```yaml
- script: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
  displayName: Install waza
```

## GitHub Actions Workflow

### Basic Evaluation Workflow

Create `.github/workflows/waza-eval.yml`:

```yaml
name: Run Skill Evaluations

on:
  pull_request:
    paths:
      - 'skills/**'
      - 'evals/**'
  workflow_dispatch:

jobs:
  evaluate:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - name: Install waza
        run: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash

      - name: Run evaluation
        run: waza run evals/my-skill/eval.yaml \
          --context-dir evals/my-skill/fixtures \
          --output results.json
        env:
          COPILOT_SDK_TOKEN: ${{ secrets.COPILOT_SDK_TOKEN }}

      - name: Check results
        run: |
          SUCCESS_RATE=$(jq -er '.summary.success_rate | numbers' results.json)
          echo "Success rate: $SUCCESS_RATE"
          if ! jq -e '.summary.success_rate >= 0.8' results.json >/dev/null; then
            echo "❌ Success rate below threshold"
            exit 1
          fi

      - name: Upload results
        if: always()
        uses: actions/upload-artifact@v4
        with:
          name: eval-results
          path: results.json
          if-no-files-found: error
```

### Multi-Model Comparison

Compare performance across models in CI. The IDs below are illustrative pins,
not an account catalog. For hosted Copilot, authenticate and check `waza models`,
then choose IDs permitted for your account. Custom providers use their own model
IDs. Live evaluations may incur usage costs.

```yaml
name: Multi-Model Evaluation

on:
  pull_request:
  workflow_dispatch:

jobs:
  evaluate:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        model:
          - gpt-4o
          - gpt-4-turbo
          - auto
    steps:
      - uses: actions/checkout@v4

      - name: Install waza
        run: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash

      - name: Run evaluation with ${{ matrix.model }}
        run: waza run evals/my-skill/eval.yaml \
          --context-dir evals/my-skill/fixtures \
          --model ${{ matrix.model }} \
          --output results-${{ matrix.model }}.json
        env:
          COPILOT_SDK_TOKEN: ${{ secrets.COPILOT_SDK_TOKEN }}

      - name: Upload results
        uses: actions/upload-artifact@v4
        with:
          name: eval-results-${{ matrix.model }}
          path: results-${{ matrix.model }}.json
          if-no-files-found: error
```

### Baseline Comparison

Track performance against a baseline:

```yaml
name: Baseline Comparison

on:
  pull_request:
  workflow_dispatch:

jobs:
  evaluate:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0

      - name: Install waza
        run: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash

      - name: Run evaluation (current)
        run: waza run evals/my-skill/eval.yaml \
          --context-dir evals/my-skill/fixtures \
          --output results-current.json
        env:
          COPILOT_SDK_TOKEN: ${{ secrets.COPILOT_SDK_TOKEN }}

      - name: Checkout main
        run: git fetch origin main:main

      - name: Run evaluation (main)
        run: |
          git stash
          git checkout main
          waza run evals/my-skill/eval.yaml \
            --context-dir evals/my-skill/fixtures \
            --output results-baseline.json
          git checkout -
          git stash pop
        env:
          COPILOT_SDK_TOKEN: ${{ secrets.COPILOT_SDK_TOKEN }}

      - name: Compare results
        run: waza compare results-baseline.json results-current.json
```

## Azure DevOps Pipelines

### Basic Evaluation Pipeline

Create `azure-pipelines.yml`:

```yaml
trigger:
  - main
  - develop

pr:
  paths:
    include:
      - skills/**
      - evals/**

pool:
  vmImage: 'ubuntu-latest'

steps:
  - script: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
    displayName: Install waza

  - script: |
      waza run evals/my-skill/eval.yaml \
        --context-dir evals/my-skill/fixtures \
        --output results.json \
        --reporter junit:test-results.xml
    displayName: Run evaluation
    env:
      COPILOT_SDK_TOKEN: $(COPILOT_SDK_TOKEN)

  - script: |
      set -euo pipefail
      SUCCESS_RATE=$(jq -er '.summary.success_rate | numbers' results.json)
      echo "Success rate: $SUCCESS_RATE"
      if ! jq -e '.summary.success_rate >= 0.8' results.json >/dev/null; then
        echo "##vso[task.logissue type=error]Success rate below threshold"
        exit 1
      fi
    displayName: Check results

  - task: PublishTestResults@2
    inputs:
      testResultsFormat: 'JUnit'
      testResultsFiles: 'test-results.xml'
    displayName: Publish test results
    condition: always()

  - task: PublishBuildArtifacts@1
    inputs:
      PathtoPublish: results.json
      ArtifactName: eval-results
    displayName: Upload results
    condition: always()
```

### Multi-Model Strategy

```yaml
strategy:
  matrix:
    gpt4o:
      MODEL: gpt-4o
    claude:
      MODEL: auto
    gpt4turbo:
      MODEL: gpt-4-turbo

pool:
  vmImage: 'ubuntu-latest'

steps:
  - script: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
    displayName: Install waza

  - script: |
      waza run evals/my-skill/eval.yaml \
        --context-dir evals/my-skill/fixtures \
        --model $(MODEL) \
        --output results-$(MODEL).json
    displayName: Run evaluation with $(MODEL)
    env:
      COPILOT_SDK_TOKEN: $(COPILOT_SDK_TOKEN)
```

## GitHub Actions: Secrets Management

Store API credentials as GitHub secrets:

1. Go to **Settings → Secrets and variables → Actions**
2. Add `COPILOT_SDK_TOKEN` with your token value
3. Reference in workflows as `${{ secrets.COPILOT_SDK_TOKEN }}`

To create a Copilot SDK token, authenticate with the CLI:

```bash
copilot auth login
```

## Azure DevOps: Secrets Management

1. Go to **Pipelines → Library → Secure files**
2. Upload `.env` or store in **Variables**
3. Add variable `COPILOT_SDK_TOKEN` (check "Keep this value secret")
4. Reference as `$(COPILOT_SDK_TOKEN)` in YAML

## Best Practices

### 1. Cache Results for Faster CI

`--cache` requests reuse; it does not guarantee a cache hit. In current source,
scenario `2.0` tasks and legacy `1.x` Copilot SDK tasks with a dynamic actor or
responder selection such as `auto` bypass cache reads and writes. Fresh Copilot
project defaults use `auto`, a dynamic selector rather than a fixed model.
Concrete pins are eligible only under the other cache rules; eligible mock tasks
can still cache with `auto`. A cache hit reuses prior evidence, not a fresh
attempt.

```yaml
- uses: actions/cache@v4
  with:
    path: |
      .waza-cache
      ~/.cache/waza
    key: waza-${{ hashFiles('evals/**') }}
    restore-keys: |
      waza-

- name: Run evaluation
  run: waza run evals/my-skill/eval.yaml \
    --context-dir evals/my-skill/fixtures \
    --cache \
    --output results.json
```

### 2. Fail on Score Thresholds

Use JSON queries to enforce quality gates:

```bash
#!/bin/bash
set -e

SUCCESS_RATE=$(jq -er '.summary.success_rate | numbers' results.json)
MIN_SUCCESS_RATE=0.85

if ! jq -e --argjson minimum "$MIN_SUCCESS_RATE" \
  '.summary.success_rate >= $minimum' results.json >/dev/null; then
  echo "❌ Success rate $SUCCESS_RATE is below minimum $MIN_SUCCESS_RATE"
  exit 1
fi

echo "✅ Success rate $SUCCESS_RATE meets threshold"
```

### 3. Run Tasks in Parallel for Speed

```yaml
- name: Run evaluation (parallel)
  run: waza run evals/my-skill/eval.yaml \
    --context-dir evals/my-skill/fixtures \
    --parallel \
    --output results.json
```

### 4. Filter Tasks by Pattern

Only run specific tasks to save time:

```yaml
- name: Run critical tasks only
  run: waza run evals/my-skill/eval.yaml \
    --context-dir evals/my-skill/fixtures \
    --task "critical-*" \
    --output results.json
```

### 5. Enable Session Logging for Debugging

```yaml
- name: Run evaluation with logging
  run: waza run evals/my-skill/eval.yaml \
    --context-dir evals/my-skill/fixtures \
    --session-dir ./logs \
    --session-log \
    --output results.json

- name: Upload logs
  if: failure()
  uses: actions/upload-artifact@v4
  with:
    name: session-logs
    path: logs/
    if-no-files-found: error
```

### 6. Post Results as PR Comment

```yaml
- name: Comment on PR
  if: always()
  uses: actions/github-script@v7
  with:
    script: |
      const fs = require('fs');
      const results = JSON.parse(fs.readFileSync('results.json', 'utf8'));
      const comment = `
## Evaluation Results
- **Success Rate:** ${(results.summary.success_rate * 100).toFixed(1)}%
- **Tasks Succeeded:** ${results.summary.succeeded}/${results.summary.total_tests}
- **Aggregate Score:** ${results.summary.aggregate_score.toFixed(3)}
- **Duration:** ${results.summary.duration_ms}ms
      `;
      github.rest.issues.createComment({
        issue_number: context.issue.number,
        owner: context.repo.owner,
        repo: context.repo.repo,
        body: comment
      });
```

### 7. Separate Fast and Slow Tests

```yaml
jobs:
  smoke-tests:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install waza
        run: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
      - name: Run smoke tests
        run: waza run evals/my-skill/eval.yaml \
          --context-dir evals/my-skill/fixtures \
          --task "smoke-*" \
          --output results.json

  full-tests:
    runs-on: ubuntu-latest
    if: github.event_name == 'push' || github.event.pull_request.draft == false
    steps:
      - uses: actions/checkout@v4
      - name: Install waza
        run: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
      - name: Run full test suite
        run: waza run evals/my-skill/eval.yaml \
          --context-dir evals/my-skill/fixtures \
          --output results.json
```

## Interpreting Results

### Exit Codes

- **`0`** — Evaluation passed (all tasks met thresholds)
- **`1`** — Evaluation failed its grading or quality threshold
- **`2`** — Configuration, startup, or operational task/run error. A result file
  may still be saved; inspect its task and run statuses for diagnostics.

### Result JSON Structure

```json
{
  "schemaVersion": "1.9",
  "eval_id": "01JEXAMPLE",
  "skill": "my-skill",
  "eval_name": "my-skill-eval",
  "timestamp": "2026-11-06T10:30:00Z",
  "config": {
    "runs_per_test": 1,
    "model_id": "auto",
    "engine_type": "copilot-sdk",
    "timeout_sec": 300
  },
  "summary": {
    "total_tests": 1,
    "succeeded": 1,
    "failed": 0,
    "errors": 0,
    "skipped": 0,
    "success_rate": 1,
    "aggregate_score": 0,
    "weighted_score": 0,
    "min_score": 0,
    "max_score": 0,
    "std_dev": 0,
    "duration_ms": 5000
  },
  "metrics": {},
  "tasks": [
    {
      "test_id": "task-001",
      "display_name": "Example Task",
      "status": "passed",
      "runs": [
        {
          "run_number": 1,
          "attempts": 1,
          "status": "passed",
          "duration_ms": 5000,
          "validations": {},
          "final_output": "Example explanation."
        }
      ]
    }
  ]
}
```

### Threshold Configuration

Set pass thresholds in `eval.yaml`:

```yaml
config:
  model: auto
  pass_threshold: 0.8
  metrics:
    - name: task_completion
      threshold: 0.85
    - name: trigger_accuracy
      threshold: 0.90
```

## Troubleshooting

### Issue: "COPILOT_SDK_TOKEN not set"

**Solution:** Add the secret to your GitHub Actions workflow:
```yaml
env:
  COPILOT_SDK_TOKEN: ${{ secrets.COPILOT_SDK_TOKEN }}
```

### Issue: Tests timeout in CI

**Solution:** Increase timeout or use `--timeout` flag:
```yaml
- name: Run evaluation
  timeout-minutes: 10
  run: waza run evals/my-skill/eval.yaml \
    --context-dir evals/my-skill/fixtures \
    --output results.json
```

### Issue: Fixtures not found

**Solution:** Ensure `--context-dir` is relative to repository root:
```bash
waza run evals/my-skill/eval.yaml \
  --context-dir evals/my-skill/fixtures
```

### Issue: Out of tokens

**Solution:** Filter tasks; a cache hit can reduce work only for eligible tasks:
```yaml
- name: Run evaluation (filtered)
  run: waza run evals/my-skill/eval.yaml \
    --context-dir evals/my-skill/fixtures \
    --task "priority-*" \
    --cache \
    --output results.json
```

## Advanced Workflows

### Approval-Based Releases

The [Release scope guard](../.github/workflows/release-scope-guard.yml)
keeps completed issues closed when GitHub records a closing PR merged to
`microsoft/waza:main` or a closing commit on `main`. Use `Fixes #N` when a PR
completes the issue. Use `Refs #N` for partial stack layers, umbrella issues,
and release trackers; only the last layer that completes an issue closes it.

For a manual close of a historical fix, the issue needs a native GitHub
closing PR link to a verified fix on `main` and no still-open closing PR.
A comment citing a PR is not sufficient. Other completed issues in a `vX.Y.Z`
milestone are reopened until GitHub publishes a non-draft release for that
exact tag. A published prerelease for that tag counts; a tag alone or a draft
does not. The guard leaves `not_planned` and `duplicate` scope drops and
post-publication closeout untouched. It handles delivered issue-close events;
GitHub does not start it for closures made with another workflow's default
`GITHUB_TOKEN`.

The guard requires the latest timeline transition to be a closure whose
timestamp is within two seconds of the issue's live `closedAt`. If those
timestamps do not match within that window, the guard fails without reopening.

```yaml
- name: Check score before release
  run: |
    SCORE=$(jq -er '.summary.success_rate | numbers' results.json)
    if ! jq -e '.summary.success_rate >= 0.95' results.json >/dev/null; then
      echo "❌ Score $SCORE requires approval"
      exit 1
    fi
```

### Trend Tracking

Store results in artifacts and compare over time:

```yaml
- name: Download previous results
  continue-on-error: true
  run: |
    gh run download -n eval-results --dir ./prev-results
  env:
    GH_TOKEN: ${{ github.token }}

- name: Compare trends
  run: |
    if [ -f ./prev-results/results.json ]; then
      waza compare ./prev-results/results.json results.json
    fi
```

## Next Steps

- **Explore the examples:** Check `examples/` in the waza repository for complete working workflows
- **Configure secrets:** Set up Copilot SDK tokens in your CI system
- **Define quality gates:** Establish pass/fail thresholds for your skills
- **Monitor trends:** Use stored results to track skill performance over time
