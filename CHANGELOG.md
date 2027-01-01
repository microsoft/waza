# Changelog

All notable changes to waza will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- The dashboard **Assurance** view can explicitly inspect preserved-native
  report 1.2, listing requirements that did not pass with in-report links to
  their cases; evidence paths are never opened (#661).

### Fixed

- The console aggregate, per-task and flaky rows, multi-model table, GitHub PR comment, JUnit `score`, `waza compare` and `--recommend` now use the weighted score that results JSON, grading and the dashboard use; artifacts without a recorded weighted score keep the unweighted value, a recorded weighted `0` stays `0` after reload, `waza compare` reports one `score_basis` for suite and task scores, and persisted min/max/std statistics stay unweighted. Based on @MFTTT11's work in #1719 (#1468).
- Console and PR-comment min/max/std-dev and flaky `±`, console group averages, the `--interpret` report, the multi-skill summary, session-log task scores, `--recommend` consistency and `waza results compare` now use the same score basis as the score beside them. Weighted task spreads are recomputed from runs (`n/a` when a task has none or they don't match its recorded `total_runs`) and the weighted suite spread and group averages from task scores (`n/a` when tasks are missing from the recorded `total_tests` or group `total`, or a task records stats without a weighted mean; a task without stats is scored from its runs); `--recommend` treats roundoff-sized metric differences as ties and scores consistency neutrally when any model's spread is unavailable; `waza results compare` prints both runs' scores instead of their pass rates, with the score basis (#1468).
- The graders guide's new **Which score each output shows** section, the CLI reference, the statistical fields page, the README and the guide now cover five points: which outputs use the weighted score, the fallback for results files without one, the single score basis of `waza compare` and `waza results compare`, which stored statistics stay unweighted, and when a recomputed spread or group average prints `n/a` (#1468).
- Independent review accepts the regenerated beginner deck as a declared generated file, judged through `.docs/build_deck.py`'s diff, and the required `Lint` check now fails unless the committed deck equals a sealed, reproducible build of its generator (#1847).
- The site and README direct users to the published v0.43.0 standalone release and keep v0.42.9 downloads in the release history (#1827).
- The PR size job now flags undeclared issue-closing keywords in PR bodies and commit messages (#1825).
- Runner budget reports no longer attribute an earlier request timeout to a later wall-time limit when cancellation delivery is delayed (#1823).
- Typist's weekly review now runs a deterministic evidence step for the TypeScript inventory and pattern search, so the agent traces only one candidate within its invocation budget (#1837).
- Go Fan accepts verified Go module tags without a matching GitHub release (#1836).

## [0.43.0] - 2026-12-30

**Waza v0.43.0 feature release.** This entry covers changes merged to `main`
after the v0.42.9 tag (`1240a175e7caeefc20451eef396fbafc8f8172b6`)
through `89b80c5eb3d22d97632ff4081355a3030359d196`, plus this release-metadata
commit. Release tracking is [#1197](https://github.com/microsoft/waza/issues/1197).

### Breaking changes

- **`waza run` OpenTelemetry:** The exporter no longer emits the old names. Replace `gen_ai.prompt` → `waza.prompt`, `gen_ai.completion` → `waza.completion`,
  `gen_ai.tool.arguments` → `waza.tool.arguments`, `gen_ai.tool.result` → `waza.tool.result`, and `gen_ai.usage.cache_read_tokens` → `gen_ai.usage.cache_read.input_tokens`.
  Replace `gen_ai.operation.name=chat` on turns with the `waza.turn` span name. See the
  [trace query migration table](https://microsoft.github.io/waza/guides/otel/#migrate-existing-trace-queries) (#1744, #1806).

### Added

- `waza assure preserved` replays current native graders over preserved
  snapshot evidence offline and writes report 1.2, with no task agent or judge.
  Review counts only with explicit `--accept-review-source` (#661).

- Usage error taxonomy 1.2 publishes a fault class (`user`, `external` or
  `waza`), the outside service of external faults, and a one-sentence fix hint
  for every error code. Telemetry events are unchanged; a failure with no code
  counts as `waza` (#1632).
- After a failed command, waza prints one line saying whether the failure is
  your setup (`user`), an outside service (`external`, naming it) or a likely
  waza bug (`waza`), with the code's fix hint. Command-line mistakes are setup
  problems; other unclassified errors count as possible waza bugs. Verdicts,
  cancellations, deadlines and `waza runner` print no line. Non-verdict exit-1
  failures record `runtime_error`, not `test_failed`; exit codes are unchanged.
  [Troubleshooting errors](https://microsoft.github.io/waza/reference/errors/)
  lists every code with its fault and hint (#1632, #1661).
- `WAZA_ERROR_FORMAT=json` prints a failed command's error as one
  `cli-error-1.0` object on stderr with its message, `error_code`, `fault`,
  `hint` and `exit_code` (#1632, #1663).
- Invalid `.waza.yaml` loads in `run`, `results list`, `results compare`,
  `check`, `init`, `registry search`, `quality` and `adversarial` report a
  setup problem and a fix hint. The seven taxonomy 1.3 codes describe a
  `runtime_error` at the `input` stage; exit codes are unchanged (#1687, #1736).

- Usage error telemetry schema 1.5 and taxonomy 1.3 define ten more `waza run`
  codes, each with a fault class and a one-sentence hint: Copilot send, resume
  and first-event failures, task timeouts, tool-policy denials, duplicate models,
  invalid run options, empty discovery, no workspace eval, and result write
  failures. `waza run` classifies duplicate models, invalid options, empty
  discovery, a workspace with no eval and denied or missing result locations
  from typed errors, but emission stays off until the collector stores schema
  1.5 (#1636, #1670, #1676).
- `waza new eval` failures now print a setup-problem line with a fix hint
  instead of calling them possible waza bugs: an invalid eval name or
  `--template` without `--scenario`, a missing skill, invalid SKILL.md
  frontmatter, an existing eval file, and a scaffold file that cannot be
  written. A failed close or rollback stays unclassified. Error text and exit
  codes are unchanged (#1635, #1714).
- `waza grade` input failures print a setup-problem line with a fix hint
  instead of calling them possible waza bugs: a missing or invalid spec, an unknown or disabled task, an unsupported
  regrade mode, an invalid `--workspace`, an unreadable, invalid or unmatched
  results file, and saved evidence that does not match. Evidence-judge
  failures print a fix hint too: a custom provider setting is a setup problem,
  and a judge start, session-create or send failure is reported as a GitHub
  Copilot failure. A judge failure joined with cleanup, policy, cancellation or
  deadline errors stays unclassified (#1635, #1718, #1724).
- `waza quality` failures print a setup-problem or GitHub Copilot line with a
  fix hint: an invalid `--format` or `--rubric`, a missing or invalid SKILL.md,
  judge provider, start, authentication and session-create failures, and a
  judge answer that is empty or not valid JSON. A rubric validation issue stays a
  warning (#1635, #1727).
- `waza adversarial` failures print a setup-problem or GitHub Copilot line with
  a fix hint: an unknown pack, unsafe-outcome policy or engine, a missing or
  invalid `--spec`, a skill that cannot be found, an artifacts or output
  location that cannot be written, and Copilot provider, start, authentication
  and session-create failures. `--engine` is now checked before the skill, so
  an unknown engine reports itself instead of asking for `--skill` (#1635, #1732).
- Taxonomy 1.3 also defines six `cli_*` codes for command-line parsing
  failures in any command, and two pre-entry codes for `assure calibrate` and
  `compare`, and `run_skill_not_found` for a `waza run` skill name that matches
  no skill. The CLI classifies these errors, including missing or unknown flags
  and invalid operands; these classifications do not enable schema 1.5
  emission, even in JSON error output (#1633, #1636, #1677, #1773, #1774).
- Taxonomy 1.3 adds 5 `new_eval_*` codes for failures after `waza new eval`
  starts, with `outcome: runtime_error` (#1635), and `run_discovery_incomplete`
  for a `waza run --discover --strict` run that rejects only some skills;
  `run_discovery_empty` now covers discovery that finds no eval (#1636).
  `waza run` classifies `run_discovery_incomplete` as described below. A test
  checks that every code source names declared identifiers, allowlisted external
  symbols such as Cobra's flag validators, or a code listed as pending (#1256, #1698, #1758).
- Taxonomy 1.3 adds 13 codes for failures after `waza grade` starts, each tied
  to its command with `outcome: runtime_error`. No CLI sends these codes yet
  (#1635, #1699).
- Taxonomy 1.3 adds 17 codes for failures after `waza quality` and `waza
  adversarial` start. No CLI sends these codes yet (#1635, #1700).
- Taxonomy 1.3 adds 13 codes for failures after `waza check` and `waza
  coverage` start, and `run_cwd_unavailable` for `waza run`. No CLI sends these
  codes yet (#1634, #1701).
- Taxonomy 1.3 adds 17 codes for failures after `waza spec verify` starts. No
  CLI sends these codes yet (#1634, #1702).
- Taxonomy 1.3 adds 15 codes for failures after the `waza tokens` subcommands
  start; each code lists the subcommands that raise it. Schema 1.5 emission
  remains off (#1634). Three codes are reserved for future classification:
  `tokens_git_unavailable`, `tokens_git_ref_invalid`, and
  `tokens_copilot_session_create_failed`. `tokens_config_invalid` covers
  `tokens check`, `profile`, `suggest` and `compare`, not `tokens count` (#1703).
- `waza check` classifies invalid options, an empty or malformed SKILL.md, a
  denied SKILL.md read and a failed JSON report write as taxonomy 1.3 codes,
  with schema 1.5 emission still off (#1634, #1725).
- `waza spec verify` classifies invalid options, a missing judge model, a
  missing or ambiguous SKILL.md, a missing eval.yaml, typed Copilot judge
  failures and a failed JSON report write as taxonomy 1.3 codes, plus an
  invalid SKILL.md, eval.yaml or task file, unmatched task globs, an invalid
  `tasks_from` dataset and a denied input read (#1634, #1728, #1730).
- `waza coverage` classifies an invalid `--format`, a missing or non-directory
  root, no skills found, a denied directory walk and a failed JSON report
  write as taxonomy 1.3 codes (#1634, #1735).
- `waza coverage` classifies a malformed or invalid `.waza.yaml` as
  `coverage_config_invalid` (#1634, #1759).
- The `waza tokens` subcommands classify invalid flag values, `tokens compare`
  outside a git repository, typed Copilot failures in `tokens suggest`, failed
  report writes, a missing path argument, an invalid `.token-limits.json` and
  a denied skill file read as taxonomy 1.3 codes (#1634, #1737, #1746, #1749).
- `waza tokens check`, `profile` and `suggest` stop on a malformed or invalid
  `.waza.yaml` and report `tokens_config_invalid` instead of silently using
  defaults, as does `tokens compare` when it reads skill paths or limits from
  the working tree. Pipelines with a broken `.waza.yaml` that passed before
  now fail until the file is fixed (#1696, #1747).
- `waza check`, `spec verify`, `coverage` and the `waza tokens` subcommands
  classify an unreadable working directory as `*_cwd_unavailable`, and
  `waza check` and `waza tokens` classify a skill name the workspace does not
  contain as `*_skill_not_found`, through the new `workspace.ErrCwdUnavailable`
  and `workspace.ErrSkillNotFound` sentinels. `waza check` also classifies a
  directory without SKILL.md as `check_skill_not_found` (#1634, #1757).
- `waza run` classifies a skill name argument the workspace does not contain as
  `run_skill_not_found`, and an unreadable working directory as
  `run_cwd_unavailable` (#1636).
- `waza run` classifies a Copilot send or session-resume failure as
  `run_copilot_send_failed` or `run_copilot_resume_failed`, and a `--discover --strict`
  rejection where some skills have an eval as `run_discovery_incomplete`. A
  model the account or provider does not offer stays unclassified. Mixed turn
  failures do not get a single-cause code (#1636, #1760, #1764).
- `waza run` classifies a Copilot turn that never starts within the
  first-event timeout as `run_copilot_first_event_timeout`, a task that
  exceeds its own timeout as `run_task_timed_out`, and a task that fails only
  because its agent's `tools:` policy denied a call as `run_tool_policy_denied`
  (#1636, #1763).
- Repeated-trial runs record an unbiased pass@k curve,
  `summary.statistics.pass_at_k` (at least one of *k* trials passes), next to
  `pass_hat_k`, under results schema `1.9`. `waza run` prints it as `Any-pass:`
  and run detail exposes `statistics.passAtK`. The dashboard's Recorded
  reliability card and lab inspector show pass@k next to pass^k, with **Not
  assessed** for results that lack it. Gates, statuses and exit codes
  are unchanged, and historical results are not backfilled (#1518, #1607, #1610).
- `waza run --baseline` pairs repeated trials with and without the skill, reports
  quality and comparable efficiency deltas per task, and summarizes them in
  `skill_impact_summary`. Missing observations are unavailable, not zero, and
  the new summaries do not change verdicts or exit codes (#1589, #1592, #1593, #1594).
- `waza check --strict` exits 1 if any checked skill violates the Agent Skills
  spec, while still reporting all checked skills (#1596).
- `waza gate --require-complete` rejects operational errors, incomplete candidate
  execution, or unavailable trial coverage independently of quality verdicts (#1586).

- Usage error telemetry schema 1.4 and taxonomy 1.2 define six `waza run`
  codes for failures after the spec loads: Copilot provider, start,
  authentication and session-creation failures, a failed `before_run` hook,
  and an empty task selection. `waza run` classifies these causes from typed
  errors and sends them as schema 1.4 events, which the collector validates and
  stores (#1256, #1627, #1628, #1672).
- Usage error groups snapshot schema 1.0 defines the closed, bounded
  aggregate the collector will publish for PM-agent error triage: one group
  per taxonomy coordinate with at least five occurrences, and first and last
  seen dates, with no identifiers, versions or free text. This change ships
  the contract, not a collector (#1256, #1536).
- An error triage planner links each snapshot group to a labeled issue or
  proposes at most one new issue per run (#1256, #1537).
- Usage error triage plan schema 1.0 closes the planner's output, and
  `internal/errortriage/cmd/error-triage-plan` prints a validated plan from
  local files only (#1256, #1539).
- A test keeps issue forms and other automation from naming the error-group
labels, which link issues to error groups (#1256, #1543).
- `error-triage-plan -decision` approves a triage agent's decision only when
  it files the recomputed plan's current proposal, so the agent never writes
  issue text (#1256, #1552).
- The Waza Error Triage gh-aw workflow plans weekly from the collector's error
  groups snapshot and files at most one recomputed proposal. It stays off until
  `WAZA_ERROR_GROUPS_URL` is set, previews in the run summary until
  `WAZA_ERROR_TRIAGE_WRITES` is `true`, and fails on a snapshot more than 48
  hours old (#1256, #1555, #1559).
- The usage telemetry docs state which failures error classification does not
  cover and what an error event still reveals (#1256, #1560).
- Linux CI rejects tracked fixtures without an explicit checkout-byte policy
  before starting Windows Go tests (#1541, #1554).
- Fork PRs get advisory contributor intake checks for linked accepted issues,
  suspected secrets or personal data in added lines, and guidance on what to
  correct (#1770, #1771, #1772, #1776).
- A `Release` workflow dispatch from `main` with `recover_extension_tag`
  republishes the azd extension of an already published CLI release from the
  tag's commit, without a new tag. Admission requires the published release
  to be the newest stable CLI release, every CLI binary's source-sha asset to
  match the tag's commit, and no `release.yml` push run for that commit to be
  active
  ([#1447](https://github.com/microsoft/waza/issues/1447), #1679, #1686).
- Candidate Release Qualification uploads a readiness receipt that records the
  `Release vX.Y.Z` tracker's scope, verified members, `release:ready` state and
  approval event for the candidate commit. No unique tracker or marker is
  recorded as `null`. An API error, or a tracker number or approval event ID
  that is not a positive integer, fails the run
  ([#1448](https://github.com/microsoft/waza/issues/1448), #1717).

### Changed

- `waza run` sends its four taxonomy 1.1 input codes (`run_spec_not_found`,
  `run_spec_invalid`, `run_module_offline_unavailable`,
  `run_program_grader_untrusted`) as schema 1.3 events now that the collector
  validates and stores schema 1.3. Consent, opt-out, offline and CI rules are
  unchanged (#1256, #1626).
- `Release Extension` checks out the source commit that `setup-version`
  records, runs its release scripts from the workflow commit, and binds the
  registry-sync handoff to that source. A tag push behaves as before
  ([#1447](https://github.com/microsoft/waza/issues/1447), #1669).
- Release Qualification also admits the release-metadata commit after `main`
  moves on: a commit on `main`'s first-parent history that last changed
  `version.txt`, while `main` keeps that version. It is dispatched from a
  pinned `release-candidate/vX.Y.Z` branch, so an unrelated merge no longer
  races candidate qualification
  ([#1448](https://github.com/microsoft/waza/issues/1448), #1697).
- A version tag push fails in `setup-version`, before any validation, unless
  a successful `workflow_dispatch` Release Qualification run exists for exactly
  the tag commit, which must still pass the candidate rule against `main` (so
  newer release metadata supersedes it) and carry the tag's version in
  `version.txt`. An Actions API error, or a run record it cannot read or
  order, fails closed
  ([#1448](https://github.com/microsoft/waza/issues/1448), #1712).
- A stable version tag also needs its `Release vX.Y.Z` tracker approved with
  `release:ready` as the newest readiness receipt, up to the admitting Release
  Qualification attempt, recorded it, so a scope change needs re-approval and
  requalification. Prerelease tags need qualification only; failed lookups
  fail closed ([#1448](https://github.com/microsoft/waza/issues/1448), #1726).
- Stable tag admission also refuses while an open issue in the `vX.Y.Z`
  milestone that the release planner would scope is missing from the tracker's
  scope, so an issue added after the last planner pass cannot ship unapproved
  ([#1448](https://github.com/microsoft/waza/issues/1448), #1729).
- When the release tracker is not approved as qualification recorded it, an
  admin or maintainer can still admit a stable tag with an override comment on
  the tracker. The comment names the tag commit and the tracker's current scope
  on a line of its own and gives a reason; minimizing it withdraws it, and an
  edited comment does not count. The author's repository role, not the author
  association, decides who qualifies. The
  `setup-version` job summary records it
  ([#1448](https://github.com/microsoft/waza/issues/1448), #1731).
- Adding `ci:full-suite` to an open PR now runs full Go CI without requiring a
  new push. Independent review confirms actionable findings with a second model
  family and accepts reviewed raster images with a bound manifest (#1630, #1695, #1576).
- Updated dependencies for the CLI, dashboard and docs, including the azd
  toolchain, Sigstore and Rekor, and dashboard and site dependency patches
  (#1569, #1578, #1622, #1709, #1779, #1789).
- Verified download and registry guidance moved to v0.42.9 after its publication (#1544, #1655).

### Fixed

- `tool_constraint` regrading compares `equals` and `range` numbers exactly against verified saved tool arguments (#1241).
- Engine shutdown now cancels diagnostic Copilot startup and authentication
  without canceling the caller's context or abandoning a shared client's
  startup (#1402).
- Engine shutdown keeps ephemeral shared-client workspaces until abandoned SDK
  calls return, collects usage from late successful sends, never reconnects a
  stopped client for cleanup, and reports failed deferred cleanup (#1402).
- The release planner can restore readiness on the next sweep when some members complete just as others leave the scope (#1800, #1814).
- Go Fan skips Go pseudo-version pins instead of looking up nonexistent release tags (#1803, #1808).
- The release planner can verify withheld issues placed and approved by maintainers without trusting agent claims (#1798, #1801).
- The release planner skips and reports a release or priority change for an issue
  whose text was withheld from its agent, even if the agent marks it verified (#1794, #1799).
- The release planner skips unverified scope changes without abandoning the
  rest of the batch (#1793).
- Typist withholds issue publication when duplicate history is incomplete or ambiguous (#1802, #1811).
- `waza preflight` shows `Executor: unavailable` instead of a blank executor
  line in human output. JSON reports and exit codes are unchanged (#1471, #1786).
- The Lab's **External adapter dispatch** panel checks each translation reply
  against its published schema and shows an error for an invalid one, instead of
  replacing the Lab with a load failure. Translating again also clears the
  previous call ([#1790](https://github.com/microsoft/waza/issues/1790), #1797).
- Usage telemetry events undelivered at exit are kept in a small private spool
  and replayed unchanged by the next run that may collect (at most 32 events
  and seven days). `waza telemetry disable` and `reset-id` delete it (#1716, #1748, #1750, #1751).
- The release planner removes `release:ready` from a release tracker before
  changing its scope or verified markers, and adds it back only after them when
  the tracker is still ready. After writing new markers it also removes a
  `release:ready` that another actor added while they changed, so when the run
  succeeds the approval event follows the new markers. A failed first removal
  leaves the approved markers unchanged; after a later failure, re-approve the
  tracker before qualifying
  ([#1448](https://github.com/microsoft/waza/issues/1448), #1723).
- Editing the title or body of a PR that opened with a label no longer turns
  its required checks red. The metadata carry-forward now leaves out a tied
  validation run that completed as cancelled; any other tie still fails
  closed ([#1710](https://github.com/microsoft/waza/issues/1710), #1713).
- A custom agent's `.agent.md` `tools:` policy, implicit grader and body now
  apply from any launch directory: the eval file's directory is searched after
  the working directory and skill paths ([#1466](https://github.com/microsoft/waza/issues/1466), #1653).
- `trigger_skill_routing` checks the session's skill directories, including the
  working directory, and warns when it omits the instruction ([#1674](https://github.com/microsoft/waza/issues/1674)).
- `trigger_skill_routing` no longer tells the model to invoke an agent-only target
  through the skill tool; it requires a `SKILL.md` and invalidates cached results
  for routing-enabled evals ([#1688](https://github.com/microsoft/waza/issues/1688), #1707).
- Commands such as `coverage`, `tokens`, `grade` and `new eval` print each
  error once instead of twice, and a hidden command-mock exit status no longer
  adds an `Error: exit code N` line ([#1648](https://github.com/microsoft/waza/issues/1648), #1662).
- `waza tokens compare` exits 1, not 2, when a file exceeds `--threshold` or,
  with `--strict`, its absolute limit, matching `waza tokens check --strict`
  and the documented exit codes. CI steps that match exit code 2 exactly
  should match nonzero or 1 instead
  ([#1646](https://github.com/microsoft/waza/issues/1646), #1660).
- `waza coverage` finds a skill whose `SKILL.md` is at the scanned root and
  scans the `.waza.yaml` `paths.skills` and `paths.evals` directories, as
  `waza check` does. An invalid `.waza.yaml` is now reported instead of
  ignored ([#1643](https://github.com/microsoft/waza/issues/1643)).
- `waza spec verify` finds `evals/<skill>/eval.yaml` and the `.waza.yaml`
  `paths.evals` layout when no eval path is given, from the workspace root or
  the skill directory ([#1644](https://github.com/microsoft/waza/issues/1644)).
- `waza check <name>` reports `skill "<name>" not found` when the name matches
  no workspace skill, instead of checking the current directory
  ([#1645](https://github.com/microsoft/waza/issues/1645), #1673).
- `waza coverage --format` rejects an unsupported format before scanning
  ([#1647](https://github.com/microsoft/waza/issues/1647)).
- `waza run`, `waza results list`, `waza results compare`, `waza check`,
  `waza init`, and `waza quality` without `--model` now report an invalid
  `.waza.yaml` with exit code 2 instead of silently falling back to
  defaults. `waza adversarial` without `--model` reports it with its
  configuration exit code 3, because its exit 2 means an unsafe outcome.
  `waza init` leaves the file and directory unchanged. `waza registry
  search` already failed and now names the line and key. A missing file
  still uses defaults (#1666, #1667, #1678).
- Unknown nested commands and help topics now exit with an error instead of
  exiting successfully with help. Flag-only commands reject stray positional
  arguments, and a misspelled flag before a command is reported as a flag
  error rather than blaming the command's operand (#1649, #1650, #1651, #1656).
- `waza run --recommend` no longer picks a winner on timing jitter: duration
  differences under 1 second or 10% of the slowest run move the Speed score only
  part of the way from 5.0 (#1472, #1617; @jeevanparajuli856).
- Release CI reopens prematurely closed milestone issues before publication,
  but preserves closures backed by verified fixes (#1615, #1620, #1769).
- The azd extension's pinned Extensions Kit install, version check, build and
  pack run from one script, `.github/scripts/extension_prepare.sh`, which owns
  the Kit pin, so Release Qualification can run the identical steps before a
  tag ([#1447](https://github.com/microsoft/waza/issues/1447), #1629).
- Release Qualification runs that script, now including the metadata check and
  bounded notes, without publishing, so those failures stop before any version
  tag exists ([#1447](https://github.com/microsoft/waza/issues/1447), #1652).
- A rerun of a failed `Release Extension` job reuses the extension tag that an
  earlier attempt created at the same commit while no extension release
  exists, instead of failing on the existing tag
  ([#1447](https://github.com/microsoft/waza/issues/1447), #1657).
- An eval that omits `config.trials_per_task` or `config.timeout_seconds` now
  fails with an error saying the field is required, and the eval YAML guide and
  schema reference no longer list defaults for them (#1471, #1601; @pcbeingused33).
- Windows telemetry settings updates wait when another process is releasing
  the settings lock, without masking permission errors (#1612, #1613).
- Lifecycle shutdown drains queued events within their individual write
  bounds instead of dropping events when their combined writes exceed two
  seconds. `waza serve` allows 35s for runtime cleanup, journal drain,
  terminal publication and delivery. A stalled write still ends recording
  without changing the execution outcome (#1528, #1614).
- The runner lifecycle journal records cancellations even when execution returns before the callback starts (#1683).
- `waza replay --bisect` reports whether ordered tool names and arguments
  match, not whether entire snapshots match. JSON retains `match` and adds
  `comparison_scope` (#1550, #1606).
- Fixed a race when concurrent tasks create or remove worktrees from the same Git repository (#1534, #1535).
- `waza new skill` grades only the basic-usage task on its content, so a fresh scaffold no longer fails its should-not-trigger and empty-prompt tasks by construction (#1500, #1562; @ADAMAMZAR).
- `waza coverage` counts the grader types of the selected tasks as well as the eval's, so a task-level grader counts toward full coverage ([#1500](https://github.com/microsoft/waza/issues/1500)).
- `waza run --output` and `--reporter junit:<path>` now create missing parent
  directories, so a finished benchmark is no longer lost when the results
  folder does not exist yet (#1496, #1590; @pcbeingused33).
- `waza assure --output` now creates missing parent directories before writing the assurance report (#1602; @pcbeingused33).
- `code` and `program` graders now receive each tool call's recorded arguments,
  including MCP tool keys, in `tool_calls[].arguments` instead of five built-in
  fields that were empty strings when unset. The program grading context version
  is now `2` (#1571, #1595; @MFTTT11).
- Added dashboard rates for `gpt-5.1-codex-mini`, `gpt-5-nano`, `gpt-4.1-mini`,
  `gpt-4.1-nano`, `gemini-2.5-flash`, and `gemini-2.5-flash-lite` so their costs
  no longer fall back to higher-priced parent models. The rate table is
  effective 2026-12-18 (#1423; @pcbeingused33).
- `waza run` preserves fractional Premium Requests in the console summary and
  model comparison table; for example, `0.33` no longer displays as `0`
  (#1488; @pcbeingused33).
- `waza new skill` rejects new names that `waza check` would flag under the
  Agent Skills naming rule, rather than generating an invalid scaffold (#1493; @pcbeingused33).
- Trends keeps pass-rate axes between 0% and 100% and gives constant series
  legible spacing and distinct tick labels (#1489; @pcbeingused33).
- Dashboard KPI cards show unavailable values when there are no runs. Run
  details distinguish an intentionally empty prompt from a legacy missing one,
  and CSV exports retain recorded precision (#1513 and #1580, @pcbeingused33; #1583).
- `waza serve` without `--lab` rescans the results directory on every run list
  and summary request, so reloading the dashboard shows new results without a
  restart. If a rescan fails, the last good snapshot is served and a warning is
  logged (#1546, #1616; @AbdAlrahmanAlQaroot).
- `waza tokens compare` now fails when a ref passed on the command line cannot
  be resolved, instead of treating it as an empty baseline that let
  `--threshold` and `--strict` gates pass (#1469, #1599; @pcbeingused33).
- CSV datasets saved with a leading UTF-8 byte order mark, such as Excel's
  "CSV UTF-8" export, now load their first column name correctly, so
  `tasks_from` and `LoadCSV` no longer return an empty first column
  ([#1739](https://github.com/microsoft/waza/pull/1739), fixes #1796).
- The dashboard's Compare Runs table matches tasks by stable task ID, so tasks
  that share a display name no longer merge into one row or open the wrong
  trajectory. Older results without IDs match by name only when the name is
  unique ([#1705](https://github.com/microsoft/waza/pull/1705), fixes #1785).
- `waza tokens profile` and `waza tokens suggest` fall back to an existing
  path when a bare argument names no skill, as `tokens count` and
  `tokens check` already do. A skill with that name still takes precedence
  ([#1740](https://github.com/microsoft/waza/pull/1740), fixes #1792).

  Thanks to @pcbeingused33 for CSV, @ChouYuanjue for Compare Runs, and @ZainnQureshii for token path fallback.

- The session timeline renders `run_complete` events (#1491; @pcbeingused33).
- `waza tokens count` and `waza tokens check` accept a bare existing path
  when it does not resolve to a skill name (#1557; @singvir23).
- Skill frontmatter parsing strips a leading UTF-8 BOM, and later workspace
  discovery errors identify the blocking Windows junction (#1581 and #1591; @pcbeingused33).
- `waza new task from-prompt` normalizes temporary workspace paths in generated
  `tool_constraint` patterns and checks for a non-blank answer rather than
  copying the recorded answer verbatim (#1579, @pcbeingused33; #1654).
- Description expansion preserves trigger clauses and avoids generic filler;
  lifecycle hooks respect quoted command arguments (#1486 and #1510; @pcbeingused33).
- Cache clearing removes only validated cache entries. Snapshot loading
  rejects unrelated JSON that lacks the writer's identifying fields
  (#1514 and #1512; @pcbeingused33).
- Snapshot redaction recognizes Waza-generated names, and `--transcript-dir`
  writes separate transcripts for each trial instead of overwriting them (#1690, #1584).
- Harbor export respects configured `paths.skills`. Behavior grading applies
  task-level `expected.behavior` in live and saved results
  (#1511 and #1509; @pcbeingused33).
- Graders preserve duplicate tool-call starts, and regrading saved results
  invokes judges for supported legacy prompt graders (#1588, #1668).
- Preflight schema diagnostics give a redacted location; `waza quality` checks
  inputs before starting Copilot, and eval scaffolding refuses competing files
  (#1585, #1658).
- Registry examples no longer point to unpublished refs; the onboarding and
  task-filter examples match the actual scaffold and CLI (#1659, #1631, #1582).
- The PR size check reads the live PR body before using the event payload
  (#1721; @MFTTT11).
- Release planning now keeps burst intake planned, recognizes mentions at word
  boundaries, reports unapplied ready proposals and decision briefs, counts
  verified landed fixes, and tolerates scope-guard timestamp skew
  (#1558, #1566, #1600, #1621, #1625, #1682).
- CI no longer depends on Go Fan shell permission, bounds lint fetches, and
  checks local complexity against the merge base (#1567, #1665, #1756, #1787).
- Independent review handles oversized lockfile rollups, sends full changed
  functions and cited test-merge files, marks malformed replies invalid, and
  tolerates already-merged queue members (#1540, #1570, #1574, #1754, #1762).

## [0.42.9] - 2026-12-19

**Waza v0.42.9 patch release.** This entry covers changes merged to `main`
after the v0.42.8 tag (`99cf71b00a2296a52635ac71668aa9bb5740e9e8`)
through `e0e0f4e8952a51729de85cc855de0dc0ba95d040`, plus this release-metadata
commit. Release tracking is [#1452](https://github.com/microsoft/waza/issues/1452).

### Added

- Usage error telemetry schema 1.3 and taxonomy 1.1 define four `waza run`
  input codes (`run_spec_not_found`, `run_spec_invalid`,
  `run_module_offline_unavailable`, `run_program_grader_untrusted`). The
  contract is published for the collector. `waza run` now classifies these
  failures, but schema 1.3 and taxonomy 1.1 emission stays disabled until the
  collector accepts it, so no CLI sends these codes yet ([#1525](https://github.com/microsoft/waza/pull/1525),
  [#1531](https://github.com/microsoft/waza/pull/1531)).
- Fix PRs get a report-only job summary showing whether their changed Go and
  Node tests fail without the fix ([#1527](https://github.com/microsoft/waza/pull/1527)).

### Fixed
- Usage telemetry drops queued requests after a recorded reset or disable,
  even if an open settings file prevents replacement on Windows. A request
  already in flight cannot be recalled. If the command cannot finish,
  collection stays off and `waza telemetry status` asks you to run it again
  ([#1529](https://github.com/microsoft/waza/issues/1529), [#1532](https://github.com/microsoft/waza/pull/1532)).
- `waza run` progress shows the saved pass/fail outcome of cached tasks;
  `waza run --help` renders the `--snapshot` flag correctly
  ([#1484](https://github.com/microsoft/waza/pull/1484), [#1492](https://github.com/microsoft/waza/pull/1492)).
  Thanks to [David Manuel (@sysdomatic)](https://github.com/sysdomatic) and
  [Alex Castillo González (@pcbeingused33)](https://github.com/pcbeingused33).
- `waza telemetry status` reports only caller-set telemetry opt-outs, not
  defaults Waza applies internally ([#1483](https://github.com/microsoft/waza/pull/1483)).
  Thanks to [David Manuel (@sysdomatic)](https://github.com/sysdomatic).
- The container runner can collect final usage metrics after a runner timeout
  ([#1490](https://github.com/microsoft/waza/pull/1490)).
- The docs site and release-feedback workflows recognize verified publication
  even if the overall Release run fails after publication
  ([#1453](https://github.com/microsoft/waza/pull/1453), [#1454](https://github.com/microsoft/waza/pull/1454),
  [#1455](https://github.com/microsoft/waza/pull/1455)).
- Windows lifecycle tests no longer depend on real storage timing and verify
  that a stalled heartbeat write does not prevent forced-stop publication
  ([#1530](https://github.com/microsoft/waza/pull/1530)).
- Go Fan now specifies plain guarded REST commands and in-command response
  projection, avoiding shell loops and pipelines that stopped dependency reviews.
- Go Fan now allows 40 model invocations instead of 20, since the router's
  model selection also counts against the cap and a complete review needed
  more than 20. It also resolves the latest tag in one read and emits its
  terminal safe output before the budget runs out.
- Focused release-planner runs inspect the requested scope and refresh
  relevant cross-release decisions; scheduled sweeps rotate bounded work and
  prioritize unverified members of open releases
  ([#1443](https://github.com/microsoft/waza/pull/1443), [#1445](https://github.com/microsoft/waza/pull/1445),
  [#1505](https://github.com/microsoft/waza/pull/1505), [#1507](https://github.com/microsoft/waza/pull/1507),
  [#1508](https://github.com/microsoft/waza/pull/1508), [#1515](https://github.com/microsoft/waza/pull/1515)).
- CI cancels superseded runs without continuing through unconditional gates,
  and stale read-root package fingerprints now warn rather than fail
  ([#1442](https://github.com/microsoft/waza/pull/1442), [#1522](https://github.com/microsoft/waza/pull/1522)).

### Changed

- Repository automation retires obsolete Squad workflows and the unreachable
  merge-group review path, and moves the living standup report to GitHub
  Agentic Workflows
  ([#1446](https://github.com/microsoft/waza/pull/1446), [#1459](https://github.com/microsoft/waza/pull/1459),
  [#1460](https://github.com/microsoft/waza/pull/1460), [#1461](https://github.com/microsoft/waza/pull/1461),
  [#1465](https://github.com/microsoft/waza/pull/1465)).

## [0.42.8] - 2026-12-18

**Waza v0.42.8 patch release.** The v0.42.7 standalone CLI was published, but
its azd extension was not: passing the entire changelog as one command-line
argument exceeded the platform limit. This entry covers changes merged to
`main` since the v0.42.7 tag (`7f555243d3907d40d6c8500f295b98461ff250c9`)
through `986b5f3b48b0801e0ea99e2fe0b4a2b9311ee7c5`, plus this release-metadata
commit. Release tracking is [#1437](https://github.com/microsoft/waza/issues/1437).

### Added

- Choose where Waza creates private task workspaces for `waza run` (including
  trigger suites), `waza adversarial`, and `waza optimize run` with
  `--workspace-root` or `WAZA_WORKSPACE_ROOT`. This supports agents that cannot
  write under the OS temp directory. `waza run` does not support custom roots
  with `--engine harbor` or `--runner-compat`. Thanks to
  [Sander Saares (@sandersaares)](https://github.com/sandersaares)
  ([#1278](https://github.com/microsoft/waza/pull/1278)).

### Fixed

- The azd extension publisher now sends only this version's changelog notes
  and rejects missing, duplicate, empty, or oversized sections before building
  or tagging the extension ([#1439](https://github.com/microsoft/waza/pull/1439)).
- Independent-review capture now uses the test merge's actual parents to
  verify the PR head and a base on `main`, so stale PR API base metadata
  no longer rejects a valid snapshot
  ([#1434](https://github.com/microsoft/waza/pull/1434)).

## [0.42.7] - 2026-12-18

**Waza v0.42.7 patch release.** This is the first release with the azd
extension since v0.42.5, and it carries the v0.42.6 product changes to azd
users. The v0.42.6 standalone CLI was published, but its azd extension was not:
the Release Extension job rejected Extensions Kit 0.15.0 at its 0.14.0 contract
gate, so no azd extension 0.42.6 exists. This entry covers changes merged to
`main` since published v0.42.6 (`a9df9c4826084270c78eda0a7ba97b22ed38fb16`)
through `08cf4c148ef450608519ff11d3a1fe2a3638b88c`, plus this release-metadata
commit. Release tracking is
[#1275](https://github.com/microsoft/waza/issues/1275).

### Fixed

- The release workflow installs exactly Extensions Kit 0.14.0 and checks
  `azd x version` against the same pin, so a new kit release no longer fails
  extension publication (#1420).
- Only the tag-triggered Release workflow publishes CLI GitHub releases. The
  Squad branch-push release workflows, one of which uploaded a Linux validation
  binary to v0.42.6 before the six-platform set, are removed, and a workflow
  contract rejects release publishing from any other workflow (#1419).

### Changed

- The independent-review evidence pilot waits for a qualifying author
  attestation instead of failing PR heads without one (#1417), verified
  `main` dispatches can publish the `independent-review` check on the live PR
  head (#1414), and merge-group heads get one `independent-review` check that
  passes only when every queued PR's newest receipt passes (#1416). The pilot
  is evidence-only and does not gate merges yet; the ruleset still requires
  one human approval. This is repository automation, not product scope.

### Compatibility

- No CLI behavior, schema, result, telemetry or usage-accounting contract
  changed since v0.42.6. azd extension users upgrading from 0.42.5 receive the
  v0.42.6 changes below, including the one-time JUnit testcase identity reset.

## [0.42.6] - 2026-12-17

**Waza v0.42.6 patch release.** This entry covers changes merged to `main`
since published v0.42.5 (`c63dc2efcc545063297347a1e1e3052a6f878337`) through
`19fc8933ba3e5204cf659fa5abdfc17ee0e626b4`, plus this release-metadata commit.
Release tracking is [#1275](https://github.com/microsoft/waza/issues/1275).

### Added

- **Custom agent directories** - `config.agent_directories` and task-level
  `agent_directories` expose configured custom-agent profiles to `copilot-sdk`
  sessions. Relative paths resolve from the eval YAML directory and apply to
  initial and resumed sessions, triggers and cache keys. A task can inherit,
  override or clear (`[]`) the eval list, and other executors reject the
  setting (#1274).
- **Evidence judge tool-result truncation** - Prompt grader
  `evidence_context.truncate_tool_results: true`
  lets an evidence judge grade a run whose largest tool results were shortened,
  with explicit markers, to fit the 256 KiB bundle. Tool results now record
  `result_sequence` on the shared message/tool counter (bundle `1.2`, or `1.3`
  with fixture declarations; saved `1.0`/`1.1` bundles stay readable) (#1307).
- Add report-only machine watchdog and CI coach gh-aw workflows for bounded
  automation health evidence and successful-main-CI runner-minute trends.
  Deterministic custom safe jobs sanitize agent annotations, verify 90-day
  report markers and never write unless the workflow's cutover variable is
  exactly `true`; the only permitted repository side effect is one issue
  creation.
- **Usage error classification** - Failed `waza aggregate`, `waza isolation
  preflight` and live `waza runner run` events now carry a typed
  `error_code` and `error_stage` from the closed taxonomy 1.0, as usage
  schema 1.2 (#1256). Only typed errors are classified; no error text, paths,
  arguments or identifiers are sent, and unknown causes keep the 1.0 event.
  Consent, opt-out, offline and CI behavior are unchanged, and successful,
  canceled, mock and CI events never carry error fields.
- Add the `waza-talk` skill for interactive talk decks on the pinned
  `githubnext/cracktro` v0.2.0 engine, with a pinned installer and a scope
  intake that turns audience, length, goal and bands into a slide plan before
  any slide is written. Dogfooded as a 15-20 minute technical talk at
  `/waza/talk/` in seven bands, from why evals through the v0.42.5 release,
  with every claim linked to pinned source lines. Example values are labelled
  illustrative. Sound is muted until the viewer enables it, and reduced motion
  and keyboard navigation are covered by browser tests.
- **`waza gate` per-task regressions** — Every gate format now lists tasks that
  passed in the baseline and did not pass in the current run, even when the
  aggregate pass rate is unchanged (#1308). JSON adds `task_regressions`, and
  github-actions emits one annotation per task. The new
  `--on-task-regression allow|warn|fail` policy defaults to `allow`, so exit
  codes are unchanged; `fail` exits 1 with outcome `task_regression`.
- **`waza gate` comparability check** — The gate compares `eval_name`, `skill`,
  `config.model_id` and `config.runs_per_test` between baseline and current
  (#1309). Values missing from older results are reported as unavailable,
  never as a match or mismatch. `--on-incomparable allow|warn|fail` defaults
  to `warn`: mismatches are reported without changing the exit code, `fail`
  exits 1 with outcome `incomparable`, and `allow` skips the check and keeps
  the previous output exactly. JSON adds `comparability` and `on_incomparable`.
- Publish build-time `llms.txt` and `llms-full.txt` documentation feeds for AI
  agents at the configured site base, with output and browser regression tests.
- Add the Waza CI Doctor for bounded diagnosis and deterministic, deduplicated
  reporting of failures from the seven named CI workflows. A compiler-supported
  custom safe job validates effect type, fixed targets, exact source binding,
  known-flake symptoms, changed lines and durable dedup keys before applying a
  bounded batch. Global queued concurrency serializes source heads; manual,
  stale, fork, cancelled-only, inconclusive and incomplete routes produce no
  persistent write.
- Give the CI Doctor agent a fixed, allowlisted `jq` evidence summary and a
  contract test that fails when the summary or prompt names an evidence field
  that prepared evidence does not produce (#1344).

### Changed

- Generate matching README and site registry guidance with the published
  extension registry entry, so release sync commits pass documentation checks
  without a manual follow-up.
- Configure one weekly Dependabot `waza-dependencies` rollup across Go, npm, and
  GitHub Actions while retaining separate security updates and the GitHub
  Actions cooldown.
- Restore public `registry.npmjs.org` tarball URLs in the site and web
  lockfiles, which had recorded an authenticated mirror that Dependabot cannot
  reach, so Dependabot npm updates no longer fail; a test now rejects
  non-public lockfile URLs.
- Remove the retired documentation chat assistant, its public/private transport,
  knowledge fingerprinting, tests, workflow wiring, and release configuration.
  The existing documentation-assistant URL now explains how agents consume the
  generated LLM-readable corpus.
- **Copilot runtime dependencies** — Go SDK to `2.0.10` and bundled CLI to `1.0.114` (#1311). The bundled CLI is unchanged; SDK 2.0.7 through 2.0.10 add optional APIs and performance fixes, and their only breaking change is to the experimental canvas provider API, which waza does not use.
- **Dependencies** — OpenTelemetry Go core, SDK, and stdout trace exporter to
  `1.48.0`; `go-runewidth` to `0.0.32`; dashboard `vite` 8.4.2, `eslint`
  10.16.0, `typescript-eslint` 8.75.0, `globals` 17.15.0, and `lucide-react`
  1.89.0; `actions/setup-node` to v7.2.0.
- **Go and developer infrastructure** — Raise the minimum Go toolchain to
  `1.27.4`, include the `rekor` 1.6.5 update (#1305), align
  `otlptracehttp` at `1.48.0`, and upgrade golangci-lint to `v2.16.0` (#1315).
- **OpenTelemetry stdout/file span output** — With OpenTelemetry Go 1.48, `--otel-exporter stdout` and `--otel-exporter file` write each span and event attribute as a single-entry object in the OpenTelemetry non-OTLP representation (for example `{"waza.turn.trial":3}`) instead of `{"Key":...,"Value":{"Type":...,"Value":...}}` (#1311). The upstream exporter's format has no stability guarantee; OTLP export is unchanged.

### Fixed

- **JUnit results for every selected outcome** - `--reporter junit:<path>` now
  writes one suite per finalized eval/model outcome, so multi-model runs no
  longer keep only the last model's results (#1253). Testcase names are stable
  authored identities (`eval=...;skill=...;[model=...;]task=...`), scenario
  evals use the eval name as classname, and duplicate or empty IDs get
  deterministic suffixes with a warning (#1254). Aborts keep completed outcomes
  without placeholder cases. This identity change resets CI testcase history
  once.
- **`tool_constraint` live/saved parity** - Saved-result regrading now uses the
  same argument decoding as live grading, verifies canonical `tool_events`
  against the typed digest, and keeps JSON number tokens. New results save
  `session_digest.tool_calls[].argument_projection`; conflicting or
  insufficient evidence stops grading instead of guessing a verdict (#1317).
- **Evidence judge** - Refused verdicts count as failures, the judge runtime
  and host are pinned (`WAZA_EVIDENCE_JUDGE_CLI=embedded` keeps the embedded
  runtime when the actor pins `COPILOT_CLI_PATH`), and `waza run
  --skip-graders` still records the bundle for a later `waza grade` (#1307).
- Result transcripts now retain runtime `session.start` and `session.resume`
  events, because the executor subscribes before creating or resuming a
  session (#1152).
- Relative workspace resources are accepted when the workspace sits at a
  filesystem, drive or UNC share root, while absolute, traversal, sibling and
  volume-qualified resources are still rejected (#950).
- Engine shutdown now cancels and drains in-flight actor and diagnostic
  requests within a bounded time, rejects new sessions after shutdown begins
  (`execute/engine_closed`), and reports cleanup failures (#1239).
- Command-mock invocation records and native receipts are ordered by call
  sequence rather than wall-clock time, so back-to-back calls on Windows keep
  their order.
- Grader lockfile lookup is read-only, so concurrent reads of an unchanged
  lockfile are safe (#1323).
- **`waza run --format` validation** — An unsupported value such as `json` is
  now rejected before any task executes, instead of after the whole evaluation
  has run, which also discarded the `--output` results.
- Go Fan now specifies serial, read-only REST evidence reads instead of
  GraphQL or concurrent fan-out while retaining guarded access and
  incomplete-run failures (#1324).
- Update `github.com/Azure/azure-sdk-for-go/sdk/azcore` to v1.24.1 so Azure
  provider errors with deeply nested JSON bodies no longer allocate
  quadratically when Waza formats them (#1267). The update also selects
  `sdk/internal` v1.13.1, `golang-jwt/jwt/v5` v5.4.0 and `golang.org/x/crypto`
  v0.60.0.
- Run replay events now send `totalTasks: 0` for a run with no stored tasks, so
  Dashboard Lab shows `0 / 0` instead of `Unavailable` (#1266).
- The dashboard rate table now prices Claude Opus 4.5 through 4.8 at $5/$25 per
  million input/output tokens (cache read $0.50, cache write $6.25) instead of
  the Opus 4.0/4.1 rates.
- `waza replay` and `waza replay --bisect` no longer start the automatic update
  check, so both stay offline as documented. (#1269)
- Recommendation reasons now report the winning outcome's aggregate score and
  pass rate when several outcomes share a model ID; previously the first outcome
  with that ID was quoted (#1270).

### Compatibility

- Eval and task YAML gain optional `agent_directories`, and prompt grader
  `evidence_context` gains optional `truncate_tool_results`; omitting them keeps
  the previous behavior.
- Results add `session_digest.tool_calls[].argument_projection` and evidence
  bundle versions `1.2`/`1.3`; older results and bundles remain readable.
- Usage telemetry sends schema 1.2 only for classified failures, with the same
  consent and opt-out rules; model events stay on schema 1.1 and all other
  events on schema 1.0.
- JUnit testcase names and scenario classnames change once, as described above.

## [0.42.5] - 2026-12-10

**Waza v0.42.5 patch release.** This entry covers changes merged to `main`
since published v0.42.4 (`7088089858b072cf6971e87c72bc6ca1ab641d17`) through
`e02b37219e4395de2b97dd562132eb083f1a9428`, plus this release-metadata commit.
Release tracking is [#1259](https://github.com/microsoft/waza/issues/1259).

### Fixed

- `waza check` now validates the optional skill `compatibility` field against
  the Agent Skills specification: when present, it must be a string containing
  1-500 decoded, untrimmed Unicode code points. Invalid values produce the
  existing advisory warning and readiness behavior rather than a command exit
  failure (#1252).

### Compatibility

- No schema version, telemetry counter, usage-accounting contract or web
  behavior changed.

## [0.42.4] - 2026-12-08

**Waza v0.42.4 hotfix.** This entry covers changes merged to `main` since
published v0.42.3 (`06377349c31c24f57139887308a288158eb309c9`) through
`b93c19bda50a830d083c91284d41ff56272b1ff0` (#1260), plus this release-metadata
commit. Qualification and publication evidence will be recorded after release.
Release tracking is [#1255](https://github.com/microsoft/waza/issues/1255).

### Fixed

- `waza dev --copilot` now defaults to `auto` instead of the retired
  `claude-sonnet-4-20250514`, and leaves the model unset for a custom provider
  (#1251).
- `waza adversarial` now resolves models in this order: explicit `--model`,
  explicit project `defaults.model`, hosted Copilot `auto`; with a custom
  provider and no configured model, the synthesized spec leaves the model
  unset. This carries forward the external contribution in #1242 while
  preserving provider-aware defaults. Shipped examples, schemas and active
  documentation no longer recommend the retired model, and an executable guard
  retains only intentional changelog-history and pricing-test references
  (release tracking: [#1255](https://github.com/microsoft/waza/issues/1255)).

### Compatibility

- No schema version, telemetry counter or usage-accounting contract changed.
  Saved adversarial evidence now records the resolved requested model instead
  of the retired hard-coded value; custom-provider runs may record no requested
  model. Live SDK-observed model evidence remains unchanged.

## [0.42.3] - 2026-12-08

Published December 8, 2026 from qualified tag commit `06377349c31c24f57139887308a288158eb309c9`.
Candidate qualification run [47938054774](https://github.com/microsoft/waza/actions/runs/47938054774)
succeeded. An earlier attempt,
[run 47929825924](https://github.com/microsoft/waza/actions/runs/47929825924),
failed only at the offline attestation trusted-root pin check because GitHub's
Sigstore trusted root had rotated, adding a Fulcio CA and TSA that chain to the
same root without removing entries; the pinned root was refreshed after review,
and the check was not weakened. Tag-triggered publication run
[47946632775](https://github.com/microsoft/waza/actions/runs/47946632775)
qualified the tag again and succeeded on its first attempt, publishing the
standalone release, runner image and azd extension.
[Release-sync PR #1249](https://github.com/microsoft/waza/pull/1249) carried the
verified generated `registry.json` update; after a follow-up commit aligned the
registry guidance and release tests, it was squash-merged to `main` as
[`df8f5a0a`](https://github.com/microsoft/waza/commit/df8f5a0a63275a5794c4500926045d59e6e3080f).
Pages [run 47955800122](https://github.com/microsoft/waza/actions/runs/47955800122)
deployed the site from the tagged source. Report-only native smoke of the
published bytes passed for all six standalone CLI platforms and for the azd
extension on linux/amd64, darwin/arm64 and windows/amd64; it does not establish
execution for extension platforms that were not smoked.
This entry covers changes merged to `main` since published v0.42.2
(`0d704971cf3eb0bd9d9092bf1f5067dbc4b9ca3f`) through the release-metadata
commit `06377349c31c24f57139887308a288158eb309c9` (#1247). See the
[release article](site/src/content/docs/releases/v0-42-3.mdx) and
[download reference](site/src/content/docs/reference/releases.mdx) for scope,
registry status and verification caveats. Standalone publication does not
itself establish native execution, authenticated validation, azd extension
publication or registry synchronization. The published v0.42.3 binaries have no
recorded authenticated evaluation. Release tracking remains in
[#1198](https://github.com/microsoft/waza/issues/1198).

### Added

- **Harbor integration** — `waza export harbor <eval.yaml>` compiles
  single-turn tasks, fixtures and skills into a self-contained Harbor dataset
  verified in-container by a static Linux waza (`waza grade harbor`).
  Filesystem graders produce rewards; other graders are deferred and preserved
  in versioned `waza-export.json` metadata (#1178). `waza results import harbor
  <job-dir>` converts Harbor verifier rewards and supported ATIF trajectories
  into waza results JSON for the dashboard, `waza compare` and baselines;
  unsupported graders make the run an error unless `--skip-unsupported` records
  them as skipped (#1180). `waza run --engine harbor` (or
  `config.executor: harbor`) runs one exported dataset as a Harbor job and
  imports its evidence with the original eval's graders. It requires the
  optional `harbor` CLI and a sandbox such as Docker; Windows and macOS also
  need `--verifier-binary` pointing to a static Linux waza from the same
  revision (#1181). See the Harbor integration guide (#1182) and the ATIF
  trajectory fidelity assessment (#1177). Export is a task-format conversion,
  not identical Copilot SDK prompt injection, and filesystem rewards alone are
  not a complete waza verdict.
- **Opt-in workspace capture precheck** — `config.workspace_capture_precheck:
  true` (default `false`; `copilot-sdk` only and incompatible with
  `workspace_capture: none`) checks the staged initial workspace against the
  existing capture limits before the actor session is created. A failure is
  reported as a workspace-capture failure and `waza run` exits 2 without
  creating that task's actor session. Opt-in runs bypass result-cache reads and
  writes; resumed and follow-up sessions are not checked, and passing does not
  guarantee post-turn capture. Preflight reports `workspace.capture_precheck`
  as unresolved (#1168, #1243).
- **Observed model usage in product telemetry** — When product usage telemetry
  is enabled (released builds on developer machines; never in CI), events
  include allowlisted live SDK-observed model names and their role (actor,
  judge, responder or other). Custom model identifiers are reduced to `other`,
  and configured models alone are not recorded as usage. Model events require
  collector schema 1.1 support before they appear in analytics (#1171).

### Changed

- **Default model is `auto`** — Fresh `waza init` projects and Copilot SDK
  evaluations with no configured model now use the SDK's `auto` routing alias
  instead of `claude-sonnet-4.6`; the interactive init prompt accepts any model
  ID. Explicit model settings, including explicit empty or null project models
  and custom-provider configurations without a model, are preserved. `auto`
  requests dynamic selection, not a fixed model or entitlement. Copilot SDK
  tasks with a dynamic actor or responder model bypass result-cache reads and
  writes, and saved `config.model_id` records the requested selection, not the
  concrete model that ran (#1211, #1238).
- **Copilot runtime dependencies** — Go SDK to `2.0.6` and bundled CLI to `1.0.114` (#1229). The bundled CLI is unchanged; SDK 2.0.2 through 2.0.6 add only optional Go APIs and keep protocol 4 negotiation.
- **Dependencies** — Go: azd `1.40.0`, `klauspost/compress` `1.20.5`,
  `go-securesystemslib` `0.11.1` and `sigstore/protobuf-specs` `0.5.2`.
  Dashboard: `lucide-react` `1.86.0`, `vite` `8.4.1` and
  `@vitejs/plugin-react` `6.3.1`. Site: `astro` `7.4.14`,
  `@astrojs/starlight` `0.43.2` and `sharp` `0.35.6`. Workflows:
  `actions/setup-go` `7.1.0` and `Azure/setup-azd` `2.4.1` (#1176, #1229).

### Fixed

- **Required skills in parent directories** — `config.required_skills`
  admission in `waza run`, offline preflight and Harbor export now accepts a
  `skill_directories` entry that is a collection of immediate child skill
  directories, not only a direct skill. Relative paths resolve from the eval
  YAML's directory, names match case-insensitively, and grandchildren are not
  searched. Harbor admits only `SKILL.md`-backed directories that the exporter
  stages. Admission remains eval-level and does not prove that a task can
  access or invoke the skill (#1179, #1234).
- **Health endpoint version** — `GET /api/health` on `waza serve` reports the
  running CLI version (the raw `waza --version` value, or `dev` when none is
  supplied) instead of a stale hard-coded `0.4.0-alpha.1` (#1210, #1233).
- **Model-unavailable recovery** — Recognized model-unavailable Copilot SDK
  errors keep the original SDK cause and add a recovery hint: list available
  models with `waza models` (or check a custom provider's model IDs), then pass
  `--model` or update `defaults.model`, `config.model`, an explicit prompt
  grader model or `inputs.responder.model`. These remain errors; `waza run`
  exits 2 (#1211, #1238).
- **Session-log and inline-script cleanup failures** — `--session-log` write or
  close failures print a stderr warning for each affected log without changing
  the run's exit status or results. Inline script graders write through the
  created file handle and warn when the temporary script cannot be removed
  (#1209). Wrapped errors elsewhere now preserve their causes (#1208).

### CI and release maintenance

These changes affect contributors and the release process, not the installed
CLI:

- Go lint covers the full tree with a shrink-only cyclomatic-complexity
  baseline, after a new-code lint pilot and removal or explanation of lint
  suppressions (#1199, #1201, #1203, #1204, #1222). Workflow and
  generated-file safeguards are enforced in CI (#1191).
- Linux remaining-shard and Windows Go jobs that run `cmd/waza` tests build
  genuine dashboard assets instead of placeholder embeds (#1233).
- Release materials and checks (#1240): PR-completeness keeps selecting Site
  validation for caption-only changes, every receipt writer prechecks its
  required steps, the Go-backed Playwright fixtures and release-media
  screenshot smoke run behind the rejecting Copilot runtime guard, and the
  release-media and beginner-deck procedures are documented. A beginner Waza
  deck and its generator live under `.docs/` (#1230). A static TypeScript
  runtime-guard checker was deferred to v0.43.0 (#1246).

## [0.42.2] - 2026-12-02

Published December 2, 2026 from qualified tag commit `0d704971cf3eb0bd9d9092bf1f5067dbc4b9ca3f`.
Candidate qualification run [46764254715](https://github.com/microsoft/waza/actions/runs/46764254715)
succeeded; tag-triggered publication run
[46772608601](https://github.com/microsoft/waza/actions/runs/46772608601)
qualified the tag again and succeeded on its first attempt, publishing the
standalone release, runner image and azd extension.
[Release-sync PR #1172](https://github.com/microsoft/waza/pull/1172) carried the
verified generated `registry.json` update; after follow-up commits aligned the
registry guidance and release test, it was squash-merged to `main` as
[`5d6bd9cd`](https://github.com/microsoft/waza/commit/5d6bd9cd143b33109bae7131d569f9a86c22b149).
Pages [run 46780429663](https://github.com/microsoft/waza/actions/runs/46780429663)
deployed the site from the tagged source. Report-only native smoke of the
published bytes passed for all six standalone CLI platforms and for the azd
extension on linux/amd64, darwin/arm64 and windows/amd64; it does not establish
execution for extension platforms that were not smoked.
This entry covers the v0.42.2 patch scope, including the responder changes in
#1155, merged through `main` commit `0d704971cf3eb0bd9d9092bf1f5067dbc4b9ca3f`, compared with published
v0.42.1 (`9375fbd6e56d723da9a23adc1a67a20a99ba06b0`). See the
[release article](site/src/content/docs/releases/v0-42-2.mdx) and
[download reference](site/src/content/docs/reference/releases.mdx) for scope,
registry status and verification caveats. Standalone publication does not
itself establish native execution, authenticated validation, azd extension
publication or registry synchronization. Release tracking remains in
[#1140](https://github.com/microsoft/waza/issues/1140).

### Added

- Completed grader results preceding an operational grading error are retained
  as unscored `partial_validations` in results `1.9`, including checkpoint
  errors. The run remains an error; incomplete results are not scored (#1151).
- `waza.responder.decision_calls` span event and `responder decision call
  rejected` log warning for responder turns with rejected or duplicate decision
  calls. They record only each call's response index, tool, outcome category,
  and answer length; never answer text or call or turn IDs (#1155).

### Changed

- Adaptive responder sessions expose only the three decision tools
  (`responder_reply`, `responder_stop`, `responder_abstain`); built-in and
  other tools are denied (#1155). In bounded Windows runs of the #1123 fixture,
  the responder issued empty `responder_reply` calls only when other tools were
  offered; this is evidence on one fixture and model, not a confirmed root cause
  of every reported empty-answer failure (related to #1123). Rejected decision
  calls still fail the run, even when a stop or valid reply follows. Denied tool
  attempts also fail the run even if a decision is recorded, retaining any
  reported execution or cleanup failure. `responder_stop` requires an explicit
  empty object (`{}`); missing, null, non-object and nonempty arguments are
  rejected as malformed. Before publication, as verification of the merged
  source `0d704971cf3eb0bd9d9092bf1f5067dbc4b9ca3f` (completed at about
  23:00 UTC on December 1, 2026), exactly three sequential paid runs of the unmodified #1123 fixture, with no
  retries, each recorded a clean responder that stopped after one follow-up,
  with zero rejected decision calls and zero task errors. The fixture's
  original `text` grader (`contains_cs: BLUE`) failed in all three runs because
  the actor answered `Blue.`, so each run exited 1. Each run also logged one
  `Session not found` final-usage warning and used the session-event usage
  fallback. This is pre-publication source verification, not an evaluation of
  the published binaries, which have no recorded authenticated evaluation. This
  is a bounded, partial mitigation: it is not a full fixture
  pass or a proven root cause, and #1123 remains open
  ([evidence](https://github.com/microsoft/waza/issues/1123#issuecomment-7328647527)).
- Opt-in OpenTelemetry traces use observed actor-turn boundaries and
  `waza.usage` events with explicit scope, state and provider rather than
  synthesized model-call spans. This changes the trace shape but not saved
  evaluation billing or dashboard billing (#1145).
- Dashboard development dependencies update `typescript-eslint` to address the
  `minimatch` advisory and `cross-spawn` to 7.1.2 (#1147, #1160).
- Deterministic SDK-runtime regression coverage exercises responder decision
  rejection (#1150).
- The v0.42.1 publication record adds bounded post-publication SDK v2 evidence
  for Windows amd64, macOS arm64 and containerized Linux amd64, including the
  Linux resume-event limitation (#1154). This does not verify v0.42.2.
- Release tooling adds a native smoke workflow for published assets and a
  policy-restricted registry-sync handoff (#1141, #1156).

### Fixed

- Trigger probes report failed execution responses and cancel early only for
  the identified target skill; unidentified invocations remain incomplete
  evidence (#1144).
- Free-form tool arguments no longer appear in projection warning logs (#1149).
- On Linux, mitigate unjoined Copilot runtime cleanup by confirming identified
  child reaps where possible and reporting unconfirmed cleanup, not claiming a
  reap guarantee. Requests capable of automatic restart that overlap graceful
  or forced cleanup conservatively retain an unconfirmed result, including
  usage-fallback resumption. Pending-start cancellation retains force-stop
  intent if startup finishes before its cleanup worker runs. Auto-starts outside
  cleanup and exits before identification remain limitations; Windows and macOS retain their existing
  behavior (#1157).
- Go PR receipt capture errors fail their producer jobs, so an older valid
  same-run receipt cannot mask a failed recapture. Legitimate partial reruns
  still retain same-source evidence for untouched units (#1159).
- PR completeness admission downloads only the newest retained receipt per unit,
  avoiding broken superseded artifact blobs on reruns while rejecting missing,
  ambiguous or invalid current evidence without falling back (#1158). PR
  metadata edits retain only verified same-source validation (#1148).

## [0.42.1] - 2026-11-30

Published November 30, 2026 from qualified tag commit `9375fbd6e56d723da9a23adc1a67a20a99ba06b0`.
Qualification run [46334042587](https://github.com/microsoft/waza/actions/runs/46334042587) succeeded;
publication run [46339374353](https://github.com/microsoft/waza/actions/runs/46339374353)
published the CLI, runner image and extension. The extension job failed only
when policy denied automated PR creation; [release-sync PR #1137](https://github.com/microsoft/waza/pull/1137)
was opened manually with the generated registry entry and merged as `main` commit
`c362460f6ccab008909235546a83d05454cf1ab7`. Pages deployment runs
[46344715064](https://github.com/microsoft/waza/actions/runs/46344715064) (fallback) and
[46419725766](https://github.com/microsoft/waza/actions/runs/46419725766) (main push) succeeded. The release skipped native package smoke;
[run 46344724308](https://github.com/microsoft/waza/actions/runs/46344724308)
succeeded as a separate same-source rebuild only, not execution of published bytes.
After publication, [run 46496310126](https://github.com/microsoft/waza/actions/runs/46496310126)
passed offline native smoke of the published standalone and extension bytes on
six standalone and three extension targets.
This entry covers the v0.42.1 hotfix scope merged through `main` commit
`9901f31ef85d5c52e1c4c25bfbcefe93d94d1e46`, compared with published v0.42.0
(`0dffb882834bedd3c798ca9d2917a2bf20b353cf`). See the
[release article](site/src/content/docs/releases/v0-42-1.mdx),
[repository blog](docs/blog/v0.42.1-hotfix.md) and
[download reference](site/src/content/docs/reference/releases.mdx) for scope,
migration, registry status and verification caveats. Standalone publication
does not itself establish native execution, authenticated validation, azd
extension publication or registry synchronization.

### Fixed

- Task generation uses returned execution events rather than requiring a
  home-directory session `events.jsonl`; unsuccessful or missing execution
  responses fail explicitly before creating a task (#1109).
- `new skill --output-dir` honors the selected scaffold destination instead
  of discovering and writing into an ancestor workspace (#1089).
- azd extension examples use the supported `new eval` command instead of the
  nonexistent `generate` command (#1110).
- `tokens count` and `tokens profile` reject unsupported output formats
  instead of silently succeeding (#1088, #1108).
- Development reports consume scaffolded trigger examples (#1090, #1107).
- Generated CI pins a standalone release, action commit SHAs and Ubuntu
  24.04; pull requests run offline preflight and live agent execution requires
  an explicit manual default-branch dispatch and configured environment (#947).
  Standalone skill scaffolds share this policy; mock results and missing or
  unknown executor identities cannot pass the agent gate.
- Go CI capture preserves terminal test evidence despite spinner carriage
  returns; Windows snapshot purity checks compare public filesystem properties.
- Candidate qualification reads the version from its exact reviewed source
  metadata instead of hard-coding the previous release.

### Changed

- Updated `go-jose/v4` from 4.1.4 to 4.1.6 for GHSA-mgcc-cww5-fp2q (#1103).
  The dependency now has a default 4096-bit RSA key-size limit and removes
  `RandReader`; affected embedders should review upstream migration notes.
- **Copilot runtime dependencies** — Migrate to the Copilot Go SDK v2 module `github.com/microsoft/copilot-sdk/go/v2`; Go SDK to `2.0.1` and bundled CLI to `1.0.114` (#1117). Session policy, provider, permission, and evaluation-result contracts are preserved. External `COPILOT_CLI_PATH` runtimes must support protocol 4; protocol-3 runtimes are rejected before session creation. `models --json` omits four optional fields no longer reported upstream: `billing.tokenPrices.cachePrice`, `billing.tokenPrices.contextMax`, `billing.tokenPrices.longContext.cachePrice`, and `billing.tokenPrices.longContext.contextMax`; missing values are not synthesized.
  **Validation limitation:** At publication, authenticated create/resume and
  live evaluation on the final source were unverified. Evidence consisted of
  offline checks and one earlier preliminary single-turn live run; final-head
  authenticated validation was deferred. After publication, authenticated
  create/resume, graders and task generation on the published Windows amd64
  binaries passed, as [recorded on #1117](https://github.com/microsoft/waza/issues/1117#issuecomment-7289971883).
  The published macOS arm64 standalone binary and registry-installed extension
  each passed an authenticated two-turn create/resume evaluation on a native
  host, as [recorded for macOS arm64](https://github.com/microsoft/waza/issues/1117#issuecomment-7293753050).
  In a Debian 12 container, the published Linux amd64 standalone binary and
  registry-installed extension each passed an authenticated two-turn
  evaluation, as [recorded for Linux amd64](https://github.com/microsoft/waza/issues/1117#issuecomment-7294448575).
  Those uninstrumented Linux transcripts lacked a `session.resume` event, which
  a separate proxy-instrumented run captured; a matching v0.42.0 run also
  lacked it (#1152). One Auto-routed Linux extension attempt failed because the
  routing service was busy before the explicit-model attempt.
  Authenticated behavior on other architectures and bare-metal Linux has not
  been verified, and these scenarios do not cover every SDK feature, provider,
  tool policy or integration.

## [0.42.0] - 2026-11-21

The [standalone release](https://github.com/microsoft/waza/releases/tag/v0.42.0)
and separately versioned
[azd extension](https://github.com/microsoft/waza/releases/tag/azd-ext-microsoft-azd-waza_0.42.0)
are published from the `v0.42.0` tag. See the
[release article](site/src/content/docs/releases/v0-42-0.mdx) and
[download reference](site/src/content/docs/reference/releases.mdx).
This entry covers the v0.42.0 milestone scope merged on current `main`
`2dd5a32a20ffbb1ebc421e870386d9ab109e5fdc`, compared with published v0.41.0
(`d537bf00d4d442a1935ceba2fbc664b9ccb497b2`), including the readiness fixes in
#1084 and opt-in keyless signer in #1086. Entries previously listed under
Unreleased are folded in here. Registry availability follows the separate
registry-sync pull request; publication does not establish native execution
on every platform or deployment-specific assurance.

### Added

- **Product usage telemetry (#1045).** Added opt-out product
  usage telemetry with a closed v1 event contract
  (`schemas/usage-telemetry-1.0.schema.json`, 4 KiB max) for
  `command_completed`, `execution_completed`, and `feature_used`, using only
  enums, buckets, booleans, and random UUIDv4s. Added `waza telemetry
  status|disable|enable|reset-id` (local-only), the global `--no-telemetry`
  flag, `WAZA_TELEMETRY_OPTOUT`, and project `telemetry.disabled` in
  `.waza.yaml`; `DO_NOT_TRACK` and azd's telemetry denial are honored, and any
  opt-out wins. Collection is on by default on developer machines and never
  runs in CI. Events go to a Microsoft-operated collector that does not log
  request bodies, masks client IPs, and retains data for 30 days. See
  [docs/USAGE-TELEMETRY.md](docs/USAGE-TELEMETRY.md).

- **Release qualification and attestations (#756).** The manual
  `Release Qualification` workflow accepts only the exact current `main`
  commit and stores candidate evidence and its workflow-linked assurance
  package as run artifacts; it creates no version tag, GitHub Release, or
  registry image. The tag release reuses the same validation, exact binary and
  runner-image builds, CycloneDX inventory, keyless GitHub provenance/SBOM
  attestations, trusted root, offline verification, and evidence packaging.
  Release assets are sourced from the validated qualification artifact rather
  than rebuilt binaries. The separate GHCR image publisher is callable only from
  the tag-release path after qualification; candidate qualification is not
  release approval.

- **Production integration assurance package (#775).** Added the versioned
  `waza.production-integration-assurance` 1.0 package and offline
  `waza runner assurance build` validation/rendering, with generated operator
  conformance matrix, threat model, production-readiness checklist, evidence
  links, migration notes, and verification limits. The package links existing
  Lab views for #769–#774; it adds no dashboard view. Its v0.42.0 candidate
  explicitly records opt-in CLI keyless signing with operator-managed trust,
  unavailable managed-KMS signing, unqualified
  legacy image inventories, post-run-only telemetry, unsupported OS resource
  accounting, the limited off-host isolation proof, and the adapter's lack of a
  scheduler. The adapter now supports a bounded operator-configured provenance
  verifier hook. See
  [maintainer guidance](docs/PRODUCTION_INTEGRATION_ASSURANCE.md) and the
  [generated site page](site/src/content/docs/guides/production-integration-assurance.mdx).

- **Native platform evidence (#905).** A platform table in `docs/RELEASE.md`
  separates native, cross-build-only, emulated, unavailable and unsupported
  evidence for the six distributed targets. The new reusable
  `native-package-smoke.yml` executes the exact digest-bound CLI binaries and
  representative extension archives on native Linux, macOS and Windows runners
  (AMD64 and ARM64). It checks version, help, an offline mock run and the
  embedded dashboard, rejects emulation, digest or architecture mismatches and
  Copilot runtime launches, and fails unless every native target has a receipt.
  `native-platform.yml` runs the Darwin `/tmp` and `/var` production-caller
  regressions on both macOS architectures and requires them to be selected and
  passed, not skipped. It also smokes candidate packages weekly, on relevant
  pushes to `main` and on demand. Tag releases run the smoke on published
  packages as reported evidence, not yet as a publication gate.

- **Runner image and plugin component inventories (#770).** `waza runner
  inventory generate` writes a deterministic CycloneDX 1.6 inventory (profile
  `waza.component-inventory/1.0`) from Go build information, the dpkg status
  database, os-release, the bundled Copilot CLI and runtime payloads (recorded
  only when embedded byte-for-byte in the binary), hashed files and imported
  CycloneDX components, bound to
  an immutable image or plugin sha256 digest. `waza runner inventory verify`
  checks offline that the inventory describes exactly the consumed image
  (`--image-digest`) or plugin (`--plugin`) and prints a
  `waza.inventory-verification` 1.0 report (exit 0 verified, 1 failed). The
  reference image publisher now runs only in the qualified tag-release path and
  generates, verifies and attests the inventory to the pushed digest
  (`actions/attest`, predicate `https://cyclonedx.org/bom`),
  and `verify-runner-reference.yml` verifies the signed inventory before
  accepting a digest. Provenance bundles bind it with
  `--bind component-inventory=PATH` (checked against the signed image digest)
  and `waza runner provenance verify --require-inventory` requires it. The Lab
  runner page adds a **Component inventory** panel backed by
  `POST /api/v1/inventory/verify`. Migration: additive; images published before
  this release have no inventory attestation until republished, and plugins
  (not loaded by the runner today) must ship an inventory bound to the artifact
  digest. See `docs/COMPONENT_INVENTORY.md`.

- **Portable external execution adapters (#774).** `waza runner adapter translate`
  turns one `waza.adapter-work-descriptor` 1.0 into exactly one public runner
  contract call (`runner submit`, `runner checkpoint create|resume` or
  `runner lineage`) and forwards the request and policy byte-for-byte. Scheduler
  fields and ambiguous, incomplete or lossy input are rejected (exit 6).
  `waza runner adapter dispatch` (`--store`, `--azure-container-url` or
  `--endpoint`) performs that call once and emits `waza.adapter-result` 1.0 with
  the mapped status, the returned manifest digest and an optional provenance
  hook state. It adds no queueing, placement, fleet or retry logic, and an
  architecture test enforces translation-only. The reference container image
  works as the entrypoint. Vendor-neutral fixtures cover exact dispatch,
  idempotent reuse, retry, checkpoint resume and independent aggregation. The
  Lab **External adapter dispatch** view uses the new offline
  `POST /api/v1/adapter/translate` route. See
  [portable external execution adapters](site/src/content/docs/guides/runner-adapters.mdx).
- **Signed execution provenance (#769)** -
  `waza runner provenance generate` writes a bundle holding an in-toto v1
  statement in a DSSE envelope that binds the canonical request digest, runner
  API version, runner image digest, Waza version, policy, runtime and model
  identity, artifact manifest and objects, and terminal outcome. `verify` checks
  bundles offline against verifier-supplied keys or Sigstore trust/identity policy
  and reports stable failure
  codes for altered artifacts, inputs, outcomes, signatures, digests and unbound
  members. `keygen` creates a local Ed25519 key (unchanged default).
  Opt-in `--signer sigstore-keyless` (#1086) uses GitHub Actions OIDC, public-good
  Fulcio and Rekor v1, saving `sigstore.bundle.json` beside the unchanged DSSE
  statement. Both signing and offline verification require an independently
  approved `--trusted-root`; signing rejects missing CA/log material before
  service calls, honors caller cancellation while queued or calling Fulcio,
  and confines Fulcio bearer-token requests to the service's HTTPS origin.
  Verification also requires the exact OIDC issuer
  and an exact workflow identity or anchored identity regexp. Documents
  permissions, egress, public-log disclosure, TUF root acquisition and a
  complete operator workflow example. No automatic signing or new release
  requirement; Lab/API verification remains local-key only. Managed-KMS
  remains unavailable (exit 5). New
  `provenance-statement`, `provenance-bundle` and `provenance-verification` 1.0
  schemas, `POST /api/v1/provenance/verify`, and a Lab **Execution provenance**
  panel. `predicate.bindings` is the extension point for digest-bound members
  such as a component inventory. Migration: additive; existing manifests,
  terminals and requests are unchanged. See
  [execution provenance](docs/EXECUTION_PROVENANCE.md).
- **Portable execution isolation capabilities (#773).** New
  `waza.execution-isolation` 1.0 contract
  (`schemas/execution-isolation-1.0.schema.json`) for requesting, declaring and
  preflighting filesystem, environment/secret, network, subprocess and
  remote-tool isolation. `waza isolation preflight` probes every claimed
  boundary by attempting the violation and reports requested, available and
  effective isolation with explicit `no_provider`, `probe_violated` and
  `probe_inconclusive` diagnostics; Waza enforces no boundary itself and never
  reports one it cannot prove. `waza run --isolation-request/--isolation-host/--isolation-report`
  rejects a run before any execution when a requested boundary is unavailable.
  The Copilot-native sandbox (#544) is modelled as a provider that is absent in
  this build. The host provider can detect but never prove secret withholding,
  so `filesystem: restricted`, `environment: restricted` and
  `subprocess: restricted` are rejected until
  such a provider exists, and
  network isolation (off-host traffic; loopback is not covered) is proved only
  without external interfaces. Lab
  **Inspect execution isolation** view under Runner contract.
  Migration: none; without the new flags behavior is unchanged. Rejected
  preflights exit 1 (`isolation preflight`) or 2 (`run`). See
  [docs/EXECUTION_ISOLATION.md](docs/EXECUTION_ISOLATION.md).
- **Execution telemetry and correlation contracts (#771)** -
  New `waza runner telemetry` derives vendor-neutral, OpenTelemetry-shaped
  traces, metrics and logs from runner contract documents (terminal, manifest,
  attempt, lineage, results JSON and aggregate). Trace and span IDs are
  deterministic from run, work, execution and attempt identifiers; aggregation
  spans link to member work traces and `--scheduler-work-id` records an external
  scheduler ID. Payloads are excluded by default (`--payload-policy digest`
  adds SHA-256/length surrogates only), every attribute is cataloged with a
  cardinality class, and span, log, link and metric-series caps report drops.
  Signals export as OTLP/JSON files (`--out-dir`) or OTLP/HTTP JSON
  (`--otlp-endpoint`, `--otlp-header`) with sanitized export diagnostics. New
  `waza.execution-telemetry` 1.0 schema and a Lab correlation view. Migration:
  additive only; `waza run --otel-*` tracing is unchanged and no existing
  document is rewritten. Not included: live hot-path emission, OTLP gRPC or
  protobuf, and raw payload export. See
  [execution telemetry](docs/EXECUTION_TELEMETRY.md).

- **Execution resource budgets (#772)** - Runner
  requests accept an optional `budgets` field declaring `wall_time_ms`,
  `model_turns`, `tool_calls`, `cpu_time_ms`, `memory_bytes`, `disk_bytes` and
  `process_count` limits plus an `unsupported` policy (`reject` default, or
  `report`). Every limit is checked against the host matrix before execution;
  limits the host cannot genuinely enforce are rejected with
  `unsupported_capability` (exit 5, diagnostic `unsupported_budget`, zero engine
  calls) or explicitly reported as unenforced. Wall time, model turns and tool
  calls are enforced on every OS (exceeding them yields `timeout` or `cancelled`
  with diagnostic `budget_exceeded`); CPU time (linux/darwin/windows) and peak
  memory (linux/darwin) are measured for the runner process but never
  enforced; disk and process count are unsupported. Terminal envelopes carry a
  `budget` report (limits, used, remaining, exceeded, termination). New
  `waza runner budgets`, `GET /api/v1/runner/budgets`, the
  `waza.execution-budget-capabilities` 1.0 schema and a Lab **Execution
  budgets** view. Migration: both fields are optional 1.0 additions; requests
  without budgets are unchanged, older runners reject `budgets` (fail closed),
  and budgets are excluded from logical identity. See
  [execution budgets](docs/EXECUTION_BUDGETS.md).

### Changed

- **Copilot runtime dependencies** — Go SDK to `1.0.34` and bundled CLI to `1.0.112`;
  projection accounting excludes SDK fields omitted
  from serialized JSON while preserving the node limit. Native Linux
  race/atomic validation now uses five shards, keeping its 30-minute
  per-shard deadline, for the larger bundled runtime.
- Dashboard CI enforces a Playwright wall-time budget for the `Test dashboard`
  step: a 0.42 s per executed test median target with a 1.25× per-run ceiling,
  retry-disabled on two workers. The dashboard compiles Ajv validators on first
  use and renders a preloaded direct-load route without the Suspense reveal
  delay, which cut the CI step from about 423 s to about 260 s (#974).

### Fixed

- Pairwise prompt grading now compares each skills-enabled output with its
  matching successful baseline output instead of grading without baseline
  evidence. Relative judgments determine baseline impact and its exit status;
  additive `skill_impact.pairwise_summary` records wins, ties, losses and
  position-inconsistent comparisons. Offline saved-result pairwise regrading
  is rejected because it cannot reconstruct both execution phases (#1081).
- Output-only evaluations may explicitly disable workspace capture after
  validation proves no selected consumer requires workspace evidence. Run,
  trigger and optimizer paths apply the admission checks, and cache entries
  distinguish capture modes; capture remains enabled by default (#1061).
- Dashboard trial diagnostics now expose allowlisted infrastructure failure
  codes and applicable capture limits without displaying raw session,
  responder or user-input errors. Normal artifacts retain their recorded
  diagnostics; closed release-artifacts 1.0 exports omit the additive field
  rather than silently changing that contract (#1060).
- Frozen judge evidence preserves explicitly declared fixture literals through
  capture and regrading using the opt-in judge-evidence 1.1 profile. Undeclared
  sensitive values remain subject to redaction, and fixture declarations are
  withheld from public evidence and grader projections (#1065).
- Strict offline snapshot replay now checks tool-event order and reconciles
  passed status only against explicitly recorded final validations and failed
  checkpoints; missing historical evidence remains unassessed (#1030).
- `waza compare --format json` no longer fails when the compared files have
  different task sets. Unavailable task scores, pass rates and deltas are now
  `null` instead of non-finite or fabricated zero values, deltas are computed
  only when both operands exist, and the additive per-task `availability`
  array reports `task_missing` or `stats_missing`. Results declaring schema
  1.0 report `null` tool metrics with `tool_metrics_availability` rather than
  measured zero calls. Fully observed comparisons keep their previous shape
  (#1029).

- Result cache keys now include the bytes of consumed inputs: every file in
  the configured skill directories (following symlinks; skipping `.git`, the
  run's cache, transcript and snapshot locations, and the generated
  `--output` files, JUnit reporter files, `--output-dir` run directories and
  session logs), the selected skill or agent definition with its directory and
  absolute path, instruction files, and `inputs.context.fixture` contents. Editing a skill, instruction file or
  context fixture without renaming it no longer returns a stale cached result,
  and an unreadable consumed input runs the task uncached. Existing cache
  entries miss once after upgrading, because earlier keys did not record
  consumed inputs such as eval-level instruction files (#1025).

- The Lab checkpoint result reader re-encodes retained runner-unit reports in
  1.0 results like the native canonical writer, so reordered properties,
  noncanonical escapes and unknown fields are rejected and canonical reports are
  verified instead of labeled unverified; reports with evidence the browser
  cannot re-encode stay unverified (#964).
- Re-dispatching a release no longer moves an existing `release/vX.Y.Z`
  registry-sync branch. The extension release job never pushes to an existing
  branch: it reuses one whose tip is the same sync of the validated commit
  (same parent and tree) and fails clearly, leaving it unchanged, when the
  branch points elsewhere (#937).
- `waza run --baseline` now runs the baseline pass with skills explicitly
  disabled (the existing `skill_directories: [none]` override), so task-level
  `skill_directories`, ambient skill discovery and ambient agent definitions no
  longer leak into the skills-disabled phase. Evals that configure skills only
  at the task level now run the baseline comparison instead of skipping it. The
  skills-enabled phase and the original configuration are unchanged (#1024).
- Independent inline prompt graders now receive task input and candidate output
  after a successful eval run. Judges that return no pass/fail verdict report
  that state instead of claiming all prompts passed. Task-level prompt
  graders bypass cached outcomes so stale pre-fix results cannot hide a rerun
  (#1071).

### Migration and verification limits

- New provenance, inventory, telemetry, budget, isolation and adapter contracts
  are additive; their document versions are independent of the CLI version.
  Older runners reject budget-bearing requests; telemetry is derived post-run,
  not live hot-path emission. CPU/peak-memory measurement is not enforcement;
  disk/process-count budgets and Windows peak-memory accounting are unsupported.
- Native sandbox/provider work (#544/#545) is not in v0.42.0. Host probes do not
  establish filesystem, secret or subprocess confinement; off-host network
  proof does not cover loopback. Waza does not enforce a sandbox itself.
- Keyless execution signing is opt-in and optional, not a release requirement;
  local Ed25519 remains the default. It needs a verifier-supplied trusted root
  plus exact OIDC issuer and workflow identity policy. Managed-KMS signing is
  unavailable. Certificate-transparency SCT and revocation checks, Lab/API
  keyless verification, GHES/custom OIDC issuers and live public-good
  acceptance testing are not included. GitHub build attestations do not sign
  execution outcomes. Inventory publication is restricted to the qualified tag-release path; old published images remain
  unqualified until republished and verified. External schedulers retain
  queueing, placement, retries and provenance-hook trust responsibilities.
  The assurance package is guidance, not deployment approval.

## [0.41.0] - 2026-11-13

The [standalone release](https://github.com/microsoft/waza/releases/tag/v0.41.0)
and separately versioned
[azd extension](https://github.com/microsoft/waza/releases/tag/azd-ext-microsoft-azd-waza_0.41.0)
are published from the `v0.41.0` tag. See the
[release article](site/src/content/docs/releases/v0-41-0.mdx) and
[download reference](site/src/content/docs/reference/releases.mdx).
This entry covers the v0.41.0 scope through the release preparation snapshot
`efb2d2b61821d556c654075ca02f77b5f37764f1`, compared with published v0.40.1
(`e0c251df896bee4e0f9b38a693a6105bf7eadd19`). Entries previously listed under
Unreleased are folded in here. The published baseline is not an ancestor of
`main`; the three demonstrated hotfix regressions are restored (#953), and no
blanket parity with every historical hotfix is asserted.
Both historical v0.40.1 tags retain `0.39.1` in `version.txt` and
`extension.yaml`; the [release reference](site/src/content/docs/reference/releases.mdx)
explains the tag-injected binary version. These immutable tags anchor source
comparison, not a new binary-provenance verification. The v0.41.0 tag carries
its exact target metadata (`0.41.0`); old tags are not rewritten. Registry
availability follows the separate registry-sync pull request. The
post-publication released-consumer
completion requirement was verified and closed in [#902](https://github.com/microsoft/waza/issues/902).

### Added

- **Checkpoint resume availability (#765, [#976](https://github.com/microsoft/waza/pull/976))** -
  `waza runner checkpoint availability CHECKPOINT_SHA256`, protected
  `POST /api/v1/checkpoints/{digest}/availability` and the Lab **Check resume
  availability** action report, without executing or reserving work, whether a
  checkpoint can be resumed: boundary, creation time, compatibility, resume
  action and a stable code with actionable guidance otherwise. New independent
  `waza.runner-checkpoint-availability` 1.0 schema; checkpoint 1.0 and result
  1.0/1.1 are unchanged. Not resumable: partial in-unit work, before-unit
  checkpoints after dispatch, and checkpoints from another build revision.
  See [troubleshooting](docs/EXECUTION_CHECKPOINTS.md#resume-availability-and-troubleshooting).
- **Execution lifecycle semantics (#767, [#979](https://github.com/microsoft/waza/pull/979))** -
  Submission owners record a bounded, chained lifecycle journal (started,
  heartbeat, cancel requested/acknowledged, forced, finished). Every
  `waza.execution-lineage` attempt now carries a required derived `lifecycle`:
  state (running, cancelling, orphaned, cancelled, timed_out, ...),
  cancellation, deadline, partial completion, advisory retry eligibility and
  allowed actions. Stale dispatched attempts are reported as `orphaned`
  (`--stale-after` / `stale_after_ms`), and the Lab lineage view shows a
  lifecycle table. New `waza.execution-lifecycle-event` 1.0 schema. Migration:
  attempts recorded earlier have no journal and report `observation:
  "unobserved"`; no records are rewritten and Waza owns no retry policy. See
  [execution lifecycle](docs/EXECUTION_LIFECYCLE.md).
- **Public submission and attempt lineage (#764, [#970](https://github.com/microsoft/waza/pull/970), [#973](https://github.com/microsoft/waza/pull/973))** -
  `waza runner submit` and protected `POST /api/v1/submissions` call the
  attempt core: distinct submissions always reserve a new execution ID (duplicates
  never overwrite), retry/branch parents are recorded, and reuse makes zero
  engine calls. `waza runner lineage` and loopback `GET /api/v1/lineage` emit
  `waza.execution-lineage` 1.0 with parent-ordered attempts, reuse decisions and
  concurrent-writer diagnostics; the Lab **Runner contract** view renders the
  same lineage read-only. No migration: historical results gain no
  synthesized attempts. See [public submission and lineage](docs/EXECUTION_ATTEMPTS.md#public-submission-and-lineage).
- **Execution evidence states and lineage in aggregates (#768, [#958](https://github.com/microsoft/waza/pull/958), [#972](https://github.com/microsoft/waza/pull/972))** -
  `waza aggregate`, `POST /api/v1/aggregates` and the Lab aggregate panel now
  show each member's verified execution `parent` (retry/branch) and declared
  evidence `lineage` (retry/resume/cache/aggregation) as optional aggregate 1.0
  fields. Originals and retries stay separate members with their own outcomes;
  nothing is overwritten and no winner is chosen. The Lab adds a legend for all
  five evidence states and marks redacted, incomplete and conflicting categories.
  Degraded or forged evidence never aggregates as present or totals usage. See
  [evidence states](docs/EVIDENCE-STATES.md) and the
  [evidence review guide](site/src/content/docs/guides/evidence-review.mdx).

- **Optimizer adapter contract (#790, [#975](https://github.com/microsoft/waza/pull/975))** - Add
  `waza optimize capabilities` and `waza optimize run`. An optimizer adapter
  proposes skill-directory or context-overlay candidates, and the existing
  runner and graders evaluate them against a pinned suite with exact
  optimization and held-out qualification splits. Contract 1.0 JSON Schemas
  cover capabilities, adapter requests and responses, and `report.json`.
  Adapters receive only optimization feedback. Iterations, evaluations and the
  deadline are bounded, and spend is `measured` or `unavailable` with no hard
  cap claimed. Failures name explicit categories. Ships offline `fake`, external
  `command` (env allowlist, strict JSON) and paid `copilot-reflect` adapters,
  plus the offline `examples/optimizer` walkthrough. Existing runs are unchanged.
  See [Optimizer Adapters](site/src/content/docs/guides/optimizer-adapters.mdx).

- **Standalone manifest aggregation (#766, [#960](https://github.com/microsoft/waza/pull/960), [#969](https://github.com/microsoft/waza/pull/969))** -
  Aggregate explicit public completed manifest/evidence references without
  agents, credential helpers or private worker ownership. Aggregate schema 1.0
  retains separate member/manifest/execution-record populations, repeated
  executions, compatible views, original failed/cancelled outcomes and explicit
  omissions/conflicts. Local CLI/API/Lab composition and canonical JSON exports
  distinguish admission completeness from pass/attestation and withhold partial
  or cached historical usage. No automatic migration invents execution records,
  evidence or billing. See [ordering, compatibility and migration](docs/MANIFEST_AGGREGATION.md).

- **Checkpoint embedding API (#765, [#959](https://github.com/microsoft/waza/pull/959), [#961](https://github.com/microsoft/waza/pull/961))** - Recover immutable
  before-unit/finalized-unit checkpoints and compatibility-checked restore atop
  the attempt core. Finalized restore reuses the original terminal; before-unit
  restore rejects a recorded dispatch even without completion, preventing
  uncertain execution from silently rerunning. Source commands `runner checkpoint
  create` and `runner checkpoint resume` emit capture-approved results. Protected
  HTTP operations and the source Lab preserve original outcomes, unavailable
  progress, and exact JSON exports without raw source inspection. Linux clean-CLI
  boundary-kill/fresh-process controls cover offline mock work; native-platform
  checkpoint acceptance beyond those controls is not claimed. See
  [checkpoint contracts and migration limits](docs/EXECUTION_CHECKPOINTS.md).

- **Logical execution-attempt embedding API (#764, [#942](https://github.com/microsoft/waza/pull/942))** - Recover
  strict attempt/completion/submission sidecars, exclusive retained creators,
  append-only parent and duplicate decisions, and original-source verified reuse.
  New submissions bind exact reservation bytes into their immutable manifest,
  including concurrent executions with identical terminal output. Reuse makes
  no new engine calls and preserves original failures and native ordinals.
  Public CLI/API/Lab submission and lineage build on this core (#970, #973). See [contracts and migration limits](docs/EXECUTION_ATTEMPTS.md).

- **Immutable artifact publication ([#930](https://github.com/microsoft/waza/pull/930))** - Add manifest schema
  `1.0` and `artifact create/upload/finalize/inspect` with conditional local and
  Azure object creation, canonical content addressing, current-byte verification,
  and explicit missing/corrupt/conflicting publication diagnostics (#763).
  Native API and Lab discover persisted declaration pointers separately from
  mutable results. Finalization is manifest-digest scoped; attempt ownership
  remains separate. Verification covers bytes and declared context, not execution
  attestation. Legacy result formats and mutable uploads are unchanged; adoption
  is opt-in and historical evidence is never synthesized. Local staging is
  retained; no whole-publication transaction, crash durability, replication or
  hostile-storage authenticity is claimed. See [migration and recovery](docs/IMMUTABLE_ARTIFACTS.md).

- **Native question callbacks** - Scenario evals can set `config.native_user_input: true` to give the agent the Copilot SDK `ask_user` tool (#818). Questions are answered by task `user_input_responses` (ordered `answer` entries with an optional `question` regex) and then by the task's adaptive responder; anything unexpected fails the run instead of getting a default answer. Results from current source use schema `1.9` and record each question in `runs[].user_input_requests`. Evals without the flag are unchanged.

- **Durable execution operations guide** - A documentation-site guide connects
  submission, immutable artifacts, checkpoints, lineage/lifecycle, retry or
  resume, aggregation and evidence review into one operational path, with a
  symptom-to-guide troubleshooting table
  ([#982](https://github.com/microsoft/waza/pull/982), roadmap #755). See
  [Durable execution operations](site/src/content/docs/guides/durable-execution.mdx).

### Changed

- **Publisher and PR completeness gates** - Every production publisher is gated on
  exact-source validation, and native Windows Go CI runs the Windows-specific
  release dashboard checker tests uncached with race detection (#899,
  [#966](https://github.com/microsoft/waza/pull/966)). Release validation builds
  the dashboard once per source/run and consumers install the digest-verified
  same-run artifact (#904, #944, #962). Ordinary pull requests now publish a
  required `completeness / PR completeness` check backed by source-bound
  receipts from Go, dashboard, site/examples, Docker, assurance, tools and
  runtime suites run through the plan-selected caller (Docker also keeps a
  standalone PR trigger, whose removal is deferred to #981) (#900,
  [#977](https://github.com/microsoft/waza/pull/977),
  [#978](https://github.com/microsoft/waza/pull/978),
  [#980](https://github.com/microsoft/waza/pull/980)). Attempt-aware CI
  evidence, docs-media separation, auxiliary receipts and PR plan/admission
  boundaries are also merged (#929, #839, #935, #945).
- **CI performance evidence** - CI trends publish a versioned, non-blocking
  latency and runner-consumption budget policy that never changes the exit
  code (#903, [#971](https://github.com/microsoft/waza/pull/971)); native shard
  placement timings are refreshed from current main runs
  ([#968](https://github.com/microsoft/waza/pull/968)). Measured cold/warm
  evidence is recorded on #903 and #904; no release-wide speedup is claimed
  here. Dashboard Playwright runs with exactly two workers in CI (#822).
- **Dashboard and runner behavior** - Cache unchanged dashboard results,
  scale trend charts for large histories, parallelize transport admission
  actions, retain intent suppression across partial results, and diagnose
  native Windows stdout timing (#841, #856, #844, #954, #936). The timing
  instrumentation is diagnostic; recurring Windows process-start timeouts
  remain under investigation (#965). Gated provider-only diagnostic storage
  is added (#957).
- **Local dashboard projections** - Cache run-list and summary projections per
  successfully loaded local snapshot, retaining defensive copies and refresh
  behavior ([#858](https://github.com/microsoft/waza/pull/858)).
- **Dashboard JSON encoding** - Use native JSON encoding for run summaries and
  details while preserving absent versus explicitly empty recorded skills
  ([#857](https://github.com/microsoft/waza/pull/857)).
- **Native capture readers** - Reduce repeated source-buffer conversions and
  reconstruction work in native capture readers while retaining validation and
  ownership boundaries ([#833](https://github.com/microsoft/waza/pull/833)).
- **Local dashboard builds** - Reuse locked dashboard dependencies when manifests
  are unchanged; `make web-deps-force` explicitly restores dependencies
  ([#837](https://github.com/microsoft/waza/pull/837)).
- **Other bounded optimizations** - Reuse case-local assurance evidence
  resolution, defer token initialization for metadata-only skill parsing,
  compile grader-owned tool regexes once, lazy-load dashboard routes, defer
  validation schema compilation, cache staged resource directories, and reduce
  model-attribution event allocations
  ([#855](https://github.com/microsoft/waza/pull/855),
  [#831](https://github.com/microsoft/waza/issues/831),
  [#848](https://github.com/microsoft/waza/issues/848),
  [#827](https://github.com/microsoft/waza/pull/827),
  [#860](https://github.com/microsoft/waza/pull/860),
  [#861](https://github.com/microsoft/waza/pull/861),
  [#863](https://github.com/microsoft/waza/pull/863)). No release-wide measured
  performance target is claimed.
- **CI and release admission** - Consolidate Go validation, harden offline
  runtime guards and shard inventories, require exact-source release evidence,
  and add rooted asset-handoff and completeness foundation controls
  ([#889](https://github.com/microsoft/waza/pull/889),
  [#901](https://github.com/microsoft/waza/issues/901),
  [#834](https://github.com/microsoft/waza/pull/834),
  [#910](https://github.com/microsoft/waza/pull/910),
  [#933](https://github.com/microsoft/waza/pull/933),
  [#934](https://github.com/microsoft/waza/pull/934),
  [#829](https://github.com/microsoft/waza/pull/829)). Foundation controls are
  not completion of the remaining asset/completeness integration.
- **Dependencies** - Update dashboard React Query to `5.105.3`, Lucide to
  `1.68.0`, Vite React plugin to `6.2.1`, ESLint to `10.14.0`, Tailwind CSS to
  `4.3.5`, site Starlight to `0.42.8` and Astro to `7.4.5`, Azure SDK modules
  (#917, #919), azd CLI module `1.37.2`, goldmark `1.8.7`, and retain
  the provenance v4 publication contract
  ([#916](https://github.com/microsoft/waza/pull/916),
  [#923](https://github.com/microsoft/waza/pull/923),
  [#920](https://github.com/microsoft/waza/pull/920),
  [#922](https://github.com/microsoft/waza/pull/922),
  [#921](https://github.com/microsoft/waza/pull/921),
  [#918](https://github.com/microsoft/waza/pull/918),
  [#915](https://github.com/microsoft/waza/pull/915),
  [#913](https://github.com/microsoft/waza/pull/913),
  [#914](https://github.com/microsoft/waza/pull/914),
  [#912](https://github.com/microsoft/waza/pull/912)).
- **Documentation and registry** - Record already-published v0.40.x availability,
  synchronize the v0.40.1 registry, retain performance-sensitive engineering
  guidance, and remove the unsupported `serve --stdio` example
  ([#883](https://github.com/microsoft/waza/pull/883),
  [#888](https://github.com/microsoft/waza/pull/888),
  [#908](https://github.com/microsoft/waza/pull/908),
  [#907](https://github.com/microsoft/waza/pull/907),
  [#932](https://github.com/microsoft/waza/pull/932)), and repair the CI/CD
  guide's UTF-8 punctuation ([#967](https://github.com/microsoft/waza/pull/967)),
  and add a reproducible release-media capture spec (`npm run release:media`
  in `web/`, [#983](https://github.com/microsoft/waza/pull/983)).
  These are not new
  v0.41.0 artifact availability.

### Fixed

- **Restored published contracts** - Restore the three demonstrated v0.40.1
  regressions in strict token-budget exits, lifecycle-hook inputs/cache identity,
  and relative adversarial artifact directories (#953). This is not a blanket
  assertion of parity for every historical hotfix.
- **Release fixture cleanup** - Fail explicitly on termination failure while
  continuing fixture-asset restoration (#955); native hidden-checker execution
  remains a separate evidence requirement.
- **Reusable evaluation workflows** - Replace removed Python CLI invocations
  with pinned standalone Go CLI installation and validate complete saved results
  before accepting evaluation outcomes
  ([#909](https://github.com/microsoft/waza/pull/909)).
- **Operational grader errors** - Keep operational grader errors distinct from
  ordinary assertion failures ([#925](https://github.com/microsoft/waza/pull/925)).
- **Workspace capture** - Bound workspace capture and retain explicit
  diagnostics for unavailable or incomplete captured evidence
  ([#845](https://github.com/microsoft/waza/pull/845), issue #830).
- Write configured reports after completed grading failures while retaining the
  grading error and any report write error (#892, #941).

- **Cancellation force-stop join** - When a canceled send or disconnect finishes
  during forced cleanup, join the force-stop callback within the remaining
  post-force grace instead of prematurely retiring its client. A callback that
  remains blocked still retires the client at the existing deadline, without
  labeling a completed session abandoned. This is post-v0.40.0 source behavior,
  not included in the published v0.40.0 artifacts.

- **Trial timeout recovery and result persistence** - Preserve completed results
  and partial recovery snapshots after trial timeout, with bounded cancellation
  and cleanup, shared-client replacement, observed-usage handling and owned-handle
  output permissions ([#870](https://github.com/microsoft/waza/pull/870)).
  This is post-v0.40.0 source behavior, not included in the published v0.40.0 artifacts.
  The documented process-lifetime and trusted-output-directory limitations remain.

### Moved to v0.42.0

These open items are not part of v0.41.0: rebalance native Go CI shards by
measured test cost (#825; #968 only refreshes placement timings), reuse Go
caches in container builds (#835; PR #836 is unmerged), restore the dashboard
Playwright wall-time budget (#974), and PR completeness gate follow-ups (#981).

## [0.40.1] - 2026-11-06

The [standalone release](https://github.com/microsoft/waza/releases/tag/v0.40.1)
and separately versioned
[azd extension](https://github.com/microsoft/waza/releases/tag/azd-ext-microsoft-azd-waza_0.40.1)
are published. See the [release article](site/src/content/docs/releases/v0-40-1.mdx)
and [download reference](site/src/content/docs/reference/releases.mdx).

### Fixed

- **Selected-task coverage** - `waza coverage` counts selected task files or CSV
  rows through the execution task loader; equivalent glob and explicit selectors
  agree, and an empty selection reports zero tasks with Partial coverage
  ([#897](https://github.com/microsoft/waza/pull/897)).
- **Strict token-budget exit** - `waza tokens check --strict` returns exit 1 for
  exceeded budgets while advisory exceedance remains exit 0 and invalid input
  remains exit 2 ([#896](https://github.com/microsoft/waza/pull/896)).
- **Tag grouping** - `config.group_by: tags` resolves each task's complete
  ordered tag set into the existing group field; tagged runs produce CLI and
  JSON group statistics and untagged tasks remain ungrouped
  ([#891](https://github.com/microsoft/waza/pull/891)).
- **Lifecycle hook inputs** - Hook commands render top-level eval `inputs`,
  reject rendered-empty commands and invalidate legacy task caches when hook
  configuration or inputs change
  ([#890](https://github.com/microsoft/waza/pull/890)).
- **Same-second multi-model runs** - Sequential models receive distinct
  nanosecond-resolution run IDs; historical duplicate IDs now produce a
  diagnostic naming both artifacts instead of hiding one result
  ([#886](https://github.com/microsoft/waza/pull/886)).
- **Adversarial artifact directories** - Bare relative, `./` relative and
  absolute `--artifacts-dir` paths execute the same selected pack
  ([#887](https://github.com/microsoft/waza/pull/887)).
- **First-event watchdog** - A healthy first Copilot event disarms the watchdog
  without canceling the active request; the no-event timeout still cancels and
  reports its distinct diagnostic
  ([#884](https://github.com/microsoft/waza/pull/884)).
- **JavaScript `code` grader input** - The JavaScript wrapper reads grading
  context directly from file descriptor 0, avoiding intermittent `EAGAIN`
  failures for large contexts on Linux and macOS. Assertions, results and the
  Python wrapper are unchanged
  ([#882](https://github.com/microsoft/waza/pull/882)).

**Full comparison:** [v0.40.0...v0.40.1](https://github.com/microsoft/waza/compare/v0.40.0...v0.40.1).

## [0.40.0] - 2026-11-04

The [standalone release](https://github.com/microsoft/waza/releases/tag/v0.40.0)
is published. Extension artifacts and registry synchronization are independent;
see [release availability](site/src/content/docs/reference/releases.mdx).
The exact-unit runner controls do not fix the broader legacy multi-trial timeout
issue [#865](https://github.com/microsoft/waza/issues/865). The later timeout/persistence
fix [#870](https://github.com/microsoft/waza/pull/870) is post-v0.40.0 source behavior,
not included in the published v0.40.0 artifacts.

### Added

- **Opt-in exact Copilot/text runner** - Add negotiated `inline.copilot-text` execution through the owned production SDK engine for one declared shard/task/trial/attempt (#758). Requires explicit model and paid consent; tools and skills are disabled and general native file/tool/skill workflows remain unsupported. Paid HTTP execution additionally requires a loopback peer, localhost/loopback Host and same-origin browser requests; remote mock and offline routes retain their previous behavior. Admitted eval metrics are identity-bound, uncomputed metadata, not aggregate values or threshold decisions. Cancellation and effective execution/shutdown deadlines interrupt the private transport; lifecycle and incomplete-usage diagnostics cannot become success, and isolated sessions never resume with unrestricted defaults solely to retrieve usage. CLI/API, terminal schema and Lab distinguish `copilot` from `mock`. Existing mock requests, identity algorithm, local adapters and result formats are unchanged; older servers reject the new capability before execution. SDK-fake conformance is not live-provider or native-platform evidence. See [invocation and migration](site/src/content/docs/guides/runner-contract.mdx#opt-in-production-copilot-text-execution).

- **Selected AgentV assertion interoperability** - Add offline, version-pinned `waza interop import/export` for one explicitly selected case-sensitive `contains` assertion and its single-check native grader mapping (#789). Retained upstream fixture/oracle controls verify binary decisions and scores; unsupported selected semantics fail explicitly and excluded task/suite semantics are reported. This is not whole-task/suite support: AgentEvals-spec, Harbor, ASSERT and full evidence/provenance round trips remain unsupported, and #789 remains open. See the [assertion guide](site/src/content/docs/guides/external-interoperability.mdx).

- **Runner container references** - Keep the default scratch `reference` target mock/text-only and add an explicit digest-pinned Debian/glibc `native-reference` target for the exact-unit native Copilot text profile (#762). The real bundled CLI is exercised against an in-container synthetic provider with runtime networking disabled, alongside positive discovery/hook controls, restriction checks, exact selection, timeout, cancellation and process cleanup. Docker CI requires native Linux AMD64; local ARM64 or emulated runs are not equivalent. Local image IDs are not registry pins. The [published image record](site/src/content/docs/guides/runner-container.mdx#published-image-and-acceptance-evidence) identifies the immutable image digest, source, platform and successful publisher/verifier: anonymous pull, signed provenance/finalization and mock plus bundled-native synthetic-provider production controls passed (1/1 test, 0 skipped). Infrastructure-owner review was waived for this one publication, not performed. This is not live-provider reliability or model-quality evidence. No scheduler or Lab change is introduced. See the [quickstart](site/src/content/docs/guides/runner-container.mdx) and [maintainer update policy](examples/runner/container/MAINTAINERS.md).

- **Bounded local compatibility** - Add offline `runner adapt` and opt-in `run --runner-compat` for one literal mock/text task, trial and attempt (#761). Both use the byte-preserving adapter; local execution uses the shared runner service, current `EvaluationOutcome` writer schema 1.8 and local 0/1/2 exits. Ordinary `run`, historical schemas and artifact commands remain available; none are deprecated. Unsupported mappings, flags, ambient configuration, fixtures and adjacent trigger work fail explicitly. Remove `--runner-compat` to retain native/local behavior, or explicitly choose terminal JSON with `runner run`. No Lab change is required because no new result evidence/status is introduced. See the [compatibility and migration table](site/src/content/docs/guides/runner-compatibility.mdx).

- **Runner negotiation 1.0** - Add offline JSON stdin/stdout `runner capabilities` and `runner negotiate`, matching HTTP APIs, strict request/response schemas, conformance fixtures and live Lab incompatibility diagnostics (#757). Compatibility alone never starts work.
- **Exact captured mock/text work units** - Add `runner validate` / `runner run` and HTTP equivalents with fail-closed shard/task/trial/attempt admission, one fresh engine call, no task scanning, cache or automatic retries, and live Lab selection validation (#758). Each explicit repeat executes again, not deduplication. Opt-in Copilot/text is described above; general native file/tool/skill workflows remain unavailable. Existing local commands and artifacts are unchanged; no forms are deprecated. See the [contract and migration guide](site/src/content/docs/guides/runner-contract.mdx).
- **Input-derived runner identities** - Admitted validation/execution receipts now carry `identity` with version `sha256-waza-c14n-v1`, canonical input digest and run/shard/task/trial/attempt lineage through CLI JSON, HTTP, Lab and validation export (#759). Independent frozen source and producer vectors define the stability boundary. Invalid/unadmitted work has no identity; later execution failures retain it without implying execution success. Historical local results and receipts without identities are unchanged and are not backfilled. The unshipped `sha256-json-v1` draft is not compatible; compare version and ID together. See [normalization, conformance and migration](site/src/content/docs/guides/runner-identities.mdx).
- **Runner terminal envelope** - `runner run` and HTTP `/runner/run` now emit one schema-validated `waza.runner-terminal` envelope, with success/evaluation/infrastructure/cancellation/timeout/unsupported/invalid exits 0–6, actual admitted identity and bounded observed verdicts (#760). This replaces only the earlier unshipped run receipt, not offline negotiation/validation or local result artifacts. Lab's explicit mock-run action shows and exports the real response; edits and errors clear stale success. Short/failed output never retries, and SIGKILL/host loss cannot guarantee delivery. See [outcomes, failure boundaries and migration](site/src/content/docs/guides/runner-terminal.mdx).
- **Task-level MCP mocks** - Task YAML accepts `mcp_mocks`. A task entry replaces the same-named eval-level mock for that task only, a new name adds a mock, and other eval-level mocks still apply. Run, preflight, `waza check` and result cache keys use each task's effective mocks. Mock fixtures are read only for enabled tasks selected by the run, and an eval-level mock's fixtures only when one of those tasks or configured trigger tests uses it. A task file that already contained an `mcp_mocks` key, previously ignored with an unknown-field warning, now applies it; an empty task list is rejected. `before_run` hooks now run before tasks are loaded for MCP admission and before the engine starts, still once per run (once per pass with `--baseline`), so they can generate task inputs. Admission retains trigger-only dependencies after initialization and each pass's setup. Ctrl+C during `before_run`, MCP admission or engine initialization now stops the run promptly, and `after_run` still runs once (bounded to one minute after an interrupt).
- **Lab conversation viewer** - The opt-in Lab inspector shows recorded user and agent messages in saved order without mixing in tool events or inventing message provenance (#753). It displays the first repetition; missing messages remain unavailable.
- **Program-grader context** - `WAZA_GRADING_CONTEXT` points program graders to a private temporary JSON file containing recorded run evidence, including tool and mocked-command observations (#799). Stdin and `WAZA_WORKSPACE_DIR` are unchanged; unavailable evidence remains null, and write or cleanup failures fail grading. See the [program grader](docs/graders/program.md) for privacy and same-user trust boundaries.
- **Host lifecycle evidence** - New results use schema `1.8` and can record model-turn boundaries and host shell observations in `runs[].host_lifecycle` (#816). Only structured native events are projected; missing observations are not inferred, and historical results remain readable.

### Changed

- **Copilot runtime dependencies** - Update the Go SDK to `1.0.28` and bundled CLI to `1.0.105` (#751, #820). Published standalone `v0.39.1` bundled SDK `1.0.21` and CLI `1.0.85`.
- **Release validation** - Harden offline release gates to require complete fresh mock outcomes, reject forbidden runtime launches and verify all native test shards (#800).
- **Frontend dependencies** - Update the dashboard's `fast-uri` and site's `postcss-selector-parser` transitive dependencies (#780).

### Fixed

- **MCP mock sequences across turns** - Finite MCP mock sequences now continue across initial, scripted follow-up, and responder-driven turns in one task attempt, even when the native runtime restarts the mock server. Each task, trial, and retry still starts fresh, and existing first-match and exhaustion behavior is unchanged. Existing eval YAML needs no new field or flag. Cleanup refuses detected replacements and fails the run if attempt-owned state cannot be removed.
- **MCP mock cache invalidation** - MCP-backed task cache keys now include the resolved mock configuration, so changed inline or fixture responses run again. Tasks without MCP mocks keep their existing cache keys. A cached outcome that records a mocked MCP server the task no longer mocks is re-run instead of reused.
- **Lab conversations** - Conversation views omit messages without non-whitespace text while retaining the original events in Trajectory (#801).
- **Responder turns** - Successful responder decisions terminate classification rather than triggering a duplicate decision (#749). Execution errors without a responder decision remain visible instead of becoming successful turns (#796).
- **ADC SDK and task diagnostics** - Honor configured HTTP retry limits, initialize Apps consistently and interrupt blocked port-forward I/O on cancellation. Unsupported task `inputs.environment` is reported without exposing values instead of silently ignored (#842); per-task environment support is not added.

**Full comparison:** [v0.39.1...v0.40.0](https://github.com/microsoft/waza/compare/v0.39.1...v0.40.0).

## [0.39.1] - 2026-10-26

### Fixed

- **Single-skill dev targets** - `waza dev` accepts workspace skill names, directories, and existing `SKILL.md` files consistently in iterative, Copilot-report, and trigger-scaffolding modes, including Windows paths. Bare names retain workspace precedence; explicit paths never fall back to another skill. Batch names and `--all` are unchanged ([#747](https://github.com/microsoft/waza/pull/747), fixes [#746](https://github.com/microsoft/waza/issues/746)).

### Changed

- **Documentation assistant** - Add Ask Waza, guarded public-chat configuration, authenticated local-preview tooling, and optional Turnstile integration. Availability follows the deployed site's configuration ([#730](https://github.com/microsoft/waza/pull/730), [#731](https://github.com/microsoft/waza/pull/731), [#732](https://github.com/microsoft/waza/pull/732), [#733](https://github.com/microsoft/waza/pull/733)).
- **Documentation** - Update skill-target examples and publish v0.39.0 and Dashboard Lab release articles ([#747](https://github.com/microsoft/waza/pull/747), [#726](https://github.com/microsoft/waza/pull/726)).
- **Dashboard build dependencies** - Update Vite from 8.3.1 to 8.3.5 and coordinated locked build-tool dependencies ([#729](https://github.com/microsoft/waza/pull/729)).

**Full comparison:** [v0.39.0...v0.39.1](https://github.com/microsoft/waza/compare/v0.39.0...v0.39.1). **Contributors:** @spboyer, Copilot, and Dependabot.

## [0.39.0] - 2026-10-20

### Added

- **Scenario-first eval authoring** — `waza new eval --scenario --template repository|cli|mcp` scaffolds workflows without a required skill. Scenarios require exact eval schema `2.0`, disable ambient skills unless opted in, and bypass result caching; legacy v1 suites retain their behavior ([#670](https://github.com/microsoft/waza/pull/670)).
- **Agent-free preflight and descriptive requirements** — `waza preflight` checks local prerequisites and named grader references without starting agents or services. Tasks can describe outcome, boundary, recovery, and quality requirements; metadata does not add assertions or prove satisfaction ([#671](https://github.com/microsoft/waza/pull/671)).
- **Deterministic dependency recovery** — Finite MCP/CLI fault sequences, recovery examples, configured dependency modes, and captured CLI attempts support testing agent decisions against controlled failures, not real-service reliability or host isolation ([#720](https://github.com/microsoft/waza/pull/720)).
- **Recorded reliability** — Trial counts, Wilson 95% task/suite pass-rate intervals, and the suite `pass^k` curve are preserved and displayed separately from weighted scores. Retry-enabled trial statistics describe reliability with retries ([#688](https://github.com/microsoft/waza/pull/688)).
- **Portable evidence and scoped requirement observations** — Ordinary run/grade paths expose source attribution, availability, completeness, opt-in selected-file capture, and supported captured-file regrading. Historical absence remains unassessed; metadata does not verify external state ([#672](https://github.com/microsoft/waza/pull/672)).
- **Evidence-backed independent prompt judging** — Final prompt graders can select bounded frozen evidence via `evidence_context`. Fresh separately owned judge sessions receive per-grader selections; persisted bundles support saved-result regrading. Explicit credentials and model calls are required; this is not OS sandboxing ([#704](https://github.com/microsoft/waza/pull/704)).
- **Experimental Dashboard Lab** — `waza serve --lab` opens saved-result charts, filtering, history, task evidence, descriptive comparisons, and reports without replacing the classic dashboard. Recorded evidence includes reliability, provenance, requirement observations, and prompt-judging metadata ([#652](https://github.com/microsoft/waza/pull/652), [#723](https://github.com/microsoft/waza/pull/723)).
- **Controlled release policies** — Source-bound planning, paired collection, strict assessment, decision views, and exports keep release dimensions separate. The default collector is offline/mock; historical results are not adopted as strict paired evidence ([#668](https://github.com/microsoft/waza/pull/668)).
- **Opt-in native release comparisons** — Explicit `native-copilot` planning/collection supports fixed named models, single turns, native text checks, retained attempts/lifecycle/output/usage, and dashboard exports. Durable creation supports Linux/macOS only; skills, client tools, native assurance, runtime-version evidence, and provider currency are unsupported or unavailable as documented. Collection can incur usage; observed budgets are not atomic spending caps ([#724](https://github.com/microsoft/waza/pull/724)).
- **Bounded grader assurance** — `waza assure` checks supported native graders against fixed reference cases; separate `waza assure calibrate` requires explicit paid-call acknowledgment and reviewed inputs. Additional preserved-native and fault/retry components retain separate, non-default API/profile boundaries ([#666](https://github.com/microsoft/waza/pull/666), [#667](https://github.com/microsoft/waza/pull/667), [#703](https://github.com/microsoft/waza/pull/703)).

### Fixed

- **Misleading significance flag** — `is_significant` no longer treats a task's non-negative score interval excluding zero as a significance test; the dashboard badge is removed and older results still load ([#688](https://github.com/microsoft/waza/pull/688)).
- **Skill base directory** — Injected skill context includes the skill's base directory for resolving supporting files ([#673](https://github.com/microsoft/waza/pull/673)).
- **Dashboard table compatibility** — Completed the TanStack React Table v9 migration ([#684](https://github.com/microsoft/waza/pull/684)).
- **Release CI reliability** — Restored historical reader compatibility and reduced parser/materialization overhead without weakening validation boundaries, coverage, limits, or deadlines (issues [#691](https://github.com/microsoft/waza/issues/691), [#692](https://github.com/microsoft/waza/issues/692)).

### Changed

- **Compatibility coverage** — Added an offline compatibility corpus for existing v1 workflows ([#669](https://github.com/microsoft/waza/pull/669)).
- **Dependencies** — Updated Copilot SDK Go from `1.0.15` to `1.0.21`, OpenTelemetry, Azure Blob Storage SDK, Astro/Starlight, React Query, dashboard/build tooling, and related lockfiles ([#712](https://github.com/microsoft/waza/pull/712), [#721](https://github.com/microsoft/waza/pull/721), plus dependency updates in the full comparison).
- **Documentation and contributor tooling** — Expanded workflow prerequisites, compatibility and recovery guidance, evidence limitations, Lab coverage, review conventions, and Squad configuration ([#699](https://github.com/microsoft/waza/pull/699), [#700](https://github.com/microsoft/waza/pull/700), [#725](https://github.com/microsoft/waza/pull/725)).

### Compatibility and operational notes

- New scenario evals require exact `schemaVersion: "2.0"`; older executables reject that major. A present `scenario` must be a nonblank string: remove invalid/null legacy fields or supply the valid scenario contract. Task/results versions evolve separately; new results use `1.7`.
- Selected-file private publication and native durable collection have Linux/macOS limits. Check individual operation documentation for Windows reader, stdout, and unsupported-output behavior.
- Existing default commands do not opt into paid calibration or native collection. Evidence-backed prompt grading invokes a judge model when explicitly configured. Missing evidence is not a pass.

**Full comparison:** [v0.38.10...v0.39.0](https://github.com/microsoft/waza/compare/v0.38.10...v0.39.0). **Contributors:** @spboyer, @akunzai, Copilot, and Dependabot. **First-time contributor:** @akunzai.

## [0.38.6] - 2026-08-14

### Added

- **Remote grader references** — `graders[].ref` can resolve Go-module-style GitHub references through `waza get`, with pinned lockfiles, digest verification, offline cache support, and runtime expansion (#15, #494).
- **Registry CLI** — Added `waza registry search` and `waza registry add` for discovering shared graders and adding compatible references to eval files (#17, #493).

### Changed

- **Dependencies** — Updated OpenTelemetry, Azure Developer CLI, JSON Schema, Vite, React tooling, Playwright, Astro, Starlight, TypeScript ESLint, Lucide, and related lockfiles (#507-#521, #525).
- **CI path filtering** — Updated `dorny/paths-filter` to v4 for current runner support and merge-queue handling (#519).

## [0.38.5] - 2026-08-06

### Fixed

- **Tool-call argument grading** — `tool_calls` graders now use canonical `tool_events[].args` data, preserving MCP and custom tool arguments across `results.json` round trips (#474, #477).
- **Dev command output race** — Trigger-discovery warnings are emitted before the Copilot spinner starts, preventing concurrent writes detected by the Go race suite (#506).

### Changed

- **Documentation site validation** — Pull requests now validate the Starlight documentation site before merge (#473, #476).
- **GitHub Actions hardening** — Third-party actions are pinned to full commit SHAs and Dependabot applies a seven-day GitHub Actions cooldown (#504).
- **Dependencies** — Updated Playwright, ESLint, TypeScript ESLint, React Query, Starlight, Goldmark, and `go-runewidth` (#495, #497, #498, #499, #500, #502, #503).

## [0.38.4] - 2026-07-27

### Fixed

- **Release workflow idempotency** — CLI artifact publishing now uploads assets to an existing release when the tag's release was created earlier in the workflow, instead of failing on `gh release create`.
- **Windows update command** — `waza update` now passes the PowerShell installer URL reliably, preventing `Invoke-RestMethod` from failing with a null or empty `Uri` (#448).
- **JSON schema grader configuration** — `json_schema` graders now accept the documented `extract_json` option in eval and task YAML, extracting exactly one JSON object or array candidate before schema validation (#457).
- **Live MCP server tool availability** — `config.mcp_servers` entries now default omitted `tools` to `["*"]`, matching MCP mock behavior so configured stdio and HTTP servers expose their tools to Copilot SDK evaluations (#449).

## [0.38.3] - 2026-07-17

### Fixed

- **MCP mock tool availability** — `mcp_mocks` now explicitly exposes declared tools to the bundled Copilot CLI, preventing valid mock servers from being skipped during Copilot SDK evaluations (#440).

## [0.38.2] - 2026-07-16

### Fixed

- **JSON schema ambiguity detection** — `extract_json` now rejects output containing a JSON code block plus any additional JSON document.

## [0.38.1] - 2026-07-16

### Fixed

- **JSON schema output extraction** — The `json_schema` grader can now extract exactly one JSON document from prose or a Markdown JSON code block with `extract_json: true`, while retaining strict pure-JSON validation by default.
- **APM-installed skill detection** — Skill discovery recognizes skills installed by Azure API Management (#402).

### Changed

- **Dependencies and tooling** — Updated the Copilot SDK, OpenTelemetry, azd, documentation tooling, dashboard dependencies, and GitHub Actions.
- **Documentation** — Added the executor to the getting-started manifest example (#435).

## [0.38.0] - 2026-06-30

### Added

- **Focused eval suggestions** — `waza suggest` now supports targeted generation with `--count`, `--focus`, `--dry-run`, `--apply`, and `--force` (#357, #380)
- **Per-turn checkpoint graders** — Task YAML can run inline graders after specific conversation turns with `checkpoints[]` and `on_failure` policies (#358, #386)
- **Rubric preset library** — Prompt graders can reuse built-in rubric presets for common judge dimensions; no separate `waza rubric` subcommand ships in this release (#360, #381)
- **Spec verification** — Added `waza spec verify` to report eval coverage against `SKILL.md` requirements (#361, #385)
- **OpenTelemetry trace export** — Added `waza run --otel-exporter`, `--otel-endpoint`, `--otel-headers`, `--otel-file`, and `--otel-include-payloads` (#362, #383)
- **MCP server mocks** — Added eval-level `mcp_mocks:` for hermetic Copilot SDK tool-call evals (#363, #387)
- **Regression gates** — Added `waza gate` with stable exit codes for pass, regression, golden failure, and config errors (#364, #384)
- **Adversarial harness** — Added `waza adversarial` and eval-level `adversarial:` pack configuration for prompt-injection and scope-bypass checks (#365, #392)
- **Tool metrics and structured argument matchers** — Results now include normalized `tool_events[]`; tool graders can assert structured argument matchers through `expect_tools[].args` and `tool_calls.expect[].args` (#366, #388)
- **Snapshot and replay** — Added `waza run --snapshot` and `waza replay` with a self-contained snapshot artifact format (#367, #391)
- **Schema version policy** — Documented and enforced MAJOR.MINOR `schemaVersion` compatibility for public artifacts (#368, #382)
- **Dashboard SSE resume** — Added `Last-Event-ID` / `lastEventId` resume support for dashboard event streams, including legacy `/api/events` (#178, #397)

### Changed

- **Phase 1 internal refactor** — Internal cleanup with no user-facing CLI, schema, or site behavior changes (#10)

## [0.37.0] - 2026-06-18

### Added

- **Interactive skill responder** — Eval runs can now drive interactive skills with an LLM responder for more realistic conversational workflows (#304, closes #303)
- **Triage automation and regression loop** — Added triage automation and regression-loop support for Squad workflow validation (#326)

### Fixed

- **Task-level context fixtures** — Task-level context fixtures now materialize in workspaces before execution (#329)
- **`waza suggest` engine failures** — Engine failures are now surfaced by `waza suggest` instead of being hidden behind success-shaped output (#330)
- **Session idle hang** — Upgraded the Copilot SDK to v1.0.2 and re-bundled Copilot CLI 1.0.64-0 to fix session idle hangs (#333)

### Dependencies

- Bump astro from 6.3.2 to 6.4.7 in /site (#331)
- Bump js-yaml from 4.1.1 to 4.2.0 in /site (#327)

## [0.36.0] - 2026-06-15

### Added

- **Squad framework v0.10.0 upgrade** — Upgraded Squad from 0.8.25 to 0.10.0 (#322, #323)
- **Squad workflow failure detection** — Added Squad workflow and failure detection infrastructure (#322, #324)

### Fixed

- **Prompt grader timeout configuration** — Prompt grader timeout can now be configured with `WAZA_PROMPT_GRADER_TIMEOUT` (#319)
- **Session-start hang detection** — Added a first-event watchdog to catch session-start hangs (#321)
- **Non-Squad coordinator canary handling** — Clarified the Squad coordinator canary guard so non-Squad sessions can continue without using Squad (#325)

### Dependencies

- Bump esbuild, @tailwindcss/vite, @vitejs/plugin-react, and vite (#317)

## [0.35.0] - 2026-06-06

### Added

- **Copilot SDK v1.0.0 upgrade** — Upgraded `github.com/github/copilot-sdk/go` to v1.0.0 and surfaced premium-request credits on the dashboard (#311)
- **Model-aware dashboard pricing** — Dashboard cost calculation now applies per-model pricing for more accurate run cost reporting (#310)
- **Git worktree resources in task inputs** — Tasks can now reference git worktree resources as inputs (#121, #302)

### Fixed

- **BYOK + `--model` startup arg** — The Copilot CLI validates the startup `--model` flag against the Copilot catalog before BYOK provider config is applied, so provider-only model IDs would fail. The `--model` startup arg is now skipped when a BYOK provider is configured (#305, #306)
- **Model override propagation** — `--model` is now passed via `CLIArgs` so it correctly overrides user settings and experiment flights (#263)
- **Copilot CLI PATH fallback** — Prevent silent fallback to a Copilot CLI on `PATH` when the bundled binary is unavailable (#300)
- **Installer latest-release selection** — Installer now correctly selects the latest standalone waza release (#299)
- **Skill best practices doc link** — Fixed the broken skill best practices reference (#295, #298)

### Changed

- **AgentEngine cancellation** — Simplified `AgentEngine` cancellation handling around caller contexts to make shutdown semantics more predictable (#290)

## [0.34.0] - 2026-05-23

### Added

- **BYOK provider wiring** — Added bring-your-own-key provider support for configured model providers (#240)
- **`waza update` command** — Added an update command for upgrading local Waza installations (#288)
- **Skill injection opt-out** — Added an option to run evals without injecting the target skill body (#285, #292)
- **Forbidden skills grading** — `skill_invocation` graders can now assert that specific skills must not be invoked (#286, #291)
- **Per-trial usage reporting** — Results JSON now includes per-trial usage details for deeper run analysis (#277)
- **Agent-friendly GitHub templates** — Added issue and pull request templates tuned for agent-authored work (#293)

### Fixed

- **Tool approval handling** — Tool permission handling now uses the SDK approval kind (#240)
- **Signal cancellation** — `waza run` now respects cancellation signals more reliably (#279)
- **Sandbox prompt handling** — Empty sandbox prompts are guarded before execution (#273, #278)
- **Custom agent example schema** — Fixed the custom-agent eval example to match the supported schema (#282)
- **Binary release links** — Fixed binary release documentation links (#276, #284)
- **Agent path guidance** — Corrected AGENTS root path guidance (#267, #269)

### Changed

- **Run concurrency** — `waza run` now reuses a shared Copilot client and auto-sizes parallel workers when `--workers` is unset (#135, #221)
- **Documentation** — Updated integration testing, custom-agent eval, and OpenAI Evals model-graded YAML documentation (#281, #283, #14, #280)
- **Release workflow** — GitHub Pages deployment now runs after the release workflow (#265)

## [0.33.0] - 2026-05-21

Note: This release includes the changes previously prepared under 0.32.0, which was not published.

### Added

- **Configurable eval file naming** — `.waza.yaml` can now configure `files.evalFile`, `files.taskGlob`, and `files.taskFileSuffix`, with the new naming carried through scaffolding, workspace discovery, discovery mode, schemas, and docs while preserving the existing `eval.yaml` and `tasks/*.yaml` defaults (#254, closes #232)
- **Instruction files in eval runs** — Eval-level `config.instruction_files` and task-level `instruction_files` now copy files from the active context into task workspaces and append path-labeled contents to the Copilot system message (#248, closes #239)

### Fixed

- **Prompt graders use the execution engine** — Prompt graders now route judge turns through `CopilotEngine` instead of constructing a Copilot client directly, keeping grader execution aligned with engine configuration and preserving follow-up recovery behavior (#258, closes #54)
- **Prompt grader follow-up recovery** — Prompt grading now preserves collected grades when a follow-up turn fails after successful grader collection (#251)
- **Bundled Copilot CLI updated** — Embedded `copilot-cli` bundles are updated from 1.0.2 to 1.0.49 across supported platforms, with reproducible pinned bundle generation via `COPILOT_CLI_VERSION` (#260, closes #244)
- **Spec-aligned skill scaffolding** — `waza new skill` no longer asks for a nonstandard skill type or emits `type:` frontmatter, and the wizard now rejects early exits that omit required name or description fields (#261, closes #243)
- **`waza check` eval discovery** — Nested skills and separated evals are discovered consistently in multi-skill workspaces (#247, closes #238)
- **Skill body routing markers** — Compliance scoring now detects trigger, anti-trigger, and routing markers in `SKILL.md` body sections as well as frontmatter descriptions (#236, closes #223)

### Changed

- **Copilot SDK v0.3.0 migration** — Updated `github.com/github/copilot-sdk/go` to v0.3.0, migrated session event handling to typed payloads, and refreshed transcript, logging, web API, usage collection, suggestion trace, and test coverage for the new API (#255, closes #253)
- **Dashboard validation coverage** — Added coverage for dashboard lint and end-to-end validation (#249)
- **Install documentation** — Replaced unsupported `go install` guidance and clarified Windows/WSL install behavior (#246, closes #242; #245, closes #241)
- **Dependencies** — Bump devalue in /site, postcss in /web, and astro in /site (#237, #235, #234)

## [0.31.0] - 2026-04-28

### Added

- **Custom agent (`.agent.md`) eval support** — Discover `.agent.md` files alongside `SKILL.md`, parse agent-specific frontmatter (`tools`, `model`, `handoffs`, `mcp-servers`, `agents`), auto-inject `tool_constraint` grader from agent `tools:` field, complete worked example under `examples/custom-agent/`, and new "Evaluating Custom Agents" docs guide (#226, closes #225)

### Fixed

- **Mock engine echoes file content** — `_output_contains` expectations against file contents now work in CI without a real model. Mock response includes task metadata, file paths, and a 1KB content preview per resource (#228, closes #227)
- **`waza serve` no longer crashes when stdin isn't a terminal** — MCP stdio server only starts when `term.IsTerminal()` is true; piped input or background mode no longer kills the HTTP dashboard (#224)

### Changed

- **Vocabulary renames** — Internal types renamed: `BenchmarkSpec` → `EvalSpec`, `TestRunner` → `EvalRunner`. Not a breaking change for external consumers (types live in `internal/`) (#222)

### Documentation

- Cross-reference audit for recent renames + custom agent feature: added `.agent.md` coverage to quickstart, getting-started, GUIDE, TUTORIAL, examples README; updated mock engine descriptions in INTEGRATION-TESTING and eval-yaml guide (#230)

### Dependencies

- Bump postcss from 8.5.6 to 8.5.12 in /site (#229)

## [0.30.1] - 2026-04-22

### Documentation

- **Updated README with missing CLI commands** — Added documentation for recently-added CLI commands that were missing from the README (#220)

## [0.30.0] - 2026-04-22

### Added

- **`waza quality` command** — LLM-as-Judge skill quality scoring that evaluates skill output quality using a configurable judge model (#218)
- **Scope-reduction advisory check** — `waza check` now includes an advisory that flags skills with overly broad scope, helping authors tighten skill definitions (#219)

## [0.29.0] - 2026-04-22

### Added

- **`--keep-workspace` flag** — Preserve the temporary workspace after task execution for debugging agent output (#123, #217)
- **`--no-skills` flag and `disabled_skills` config** — Disable specific skills during evaluation to isolate behavior (#126, #216)
- **Non-blocking version update check** — CLI now checks for newer waza versions in the background without slowing startup (#104, #214)
- **Per-task `skill_directories`** — Specify different skill directories for individual tasks in eval YAML (#156, #215)

### Dependencies

- Bump astro and @astrojs/starlight in /site (#212)

## [0.28.0] - 2026-04-21

### Added

- **Follow-up prompts in eval YAML** — Tasks can now include pre-written follow-up prompts for multi-turn evaluation conversations (#189, #209)
- **`waza models` command** — List all available models supported by the configured engine (#208)
- **Early termination for trigger tests** — Trigger tests can now stop early once the target skill is invoked, reducing evaluation time (#207)

### Fixed

- **Stricter YAML validation** — Audited all YAML parsers; unknown fields in `TestCase` definitions are now properly rejected (#132, #206)
- **Test fixture assertion syntax** — Fixed invalid Python expression in a test fixture assertion (#197)
- **CI integration test stability** — CI integration tests now correctly handle expected eval failures when using the mock executor (#210)

### Documentation

- Added Quick Start guide to the documentation site (#205)

## [0.27.0] - 2026-04-21

### Added

- **`output_contains_any` expectation** — New expectation field that passes when the agent response contains any one of the specified strings (#203)
- **`max_response_time_ms` behavior rule** — Enforce maximum response time constraints on agent execution (#201)
- **Task prompt from file** — Task `prompt` field can now reference an external file path instead of inline text (#157, #200)
- **`tool_calls` grader** — New grader type that validates the specific tool calls an agent makes during execution (#187, #202)

### Fixed

- **Webserver test resilience** — Webserver tests now skip gracefully when frontend assets are not built (#204)

## [0.26.0] - 2026-04-21

### Changed

- **Timestamped output directories** — `run --output-dir` now groups result files by timestamp for cleaner organization (#153)
- **Improved debug logging** — Debug output is now more structured and useful for troubleshooting (#152)

### Fixed

- **`--discover` finds eval.yaml in nested layout** — Skill discovery now correctly locates `eval.yaml` files in `evals/{name}/` directories at the project root (#44)
- **Diff grader reads post-execution workspace** — The diff grader now reads files from the workspace after agent execution completes, not before (#165, #196)
- **Grader config validation** — Required grader configuration fields are now validated before evaluation starts (#195)
- **macOS install and trigger test count** — Fixed macOS binary installation and an off-by-one error in trigger test counting (#164, #184, #193)

### Documentation

- Added cache command reference, prompt mode documentation, and complete YAML schema reference (#198)
- Updated demo guide and added CI/CD integration guide (#112, #89, #194)

### Dependencies

- Bump defu from 6.1.4 to 6.1.6 in /site (#181)
- Bump vite from 6.4.1 to 6.4.2 in /site and /web (#182, #192)
- Bump go.opentelemetry.io/otel/sdk from 1.42.0 to 1.43.0 (#185)
- Bump astro from 5.17.3 to 5.18.1 in /site (#163)
- Bump picomatch from 4.0.3 to 4.0.4 in /site and /web (#159, #160)
- Bump smol-toml from 1.6.0 to 1.6.1 in /site (#158)

## [0.25.0] - 2026-04-21

### Added

- **Eval coverage grid generator** — New coverage output that visualizes which skills have eval coverage across grader types (#92)

### Fixed

- **SKILL.md injection and trigger fixture loading** — `waza run` now correctly injects SKILL.md content into the evaluation context, loads trigger test fixtures, and passes MCP server configuration to the engine (#191)

### Dependencies

- Bump h3 from 1.15.5 to 1.15.8 in /site (#144)

## [0.24.0] - 2026-03-25

### Changed

- **Strict YAML validation** — All YAML parsers now use `KnownFields(true)` to reject unknown fields, catching typos and misconfigurations early (#132, #133)
- **`max_workers` renamed to `workers`** — Config YAML key renamed for consistency across all config types (**breaking change**)
- **Unified token counting** — `waza check` and `waza tokens count` now share the same counting logic for consistent results (#146)

### Fixed

- **Typo in prompt grader** — Fixed "prmopt" → "prompt" in error message

### Dependencies

- Bump h3 from 1.15.8 to 1.15.9 in /site (#155)
- Bump github.com/buger/jsonparser from 1.1.1 to 1.1.2 (#149)

## [0.21.0] - 2026-03-12

### Added

- **`waza new task from-prompt` command** — Record Copilot sessions into task YAML files for eval creation (#110)
- **Trigger heuristic grader** — New grader type that scores based on trigger/anti-trigger matching heuristics (#90)
- **Eval scaffolding command** — `waza eval new` generates eval.yaml scaffolding for skills (#94)
- **Multi-trial flakiness detection** — Detect flaky evals across multiple trial runs (#103)
- **Snapshot auto-update workflow** — Diff grader can now auto-update snapshot files on mismatch (#95)
- **Per-file token budget configuration** — Configure token budgets per-file in `.waza.yaml` (#96)
- **Skill-aware thresholds** — `waza tokens compare` supports skill-specific threshold configuration (#93)
- **Sensei scoring parity** — WHEN triggers, spec-security, invalid level, and advisory checks 16-18 (#79)
- **CI/CD integration guide** — GitHub Actions and Azure DevOps integration documentation (#100)
- **FileWriter service** — Refactored `waza init` inventory with FileWriter abstraction (#63)

### Fixed

- **`waza suggest` deadlock** — `Execute()` now applies the request timeout before calling `Start()`, preventing goroutine deadlock (#43)
- **`ResourceFile.Content` type** — Changed from `string` to `[]byte` for proper binary file handling (#117)
- **`tokens compare` in subdirectory** — No longer shows all files as "added" when run from a subdirectory (#105)
- **`--output-dir` ignored** — Fixed `--output-dir` having no effect for single-skill runs (#109)
- **Web dashboard build order** — Build dashboard assets before Go compilation (#107)
- **Test file leak** — Fixed test that leaked files into the repo (#120)
- **Config schema defaults** — Aligned `config.schema.json` defaults with Go source of truth (#65)
- **Skill discovery path** — Discover skills under `.github/skills/` directory (#69)

### Changed

- Renamed `config` node `max_workers` to `workers` for consistency across all config types
  - This is a breaking change
- Custom YAML deserializers for config types (#106)
- Validate only known fields in YAML decoders. (#132)
- Token limits priority inverted to `.waza.yaml` first (#64)
- `@wbreza` added to CODEOWNERS (#111)
- Go 1.26+ noted in agent instruction files (#108)

## [0.9.0] - 2026-02-23

### Added

- **A/B baseline testing** — `--baseline` flag runs each task with and without skill, computes weighted improvement scores across quality, tokens, turns, time, and task completion (#307)
- **Pairwise LLM judging** — `pairwise` mode on `prompt` grader with position-swap bias mitigation. Three modes: pairwise, independent, both. Magnitude scoring from much-better to much-worse (#310)
- **Tool constraint grader** — New `tool_constraint` grader type with `expect_tools`, `reject_tools`, `max_turns`, `max_tokens` constraints. Validates agent tool usage behavior (#391)
- **Auto skill discovery** — `--discover` flag walks directory trees for SKILL.md + eval.yaml pairs. `--strict` mode fails if any skill lacks eval coverage (#392)
- **Releases page** — New docs site page at `reference/releases` with platform download links, install commands, and azd extension info (#383)

### Fixed

- **Lint warnings** — Resolved errcheck (webserver) and ineffassign (utils) lint warnings

### Changed

- **Competitive research** — Added OpenAI Evals analysis (`docs/research/waza-vs-openai-evals.md`), skill-validator analysis (`docs/research/waza-vs-skill-validator.md`), and eval registry design doc (`docs/research/waza-eval-registry-design.md`)
- **Mermaid diagrams** — Converted remaining ASCII diagrams to Mermaid across all markdown files. Added Mermaid directive to AGENTS.md

## [0.8.0] - 2026-02-21

### Added

- **MCP Server** — `waza serve` now includes an always-on MCP server with 10 tools (eval.list, eval.get, eval.validate, eval.run, task.list, run.status, run.cancel, results.summary, results.runs, skill.check) via stdio transport (#286)
- **`waza suggest` command** — LLM-powered eval suggestions: reads SKILL.md, proposes test cases, graders, and fixtures. Flags: `--model`, `--dry-run`, `--apply`, `--output-dir`, `--format` (#287)
- **Interactive workflow skill** — `skills/waza-interactive/SKILL.md` with 5 workflow scenarios for conversational eval orchestration (#288)
- **Grader weighting** — `weight` field on grader configs, `ComputeWeightedRunScore` method, dashboard weighted scores column (#299)
- **Statistical confidence intervals** — Bootstrap CI with 10K resamples, 95% confidence, normalized gain. Dashboard CI bands and significance badges (#308)
- **Judge model support** — `--judge-model` flag and `judge_model` config for separate LLM-as-judge model (#309)
- **Spec compliance checks** — 8 agentskills.io compliance checks in `waza check` and `waza dev` (#314)
- **SkillsBench advisory** — 5 advisory checks (module-count, complexity, negative-delta, procedural, over-specificity) (#315)
- **MCP integration scoring** — 4 MCP integration checks in `waza dev` (#316)
- **Batch skill processing** — `waza dev` processes multiple skills in one run (#317)
- **Token compare --strict** — Budget enforcement mode for `waza tokens compare` (#318)
- **Scaffold trigger tests** — Auto-generate trigger test YAML from SKILL.md frontmatter (#319)
- **Skill profile** — `waza tokens profile` for static analysis of skill token distribution (#311)
- **JUnit XML reporter** — `--format junit` output for CI integration (#312)
- **Template Variables** — New `internal/template` package with `Render()` for Go text/template syntax in hooks and commands. System variables: `JobID`, `TaskName`, `Iteration`, `Attempt`, `Timestamp`. User variables via `vars` map (#186)
- **GroupBy Results** — New `group_by` config field to organize results by dimension (e.g., model). CLI shows grouped output, JSON includes `GroupStats` with name/passed/total/avg_score (#188)
- **Custom Input Variables** — New `inputs` section in eval.yaml for defining key-value pairs available as `{{.Vars.key}}` throughout evaluation. Accessible in hooks, task templates, and grader configs (#189)
- **CSV Dataset Support** — New `tasks_from` field to generate tasks from CSV files. Each row becomes a task with columns accessible as `{{.Vars.column}}`. Optional `range: [start, end]` for row filtering. First row treated as headers (#187)
- **Retry/Attempts** — Add `max_attempts` config field for retrying failed task executions within each trial (#191)
- **Lifecycle Hooks** — Add `hooks` section with `before_run`/`after_run`/`before_task`/`after_task` lifecycle points (#191)
- **`prompt` grader (LLM-as-judge)** — LLM-based evaluation with rubrics, tool-based grading, and session management modes (#177, closes #104)
  - Two modes: `clean` (fresh context) and `continue_session` (resumes test session)
  - Tool-based grading: `set_waza_grade_pass` and `set_waza_grade_fail` tools for LLM graders
  - Separate judge model configuration: run evaluation with a different model than the executor
  - Pre-built rubric templates adapted from Azure ML evaluators
- **`trigger_tests.yaml` auto-discovery** — measure prompt trigger accuracy for skills (#166, closes #36)
  - New `internal/trigger/` package for trigger testing
  - Automatically discovered alongside `eval.yaml`
  - Confidence weighting: `high` (weight 1.0) and `medium` (weight 0.5) for borderline cases
  - `trigger_accuracy` metric with configurable cutoff threshold
  - Metrics: accuracy, precision, recall, F1, error count
- **`diff` grader** — new grader type for workspace file comparison with snapshot matching and contains-line fragment checks (#158)
- **Azure ML evaluation rubrics** — 8 pre-built rubric YAMLs in `examples/rubrics/` adapted from Azure ML evaluators (#160, #161):
  - Tool call rubrics: `tool_call_accuracy`, `tool_selection`, `tool_input_accuracy`, `tool_output_utilization`
  - Task evaluation rubrics: `task_completion`, `task_adherence`, `intent_resolution`, `response_completeness`
- **MockEngine WorkspaceDir support** — test infrastructure for graders that need workspace access (#159)

### Changed

- **Dashboard** — Aspire-style trajectory waterfall, weighted scores column, CI bands with significance indicators, judge model badge (#303, #330, #331, #332)
- **Docs site** — Dashboard explore page with 14+ screenshots, light/dark mode, navbar polish (#357, #358, #360)

### Fixed

- **install.sh macOS checksum** — added `shasum -a 256` fallback for macOS (which lacks `sha256sum`) (#163)
- Dashboard compare-runs screenshot now shows 2 runs selected with full comparison
- GitHub icon alignment and search bar width on docs site

## [0.4.0-alpha.1] - 2026-02-17

### Added

- **Go cross-platform release pipeline** — `go-release.yml` workflow builds binaries for linux/darwin/windows on amd64 and arm64 (#155)
- **`install.sh` installer** — one-line binary install with checksum verification: `curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash`
- **`skill_invocation` grader** — validates orchestration workflows by checking which skills were invoked (#146)
- **`required_skills` preflight validation** — verifies skill dependencies before evaluation (#147)
- **Multi-model `--model` flag** — run evaluations across multiple models in a single command (#39)
- **`waza check` command** — skill submission readiness checks (#151)
- **Evaluation result caching** — incremental testing with cache invalidation (#150)
- **GitHub PR comment reporter** — post eval results as PR comments (#140)
- **Skills CI integration** — GitHub Actions workflow for microsoft/skills (#141)

### Fixed

- **Engine shutdown leak** — `runSingleModel()` now calls `engine.Shutdown(context.Background())` via defer after engine creation (#153, #154)

### Changed

- **Python release deprecated** — the Python release workflow is no longer maintained; Go binaries are the official distribution
- **First Go binary release** — v0.4.0-alpha.1 is the first release distributed as pre-built binaries

## [0.3.0] - 2026-02-13

### Added

- Grader showcase examples demonstrating all grader types (#134)
- Reusable GitHub Actions workflow for waza evaluations (#132)
- Documentation for prompt and action_sequence grader types (#133)
- Documentation for `waza dev` command and compliance scoring (#131)
- Auto-loading of skills for testing (#129)
- Debug logging support (`--debug` flag) (#130)

### Fixed

- Always output test run errors to help debug failures (#128)
- Include cwd as a skill folder when running waza (workspace fix)

### Changed

- Exit codes for CI/CD integration: 0=success, 1=test failure, 2=config error (#135)
- Reordered azd-publish skill workflow steps (#127)
- Auto-merge bot registry PRs in release workflow

## [0.2.1] - 2026-02-12

### Added

- `waza dev` command for interactive skill development and testing (#117)
- Prerelease input to azd publish workflow
- CHANGELOG.md as release notes source for azd extension releases
- `waza generate --skill <name>` - Filter to specific skill when using `--repo` or `--scan`

### Fixed

- Fixed azd extensions documentation link
- Corrected `azd ext source add` command syntax
- Branch release PR from origin/main to avoid workflow permission error (#121)

### Changed

- Removed path filters from Go CI to unblock non-code PRs
- Removed auto-merge from azd publish PR workflow
- Added azd extension installation instructions to README

## [0.2.0] - 2026-02-02

### Added

- **Skill Discovery** (#3)
  - `waza generate --repo <org/repo>` - Scan GitHub repos for SKILL.md files
  - `waza generate --scan` - Scan local directory for skills
  - `waza generate --all` - Generate evals for all discovered skills (CI-friendly)
  - Interactive skill selection with checkboxes when not using `--all`

- **GitHub Issue Creation** (#3)
  - Post-run prompt to create GitHub issues with eval results
  - Options: create for failed tasks only, all tasks, or none
  - Issues include results table, failed task details, and suggestions
  - `--no-issues` flag to skip prompts (CI-friendly)

- **New Modules**
  - `waza/scanner.py` - Skill discovery from GitHub repos and local directories
  - `waza/issues.py` - GitHub issue creation and formatting

### Changed

- Improved documentation with new feature guides
- Added skill discovery section to DEMO-SCRIPT.md
- Updated TUTORIAL.md with discovery and issue creation steps

## [0.1.0] - 2026-02-02

### Changed

- **Renamed project from `skill-eval` to `waza`** (技 - Japanese for "technique/skill")
  - New CLI command: `waza` (previously `skill-eval`)
  - New package name: `waza` (previously `skill_eval`)
  - Repository renamed to `waza`
- Bumped version to 0.1.0 to mark the rename milestone

### Migration

If you were using `skill-eval`, update your scripts:

```bash
# Old
skill-eval run ./eval.yaml
pip install skill-eval

# New
waza run ./eval.yaml
pip install waza
```

## [0.0.2] - 2026-02-01

### Added

- `--suggestions-file` option to save improvement suggestions to markdown file
- Improved progress display with step-by-step status (tool counts, activity indicators)
- Copilot SDK usage guide in AGENTS.md

### Fixed

- Fixed Copilot SDK import (`from copilot import CopilotClient` not `copilot_sdk`)
- Fixed Windows glob pattern in release workflow
- Fixed linting issues across codebase (import sorting, exception chaining, etc.)
- Clarified fixture isolation between tasks (each task gets fresh temp workspace)

## [0.0.1] - 2026-02-01

### Added

- **CLI Commands**
  - `waza run` - Run evaluation suites against skills
  - `waza generate` - Auto-generate evals from SKILL.md files
  - `waza init` - Initialize new eval suites interactively
  - `waza report` - Generate reports from results

- **Eval Generation**
  - Pattern-based generation from SKILL.md files
  - LLM-assisted generation with `--assist` flag for better tasks/fixtures
  - Support for multiple models (Claude, GPT-4, etc.)

- **Executors**
  - Mock executor for testing without LLM calls
  - Copilot SDK executor for real integration testing

- **Graders**
  - Code graders with Python assertions
  - Regex graders for pattern matching
  - LLM graders for semantic evaluation

- **Features**
  - Real-time progress display with conversation streaming (`-v`)
  - Transcript logging (`--log`)
  - Project context support (`--context-dir`)
  - LLM-powered improvement suggestions (`--suggestions`)

- **Documentation**
  - Comprehensive README with examples
  - Tutorial guide
  - Grader reference
  - Demo script for walkthroughs

### Fixed

- Grader eval context now includes `str`, `int`, `bool`, etc.
- Transcript normalization for proper tool call detection
- YAML escaping for regex patterns with backslashes
- Progress bar now shows 100% on completion

[Unreleased]: https://github.com/microsoft/waza/compare/v0.43.0...HEAD
[0.43.0]: https://github.com/microsoft/waza/compare/v0.42.9...v0.43.0
[0.42.9]: https://github.com/microsoft/waza/compare/v0.42.8...v0.42.9
[0.42.8]: https://github.com/microsoft/waza/compare/v0.42.7...v0.42.8
[0.42.7]: https://github.com/microsoft/waza/compare/v0.42.6...v0.42.7
[0.42.6]: https://github.com/microsoft/waza/compare/v0.42.5...v0.42.6
[0.42.5]: https://github.com/microsoft/waza/compare/v0.42.4...v0.42.5
[0.42.4]: https://github.com/microsoft/waza/compare/v0.42.3...v0.42.4
[0.42.3]: https://github.com/microsoft/waza/compare/v0.42.2...v0.42.3
[0.42.2]: https://github.com/microsoft/waza/compare/v0.42.1...v0.42.2
[0.42.1]: https://github.com/microsoft/waza/compare/v0.42.0...v0.42.1
[0.42.0]: https://github.com/microsoft/waza/compare/v0.41.0...v0.42.0
[0.41.0]: https://github.com/microsoft/waza/compare/v0.40.1...v0.41.0
[0.38.6]: https://github.com/microsoft/waza/compare/azd-ext-microsoft-azd-waza_0.38.5...azd-ext-microsoft-azd-waza_0.38.6
[0.38.5]: https://github.com/microsoft/waza/compare/azd-ext-microsoft-azd-waza_0.38.4...azd-ext-microsoft-azd-waza_0.38.5
[0.38.4]: https://github.com/microsoft/waza/compare/azd-ext-microsoft-azd-waza_0.38.3...azd-ext-microsoft-azd-waza_0.38.4
[0.38.3]: https://github.com/microsoft/waza/compare/v0.38.2...v0.38.3
[0.38.2]: https://github.com/microsoft/waza/compare/v0.38.1...v0.38.2
[0.38.1]: https://github.com/microsoft/waza/compare/v0.38.0...v0.38.1
[0.38.0]: https://github.com/microsoft/waza/compare/v0.37.0...v0.38.0
[0.37.0]: https://github.com/microsoft/waza/compare/v0.36.0...v0.37.0
[0.36.0]: https://github.com/microsoft/waza/compare/v0.35.0...v0.36.0
[0.35.0]: https://github.com/microsoft/waza/compare/v0.34.0...v0.35.0
[0.34.0]: https://github.com/microsoft/waza/compare/v0.33.0...v0.34.0
[0.33.0]: https://github.com/microsoft/waza/compare/v0.31.0...v0.33.0
[0.31.0]: https://github.com/microsoft/waza/compare/v0.30.1...v0.31.0
[0.30.1]: https://github.com/microsoft/waza/compare/v0.30.0...v0.30.1
[0.30.0]: https://github.com/microsoft/waza/compare/v0.29.0...v0.30.0
[0.29.0]: https://github.com/microsoft/waza/compare/v0.28.0...v0.29.0
[0.28.0]: https://github.com/microsoft/waza/compare/v0.27.0...v0.28.0
[0.27.0]: https://github.com/microsoft/waza/compare/v0.26.0...v0.27.0
[0.26.0]: https://github.com/microsoft/waza/compare/v0.25.0...v0.26.0
[0.25.0]: https://github.com/microsoft/waza/compare/v0.23.0...v0.25.0
[0.24.0]: https://github.com/microsoft/waza/compare/azd-ext-microsoft-azd-waza_0.23.0...azd-ext-microsoft-azd-waza_0.24.0
[0.21.0]: https://github.com/microsoft/waza/compare/azd-ext-microsoft-azd-waza_0.20.0...azd-ext-microsoft-azd-waza_0.21.0
[0.9.0]: https://github.com/microsoft/waza/compare/v0.8.0...azd-ext-microsoft-azd-waza_0.20.0
[0.8.0]: https://github.com/microsoft/waza/compare/v0.4.0-alpha.1...v0.8.0
[0.4.0-alpha.1]: https://github.com/microsoft/waza/compare/azd-ext-microsoft-azd-waza_0.3.0...v0.4.0-alpha.1
[0.3.0]: https://github.com/microsoft/waza/compare/azd-ext-microsoft-azd-waza_0.2.1...azd-ext-microsoft-azd-waza_0.3.0
[0.2.1]: https://github.com/microsoft/waza/compare/azd-ext-microsoft-azd-waza_0.2.0...azd-ext-microsoft-azd-waza_0.2.1
[0.2.0]: https://github.com/microsoft/waza/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/microsoft/waza/compare/v0.0.2...v0.1.0
[0.0.2]: https://github.com/microsoft/waza/compare/v0.0.1...v0.0.2
[0.0.1]: https://github.com/microsoft/waza/releases/tag/v0.0.1
