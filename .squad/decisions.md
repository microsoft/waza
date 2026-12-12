# Team Decisions

Current team ownership and model policy: `.squad/governance.md` and
`.squad/model-policy.md` (2026-10-15). Earlier model assignments below and in
member histories are preserved as historical records, not active instructions.

## 2026-02-19: User directive — preserve .squad/ state

**By:** Shayne Boyer (via Copilot)

**What:** .squad/ directory and its contents must be maintained and preserved across all work. Never gitignore it. It should be committed on feature branches. The Squad Protected Branch Guard CI is the enforcement mechanism that prevents it from reaching main/preview — that's the correct design. All agents and workflows must respect this.

**Why:** User request — captured for team memory. The worktree-local strategy depends on .squad/ being tracked on feature branches so state flows through git merge. Gitignoring it would break squad state propagation.

## 2026-02-18: Model selection directive (updated)

**By:** Shayne Boyer (via Copilot)

**What:** All coding work must use Claude Opus 4.6 (premium). All code reviews must use GPT-5.3-Codex. This supersedes and consolidates the earlier review-only directive from 2026-02-18.

**Why:** User request — captured for team memory. User explicitly stated "make sure we are coding in opus 4.6 high and reviewing in Codex 5.3" and requested this be persisted so it doesn't need repeating.

## 2026-02-18: Web UI model assignments

**By:** Shayne Boyer (via Copilot)

**What:** For Web UI (#14) implementation: coding in Claude Opus 4.6 (premium), checks/reviews in GPT-5.3-Codex, design work in Gemini Pro 3 Preview

**Why:** User request — optimizing model selection per task type for this epic

## 2026-02-18: Dashboard design — DevEx colors, no gradients

**By:** Shayne Boyer (via Copilot)

**What:** Dashboard theme should use colors/styling close to the DevEx Token Efficiency Benchmarks dashboard. No fancy gradients — keep it clean and functional.

**Why:** User preference — captured for design consistency

## 2026-02-19: Screenshot spec conventions

**By:** Basher (Tester / QA)
**Issue:** #251

**What:** Screenshot tests live in `web/e2e/screenshots.spec.ts` and output to `docs/images/`. Conventions:
- Viewport: 1280×720, chromium only (no firefox — screenshots must be pixel-consistent)
- Paths: Use `../docs/images/` (relative to Playwright config root `web/`), NOT relative to the test file
- Mock data: Reuse `mockAllAPIs` and existing fixtures — no screenshot-specific mock data
- Views requiring interaction: Set up state (select options, expand rows) before capturing
- Naming: kebab-case matching the view name: `dashboard-overview.png`, `run-detail.png`, `compare.png`, `trends.png`

**Why:** Reproducible screenshots from mock data mean docs images stay consistent regardless of when/where they're generated. Running `npx playwright test e2e/screenshots.spec.ts --project=chromium` regenerates all four images deterministically.

## 2026-02-19: Documentation Maintenance Routing (Issue #256)

**By:** Saul (Documentation Lead)

**Status:** Implemented

**What:** Established Saul (Documentation Lead) as the documentation quality gate. Added two new PR review rules:
- **Doc-review gate** (Rule 9): Saul reviews PRs touching CLI code (`cmd/waza/`, `internal/`, `web/src/`) for documentation impact
- **Doc-consistency gate** (Rule 10): Saul reviews PRs touching documentation files for style consistency and accuracy

Added Documentation Impact Matrix mapping code paths to required doc updates, showing which doc files must be checked when specific code changes.

**Why:** **Problem:** Documentation was reactive rather than proactive. Code changes happened without corresponding doc updates. Screenshots became stale. Examples diverged from actual behavior. No clear responsibility for doc freshness.

**Solution:** Make documentation review a first-class routing rule, like code review. Saul owns ongoing doc-freshness verification across all PRs. The Impact Matrix provides clear guidance on what needs checking for each code path.

**Scope:**
- **routing.md:** Added Rules 9–10 and Documentation Impact Matrix
- **charter.md:** Added doc-freshness reviews to "What I Own" and PR monitoring to "How I Work"
- **AGENTS.md:** Added Documentation Maintenance section with tables for "When to Update Docs" and screenshot regeneration steps
- **history.md:** Recorded doc-freshness reviews as a key learning

**Impact:** All code PRs (`cmd/waza/`, `internal/`, `web/src/`) now automatically routed to Saul for doc-impact review. All doc PRs (`docs/`, `README.md`, `DEMO-SCRIPT.md`) routed to Saul for consistency check. Clear accountability: Saul owns the matrix and updates it as new paths are discovered. Screenshot maintenance can be automated via Playwright tests.

## 2026-02-19: --tokenizer flag should be available on all token commands

**By:** Rusty (Lead / Architect)  
**PR:** #260  
**Date:** 2026-02-19

**What:** The `--tokenizer` flag is currently only on `waza tokens count`. The `check`, `compare`, and `suggest` commands hardcode `TokenizerDefault`. For consistency, all token commands should accept `--tokenizer` so users can choose between BPE and estimate across the board.

**Why:** If a user needs the fast estimate for CI (where speed matters more than precision), they should be able to use it from any token command — not just `count`. The current design forces BPE on `check` and `compare` with no escape hatch.

**Status:** Follow-up work, not blocking PR #260.

## 2026-02-20: Unified Release Trigger & Version Single Source-of-Truth

**By:** Rusty (Lead / Architect)
**Date:** 2026-02-20
**Status:** PROPOSED
**Impact:** Release process, artifact consistency, extension users

**What:** Unify the release process under a single `release.yml` workflow triggered by `v*.*.*` Git tags. Retire `go-release.yml` and `azd-ext-release.yml` once stable. Pre-flight validation ensures `version.txt == tag`. Version sync runs before builds, not after.

**Why:** Current two-workflow approach causes version desync (extension.yaml lags CLI), stale registry.json, dual tag schemes, and no validation. Tag-driven approach is Git-native, immutable, auditable.

**See Also:** Issue #223, `.squad/agents/rusty/history.md`

## 2026-02-20: Model assignment overhaul — quality-first policy

**By:** Scott Boyer (via Copilot)
**Date:** 2026-02-20
**Status:** APPROVED

**What:** Full model reassignment — cost is not a constraint, optimize for quality/speed per role:
1. Rusty (Lead) → `claude-opus-4.6` — always premium, no downgrade for triage
2. Linus (Backend Dev) → `claude-opus-4.6` — highest SWE-bench (81%), best debugging
3. Basher (Frontend Dev) → `claude-opus-4.6` — same quality advantage for components
4. Livingston (Tester) → `claude-opus-4.6` — best logical reasoning for edge cases
5. Saul (Documentation Lead) → `gemini-3-pro-preview` — 1M context, good for large docs
6. Scribe (Session Logger) → `gemini-3-pro-preview` — mechanical ops, Gemini handles fine
7. Diversity reviews → `gemini-3-pro-preview` — different provider = different perspective
8. Heavy code gen (500+ lines) → `gpt-5.2-codex` — 3.8× faster, 400K context

**Why:** User directive: "Cost is not an issue — optimize for best/fastest per role." Benchmarks consulted: SWE-bench Verified (Feb 2026). Claude Opus 4.6 leads at 81%, GPT-5.2 Codex wins speed, Gemini 3 Pro wins context window + provider diversity.

**Supersedes:** "Model selection directive (updated)" from 2026-02-18 and "Web UI model assignments" from 2026-02-18.

## 2026-02-21: User directive — MCP always on

**By:** Shayne Boyer (via Copilot)

**What:** MCP server always launches with `waza serve` — no --mcp flag needed. It's always on, supporting all features.

**Why:** User request — simplify the CLI surface, MCP is a core feature not an opt-in

## 2026-02-21: User directive — Waza skill should orchestrate workflows

**By:** Shayne Boyer (via Copilot)

**What:** The waza interactive skill (#288) should support scenarios and orchestrate user workflows — not just be a reference doc. It should guide users through creating evals, running them, interpreting results, comparing models, etc.

**Why:** User request — the skill needs to be a real workflow partner, not a tool catalog

## 2026-02-21: User directive — Use Mermaid for diagrams

**By:** Shayne Boyer (via Copilot)

**What:** Use Mermaid for all markdown diagrams in documentation and design docs — no ASCII art diagrams

**Why:** User request — captured for team memory

## 2026-02-20: Grader Weighting Design

**By:** Linus (Backend Dev)
**Date:** 2026-02-20
**Issue:** #299

### What

Added optional `weight` field to grader configs for weighted composite scoring. Key design choices:

1. **Weight lives on config, not on the grader interface.** Graders don't know their own weight — the runner stamps it onto `GraderResults` after grading. This keeps grader implementations simple and weight-unaware.

2. **Default weight is 1.0** (via `EffectiveWeight()`). Zero and negative values are treated as 1.0. This means all existing eval.yaml files produce identical results — no migration needed.

3. **Weighted score is additive, not a replacement.** `AggregateScore` (unweighted) is preserved. `WeightedScore` is a new parallel field. The interpretation report only shows weighted score when it differs from unweighted.

4. **Weight flows through the full pipeline:** `GraderConfig.Weight` → `GraderResults.Weight` → `RunResult.ComputeWeightedRunScore()` → `TestStats.AvgWeightedScore` → `OutcomeDigest.WeightedScore`. Web API also carries weight per grader result.

### Why

Weighted scoring lets users express that some graders matter more than others (e.g., correctness 3× more important than style). Without breaking existing pass/fail semantics.

### Impact

- `internal/models/` — new fields on `GraderConfig`, `GraderResults`, `TestStats`, `OutcomeDigest`
- `internal/orchestration/runner.go` — weight stamping in `runGraders`, weighted stats in `computeTestStats`/`buildOutcome`
- `internal/reporting/` — conditional weighted score display
- `internal/webapi/` — weight exposed in API responses
- JSON schema unchanged (eval.yaml schema is separate from waza-config.schema.json)

## 2026-02-20: SpecScorer as separate scorer from HeuristicScorer

**By:** Linus (Backend Developer)
**Date:** 2026-02-20
**PR:** #322
**Issue:** #314

**What:** The agentskills.io spec compliance checks are implemented as a separate `SpecScorer` type rather than extending `HeuristicScorer`. Both run independently — `HeuristicScorer` handles heuristic quality scoring (triggers, anti-triggers, routing clarity) while `SpecScorer` handles formal spec validation (field presence, naming rules, length limits).

**Why:** The two scorers have different concerns: `HeuristicScorer` is about quality/adherence level (Low→High), while `SpecScorer` is about pass/fail conformance to the agentskills.io specification. Keeping them separate means each can evolve independently. The spec may change without affecting heuristic scoring, and vice versa.

**Impact:** Both `waza dev` and `waza check` now run both scorers. Any new spec checks should be added to `SpecScorer` in `cmd/waza/dev/spec.go`. The `SpecResult.Passed()` method only considers errors (not warnings) — warnings like missing license/version don't block readiness.

## 2026-02-21: Releases page pattern

**By:** Saul (Documentation Lead)
**Date:** 2026-02-21
**Issue:** #383
**PR:** #384

**What:** Created a releases reference page at `site/src/content/docs/reference/releases.mdx` that shows the current release (v0.8.0) with changelog highlights, download table, install commands, and azd extension info. Older releases link out to GitHub Releases rather than duplicating content.

**Why:** The docs site should be a self-contained starting point for users downloading waza. Having binaries, install commands, and changelog highlights in one place reduces friction. Linking to GitHub Releases for history avoids maintaining two changelog surfaces.

**Pattern for future releases:** When cutting a new version, update the releases.mdx page — change the version number, update the changelog highlights, and update download URLs. The CHANGELOG.md remains the source of truth; the releases page is a curated summary of the latest.

## 2026-02-26: Performance Audit — 30 findings from dual-model assessment

**By:** Turk (Go Performance Specialist)
**Requested by:** Shayne Boyer
**Date:** 2026-02-26
**Scope:** runner, cmd_run, execution, jsonrpc, webapi, tokens, graders, links
**Status:** INFORMATIONAL + PRIORITIZED REMEDIATION

### What

Full independent performance audit of waza Go codebase across two models:
- **GPT-5.3-Codex pass:** 28 findings (3 P0, 9 P1, 16 P2)
- **Claude Opus 4.6 pass:** 23 findings (3 P0, 9 P1, 11 P2)
- **Coordinator synthesis:** 30 total unique findings (19 overlapping, 7 Codex-only, 4 Opus-only)

### Critical P0 Findings

1. **O(N²) stop-on-error scan** (runner.go:658–671): Sequential test iteration re-scans all previous outcomes. **Fix:** Track `hadFailure` flag instead.
2. **Grader instances recreated per run** (runner.go:1167–1233): `runGraders()` calls `graders.Create()` for every grader on every run. 10 tasks × 3 runs × 4 graders = 120 factory calls, each loading `.waza.yaml`. **Fix:** Create instances once during test init, reuse.
3. **Resource files read into memory per run** (runner.go:1081–1144): `loadResources()` reads fixture files as strings on every run. 1MB × 10 tests × 3 runs = 30MB redundant read. **Fix:** Cache across runs or use direct file copy.
4. **No signal propagation on long-running evals** (cmd_run.go:607): `runSingleModel` uses `context.Background()` — Ctrl+C never reaches engine/graders. **Fix:** Wire `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)`.

### Important P1 Findings

- Inline script grader creates temp file per invocation; write once in constructor
- Program grader loads `.waza.yaml` on every construction; accept timeout as parameter
- FileStore recomputes summaries on every API call; cache on load
- Goldmark parser recreated per markdown file; use single shared instance
- JSON transport allocates per message; use `json.Encoder` with buffer
- BPE tokenizer regex applied char-by-char with repeated substring slicing
- HTTP response bodies not drained, blocking connection reuse

### Nice-to-Have P2 Findings (11 total)

Cache mutex should be RWMutex, token limits reads files twice, session runs never evicted, spinner uses `time.After` in select loop, repeated JSON marshaling for cache keys, context ignored in `Shutdown()`, and others.

### Remediation Priority

1. **Concurrency/cancellation first:** Fix lifecycle leaks, add `ctx.Done()` checks before semaphore acquisition, wire signal context
2. **High-frequency I/O second:** Remove repeated config loads, reduce lock-held disk I/O, revisit workspace lifecycle
3. **CPU/allocation micro-optimizations third:** Tokenizer hot loops, pretty JSON on machine paths, HTTP link checker reuse

### Why

Top issues are multiplicative with benchmark scale (tasks × runs × graders). Correctness-oriented fixes prevent wasted work and leaks. Grader/store I/O reductions deliver largest immediate wall-clock gains. Micro-optimizations follow after control-path fixes.

### Session Log

See `.squad/log/2026-02-26-performance-audit.md` for detailed session notes.

## 2026-03-05: Token Diff Distribution Strategy (Issue #81)

**By:** Rusty (Lead / Architect)  
**Issue:** #81  
**Status:** APPROVED

### What

For the GitHub Action token budget PR comment feature (#81), **implement `waza tokens diff` CLI command + lightweight wrapper action**, not action-only or CLI-only.

### Implementation

1. **CLI command:** `waza tokens diff [ref1] [ref2] [--format json|table] [--strict]`
   - Compares token counts between git refs (default: origin/main to HEAD)
   - Outputs JSON or formatted table
   - Exit code 1 if limits exceeded and --strict is set
   - Works everywhere: GitHub, GitLab, Azure Repos, local CI

2. **Wrapper action:** `.github/actions/token-diff/action.yml` (thin, ~20 lines)
   - Calls `waza tokens diff`, posts PR comment
   - For GitHub users who want automation without custom workflow logic
   - Optional convenience layer, not required

### Why This Over Alternatives

**Rejected: Action-only (#1)** — Vendor lock-in to GitHub; semantically wrong (action is infrastructure, token-diff is product).

**Rejected: CLI-only (#2)** — Ignores GitHub users who want PR comment automation without custom workflow YAML.

**Rejected: azd extension (#3)** — Redundant wrapper; doesn't solve the underlying problem.

**Rejected: Template (#4)** — Doesn't scale; requires manual sync; no centralized maintenance.

**Chosen: Combination (#5)** — Splits concerns cleanly: domain logic (diff) in CLI, GitHub automation (posting) in action. Serves all audiences (binary, azd, GitHub). No vendor lock-in. Semantically correct. Low maintenance.

### User Choice

- **GitHub workflow (simple):** `uses: microsoft/waza/.github/actions/token-diff@main`
- **Custom workflow:** Call `waza tokens diff` directly, parse JSON
- **Non-GitHub CI:** Use `waza tokens diff` CLI directly
- **azd users:** `azd waza tokens diff` (auto-wrapped)

### Reasoning

Distribution should serve the user, not reverse-engineer infrastructure. The action is infrastructure; token tooling is product. Keeping token-diff in the CLI makes it independently useful (other tools can integrate, no GitHub lock-in). The action is optional, thin, and can be maintained with minimal effort. This avoids the semantic inversion of "GitHub Actions are user-facing product distribution mechanisms."

### Impact

- Code: Add `diff.go` (~100-150 lines, reuse `compare` logic)
- Tests: Unit tests for CLI, e2e test for action
- Docs: CLI reference, usage guide
- Maintenance: Single source of truth (CLI), thin wrapper (action)

## 2026-03-05: Model + Workflow Directive — Code in Codex, Verify in Opus, Use Worktrees

**By:** Shayne Boyer (via Copilot)
**Date:** 2026-03-05T00:36Z

**What:** 
- **Code generation:** Use GPT-5.3-Codex (speed + 400K context for large skills)
- **Code review/verification:** Use Claude Opus 4.6 (highest quality, best reasoning)
- **Workflow:** Use worktrees for parallel issue work across issues #80-89
- **PR gating:** All PRs must be green (CI passing) before merge

**Why:** User request — captured for team memory. Codex excels at code generation speed and large context. Opus excels at review and logical verification. Worktrees enable parallel work on multiple issues without context switching. Green CI enforces quality.

## 2026-03-05: CI Fixes — git config for temp repositories (Issue various)

**By:** Linus (Backend Dev)  
**Date:** 2026-03-05  
**PRs:** #65, #64, #55 (merge conflict and test failure fixes)

**What:** When git-history tests create temporary repositories (`cmd/waza/tokens/internal/git/git_test.go`), configure those temp repos with:
- `core.autocrlf=false`
- `core.safecrlf=false`

**Why:** On Windows, strict LF/CRLF conversion checks can fail `git add -A` inside temp repos even when test logic is correct. Setting repo-local git config in test setup removes environment-specific failures and keeps test behavior consistent across Ubuntu and Windows CI.

## 2026-03-05: CI/CD Integration Guide Structure (Issue #89)

**By:** Livingston (Documentation Specialist)  
**Date:** 2026-03-05  
**Status:** INFORMATIONAL  
**Related Issue:** #89  
**PR:** squad/89-ci-integration-guide

**What:** Expanded the CI/CD integration guide from GitHub Actions–only to a comprehensive multi-platform guide covering GitHub Actions, Azure DevOps, and GitLab CI.

**Key Decisions:**

1. **Structure: Installation → Platform Guides → Best Practices → Troubleshooting**
   - Installation first — azd extension (recommended), binary, source — reduces friction
   - Platform guides — Complete, runnable examples for each major platform
   - Best practices — 8 focused practices (filters, caching, timeouts, fail-fast, budgets, secrets, artifact retention)
   - Troubleshooting — Common issues: PATH, timeouts, token auditing, rate limits

2. **Real Patterns from the Repo** — All workflow examples based on:
   - `.github/workflows/go-ci.yml` — Multi-OS matrix pattern
   - `.github/workflows/waza-eval.yml` — Context-dir detection, input dispatch, artifact upload

3. **Token Budget as Core Pattern** — Included `waza tokens diff` command prominently (Issue #81 implementation) for PR-level token budget enforcement.

4. **MDX Tabs for Secrets Management** — Used Starlight's `<Tabs>` component for platform-specific secrets handling without duplication.

**Why:** 
1. **Visibility:** Users on different CI platforms deserve equal-quality guidance
2. **Real patterns:** All examples based on actual waza patterns from go-ci.yml and waza-eval.yml
3. **Installation upfront:** Developers often don't know how to install waza in their CI — covering this first prevents blocking issues
4. **Best practices driven by cost:** Path filtering and caching examples emphasize cost reduction (key concern in CI/CD)
5. **Platform-agnostic secrets:** Used MDX Tabs to show secrets management across three platforms without repeating boilerplate

**Impact:**
- **Docs site:** Guide is now comprehensive and covers 3 major CI/CD platforms
- **Build:** Site builds successfully, all 14 pages including ci-cd page
- **Sidebar:** No changes needed — entry already existed in astro.config.mjs
- **Users:** Single source of truth for CI/CD integration across platforms

## 2026-03-05: Batch PR Review & Issue Triage Routing

**By:** Rusty (Lead / Architect)  
**Date:** 2026-03-05T00:37Z  
**Status:** COMPLETED

**What:**

### PR Reviews (6 total)
All 6 PRs reviewed and set to auto-merge via squash:

| PR | Title | Verdict |
|----|-------|---------|
| #88 | Dependabot: svgo 4.0.0→4.0.1 | ✅ Approved + merged |
| #87 | fix: docs link to GitHub Pages | ✅ LGTM comment + auto-merge |
| #71 | chore: add MIT LICENSE | ✅ LGTM comment + auto-merge |
| #44 | fix: --discover project-root layout | ✅ Approved + auto-merge |
| #69 | fix: discover .github/skills/ | ✅ LGTM comment + auto-merge |
| #79 | feat: sensei scoring parity | ✅ LGTM comment + auto-merge |

PRs #87, #71, #69, #79 authored by spboyer — GitHub API prevents self-approval, so review comments were left confirming LGTM status.

### Issue Triage (8 issues)
All issues routed to qualified squad members:

| Issue | Title | Routed To | Rationale |
|-------|-------|-----------|-----------|
| #80 | Trigger heuristic grader (P0) | squad:linus | Go grader implementation |
| #81 | Token budget diff CLI (P1) | squad:linus | Go CLI command |
| #82 | Eval coverage grid (P1) | squad:linus | Go CLI command |
| #83 | Eval scaffolding waza eval new (P1) | squad:linus | Go CLI command |
| #84 | Multi-trial flakiness (P1) | squad:linus | Go orchestration engine |
| #85 | Snapshot auto-update (P2) | squad:linus | Go grader integration |
| #86 | Per-file token budget (P2) | squad:linus | Go config + token system |
| #89 | CI/CD integration guide (P1) | squad:livingston + squad:saul | Documentation with doc-review gate |

**Why:** Batch review + triage ensures all green PRs merge cleanly and new work is routed to the right specialist without manual coordination. Parallel work begins immediately once triage is complete.

## 2026-10-15: Squad 1.0, complete ownership, and GPT-first role models

**Status:** Active
**Source:** User-approved Squad upgrade and team expansion; codebase at `b8be34296`;
published `@bradygaster/squad-cli@1.0.0`; current host model identifiers.

**Decision:** Upgrade managed Squad assets from 0.10.0 to the latest npm-published
stable 1.0.0, pin the state MCP package, and preserve Waza's eleven customized
workflows and repository contributor safeguards. GitHub's 1.0.1 release was not
available as an npm package at implementation time; do not substitute an insider tag.

Refresh every active charter against the current CLI/runtime, evidence/assurance/
release-policy foundations, React dashboard and opt-in Lab, Astro/Starlight docs,
tests, packaging, and developer workflows. Add Yen for frontend/design/accessibility,
Danny for DevRel/socialization drafts, and Virgil for release/developer infrastructure.
Rusty retains architecture/review, not routine frontend implementation.

Use persisted role choices in `config.json`: Sol for implementation, Terra for
architecture/performance analysis and all code reviews, Luna for documentation,
DevRel, logging, and monitoring. Exact IDs and explicit fallback rules live in
`model-policy.md`; model configuration is not proof of host entitlement.

Replace eager fan-out with one accountable owner and a bounded independent gate.
Keep fixed Scribe/Ralph/Rai/Fact Checker support identities separate from specialist
issue routing. Public posting, release publication, and paid calls need their own approval.

**Casting migration:** The old casting pair lacked the schema/revision fields
required by Squad 1.0. Preserve its original bytes in
`casting/legacy-v0.10.0/`, normalize the live pair, and publish it through the SDK's
locked registry/history transaction API. Correct the active Ocean's Eleven metadata
without renaming members. Retain Scribe's old registry entry inactive only for
historical references; Scribe remains an active fixed support identity.

**Supersedes:** The model assignments from 2026-02-18 ("Model selection directive"
and "Web UI model assignments"), 2026-02-20 ("Model assignment overhaul"), and the
model portions of 2026-03-05 ("Model + Workflow Directive"). Existing worktree,
compatibility, documentation, and green-CI requirements remain in force.

## 2026-12-04: Team evaluation — alumni, ownership gaps, Reuben and Frank

**Status:** Active
**Source:** User-approved team evaluation on `main` at `b18bd4e3`.

Edie and Kobayashi had no charter and are retired to `.squad/agents/_alumni/`;
legacy `.squad-templates/` is removed. Scribe's inactive casting record stays as
documented above.

Ownership gaps are closed without new routing destinations for support identities:
Yen owns website presentation under `site/src/` (Livingston/Saul keep docs content),
Turk owns observability and telemetry, Virgil owns the vendored `.adc-sdk/`,
Livingston owns `waza-runner/`, and Rai is the selected security review gate while
path owners implement fixes.

Two specialists join the Ocean's Eleven cast through the locked casting transaction,
both on `hydrafusion`: **Reuben** (Eval Science & Grader Methodology) owns
`internal/graders/`, `internal/scoring/`, `internal/judgeevidence/`, judge
calibration, saturation and grader cascades, offloading Linus; **Frank** (Waza
Plugin & Canvas) owns `plugins/waza/` and the task canvas. Existing author/reviewer
lockouts and in-progress Linus assignments are unchanged.

## 2026-12-04: Code is memory: checks over prose

**Status:** Active
**Source:** User-approved code-quality proposal on `main` at `8e1a9807`.

Comments explain only "why": an external contract, a spec quirk, or a measured
performance reason. No narration, workaround notes, TODOs, or commented-out code.
Exported Go doc comments remain.

When a review finding recurs, the fix adds a lint rule, test, or type rather than
prose. Charters carry the rule: prefer refactor > lint rule > test >
comment/instruction, and no workaround without a linked issue and a check.

## 2026-12-08: Role-specific completion evidence gates

**Status:** Active
**Source:** User-approved adoption after the gated weekly independent review pilot.

Charters for Fact Checker, Reuben, Basher, Turk, Rusty, Virgil, Livingston, Saul,
Danny and Tess carry role-specific evidence gates in `Completion Evidence`, adapted
from pstack skills (cursor/plugins@ecaecf2, MIT). Gates are plain rules: no skill
dependencies, new agents, or roster changes. The weekly independent review
automation keeps its own evidence gate. The 2026-12-08 gated run filed three
reproduced issues (#1252, #1253, #1254); the ungated 2026-12-05 run filed
#1225-#1228 without reproduction.

## 2026-12-11: Recurring review feedback becomes checks, reflected every release

**Status:** Active
**Source:** Merged-PR feedback analysis requested by Shayne (microsoft/waza 672
PRs and 2,326 review threads; spboyer/waza-telemetry 16 PRs with no review threads).

Go bug fixes carry `bash .github/scripts/regression_proof.sh` output; `PROVEN`
is the evidence and `NOT PROVEN` means the regression test is vacuous. This was
the fastest-growing finding (12 PRs before the 2026-10-15 standards, 35 after).
`make lint` runs before every push (CI lint failed in 87 merged PRs).

After each stable release, `.github/workflows/pr-feedback-reflection.yml` mines
that release's PR feedback with `.github/pr-feedback-taxonomy.json`, upserts one
`<!-- waza:pr-feedback-reflection:v1 tag=<tag> -->` comment on the
`release:<tag>` tracker, uploads `waza.pr-feedback-reflection/v1` JSON as
`pr-feedback-reflection-<tag>-analysis-<run_attempt>`, and opens deduplicated
follow-ups only when enabled. It never closes issues. Virgil owns it; the
release retro reads it.
