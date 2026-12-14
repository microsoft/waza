# Meet the Waza Squad

Waza's team is configured for the current Go CLI/evaluation runtime, React
dashboard, opt-in Dashboard Lab, Astro/Starlight documentation, and cross-platform
distribution. The canonical roster and exact GPT model IDs are in
[team.md](.squad/team.md); use [routing.md](.squad/routing.md) to assign work.

Rusty owns architecture and independent code review. Linus owns Go/runtime
implementation, Basher test/evaluation quality, Turk measured performance and
observability, Yen web design/frontend/accessibility and website presentation, Livingston technical documentation/examples, Saul
documentation architecture, Danny developer relations/socialization drafts,
Tess reproducible release-media capture/edit/export, Virgil
release/developer infrastructure, Reuben eval science and grader methodology, and
Frank the Copilot plugin and task canvas. Scribe, Ralph, Rai, and Fact Checker are
bounded support identities, not specialist issue owners.

Squad membership and implementation routing are AI-only. Linus covers Copilot SDK
and backend responsibilities; Rusty covers architecture and independent review,
with Basher covering test strategy. No human issue assignments, implementation
consultations, or overflow handoffs are configured. Coverage gaps go to the
coordinator, not a human fallback. Existing AI identities, model assignments,
and reviewer/author lockouts are preserved. Tess is an AI media specialist, not
a Go revision owner or a replacement for existing product owners.
This does not remove repository collaborators, change CODEOWNERS or required
native approvals, or change Shayne Boyer's project-owner/requester role.
Historical decisions and member records remain intact.

[Governance](.squad/governance.md) gives each task one accountable owner and a
bounded independent gate. [Model policy](.squad/model-policy.md) assigns Copilot Fusion
(`hydrafusion`, or `hydrafusion-max` for Rusty and Turk) to authoring roles,
`mai-code-2-flash` to Scribe and Ralph, and selects reviews through its
author-aware matrix. Fusion may route to any family, so reviews disclose that
family independence is unproven rather than claiming it. The config does not
override a host that cannot select per-agent models or grant access to a model.
Danny drafts announcements; publishing still requires explicit approval.

Every release has a [gated media task](docs/RELEASE-MEDIA.md), created or reused
at a manual release-checklist checkpoint. Tess uses `hydrafusion` for capture and
exports; Danny uses `hydrafusion` for narrative and copy; independent technical
review follows the [author-aware matrix](.squad/model-policy.md). Actual footage
waits for verified readiness. These are role-fit preferences, not proof of
runtime enforcement or benchmark rankings; the process neither auto-creates
issues nor authorizes publication.

## Verify the installation

Squad automation is retired pending removal. The retired Squad workflows are
dispatch-only (`squad-release.yml` and `squad-insider-release.yml` remain active
release publishers, and `squad-tools-ci.yml` now runs only non-Squad repository tools CI), and no Squad regression, SDK, CRLF or linked-worktree check in
this file runs in CI. The checks below are manual reference only.

Use the pinned CLI rather than assuming a shared/global `squad` installation is
current. Node.js 22.5 or newer is required.

```bash
npm exec --yes --package=@bradygaster/squad-cli@2.0.0 -- squad doctor
npm exec --yes --package=@bradygaster/squad-cli@2.0.0 -- squad health --json
node --test .github/scripts/ralph-triage.test.cjs
node --test .github/scripts/squad-state.test.cjs
node --test .github/scripts/squad-worktree.test.cjs
node --test .github/scripts/squad-casting.test.cjs .github/scripts/squad-triage.test.cjs
node --test .github/scripts/squad-governance.test.cjs
```

The coordinator and managed templates are Squad 2.0.0; `.mcp.json` pins the same
package for `squad_state`. The repository has no new root Node application or
global CLI installation requirement.

## Always-loaded budget and on-demand references

Byte measurements below use Git-style LF bytes, not token counts or timing
claims. Raw working-tree bytes can be larger on a CRLF checkout for files under
the repository's default `* text=auto`; the exact-byte coordinator and archive
inputs have explicit LF attributes and retain the same raw bytes on LF and CRLF
checkouts.

| Surface | Regression ceiling (LF bytes) | Current (LF bytes) |
|---|---:|---:|
| Active/template coordinator core | 56,000 each | 54,303 / 54,321 |
| Routing | 12,000 | 11,590 |
| Governance | 5,000 | 4,609 |
| Model policy | 8,000 | 7,195 |
| Session-init reference | 8,000 | 7,184 |
| Spawn reference | 10,000 | 9,173 |
| Worktree reference | 8,000 | 7,553 |
| Response-mode skill | 6,000 | 3,757 |
| Ceremony configuration | 3,000 | 1,890 |
| Decisions static preamble (before Accepted decisions) | 2,000 | 958 |
| Cold-start instruction closure | 107,000 | 105,364 |
| Required default-dispatch closure (adds fixed config/team/registry/ceremony data) | 117,000 | 116,657 |

The cold-start instruction list is executable in
`squad-governance.test.cjs`: active coordinator, routing, governance, model
policy, session-init, spawn, and worktree references, plus the
`.github/skills/coordinator-response-mode/SKILL.md` loaded by the core for the
actual dispatch decision. The required default dispatch closure adds
`.squad/config.json` (583 LF bytes), `.squad/team.md` (4,481 LF bytes),
`.squad/casting/registry.json` (4,339 LF bytes), and `.squad/ceremonies.md`
(1,890 LF bytes), for an 11,293-byte fixed-data
subtotal. Standard, Lightweight, and widened dispatch all use these same fixed
inputs only to the extent their governing path requires them. Selected charters,
conditional model/ceremony/history references, task-specific source and
repo/backend state, and user task inputs remain conditional rather than fixed
inventory.
Trigger-based references have individual regression caps in the test. In
particular, the 19,966-byte model selection reference loads when a preference
applies or the user asks to set, clear, or query one. The decisions cap measures
only the LF-normalized static preamble before the unique anchored
`## Accepted decisions` boundary, including its current-source links and archive
hash. Append-only accepted `###` entries below that boundary remain governed by
the existing 20,480-byte/30-day and 51,200-byte/7-day archival thresholds rather
than the static-preamble budget. Task-specific charters and source files, runtime
tool output, user-owned state, and inherited state are conditional or task state
and are not counted here.

Comparing the same eight instruction files in committed `HEAD` with the
streamlined source gives 140,854 → 105,364 LF bytes (35,490 fewer, 25.20%).
The coordinator alone is 89,260 → 54,303 LF bytes (34,957 fewer, 39.16%);
the active and template copies remain behaviorally aligned. These measurements
do not claim token or latency savings.

The generated Team Capabilities block is unchanged (4,325 LF bytes,
SHA-256 `854BB1AA44D1E9B3B193E6801648AB50E70A1F75CC8F2AFC5F863660689618F2`)
and must be rerendered only through the safe SDK procedure. The original
committed 28,350-byte LF decisions blob is preserved at
`.squad/decisions/archive/2026-12-13-decisions.md` with SHA-256
`7D4A2AFC7B4D0DD0B705D98B6E033B2D14A5F6FFAB467528B9597BE6AFEB3B32`;
the 958-byte static preamble links to that archive. The live file's append-only
accepted-decision section begins after the `## Accepted decisions` boundary. The
current CRLF working-tree representation of the preamble is 982 bytes, and the
LF-pinned archive remains 28,350 bytes.

On upgrade, preserve:

- the HEAD/EOF canaries, state-backend handshake, Waza casting repair, strict
  reviewer lockout, and model-policy hooks in both coordinator copies;
- the concrete references and their complete fixed-input budget/integrity
  regressions, plus fresh LF and CRLF linked-worktree evidence;
- the decisions index/archive split and original committed Git-LF byte identity;
- one explicit `hydrafusion` availability probe per session/host, followed by
  direct explicit `mai-code-2` delegation only after confirmed rejection of that
  exact model ID; and
- no routine history load, Scribe/logging/fan-out, or automatic retrospective.

The 2.0.0 upgrade merged the managed coordinator, its template, the managed
skills, and `.squad/templates/` while keeping the Waza overrides below. It
rejected the upgrader's generic Coding Agent block in contributor instructions,
generated workflow stubs and an extra `squad-ci.yml`, and Rai audit-trail
persistence. In Squad 2.0, `squad_state_write` rejects static team files
(`team.md`, `routing.md`, `config.json`, charters, templates, skills) and casting
files; change them on the source branch, and change casting only through the
locked helper in [casting transactions](.squad/casting-transactions.md).

The Copilot coding agent (`@copilot`) is not a Squad member. Triage, the
issue-assignment workflow, Ralph's heartbeat, and label sync never create
`squad:copilot`, route to it, or assign it. Historical issues and labels remain
untouched, and the product's Copilot SDK runtime is unaffected.

## Upgrade without losing Waza configuration

Virgil owns upgrade integration. Check npm for the requested stable release;
a GitHub tag alone does not prove the corresponding npm package exists.
Preview with the chosen package version, for example:

```bash
npm exec --yes --package=@bradygaster/squad-cli@2.0.0 -- squad upgrade --dry-run
```

Before applying an upgrade, preserve user-owned state and inspect the proposed
changes. The upgrader overwrites all eleven Squad workflows, can replace Go CI
and release commands with generic stubs, and rewrites contributor instructions.
Keep Waza's working build/release commands, triggers, action pins, permissions,
and contributor safety guidance; do not accept generated no-op workflows.

Reapply the small project model-policy hook in
`.github/agents/squad.agent.md` and preserve the contributor hook in
`.github/copilot-instructions.md`. Keep HEAD/EOF canaries and the pinned MCP
package. Generic managed templates remain upstream-owned; do not maintain a
second hand-edited model catalog. The narrow project repairs to casting mutation
procedures are an explicit exception: see
[casting transactions](.squad/casting-transactions.md). Preserve these overrides
and their actual locked-writer tests; do not restore registry-only write advice. Re-render generated Team Capabilities with the
SDK after changing the roster, without rerunning the destructive workflow refresh.

The installed standalone triage script includes Waza-local routing and GitHub API
fixes. Preserve them when refreshing managed assets unless the upstream release
already contains them. The regression command above
checks all specialist routes, ambiguous/duplicate matches, and public/Enterprise API defaults.
The retired `issues:labeled` handler in `.github/workflows/squad-triage.yml`
called `.github/scripts/squad-triage.cjs`, which uses that same shared router.
This is the deliberate exception to preserving the eleven existing customized
workflows unchanged. The coding-agent removal also edited the heartbeat,
issue-assignment and label-sync workflows; the other seven remain unchanged. It fixes substring routing
such as `ui` inside `Build Docker image`, which must route to Virgil, not Yen.
Actual workflow-script tests retain the event/label gate, existing-owner labels,
and API-failure guards, and prove that former coding-agent work (bug fixes, tests,
dependency updates) routes only to specialists even when a stale roster still lists
`@copilot` or a `## Coding Agent` section. Workflow-source checks reject
`squad:copilot`, coding-agent assignment, and its token in the Squad workflows.
Fallback and ambiguous matches use the handler's already-resolved team lead,
including a Coordinator, rather than a second Lead/Architect-only lookup.
This remains keyword routing, not proof of semantic eligibility.
The generic router can still parse human roster rows, but Waza's active roster
and policy configure AI targets only; do not add human fallback rows.
Existing human assignees are left untouched.
On Ubuntu and native Windows it also checks role-model agreement and a real Git
`core.autocrlf=true` checkout: the hash-bound casting files must stay LF while a
control file converts to CRLF. Before running it, fetch the SDK 2.0.0 tarball yourself,
verify its SHA-512 integrity `xdglMuJldvW5iIKmT06WMOSUvcMe5JCXg8IL3ncCP2bsMbyv/fDc8A25d0STJQOKvhskMBCA5032vJ+PvNJg+g==`,
and extract it without installing dependencies or executing package scripts; the check then uses its real
`readCastingRegistryPair` reader to accept the checkout and reject content
corruption. Squad 2.0's reader treats Git's CRLF conversion of casting JSON as
equivalent to LF, but Waza keeps the LF rules so raw-byte hashes stay stable.
For the same SDK check locally, set `SQUAD_SDK_READER` to that package's
`dist/casting/durable-registry.js`; without it the SDK-dependent checks report
skips. Configure the real reader and require zero skips, including in the
linked-worktree child suite.
Preserve the casting LF rules in `.gitattributes` and do not regenerate the commit
manifest merely to accommodate checkout line-ending conversion.
The worktree regression creates an isolated repository and a genuine linked Git
worktree, then runs the triage/state checks plus the paired-mutation
and actual-workflow-handler regressions there, including the SDK checks when
configured. Test scratch directories are bounded
under the actual checkout root and cleaned afterward; `.git` may be a file, not
a directory, in a linked worktree.

Reviewer seeding and rejection procedures also have narrow Waza project repairs,
not pristine upstream bytes. Preserve the Fact Checker/Rai policy templates,
active/template coordinator boundaries, reviewer skills and gate-wiring examples
on upgrade: concrete counter-evidence, a different qualified revision owner, and
focused rereview without locked-out-author or rejecting-gate pairing. Init Mode
seeds both reviewers' repaired policy and charter together. Successful focused rereview of
an independently corrected revision may return approval/PASS, never native repository
approval or merge authority. Charter output restrictions override policy and generic
logging/inbox directions: reviewers return findings; only an authorized coordinator or
Scribe handles required persistence. These are Squad-only rules, not
ordinary Copilot activation. Source-contract tests exercise the actual Init Mode
seed declarations and a bounded role/policy/caller consistency matrix, rejecting contradictory
ownership, pairing, evidence, gate-clearance and reviewer-persistence instructions.

Scribe procedures are also a narrow project override, not pristine upstream bytes.
Only the Coordinator accepts decisions; it may delegate mechanical merges of explicit
accepted inbox IDs to Scribe. Active/template hierarchies and the on-demand after-agent
procedure preserve that distinction. The decision-only spawn does not write logs,
specialist histories or durable health reports; it returns its merge result to the
Coordinator. Backend-aware archival safety remains a separate Coordinator responsibility.
Preserve these boundaries and their positive/negative source regressions on upgrade.

Managed help/menu invocation has a project correction too: the `Squad` coordinator
agent is distinct from the installed `squad` menu skill. Slash invocation is host-dependent;
help, menu metadata and both coordinator copies retain natural-language fallbacks.

Verify config/charter/roster agreement, active casting identities and commit
manifest integrity, required support charters, live references, and unchanged
historical member files. Run the doctor and health commands above. Backups,
transaction scratch files, and local machine paths must not enter the commit.

The pre-1.0 casting files are archived verbatim under
`.squad/casting/legacy-v0.10.0/`; they are history, not alternative live registries.
Their immutable bytes are checkout-conversion-disabled. SDK preparation rejects
these files before a mutation callback can run: follow the transaction guide's
explicit, approved **archive-and-initialize** procedure, not in-place callback
normalization. It requires stopped old readers/writers, a verified durable
archive, a genuinely empty new active target, and disclosure of downtime,
non-atomic archive steps and limited historical/provenance continuity. Corrupt
managed pairs are never automatically treated as legacy.
