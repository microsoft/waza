# Release Process

This document describes how Waza qualifies and publishes releases. The reusable
validation contract is `.github/workflows/release-validation.yml`; the reusable
qualification contract is `.github/workflows/release-qualification.yml`.
Every publisher must use the exact source SHA that completed qualification.

## Issue completion and milestone closeout

Use `Fixes #N` in the PR that fully fixes an issue. Use `Refs #N` for partial
stack layers, umbrella issues, and release trackers; only the last layer that
completes an issue closes it. A completed issue stays in its milestone and
counts as done before publication. Closed means fixed, not shipped. The
planner and tag gate review the remaining open milestone work. When the last
scoped issue closes as completed, the planner keeps its completion record
separate from open scope, so it does not approve a later reopening. Close
the milestone after publication, not when its individual fixes merge.

For historical fixes, verify that the PR fully addresses the issue and that
its merge commit is on `main`. Before manually closing an unpublished
milestone issue, verify that GitHub links the merged PR as a closing reference
and that no closing PR remains open. Link the verified fix in the closing
comment. The [release scope guard](CI-CD-GUIDE.md#approval-based-releases)
reopens completed closures without verified evidence before publication.

## Merged-PR feedback reflection

`.github/scripts/pr-feedback-reflection.cjs` is a read-only, dependency-free
reflection entrypoint for release-worker retrospectives. It uses `gh` and records
the authenticated account in its default user mode; pass `--expected-login LOGIN`
to fail collection when a different account is authenticated. The release
workflow uses `GITHUB_TOKEN` with `--auth-mode github-actions-installation`,
which records that token mode without claiming a user identity or calling
`/user`. It never switches accounts, posts, publishes, schedules, tags, or
mutates repository state.

Choose exactly one selection mode:

```bash
node .github/scripts/pr-feedback-reflection.cjs collect \
  --repo microsoft/waza \
  --from-tag v0.42.4 --to-tag v0.42.5 \
  --expected-login spboyer \
  --output evidence.json

node .github/scripts/pr-feedback-reflection.cjs collect \
  --repo microsoft/waza \
  --milestone "v0.42.5" \
  --output evidence.json

node .github/scripts/pr-feedback-reflection.cjs collect \
  --repo microsoft/waza \
  --since 2026-09-12T20:48:52.912Z \
  --until 2026-12-11T20:48:52.912Z \
  --output evidence.json
```

Window mode searches one whole-second `merged:` range covering `[since, until)`,
then keeps only PRs whose exact `merged_at` is inside the half-open window. It
fails closed if GitHub search reports more than 1,000 merged PRs; use tag-range
or milestone selection, or a narrower window, for larger histories.

The evidence file has an explicit `coverage` manifest and an `unclassified`
source inventory. An agent or maintainer must then create the
`waza.pr-feedback-ledger` JSON, semantically separating distinct findings,
duplicates/replies, non-findings, ownership attribution and disposition of fix
evidence. The reporter does not infer those semantics:

```bash
node .github/scripts/pr-feedback-reflection.cjs report \
  --input evidence.json \
  --ledger findings.json \
  --output reflection.md
```

For an intentionally full-read stratified sample, the reporter also accepts
`--frame sampling-frame.json`. A `waza.pr-feedback-sampling-frame` version 1 file
binds the evidence hashes, repositories and selectors, then partitions every
captured source into stable strata. Each stratum records
`population_count`, `sampled_count`, `population_source_ids`, and
`sampled_source_ids`; the CLI rejects duplicate, unknown, cross-stratum or
unclassified sampled sources. With a frame, category counts are labeled
estimates of source-level finding occurrences computed as `sum_s N_s * mean_s`:
a finding linked as evidence or duplicate from several sources counts once per
source, so the estimate is not a distinct-finding count. Sampled distinct-PR
counts come only from sampled sources and are reported without a population PR
estimate. Without a frame, category and
distinct-PR counts remain census ledger counts and no sample-estimate language
is used.

Use repeated `--input` options to combine evidence from distinct repositories.
The report is deterministic for a given evidence/ledger pair and fails on
incomplete collection, evidence-hash or source-binding mismatch, unknown
categories, or duplicate IDs/links. API collection coverage and semantic ledger
coverage are reported separately. Exact opaque serialization bodies are listed
as `opaque-serialized`, never as findings or non-findings, and make semantic
coverage prominently incomplete. Missing non-sample classifications are
reported as incomplete; sampled classifications are required when a frame is
used. A resolved review thread is metadata, not proof of a fix.

The fixture-backed public-CLI controls use a fake `gh` executable and no live
network or model inference:

```bash
node --test .github/scripts/pr-feedback-reflection.test.cjs
```

After any completed stable-tag `Release` workflow run whose release is
published, `.github/workflows/pr-feedback-reflection.yml` collects the tag range
from the newest earlier published stable release through the new tag. A release
is published when `.github/scripts/release_published.sh` finds a non-draft,
non-prerelease GitHub release with every asset in
`.github/release-published-assets.txt`; a late Release job failure does not
matter, and an unpublished tag skips collection. Manual dispatch accepts an
explicit `to_tag` and optional `from_tag`; without `from_tag`, it uses the newest
earlier published stable release. It uploads
`pr-feedback-evidence-<tag>-run-<run_id>-attempt-<run_attempt>` containing
`pr-feedback-evidence.json` with `kind: waza.pr-feedback-evidence` and
`schema: 1`, plus the `taxonomy.json` snapshot used for the retro. The release
worker consumes those files, creates the source-linked
`waza.pr-feedback-ledger`, and invokes `report`; raw collected evidence is not a
semantic reflection or a decision to open follow-up issues.
The workflow is read-only apart from its retained artifact and does not add a
publishing dependency to qualification or release.

## v0.42.1 dogfood hotfix

The [hotfix article](../site/src/content/docs/releases/v0-42-1.mdx) tracks the
candidate fixes and migration guidance. Keep its publication status, the
changelog, README and site download reference consistent with verified release
state. Existing generated CI files are not automatically rewritten by an
upgrade. Qualify the final merged source before tagging, then validate the
actual published binaries and extension archives; a same-source rebuild does
not establish that the distributed packages ran.

The tag workflow retains GitHub's success-only dependency conditions for each
builder and publisher. Required validation and evidence-verification steps may
not be skipped or tolerate failures; workflow regression controls exercise those
bypasses on both LF and CRLF checkouts.
Windows tests use the same proven native rejecting runtime guard as ordinary Go
CI, and fail on its launch marker even if a test tolerates a rejected launch.
Release Linux and Windows suites disable Go's test-result cache with `-count=1`
so their successes require fresh execution under the current run's guard.

## Nonpublishing Dashboard Handoff Acceptance

`release-dashboard-acceptance.yml` is a manual-only, two-job control for the
accepted source `76fe63e71fcf488ce55ef1d8cbe5077a187c197f`, not a publisher or
general source selector. Its independently reviewed control workflow must first
land on the default branch. Dispatch and its hosted artifact upload require
separate authorization; adding the workflow grants neither.

Both jobs check out that immutable source and log the actual workflow-control
and event SHAs separately. Only original source-admission/handoff subprocesses
receive the accepted source through `GITHUB_SHA`; repository, hosted run ID and
attempt remain authentic. One genuine dashboard build is packed and uploaded,
then a separate runner downloads the exact same-run/source/attempt artifact.
The manifest digest arrives independently through the producer job output.
Original install, verification, semantic and clean-source checks must succeed.
Summaries retain observed tree sizes/digests; the upload action log records
transport archive bytes separately. Neither is a measured speedup.

The consumer then exercises the original configured azd registry bootstrap and
requires selected Extensions Kit 0.14.0. No registry override, direct-Kit
substitute, cloud login, product compilation, packaging or publication occurs.
Bootstrap failure fails the job/run; an earlier successful transfer step is
only partial evidence, not full acceptance. The two jobs have 15-minute limits,
read-only repository permissions and three-day dashboard artifact retention.
This control does not replace release validation, establish native Windows
execution, or repeat the retained twelve-product/six-package acceptance.

## Candidate qualification without publication

Before creating a version tag, dispatch **Release Qualification** from the
reviewed `main` commit and provide that exact full commit SHA. The workflow
admits the candidate with `.github/scripts/release_candidate_check.sh`, runs the
release validation, builds the release binaries and runner image, generates and
verifies the image inventory, creates GitHub artifact attestations, verifies
them offline, and uploads the evidence and workflow-linked assurance package
only to that workflow run. This candidate path has read-only repository
permissions plus attestation permissions; it creates no version tag, GitHub
Release assets, or public registry image.

The candidate must be the dispatched commit and one of the following:

- `main`'s head (`rule=main-head`);
- the release-metadata commit after `main` has moved on (`rule=metadata-commit`):
  a commit on `main`'s first-parent history that is the newest first-parent
  commit to change `version.txt`, while `main` still has the same `version.txt`.

An unrelated merge that lands after the release metadata therefore does not
require a new candidate, but newer release metadata does. Qualification
validates the dispatched ref's commit, so once `main` has moved on, pin the
metadata commit on a candidate branch and dispatch from it:

```bash
# While the metadata commit is main's head:
gh workflow run release-qualification.yml --repo microsoft/waza --ref main -f candidate_sha=<sha>
# After main has moved on:
git push origin <sha>:refs/heads/release-candidate/vX.Y.Z
gh workflow run release-qualification.yml --repo microsoft/waza \
  --ref release-candidate/vX.Y.Z -f candidate_sha=<sha>
```

No workflow runs on a push to `release-candidate/*`. Delete the branch once the
release is tagged.

Qualification's `extension-dry-run` job also runs `.github/scripts/extension_prepare.sh`,
the entry point `release.yml` uses, on the exact source without publishing. It
checks committed `version.txt` and `extension.yaml`, writes the bounded notes,
installs and checks the pinned Extensions Kit, and builds and packs the
extension, so a notes, metadata or Kit failure fails before any tag exists.
For a tag, the same job fails `release.yml` before the CLI release.

A candidate run also records a readiness receipt. Its `readiness` job reads the
release tracker, which is the single open `Release vX.Y.Z` issue labeled
`agent:tracking`, using `.github/scripts/release_readiness.sh`, and uploads
`release-readiness-<sha>-<run>-<attempt>` to the run. The receipt records the
tracker's number, its `waza-release-scope` list, its `waza-release-verified`
entries, whether it carries `release:ready`, and the ID of its newest
`release:ready` label event, or null when that event removed the label:

```json
{"kind":"waza.release-readiness","schema_version":"1.0","repository":"microsoft/waza",
 "source_sha":"<sha>","version":"X.Y.Z",
 "tracker":{"number":1500,"scope":[1447,1448],"verified":["1447@2026-12-23T15:20:49Z"],
            "ready":true,"ready_event_id":123456789}}
```

No tracker, more than one, or a missing or repeated marker is recorded as
`"tracker": null`, never as readiness. An API error, an empty or non-array
response, or a tracker number or approval event ID that is not a positive
integer, fails the job and the candidate run. The receipt records the tracker
as it stands when the job runs, so approve the release scope (`release:ready`)
before dispatching qualification. The release planner removes `release:ready`
before it changes a ready tracker's markers and adds it back only after them.
After writing new markers it also removes a `release:ready` that another actor
added while they changed, so when the run succeeds the approval event follows
the new markers. A failed first removal leaves the approved markers unchanged.
If a later step fails, the planner has not approved the new markers, but a grant
another actor made during the run can remain; re-approve the tracker before
qualifying.

Candidate admission, tag admission and runner-image publication use the same
version check (`.github/scripts/release_version_check.sh`). The supported
profile is `major.minor.patch` (unsigned 64-bit components, no leading zeroes)
with an optional dot-separated alphanumeric prerelease such as `0.42.1-rc.1`;
numeric prerelease identifiers also cannot have leading zeroes. Build metadata
(`+build.2`) and internal prerelease hyphens are not supported by this shared
candidate/tag profile. Versions are limited to 127 ASCII bytes: the publisher
uses the unchanged `v`-prefixed version as an OCI tag, which forbids `+` and is
limited to 128 bytes. Qualification does not admit a broader version syntax
than publication.

Qualification consumes the exact-source dashboard artifact produced by release
validation and rechecks its manifest and installed output before building. It
stamps the candidate version into the runner image and checks the image's
`--version` output. Evidence, assurance-package, and native-smoke package
artifacts include the workflow run ID and producer attempt. The release
publisher receives the qualification artifact name and its recorded producer
attempt, rather than assuming it matches the publisher job's attempt. Native
receipt collection downloads only artifacts from the exact workflow run and
keeps each attempt in a separate directory. Each status and passing receipt is
bound to its producing run and attempt. The collector also reads each native
matrix job's attempt and receipt-upload step result from the Actions API. It
requires the newest job attempt for each target to have a matching receipt
artifact and successful upload, so a failed upload or an absent rerun artifact
cannot silently reuse an earlier pass. Successful receipts from targets not
rerun remain valid.

Release validation's tested-binary and complete-validation artifacts include
the workflow run attempt in their names. Reusable-workflow outputs carry each
exact artifact name and producer attempt to consumers; release publishers
download the reported artifact and check that its embedded source and attempt
match those producer outputs. This avoids immutable artifact-name collisions
when a workflow run is rerun while allowing a downstream retry to use the exact
earlier validation artifact when only publication is rerun.

Offline GitHub attestation verification requires two independently trusted
policy values: the repository's immutable numeric ID and the SHA-256 digest of
the Sigstore trusted-root file. The qualification workflow gets the repository
ID from `github.repository_id` and requires the root digest in the
`WAZA_SIGSTORE_TRUSTED_ROOT_SHA256` repository Actions variable. It checks the
root digest before using that root and compares the repository ID in every
verification result; `--repo` owner/name matching alone is not sufficient for
locally supplied bundles. See GitHub's [offline verification
guidance](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/verify-attestations-offline)
and the [`upload-artifact` immutable-artifact
behavior](https://github.com/actions/upload-artifact#not-uploading-to-the-same-artifact).

To prepare policy values for an offline consumer, use a trusted online machine:

```bash
gh api repos/microsoft/waza --jq .id
gh attestation trusted-root > trusted_root.jsonl
sha256sum trusted_root.jsonl
```

Transfer the repository ID, trusted-root file, and its SHA-256 through a
trusted policy channel separate from the artifact and attestation bundle.
Record the expected digest there; do not calculate it from an untrusted root
delivered beside the artifact. Refresh the root and its policy digest when
Sigstore trust material is updated. Before invoking `gh attestation verify`
offline, compare the root file to that policy digest, then verify every
attestation with JSON output and require each
`verificationResult.signature.certificate.sourceRepositoryIdentifier` to equal
the independently obtained repository ID. The `-R`/`--repo` owner/name check
does not replace this ID comparison.

The repository's fail-closed policy checker can enforce both checks for
locally supplied verification reports:

```bash
go run ./.github/scripts/attestation-policy verify \
  "$EXPECTED_REPOSITORY_ID" "$EXPECTED_TRUSTED_ROOT_SHA256" \
  trusted_root.jsonl verification/*.json
```

Review the candidate artifacts and verifier output before approving a release.
The package identifies the workflow run, source commit, artifact ID and digest,
and hashes every qualification file. A successful candidate run alone does not
authorize publication.

## Cutting a Release

Prepare and commit the target `version.txt`, `extension.yaml`, changelog, and
matching dashboard index/favicon before creating the semver tag. Review a
successful candidate qualification and approved release tracker for the exact
commit first; [tag admission](#tag-admission) refuses a tag without them. Release
builds reject a dashboard rebuild that changes tracked source; publication never
repairs the tagged metadata. Create the tag on the qualified commit by its full
SHA, not on local `HEAD`, which may be a newer `main` commit:

```bash
git tag vX.Y.Z <sha>
git push origin vX.Y.Z
```

This triggers tag-release qualification, then publishes the qualified runner
image and inventory, exact qualified CLI binaries and qualification bundle,
builds the extension, opens its registry-sync PR, and deploys the GitHub Pages
release notes. The GHCR publisher is reusable only from this tag-release path;
it has no candidate `workflow_dispatch` route and refuses to replace an existing
versioned image tag. A retry may continue only if the existing versioned tag
already resolves to the exact digest from qualification; it then skips the
image copy and repeats provenance/inventory attestation and verification.
Different or unprovable registry state fails closed.

### Tag admission

On a tag push, `setup-version` runs `.github/scripts/release_tag_admission.sh`
before any validation. It refuses the tag unless all of the following hold:

- the tag commit is still a release candidate on the fetched `main`, by the
  same `release_candidate_check.sh` rule as
  [candidate qualification](#candidate-qualification-without-publication), so
  newer release metadata on `main` supersedes an older qualified commit;
- its `version.txt` is the tag's version;
- a `workflow_dispatch` run of `.github/workflows/release-qualification.yml` for
  exactly that commit concluded `success`.

It logs the newest such run. An Actions API error, or a run record it cannot
read or order, fails closed. Without
such a run, the refusal prints the dispatch command: qualify the commit as
described in [candidate qualification](#candidate-qualification-without-publication),
then re-run the failed jobs of that **Release** run. Do not move or re-push the
tag. Qualification cannot fix the other refusals: a commit that is not, or is no
longer, the release candidate, or whose `version.txt` differs from the tag, is
never admitted under that tag; release the current candidate instead.

Admission runs in the tagged commit's own `release.yml`, so it guards only tags
on commits that contain it, which includes every release-metadata commit after
it landed; a tag on an older commit would run that commit's workflow without
admission. The **Release tag protection** repository ruleset therefore lets
only repository admins and maintainers create, update or delete `refs/tags/v*`
([#1704](https://github.com/microsoft/waza/issues/1704)). Tag only the
qualified candidate.

A stable tag also needs release readiness (lesson L56); a prerelease tag needs
qualification only. Admission reads the release tracker again with
`release_readiness.sh` and downloads that run's newest unexpired readiness
receipt for the commit, up to the qualifying attempt; receipts last 90 days. It
admits the tag only when the tracker carries `release:ready` and equals the
receipt's tracker: the same number, scope, verified entries and approval event.
Otherwise it refuses:

- no single open `Release vX.Y.Z` tracker with scope and verification markers;
- no `vX.Y.Z` milestone, or an open issue in it that the planner would scope
  (not a pull request, `agent:tracking` or `type:roadmap`) is outside the
  tracker's scope, such as one added after the last planner pass; run the
  release planner, approve the tracker and qualify again;
- the tracker is not approved with `release:ready`;
- the run has no readiness receipt for the commit, or the receipt records
  another repository, commit or version;
- the tracker changed after the receipt recorded it.

Expanding the scope after qualification is refused whether or not the tracker
is re-approved: the planner removes `release:ready`, and re-approval records a
scope, verified entries and approval event that differ from the receipt. To
recover, approve the tracker, then dispatch a new candidate run or re-run the
qualification run, whose newest attempt records a fresh receipt, and re-run the
failed jobs of the **Release** run. A failed tracker, milestone, artifact or
receipt lookup, or a receipt that is not one JSON object with a tracker, fails
closed (exit 2).

Instead of requalifying, an admin or maintainer can admit the commit with an
override comment on the tracker. The marker, for the tag commit and the
tracker's current scope in sorted order, goes on a line of its own, and the
reason goes on another line:

```html
<!-- waza-release-override:v1 sha=<40-hex commit> scope=1447,1448 -->
```

Only an unedited comment by a user whose repository role is `admin` or
`maintain` counts, whatever author association GitHub reports. Anyone with
write access can edit another user's comment, so an edited override needs a
new comment. The newest such comment admits the tag, and the `setup-version`
job summary records its author, link and reason. A marker for another commit
or scope, without a reason outside HTML comments, indented four or more
spaces, inside fenced code or a `>` quote, sharing a line with other text, or
from a bot is ignored, so a later scope change needs a new override.
Minimizing the comment withdraws it. A failed comment, minimized or edited
state, or role lookup, or a role response without a role name, fails closed,
as does an override comment record without a positive integer ID or with
whitespace in its node ID, login or link. Each author's role is read once,
before any comment state, so a marked comment whose author's role cannot be
read blocks admission even when minimized; delete it instead. With no tracker
there is nothing to override, and an override does not bypass the milestone
check.

## What the Workflow Does

1. **qualification** — Calls the reusable release qualification workflow for the tag's
   exact SHA. It requires the five native Linux race/atomic shards, the remaining
   Linux race/atomic suite, native Windows race tests, vet, the checksum-pinned
   lint schema, fail-closed offline integration, exhaustive shard inventories,
  and complete digest/source evidence. It also builds the six CLI binaries and
  an OCI runner image, generates an inventory for the OCI manifest digest,
  creates provenance/SBOM attestations for that exact digest, downloads the
  Sigstore trusted root, and verifies the binaries, manifest, archive and SBOM
  offline. Missing, failed, cancelled,
   skipped, stale-SHA, or incomplete evidence fails qualification.
2. **setup-version** — On a tag push, first requires [tag admission](#tag-admission).
   Extracts the version from the pushed tag (strips `v`) and validates semver format.
   It also outputs `source_sha`, the commit that release-extension checks out and publishes.
   An [extension recovery dispatch](#extension-recovery-dispatch) gets all three values from
   `extension_recovery_admission.sh` instead.
3. **runner-reference** — After qualification succeeds, downloads the exact OCI
   image archive and inventory from that run, verifies the source-bound digest
   attestations offline, and copies that archive to GHCR with digest preservation.
   It fails if the registry digest differs, attaches the inventory attestation to
   the same digest, verifies it offline, and uploads publication evidence.
4. **release-cli** — Downloads the exact qualification artifact, verifies the
   binary source and digest sidecars, and creates or updates the **CLI GitHub
   Release** (`Waza vX.Y.Z`) with the binaries, assurance package and a
   qualification evidence archive that includes the runner image, inventory,
   signatures, trusted root and verification reports.
5. **release-extension** — After qualification and runner-image publication succeed (an
   [extension recovery dispatch](#extension-recovery-dispatch) runs it without them), checks out `source_sha` and copies the workflow commit's `.github/scripts` into the
   runner's temporary directory with `git archive`. Publication runs those copies
   (`RELEASE_LOGIC`), so it never changes the source checkout; on a tag push the
   workflow commit and the source are the same commit. The job runs
   `extension_prepare.sh`, which verifies already-committed
   `version.txt` and `extension.yaml`, then writes this version's `CHANGELOG.md`
   section to a temporary notes file with `.github/scripts/release_notes.sh`.
   `azd x release` passes the notes to `gh` as one argument, which Linux caps at
   131072 bytes, so the job fails before building or creating the extension tag
   when that section is missing, duplicated, empty, or over 65536 bytes. It then
   installs and checks the
   pinned Extensions Kit and builds and packs the azd extension. The job records the exact source
   SHA and package digests in `release-provenance.txt`, creates the **Extension
   GitHub Release** (`Waza azd Extension vX.Y.Z`) with those notes, publishes the package-only
   release to the azd registry, uploads public provenance, then opens a PR with
   updated `registry.json`.
6. **native-smoke** — After both publishers' builds, calls
   `native-package-smoke.yml` to execute the exact uploaded CLI binaries and
   representative extension archives on native runners. See
   [Native Platform Evidence](#native-platform-evidence); it is reported
   evidence, not yet a publication gate. It runs with `report_only: true`, and
   the extension-package upload may fail without stopping publication, so a
   smoke failure shows on its jobs without failing the `Release` conclusion
   that Pages deployment waits on.
7. **pages.yml** — Deploys the documentation site after the `Release` workflow completes successfully, ensuring release notes and download links published to `site/` are pushed to GitHub Pages.

Only the tag-triggered `Release` workflow publishes CLI releases and assets.
Branch pushes, including `main` and `insider`, do not publish even if the
checked-out commit already has a release tag. The generic Linux `waza`,
`waza.sha256`, and `source-sha.txt` produced by release validation are internal
workflow evidence, not the public CLI package.

The six CLI matrix binaries and azd packages are release builds from the
validated source, with recorded digests; they are not the Linux binary exercised
by offline integration. Native execution evidence for them comes only from the
separate native smoke described in
[Native Platform Evidence](#native-platform-evidence).
The packaged-dashboard integration restores its original source assets even if
the server exits between the cleanup liveness check and termination. A failed
termination still fails the check explicitly; it does not skip restoration or
prove that a server whose termination was denied has stopped.
Extension metadata must already match the detected version before building.
Source lookups, source-record reads, sidecar reads, and binary hashing must each
succeed before their captured outputs are compared. Matching output from a
failed command is not validation evidence.
Workflow regression controls bind Windows tests to `windows-latest`, Linux
validation and publishers to `ubuntu-latest`, and native shards to their reusable
workflow delegation. Changing platform labels cannot substitute for native tests.
Release versions and tags remain bound to their production detector outputs,
including branch creation and CLI/extension consumers; independently injected
test versions do not establish that handoff.
The validation workflow's Linux `build-test` job is the sole dashboard producer
for a release source/run. After its genuine `npm ci && npm run build`, semantic
dashboard and clean-source admission, it packs `web/dist` with the landed
`release-assets-helper`. A same-run artifact named with the exact source SHA and
run attempt contains `manifest.json` and the source-relative `web/dist` tree.
The canonical manifest binds repository, source SHA, run ID/attempt, every file's
size and SHA256; its own digest travels independently through step, job, and
reusable-workflow outputs, not through a trusted value read from the download.

The handoff helper and filesystem checker share one HTML/URL validator.
Inventory verification therefore accepts the same relative URLs and root-preserving
base elements, ignores comments and inert template/noscript content, and checks
resolved references without normalizing or rewriting the packaged bytes.

Consumers export their artifact directory from `$RUNNER_TEMP` through
`$GITHUB_ENV` before downloading; runner paths are not valid job-level `env`
expressions. The independent producer manifest digest remains job-level input.

All six CLI consumers and the azd consumer retain success-only dependencies on
the entire validation workflow. They download only that named same-run artifact,
verify the independent digest and observed checkout identity, and install only
missing intended assets. Existing tracked index/favicon must match; conflicting,
extra, truncated, absent or mismatched content fails rather than being repaired.
The manifest stays outside embedded `dist`. Artifact paths are outside the
checkout, preserving clean-source admission. Before extension compilation,
`build.sh` re-verifies the installed inventory against the same manifest and
repeats semantic/source admission instead of running npm again. Ordinary local
builds, and standalone release-admission builds without a supplied handoff, keep
their existing real web build. Supplying only half a handoff fails closed.

The Linux tested-binary, six CLI matrix builds, and extension builder retain
the shared semantic output check before compiling.
It requires a nonempty regular index/favicon, JavaScript/CSS bundles, and every
index-referenced asset, rejecting missing, partial, nonregular, or symlink output.
Root-relative and relative asset URLs are checked locally; malformed or nonlocal
script/stylesheet/preload references fail without fetching external content.
Every preload destination, including fonts/images and unspecified destinations,
uses the same local regular-file admission; preloads never satisfy entry/style roles.
The host-native checker uses the pinned public Go HTML parser, with module
preparation separate from its offline execution. Ambient cross-compilation
targets are cleared for the checker, not for the published binary.
The isolated distribution fixture resolves its checker dependency versions from
the root module graph using offline, read-only module lookup. Its empty-cache
negative control must still fail explicitly rather than fetch missing modules.
DOM roles require an active executable HTML script and enabled non-alternate
stylesheet with omitted/empty type or `text/css`. Template/noscript descendants,
comments, raw text, and foreign elements cannot satisfy those roles.
HTML role tokens and MIME hints use only space, tab, LF, CR and form feed as
whitespace; entity-decoded Unicode spaces cannot promote inert content to a role.
Role and MIME case folding also changes only ASCII A-Z; Unicode lookalikes do
not become supported executable types.
Script defaults use the original field presence and literal empty values:
`type` always overrides `language`. ASCII padding is accepted only for supported
JavaScript MIME hints in a present `type` attribute. Module identifiers and
language-derived MIME hints are matched without trimming; whitespace-only
`type` values do not become defaults.
Classic scripts with both legacy `for` and `event` attributes count only when
their ASCII-trimmed, ASCII-folded values are `window` and `onload` or `onload()`.
Present empty values do not qualify. Module scripts and scripts with only one
of these attributes are unaffected; all asset references are still checked.
Release admission additionally requires at least one unconditional stylesheet:
its `media` must be omitted, ASCII-empty, or an ASCII-trimmed, ASCII-folded `all`.
Conditional stylesheets may coexist with that fallback, and their files are
still checked. Conditional-only stylesheets, including `screen` and query lists,
do not establish styling under this intentionally tighter static release profile.
They are not invalid HTML; the checker does not evaluate media queries or claim
viewport-specific applicability.
Static stylesheet-set selection follows active HTML declarations in document
order. The first eligible non-alternate, non-disabled titled stylesheet chooses
the preferred name; inline styles participate but do not replace the required
external fallback. Nonempty `default-style` metadata can change that name,
including after earlier links. Candidate titles and names are entity-decoded,
case-sensitive, and not trimmed. Untitled persistent stylesheets remain enabled;
titled candidates must match the final preferred name. Inline style types use
raw HTML keywords, unlike link MIME hints. This does not execute scripts, model
HTTP headers/CSP or asynchronous loading, or establish browser-rendering evidence.
Duplicate attributes and unfinished tokens
are rejected before DOM normalization; this is a strict built-index profile, not
a claim to execute arbitrary HTML. The first active base href must resolve to
the synthetic `https://dashboard.invalid/` origin and root path; `/`, `./`, and
an empty local base are supported, while supplied hosts/schemes and nested bases
are rejected. Local asset paths are percent-decoded without changing case;
query strings and fragments do not become filesystem names.
The final dashboard handoff inside `build.sh` repeats release-only admission before
extension compilation. Clean tracked and untracked source is checked separately
from each published binary's actual `vcs.revision` and `vcs.modified=false`
build metadata. Metadata inspection does not execute cross-platform binaries or
prove native checkpoint execution.
The Linux suite also runs the embedded asset tests. Compile-only Windows/lint
stubs are not release assets or proof that those asset tests executed.
Extension provenance enumerates archive globs directly and requires a nonempty
regular-file inventory; directory admission and digest failures stop publication
rather than being hidden by a process-substitution discovery pipeline.
The Extensions Kit pin is `kit_version` in
[`extension_prepare.sh`](../.github/scripts/extension_prepare.sh), the one
entry point that installs the Kit and builds and packs the extension. It installs that exact
version from the `azd` source, then independently checks `azd x version`
against the same pin. An install failure, version mismatch, or unavailable
version stops publication. To bump the pin, review the new Kit release and
its release and registry-publish contracts, update `kit_version`, and
rerun the focused release workflow tests before publishing.
That tagged contract consumes every GitHub release asset when publishing with
`--repo`. Nonpackage assets therefore stop registry admission, and
`release-provenance.txt` is uploaded only after successful registry publication.
The workflow creates the extension tag at the validated SHA through GitHub's
create-ref endpoint before invoking Kit, using
[`extension_tag.sh`](../.github/scripts/extension_tag.sh). If an earlier attempt
already created that tag at the same commit and no extension release exists,
the script prints `extension_tag=reused` and publication resumes. A tag at
another commit, an annotated tag, an existing extension release, or a failed
lookup stops the job without replacing the tag. CLI publication verifies its
existing remote tag (including annotated tags), passes the exact target SHA,
and forbids default-branch tag creation.
Target metadata admission explicitly selects Bash with pipeline failure
propagation; matching output from a failed manifest read cannot pass.

## Native Platform Evidence

Checksums establish byte integrity, not behavioral compatibility. Platform
claims are limited to what the table below actually executes.

| Target | Runner | Source tests | Package evidence |
|---|---|---|---|
| linux/amd64 | `ubuntu-latest` | Native: full Go CI suite and shards | Native: CLI and extension archive smoke |
| linux/arm64 | `ubuntu-24.04-arm` | Cross-build only | Native: CLI smoke |
| darwin/arm64 | `macos-latest` | Native: pinned judge runtime (Go CI) and Darwin production callers | Native: CLI and extension archive smoke |
| darwin/amd64 | `macos-15-intel` | Native: Darwin production callers | Native: CLI smoke |
| windows/amd64 | `windows-latest` | Native: full Go CI race suite | Native: CLI and extension archive smoke |
| windows/arm64 | `windows-11-arm` | Cross-build only | Native: CLI smoke |
| Other OS/architectures | — | Unsupported | Unsupported: not built or distributed |

Evidence classes:

- **Native** — executed on a hosted runner whose OS and architecture equal the
  target. The checker also requires the runner-reported platform to match and,
  on macOS, `sysctl.proc_translated=0`, so Rosetta translation fails.
- **Cross-build only** — compiled and header/build-info checked on Linux; never
  reported as executed.
- **Emulated** — not used. QEMU or Rosetta execution is rejected rather than
  counted as native.
- **Unavailable** — a supported target whose native runner is not available.
  It is moved to `evidenceUnavailable` with a reason in
  `.github/scripts/native-package-smoke/platforms.go` and reported as
  `unavailable`, never as passed.
- **Unsupported** — not built or distributed.

### Package smoke

`.github/workflows/native-package-smoke.yml` is reusable. It never rebuilds. Each
job checks out the exact source, installs the rejecting Copilot runtime guard,
downloads one package and runs `.github/scripts/native-package-smoke`:

1. native host proof (above);
2. CLI `.sha256` and `.source-sha.txt` sidecars, or extension
   `release-provenance.txt`, must name the downloaded bytes and revision;
3. the executable's object header and Go build info must name the target,
   the revision and `vcs.modified=false`;
4. `--version` must print exactly `waza version X.Y.Z`; `--help` must list
   `run` and `serve`;
5. the shared `release_integration_test.sh` offline mock run must produce a
   complete error-free outcome without launching the Copilot runtime;
6. `serve` from an empty directory must return the production dashboard index
   and every referenced `/assets` file with a script or stylesheet media type,
   proving the dashboard is embedded rather than read from disk.

Extension archives must contain exactly `extension.yaml` (byte-equal to the
source manifest and declaring the version) and the platform entry point as
regular files, executable on Linux. The extension is not installed into azd
and no credentials are used. The extension layout is checked on one
representative target per OS: linux/amd64, darwin/arm64 and windows/amd64.

Each job writes a receipt. The evidence job runs even when smoke jobs fail and
fails unless every native target has a receipt for the same source, revision
and version with every check, a package digest and at least one fetched
dashboard asset. Missing runners, artifacts or receipts, digest mismatches,
wrong architectures, emulation and runtime launches therefore fail instead of
producing success-shaped evidence. The table is written to the job summary.

### Darwin production callers

`TestScenarioDarwinSystemOutputAlias`, `TestSystemRootAliasPlatform`,
`TestWorkspaceRootExplicitSystemAliases` and
`TestPrivateWriterPhysicalAndCleanedRoots` cover the Darwin `/tmp` and `/var`
system-alias callers in `cmd/waza` and `internal/snapshot`. The
`native-platform.yml` job runs them with `go test -json` on both macOS
architectures and requires each to be selected and passed. A skip, such as the
non-Darwin skips in the first and third tests, fails the job.

### Cadence

| When | What runs | Gate |
|---|---|---|
| Every PR | Checker unit, mutation and workflow-contract tests in `./.github/scripts` | Required (Go CI) |
| PR changing the smoke workflows or checker | `native-platform.yml` in full | Reported on the PR |
| Push to `main` touching platform code, weekly, or manual dispatch | `native-platform.yml`: Darwin production callers, plus candidate packages built with the release commands and smoked on every native runner | Reported; failures are visible on `main` |
| Release tag | `release.yml` `native-smoke` on the exact published packages | Reported; not yet a publication gate |

A candidate built from a commit whose tracked `web/dist/index.html` predates the
current dashboard records the rebuilt index in a local commit. The packages
then name that commit as `package_revision`, while fixtures come from the
pushed `source_sha`.

Measured cost on the first candidate run is recorded below. Making the release
smoke a publication gate is a separate decision once its runner availability
and latency are established across releases.

Measured on candidate run
[43506097460](https://github.com/microsoft/waza/actions/runs/43506097460)
(2026-11-13): 11m43s wall time, about 24 runner-minutes, of which about 7.4
were macOS.

| Job | Wall time |
|-----|-----------|
| Candidate packages (web UI, six CLIs, extension pack) | 9m23s |
| Darwin production callers (macos-latest / macos-15-intel) | 2m18s / 1m41s |
| CLI smoke (windows/amd64, darwin/amd64, linux/amd64, windows/arm64, darwin/arm64, linux/arm64) | 1m36s, 1m33s, 28s, 1m08s, 42s, 14s |
| Extension smoke (windows/amd64, linux/amd64, darwin/arm64) | 1m55s, 1m22s, 1m08s |
| Evidence aggregation | 13s |

The Darwin callers run in parallel with candidate packaging, so the smoke and
evidence jobs add about 2m10s after packaging. In `release.yml` the packages
already exist, so that tail is the release's added latency.

## Retry and Partial-Publication Behavior

Branch candidate checkout pins the event SHA, fetches complete history and tags,
and verifies HEAD before detection. Job outputs bind the named detector's
publication decision and tag; missing history or broken bindings are rejected by
the workflow regression controls rather than silently treated as untagged input.

Validation evidence is scoped to the current workflow run and named with the
exact `${{ github.sha }}`. Publishers do not search for a same-named check or
artifact from another run or SHA. Retrying a failed run therefore repeats any
missing validation/build work and cannot reuse stale evidence.
Dashboard identity also includes the producer's `github.run_attempt`: a partial
rerun without the matching producer artifact fails closed. Validation carries the exact
artifact name and producer attempt through reusable-workflow outputs, and each
consumer installs using that recorded producer attempt rather than its own
rerun number. This permits a failed downstream job to reuse the successful
dashboard producer from the same workflow run without relabeling an artifact;
missing or mismatched producer outputs still fail closed.

This removes repeated dashboard compilation, not a measured release-speed claim.
Observe cold and warm runs before reporting outcomes: compare summed runner work
separately from end-to-end release latency, and include producer packing/upload
and all seven download/verification/install costs. Parallel builds mean less
summed work need not shorten the release's critical path. No before/after
performance result is established by the workflow graph or local cross-builds.

CLI release upload replaces assets only after tag and artifact admission. Extension
release and registry publication remain sequential; if a later step fails after
an earlier external write, rerun the same tag workflow only after inspecting the
existing release/registry state. The workflow never treats a partially published
release as proof that remaining publishers succeeded, and the registry-sync PR is
still subject to normal review and CI.

A failure after the extension tag is created but before `azd x release` creates
the extension release is resumable: rerun the failed `Release Extension` job,
and it reuses the tag at the same commit. A rerun uses the workflow file at the
tag, so this applies only to tags whose `release.yml` includes
`extension_tag.sh`; otherwise use the
[extension recovery dispatch](#extension-recovery-dispatch). An existing extension release, failed package publication,
failed registry update, or failed provenance upload remains explicit partial
state requiring inspection; rerunning cannot overwrite the reserved tag or
existing provenance. Ref creation
and subsequent publication are not a transaction against other remote writers.
The generated registry-sync branch uses an empty-expected-value ref lease:
creation only, never force-update or deletion of an existing branch. A collision
or permission failure leaves the competing ref unchanged and stops the job.
The checked push receipt must confirm a new ref; an already-up-to-date identical
competing branch is not accepted as an invocation-owned creation.
The `release/vX.Y.Z` identity is immutable per version. Before pushing, the job
looks up the remote branch: a lookup failure stops the job, and an existing
branch is never pushed to. A re-dispatch reuses an existing branch only when its
tip is the same registry sync (single parent at the validated release commit
and an identical tree); it then creates the registry-sync PR if none exists, or
reports the existing PR. Any other existing branch fails the job with the
branch left unchanged; publish a new version or inspect it manually.
Generated PRs preserve the repository template, an Agent assessment at the exact
sync commit, and the Copilot commit trailer. The publisher uploads a required
`registry-sync-RUN_ID-PRODUCER_ATTEMPT` handoff artifact after exclusive branch
admission. It contains `request.json`, `pr-body.md`, and operator instructions;
it contains no credentials.

### Extension recovery dispatch

When a CLI release is published but its azd extension publication failed, recover the
extension without a new tag by dispatching **Release** from `main`:

```bash
gh workflow run release.yml --repo microsoft/waza --ref main -f recover_extension_tag=vX.Y.Z
```

`setup-version` runs `.github/scripts/extension_recovery_admission.sh`, which refuses
unless all of the following hold:

- the dispatch ref is `main`;
- `release_published.sh` confirms that the stable CLI release `vX.Y.Z` is published with every required asset;
- `vX.Y.Z` is the newest published stable `vX.Y.Z` release (GitHub's *Latest* release is
  usually the paired extension release), so an older release's registry entry and
  guidance cannot replace a newer one's;
- the tag resolves to a commit, through a lightweight or an annotated tag;
- every CLI binary's `.source-sha.txt` release asset records that commit, and the
  release has no other `waza-*.source-sha.txt` asset;
- no `push` run of `release.yml` for that commit is queued or in progress.

A failed lookup or download is not a refusal: admission exits 2, not 1, and the
run fails without deciding whether the release qualifies.

The run skips qualification, the runner image, the CLI release and native package
smoke. `Release Extension` and `registry-sync` then publish the tag's commit with the
release scripts from `main`. Limits:

- No new qualification or native smoke runs. Instead of installing a qualification
  dashboard artifact, the tag's `build.sh` rebuilds the dashboard with Node 22 and
  requires the tracked `web/dist/index.html` and a clean source tree.
- The tag's source must include the build helpers the job runs (`build.sh`,
  `go_mod_download.sh`, `release_source_check.sh` and the dashboard check), and its
  `version.txt` and `extension.yaml` must match the version.
- An existing extension release still stops the job before `azd x release`;
  recovery does not resume after that point.
- The `release-extension-<version>` concurrency group serializes publication of
  one version, and a newer pending run replaces an older pending one. The tag's
  original `Release` run is not part of that group, so do not re-run it, or any of
  its jobs, after dispatching recovery: a re-run that starts after admission is not
  serialized with the recovery run.

### Policy-restricted registry-sync handoff

The separate **Registry sync PR** job downloads only that run's named producer
attempt, with its own 40-minute job budget, a 35-minute step budget, and a
30-minute polling deadline. Packaging retains its independent 45-minute budget,
so slow packaging cannot consume the PR wait. Re-running only this verification
job can reuse the recorded producer attempt; it never re-runs publication.
Its checkout is the workflow commit (the release source on a tag push) without
persisted Git credentials, and `RELEASE_SOURCE_SHA` binds the handoff to the
release source.

The verifier first queries all PR pages. It accepts exactly one **open** PR with
the expected same-repository head/base, immutable sync SHA, title and supplied
body (normalizing CRLF and trailing whitespace only). A closed/merged PR,
multiple PRs, wrong repository/ref/SHA/body, changed remote branch, malformed
response, or API failure stops the job; the ref is rechecked before success.
Do not merge the PR or delete its branch while this verification is pending.
This is point-in-time verification, not a lock on future branch or PR edits.

If no PR exists, the workflow attempts creation once. Only the explicit
`GitHub Actions is not permitted to create or approve pull requests` policy
denial enters the authorized-operator wait; other create errors fail, and
uncertain writes are not retried. A successful create command is not evidence
of a PR: the same API verification must pass.

When that policy denial appears, an authorized maintainer must:

1. Download `registry-sync-RUN_ID-PRODUCER_ATTEMPT` from the Release run into a
   new local directory. Its `README.md` has exact `gh run download`, `gh api`,
   and `gh pr create` commands with the repository/host and admitted head/base.
2. Verify `request.json` against the release run/source, the remote branch's
   exact SHA, and the commit's single source parent. Review registry package
   URLs/digests against the already-published extension and provenance.
3. Use their own authorized account to create the PR from `release/vX.Y.Z`
   to `main`, with the exact title and `pr-body.md`. Do not push another commit,
   replace refs, edit the supplied body, change repository permissions, or
   give credentials to Actions. A coding session needs explicit authorization
   for that different-head CLI operation; the app's native PR tool cannot
   select a head other than its own session branch.

The waiting workflow records the verified PR number, URL, exact head/source,
producer attempt and verification attempt in
`registry-sync-receipt-RUN_ID-VERIFICATION_ATTEMPT/receipt.json`. It does not
report success without the actual PR and receipt upload. Its logs and summary
distinguish the handoff request from verified completion. No product telemetry
or consent settings are changed; these are release-job evidence only.

A timeout remains a failed release even if packages are public. Inspect all
publication and PR state first. If the correct PR is subsequently created,
re-run **only Registry sync PR** (and the dependent smoke job as needed), never
the publisher. If the PR is closed/merged or the immutable branch changed,
stop for inspection rather than replacing it or treating it as success.
The [Published Release Native Smoke](#native-platform-evidence) workflow can
collect published-byte evidence separately without retrying publication.

The registry-sync PR remains open until its normal review requirements and real
CI checks pass. The release workflow does not synthesize successful checks or
merge this PR itself. The generated sync commit includes `registry.json` together
with matching README and site registry-version guidance. This generation runs
only after publication verification, so the normal sync commit needs no manual
registry guidance follow-up.
The `release entry points agree on published versions and the current runner result writer` site test rejects stale standalone labels once the registry advances; update the standalone guidance before the sync PR merges.
If more source changes are necessary,
complete the immutable-head handoff first, then use a reviewed follow-up or a
normally merged update with fresh current-head checks; never force-push the
admitted head.
When the workflow token creates
the PR successfully, the resulting CI runs require approval: a maintainer with
write access must select **Approve workflows to run** in the PR's merge box.
Approving workflow execution does not replace the required code review or
passing checks.

Pages deploys when `.github/scripts/release_published.sh v$(cat version.txt)`
reports the release published: a non-draft, non-prerelease GitHub release that
lists every asset in `.github/release-published-assets.txt`. Release creates the
GitHub release only after qualification, with all CLI assets in one
`gh release create` call, so a later failure in `Release Extension` or
**Registry sync PR** no longer withholds Pages. A completed Release run of any
conclusion triggers a Pages build; an unpublished version skips Deploy and
records the reason in the job summary. Pages does not synchronize the registry.
When Release fails after publication, its downstream `Native package smoke` job
is skipped, so record native smoke evidence separately and distinguish a
same-source rebuild from tests of the published bytes.

## Release Media (Every Release)

Plan a release-media task for **every** release, including patch releases. This
is a manual release-planning checkpoint; no automation creates or runs the task.
Before opening a new issue, search both open and closed issues for an existing
task for the target version. Reuse an existing task when appropriate, or create
one from [`docs/templates/release-media-task.md`](templates/release-media-task.md)
and record its URL in the release plan. Assign AI ownership to Tess
(`squad:tess`); do not assign a GitHub human.

The task is tracked during planning, but capture starts only after Virgil verifies
the release-candidate or shipped scope: record the full source commit SHA (or
shipped tag and resolved SHA), confirm the required checks and usable
deterministic fixture/capture paths, and identify which merged features are
actually in scope. This is a readiness handoff, not a new code-merge or release
blocker. A task noticed by an automated issue monitor, including one labeled
`squad:tess`, is not thereby authorized or ready for capture. If the source SHA
changes, revalidate the scope and recapture any affected assets.

Follow the complete evidence, capture, review, and publication boundaries in
[`docs/RELEASE-MEDIA.md`](RELEASE-MEDIA.md). The release-media deliverables are
review-ready drafts, not an announcement or permission to publish.

### Beginner deck refresh

Also perform the every-release beginner-deck check in
[`.docs/README.md`](../.docs/README.md). This is a separately owned,
nonblocking learning-material handoff, not a release qualification or
publication gate. If generator source and `.pptx` regeneration land in
authorized linked PRs, record the exact generator merge SHA and say explicitly
that the source-only PR did not regenerate the presentation; the deck owner
must link the later regenerated and visually checked artifact PR back.

## Production Integration Assurance (v0.42.0)

Before tagging v0.42.0, validate the versioned production-integration package
and regenerate its documentation page from the same commit:

```bash
go run ./cmd/waza runner assurance build
go run ./cmd/waza runner assurance build --format markdown
```

The package records contract evidence and unsupported/unavailable states; it is
not a blanket deployment approval. Release and migration notes must retain the
documented gaps for keyless/KMS signing, inventory publication restricted to the
qualified tag-release path and unqualified previously published images, post-run
telemetry, OS resource accounting, host-enforced isolation, and external scheduler/provenance-hook
responsibilities. Operators reassess against the exact released Waza version
and image digest after upgrades. See
[`docs/PRODUCTION_INTEGRATION_ASSURANCE.md`](PRODUCTION_INTEGRATION_ASSURANCE.md).

## Version File Locations

| File | Purpose |
|------|---------|
| `version.txt` | Canonical version string used by build scripts |
| `extension.yaml` | `version:` field for the azd extension manifest |
| `registry.json` | Extension registry with download URLs and checksums (updated by publish step) |

## Deprecated Workflows

The following workflows are superseded by `release.yml` and kept for reference only:

- `go-release.yml` — Previously handled standalone CLI releases
- `azd-ext-release.yml` — Previously handled azd extension releases
