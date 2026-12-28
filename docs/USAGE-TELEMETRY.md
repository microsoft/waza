# Product Usage Telemetry

Waza includes an opt-out product usage telemetry client (#1045) so the Waza team
can learn which commands and features are used, how often evaluations succeed,
and which platforms to support. It is separate from:

- [OpenTelemetry trace export](https://microsoft.github.io/waza/guides/otel/)
  (`--otel-*`), which you control and send to your own backend;
- [execution telemetry correlation](EXECUTION_TELEMETRY.md) and evaluation
  results, exports, artifacts, and storage uploads;
- model provider calls made by the agent or LLM judges;
- the [automatic update check](../README.md#update-notifications).

None of these are product usage telemetry. The only model-call data product
telemetry reads is the model identifier on a live SDK assistant usage event,
reduced to the approved enum described below; it never forwards call payloads.

## Telemetry and privacy

Product usage telemetry is **enabled by default** in released Waza builds on
developer machines. It is **never collected in CI**: when a CI environment is
detected, Waza sends nothing and creates no installation identifier.

Telemetry records which commands and features are used, command and
evaluation outcomes, bucketed durations and task counts, allowlisted observed
model names and roles, and basic version,
OS, architecture, and distribution information. Events from developer machines
include a random, resettable installation identifier. This identifier is
pseudonymous, not anonymous: it is not derived from your machine or account,
but it links events from the same installation.

Telemetry never includes source code, prompts, model outputs, skill or file
names, paths, repository names, command arguments or flag values, raw error
messages, environment values, URLs, hashes, or OpenTelemetry attributes.
Evaluation results, transcripts, and artifacts stay local and are never sent as
product usage telemetry.

To turn it off, use any one of the controls in [Opting out](#opting-out), for
example `WAZA_TELEMETRY_OPTOUT=1`, `DO_NOT_TRACK=1`, or `waza telemetry disable`.
Turning off telemetry does not change any other Waza behavior.

Events are sent over HTTPS to a Microsoft-operated Azure collector that accepts
only the closed schema below, does not log request bodies, masks client IP
addresses, and retains events for 30 days. See the
[Microsoft Privacy Statement](https://go.microsoft.com/fwlink/?LinkId=521839).

## Opting out

Any opt-out wins over every other setting, including `waza telemetry enable`:

| Control | Scope |
|---------|-------|
| `WAZA_TELEMETRY_OPTOUT=1` (or `true`) | Process and its children |
| `--no-telemetry` | One invocation and its children |
| `waza telemetry disable` | Persistent, per user |
| `telemetry: { disabled: true }` in `.waza.yaml` | Project |
| `DO_NOT_TRACK=1` | Host-wide convention |
| `AZURE_DEV_COLLECT_TELEMETRY=no` | Inherited from `azd` |

An invalid or unreadable telemetry settings file, or an invalid `telemetry`
section in `.waza.yaml`, also disables collection. Policy is resolved before
any command runs. A denial is exported to child processes, servers, and the
dashboard through `WAZA_TELEMETRY_OPTOUT=1`.

## Commands

All `waza telemetry` subcommands are local-only, send nothing, and are never
themselves collected.

| Command | Effect |
|---------|--------|
| `waza telemetry status` | Show whether collection is active, why, the persistent setting, and whether an installation ID exists |
| `waza telemetry disable` | Persistently disable collection, delete the installation ID, and discard pending and spooled events |
| `waza telemetry enable` | Remove a persistent disable; other opt-outs still apply |
| `waza telemetry reset-id` | Delete the installation ID and any spooled events |

Settings are stored in `~/.waza/telemetry.json`. Updates are serialized across Waza processes with a short-lived `telemetry.json.lock` file. On Windows, the lock remains busy while its deletion is pending; actual permission errors are reported without waiting for the lock. Before each request, including retries, running Waza processes check the settings and local revocation records. `disable` and `reset-id` write the revocation time and, when an ID exists, its SHA-256 fingerprint before replacing the settings. If an open file blocks replacement on Windows, pending events are dropped and a new Waza process cannot reuse that ID. If the settings or fingerprint cannot be fully updated, telemetry stays off and `waza telemetry status` reports the incomplete command until it is retried successfully. Retry the command after the file is released. Requests already in flight cannot be recalled.

## What is collected

Command, execution, and feature events follow the unchanged closed v1 contract
[`schemas/usage-telemetry-1.0.schema.json`](../schemas/usage-telemetry-1.0.schema.json).
Events are at most 4 KiB, and Waza drops any event that fails validation.
Every value is an approved enum, a bucket, a boolean, or a random UUIDv4.
A typed failure may instead be sent as schema 1.2, which adds closed error
fields to the same event; see [Error classification](#error-classification).

| Field | Values |
|-------|--------|
| `schema_version` | `1.0` |
| `event_id` | Random UUIDv4, reused when a delivery is retried |
| `event` | `command_completed`, `execution_completed`, `feature_used` |
| `waza_version` | `X.Y.Z`, `dev`, or `other` |
| `os` / `arch` | `windows`, `linux`, `darwin`, `other` / `amd64`, `arm64`, `other` |
| `distribution` | `standalone`, `azd_extension`, `dev` |
| `ci` | Whether a CI environment was detected |
| `installation_id` | Random, resettable UUIDv4; never sent from CI |
| `command` | Command path from the command tree, for example `run` or `runner submit`; otherwise `root` or `unknown` |
| `outcome` | Commands: `success`, `test_failed`, `setup_error`, `runtime_error`, `canceled`. Executions: `passed`, `failed`, `error`, `canceled` |
| `duration_bucket` | `lt_1s`, `1s_10s`, `10s_1m`, `1m_10m`, `10m_1h`, `ge_1h` |
| `surface` | `benchmark`, `runner_unit` |
| `execution_mode` | `live`, `mock` |
| `task_count_bucket` | `0`, `1`, `2_5`, `6_20`, `21_100`, `gt_100` |
| `feature` | `llm_judge`, `http_api`, `dashboard`, `mcp_server`, recorded at most once per process |

A command's `test_failed` outcome means a completed negative verdict, such as
failed tests or a gate regression. Other failures after the command starts,
including exit 1, are `runtime_error` and print the CLI fault line.

Benchmark counts include each task at most once per pass across actor turns,
trials, and retries; cache hits and tasks proven not to have reached an actor
are excluded. Copilot observes the SDK's assistant-turn-start event, while mock
execution signals a synthetic turn. Missing or late signals, and engines without
a trusted observation contract, leave the task's start unknown. Responder and
grader turns are not actor starts. Waza emits the
benchmark execution event only when every possible task count fits the same
bucket; otherwise it omits the whole event, including its outcome. This can bias
observed outcomes and volume downward. Bucketed volumes are bounded estimates,
not exact totals, and the highest bucket has no upper bound. Runner-unit events
count admitted units, not observed actor starts. Waza never sends prompts,
outputs, arguments, flag values, paths, file or skill names, raw errors,
environment values, URLs, hashes, or OpenTelemetry attributes. The
installation ID is pseudonymous: it is random, is not derived from your machine
or account, and is deleted by `disable` or `reset-id`.

## Model usage and ingestion

`model_used` events use the separate closed
[`schemas/usage-model-telemetry-1.1.schema.json`](../schemas/usage-model-telemetry-1.1.schema.json)
contract. Common metadata and privacy controls are the same as for 1.0.
The additional fields are `model` (an exact allowlisted public identifier,
`other` for unrecognized/custom identifiers, or `unknown` for a missing
identifier), `model_role` (`actor`, `judge`, `responder`, or `other` for
unclassified callers), and `model_source` (always `sdk_assistant_usage`).
Matching is case-sensitive with no prefix, suffix, or whitespace normalization.
Blank identifiers and `auto`/`unknown` placeholders (ignoring case and surrounding
whitespace) are `unknown`. Raw custom identifiers never leave the process.
Allowlist additions require a reviewed schema change in both sender and collector.

Only live Copilot SDK assistant usage events qualify, including the isolated
evidence judge. Configured/requested model names and response `ModelID` values
are not observations. Mock execution, cache hits, saved results, and historical
or cumulative session metrics do not generate model events. Subsequent execution
failure does not erase already observed usage. SDK calls that do not emit an
assistant usage event are unobserved, not proof of no model use. Models reported
only in nested token details, shutdown, or metrics RPC data are not included.

Saved evaluation result `config.model_id` records the requested selection,
including the dynamic `auto` alias. It does not identify a model observed in
execution; a `model_used` event may be absent, `unknown`, or `other`.

Each canonical model-role pair is queued at most once per process, sharing the
existing bounded queue and best-effort delivery. SDK usage callbacks hand
observations to a bounded background worker without waiting for installation
ID setup; an observation is dropped when that handoff buffer is full. This measures **presence**, not
model-call frequency, tokens, billing, or complete usage. Queue pressure,
shutdown deadlines, absent events, and unrecognized identifiers limit coverage.

**Collector rollout required:** inspection of the collector source on 2026-12-01
found that it accepts only 1.0 and rejects the new event. Before model usage can
appear in `WazaUsage_CL` or its dashboard, the collector must accept both contracts,
add `model_used` and its closed enums to validation/deserialization, map
`model`, `model_role`, and `model_source` in its ingestion sink, add corresponding
table and data collection rule columns/projections, and update adoption queries
and contract tests. Deploy the collector changes before a Waza release containing
this sender. Existing 1.0 events remain unchanged; an old collector drops new
model events. This repository change does not deploy ingestion or enable model
charts, and historical rows cannot be backfilled from configured models.

## Error classification

Schema 1.2, [`schemas/usage-error-telemetry-1.2.schema.json`](../schemas/usage-error-telemetry-1.2.schema.json),
adds a typed failure classification to existing `command_completed` and
`execution_completed` events. It is the 1.0 event plus three required fields:
`taxonomy_version` (`1.0`), `error_code`, and `error_stage`, taken only from the
closed [`schemas/usage-error-taxonomy-1.0.json`](../schemas/usage-error-taxonomy-1.0.json) taxonomy.
`execution_completed` errors also carry `command` (`runner run`). No error
message, stack, argument, path, provider response, identifier or hash is sent.

| Code | Stage | Classified from |
|---|---|---|
| `aggregate_invalid_input` | `input` | `waza aggregate` input-admission sentinel |
| `isolation_invalid_input` | `input` | `waza isolation preflight` input sentinel |
| `copilot_provider_failed`, `copilot_start_failed`, `copilot_auth_failed` | `initialize` | Typed Copilot diagnostics in `waza runner run` (live) |
| `copilot_session_create_failed`, `copilot_session_send_failed` | `execute` | Typed Copilot diagnostics in `waza runner run` (live) |

Codes come only from typed errors (`errors.Is` sentinels or exact typed
diagnostics); error text is never parsed. Unknown or ambiguous causes, success,
cancellation, mock execution and CI events keep the unchanged 1.0 event; there
is no catch-all code. Each event is one occurrence with its own `event_id`;
transport retries resend identical bytes, so collectors deduplicate by
`event_id`. Counts are occurrences, not affected users.

**Same consent as usage telemetry.** Error classification is not a separate stream.
It is added only to an event usage telemetry would already send, so opt-out,
offline and inactive builds send nothing. Successful, canceled, mock and CI
events never carry error fields, and a 1.2 event that fails local validation
falls back to the unchanged 1.0 event. The collector validates schema 1.2
before ingestion (#1256). A sanitized example:

```json
{"schema_version":"1.2","event_id":"6f1c2b3a-4d5e-4f60-8a71-92b3c4d5e6f7","event":"command_completed","waza_version":"0.43.0","os":"linux","arch":"amd64","distribution":"standalone","ci":false,"installation_id":"0b8c8a3e-1d2f-4a6b-8c9d-0e1f2a3b4c5d","command":"aggregate","outcome":"runtime_error","duration_bucket":"lt_1s","taxonomy_version":"1.0","error_code":"aggregate_invalid_input","error_stage":"input"}
```

**Coverage and privacy limits.** Only the typed boundaries above are
classified. Everything else keeps the unclassified 1.0 event, including
`waza run` Copilot session resume and send failures, `waza runner run`
failures other than its Copilot diagnostics, and any untyped error. A panic or
a killed process sends no event for that failure, and the [Delivery](#delivery)
limits apply, so counts are a lower bound, not an inventory of every failure.
Error fields are closed codes, but each event still carries the installation
identifier, Waza version, OS, architecture and command, so the collector can
see which installation hit which code. The `--no-telemetry`, environment, host
and project opt-outs stop sending but leave an existing ID in place;
`waza telemetry disable` or `waza telemetry reset-id` deletes it. The error
groups snapshot that triage reads (below) drops identifiers and omits groups
with fewer than five occurrences.

### Taxonomy 1.1

Schema 1.3, [`schemas/usage-error-telemetry-1.3.schema.json`](../schemas/usage-error-telemetry-1.3.schema.json),
defines four `waza run` input codes from
[`schemas/usage-error-taxonomy-1.1.json`](../schemas/usage-error-taxonomy-1.1.json):
`run_spec_not_found`, `run_spec_invalid`, `run_module_offline_unavailable` and
`run_program_grader_untrusted`. It is the 1.2 command shape with
`command: "run"` and `taxonomy_version: "1.1"`; no spec path, module reference
or message is sent. The taxonomy 1.0 codes stay on schema 1.2, so existing
groups do not split. The CLI classifies these causes only from typed errors at
the spec-load and registry boundaries, never from text. A spec whose
referenced schema or file cannot be loaded is not counted as
`run_spec_invalid`. The collector validates and stores schema 1.3 before
ingestion ([#1256](https://github.com/microsoft/waza/issues/1256)).

### Taxonomy 1.2

Schema 1.4, [`schemas/usage-error-telemetry-1.4.schema.json`](../schemas/usage-error-telemetry-1.4.schema.json),
defines six `waza run` codes for failures after the spec loads, from
[`schemas/usage-error-taxonomy-1.2.json`](../schemas/usage-error-taxonomy-1.2.json):

| Code | Stage | Classified from |
|---|---|---|
| `run_copilot_provider_failed`, `run_copilot_start_failed`, `run_copilot_auth_failed` | `initialize` | Typed Copilot initialization failures |
| `run_copilot_session_create_failed` | `execute` | Typed Copilot session-creation failures of every errored task |
| `run_setup_hook_failed` | `initialize` | A failed `before_run` hook |
| `run_no_tasks_selected` | `input` | No task left after loading and filtering |

It is the 1.3 command shape with `taxonomy_version: "1.2"`; no model name,
hook command, path or message is sent. The codes do not reuse earlier code
strings, so each code still names one group. Task admission, required skills,
task loading, workspace checks, session resume or send failures, mixed causes,
cancellation and deadlines stay unclassified. The collector validates and
stores schema 1.4, so these causes are sent as schema 1.4 events (#1256).

Taxonomy 1.2 also publishes `fault_classes` and one `faults` item per code in
taxonomies 1.0 through 1.2: `fault` (`user`, `external` or `waza`), `service`
for external faults, and a one-sentence `hint`. Events carry no fault field;
the collector maps it from `error_code`, and a failure with no code counts as
`waza` (#1632).

### Taxonomy 1.3 (contract, not yet emitted)

Schema 1.5, [`schemas/usage-error-telemetry-1.5.schema.json`](../schemas/usage-error-telemetry-1.5.schema.json),
defines more codes from
[`schemas/usage-error-taxonomy-1.3.json`](../schemas/usage-error-taxonomy-1.3.json). Each code also
carries a fault class (`user`, `external` or `waza`) and a one-sentence hint
in the taxonomy's `faults` list; neither is an event field.

| Code | Stage | Fault | Classified from |
|---|---|---|---|
| `run_copilot_send_failed`, `run_copilot_resume_failed` | `execute` | `external` | Typed Copilot send and resume failures |
| `run_copilot_first_event_timeout` | `execute` | `external` | Copilot did not start the turn within the first-event timeout |
| `run_task_timed_out` | `execute` | `user` | A task exceeded its own `timeout_seconds` while the run was live |
| `run_tool_policy_denied` | `execute` | `user` | A tool call denied by the agent's `tools:` allow-list |
| `run_duplicate_model`, `run_invalid_options` | `input` | `user` | Repeated `--model` values, or conflicting or invalid run options |
| `run_discovery_empty`, `run_workspace_no_eval` | `input` | `user` | `--discover` or workspace detection found no eval to run, including a `--strict` run where no skill has one |
| `run_discovery_incomplete` | `input` | `user` | `--discover --strict` found evals for some skills and rejected the skills without one |
| `run_output_write_failed` | `execute` | `user` | A results or summary write denied or missing its output directory |
| `run_skill_not_found` | `input` | `user` | A skill name argument that matches no skill |
| `run_cwd_unavailable` | `input` | `user` | `waza run` cannot read its working directory |
| `cli_unknown_command`, `cli_unknown_flag`, `cli_invalid_flag_value`, `cli_invalid_arguments`, `cli_missing_required_flag`, `cli_invalid_flag_combination` | `input` | `user` | Command-line parsing failures before a command runs, sent for the failing command (`root` for an unknown top-level command) with `outcome: setup_error` |
| `assure_calibrate_output_unsupported`, `compare_policy_with_result_files` | `input` | `user` | `assure calibrate --output` where the file cannot be replaced atomically, and `compare` result files given with policy, collection or assessment flags; `outcome: setup_error` |
| `new_eval_*` (5 codes) | `input`, `execute` | `user` | `waza new eval` options, SKILL.md lookup or frontmatter, an existing eval directory and scaffold writes |
| `grade_*` (13 codes) | `input`, `initialize`, `execute` | `user`, `external` | `waza grade` spec, task, mode, workspace, results and evidence inputs, and the evidence judge's typed Copilot provider, start, session-create and send failures |
| `quality_*` (8 other codes) | `input`, `initialize`, `execute` | `user`, `external` | `waza quality` options and SKILL.md lookup or frontmatter, the judge's typed Copilot failures, and an unusable judge response |
| `adversarial_*` (9 other codes) | `input`, `initialize`, `execute` | `user`, `external` | `waza adversarial` options, spec, skill and output writes, and forwarded typed Copilot failures |
| `check_*` (6 other codes) | `input`, `execute` | `user` | `waza check` options, working directory, skill lookup and SKILL.md frontmatter, unreadable inputs and report writes |
| `run_config_invalid`, `results_config_invalid`, `check_config_invalid`, `init_config_invalid`, `registry_search_config_invalid`, `quality_config_invalid`, `adversarial_project_config_invalid` | `input` | `user` | Typed `.waza.yaml` load failures after these commands start (`outcome: runtime_error`); `results list` and `results compare` share a code |
| `coverage_*` (7 codes) | `input`, `execute` | `user` | `waza coverage` options, working directory, root, `.waza.yaml`, no skills, unreadable directories and report writes |
| `spec_*` (17 codes) | `input`, `initialize`, `execute` | `user`, `external` | `waza spec verify` options and judge model, working directory, skill and eval lookup, task and dataset definitions, unreadable inputs, typed Copilot failures and report writes |
| `tokens_*` (15 codes) | `input`, `initialize`, `execute` | `user`, `external` | The `waza tokens` subcommands' options, working directory, paths and skills, `.waza.yaml` and token limits, unreadable files, git, typed Copilot failures in `tokens suggest` and report writes; a code lists each subcommand that raises it |

It is the 1.4 command shape with `taxonomy_version: "1.3"`, and each code
is tied to its command, outcome and stage. The `cli_*` codes are valid for any
usage-telemetry 1.0 command, and no command name, flag or value that was typed
is sent. Model
availability, rate limits, mixed causes, cancellation and the caller's deadline
stay unclassified. `waza run` classifies the input codes and result write
failures from typed errors, but emission stays off until the collector stores
schema 1.5 (#1636).
`waza check` classifies invalid options, an invalid SKILL.md, a denied
SKILL.md read and a failed report write the same way (#1634).
`waza spec verify` classifies its option, skill and eval lookup, judge model,
Copilot judge, input file and report write failures the same way (#1634).
`waza coverage` classifies its option, root, empty scan, directory walk and
report write failures the same way (#1634).
The `waza tokens` subcommands classify their option, path, token limits,
file read, git repository, Copilot, `.waza.yaml` and report write failures the
same way (#1634).
All four classify an unreadable working directory, and `waza check` and
`waza tokens` a skill name the workspace does not contain (#1634).

Taxonomy 1.2 also publishes `fault_classes` and one `faults` item per code in
taxonomies 1.0 through 1.2: `fault` (`user`, `external` or `waza`), `service`
for external faults, and a one-sentence `hint`. Events carry no fault field;
the collector maps it from `error_code`, and a failure with no code counts as
`waza`. The CLI prints the same fault and hint after an error
([troubleshooting errors](https://microsoft.github.io/waza/reference/errors/), #1632).

### Error groups snapshot 1.0 (contract, not yet produced)

[`schemas/usage-error-groups-1.0.schema.json`](../schemas/usage-error-groups-1.0.schema.json)
is the only telemetry a PM triage agent reads; agents never query the event
store. The collector will publish it read-only. A snapshot holds one group per
taxonomy coordinate with at least five occurrences in a window of up to 90 UTC
dates. Each group has the grouping tuple (`taxonomy_version`, `command`,
`error_code`, `error_stage`), the `occurrences` count after `event_id`
deduplication, and the `first_seen` and `last_seen` dates. Smaller groups are
omitted, not rounded. Event time is when the collector stored the event, in
UTC, because events carry no client clock. The collector deduplicates by
`event_id` before applying the window, keeping each event's earliest stored
time. A snapshot has no installation or event identifiers,
versions or free text, and occurrences count events, not users. Category,
severity and classification come from the taxonomy. Waza admits a snapshot
only through `internal/errortriage.ParseSnapshot`. It accepts every integer
spelling the schema does, such as `5.0` or `1e1`. It rejects bodies over 8 KiB;
duplicate, case-aliased or unknown members; unknown coordinates; repeated
groups; and dates outside the window. Its errors are fixed and never echo
input. Conformance fixtures are in
[`schemas/testdata/usage-error-groups-1.0/`](../schemas/testdata/usage-error-groups-1.0/).
The pinned SHA-256 covers the repository file at a given commit. The published
copy under `/waza/schemas/` is the same JSON value re-serialized, not the same
bytes, so verify digests against the repository file.

### Error triage plan 1.0 and workflow

`internal/errortriage.BuildPlan` turns an admitted snapshot and
`gh issue list --state all --label telemetry:error-group --limit 1001 --json number,state,labels`
output into the only input a PM triage agent acts on. A group links to the
lowest-numbered open, else closed, issue labeled both `telemetry:error-group`
and `error-group:<error_code>`. Issue text is never read, because its author
can edit it after labeling. Each run proposes at most one issue: the unlinked
group with the most occurrences at or above its threshold (10 `operational`,
50 `expected_configuration`), ties broken by tuple. Other eligible groups are
deferred, the rest skipped. Proposals hold only taxonomy identifiers, counts,
dates and fixed text, and carry both labels. Only maintainers and the
workflow's proposals may apply them, or anyone could suppress a proposal. The
demo in [`internal/errortriage/testdata/`](../internal/errortriage/testdata/)
covers edited bodies, near-miss labels, injected text and seeded secrets.

`MarshalPlan` writes only plans that satisfy
[`schemas/usage-error-triage-plan-1.0.schema.json`](../schemas/usage-error-triage-plan-1.0.schema.json),
name each group once and label any proposal for its own group.
`go run ./internal/errortriage/cmd/error-triage-plan -snapshot FILE -issues FILE`
prints one from local files without network access; rejected input exits 1
with no output.

With `-decision FILE` it instead prints the publisher's verdict on a gh-aw
agent output file of at most 64 KiB: `{"outcome":"file","proposal":{...}}`,
`{"outcome":"declined"}` or `{"outcome":"stale"}`. The file must hold exactly
one `file_error_group_issue` item with non-empty `snapshot_generated_at`,
`group`, `title` and `body`, whose `decision` is `file`, or `decline` with `reason`
`needs_more_data`, the only reason a plan can support. Either decision counts only when those
four fields match the recomputed plan's proposal exactly, so a decision about
a plan that changed after the agent read it is stale. The filed title, body
and labels come from that plan, never from agent text. Other members, except gh-aw's
`output_id` and `depends-on`, and any empty `-decision` value are errors. Every input must be a
regular file; a FIFO is rejected without blocking. Anything else exits 1 with
no output.

[Waza Error Triage](../.github/workflows/waza-error-triage.md) runs this weekly on `main`, and only
once maintainers set the repository variable `WAZA_ERROR_GROUPS_URL` to the
collector's snapshot URL; no collector publishes one yet. Its script,
`.github/scripts/waza-error-triage.sh`, fetches the snapshot from a
credential-free HTTPS URL with no redirects, a 30-second limit and 8,192 bytes
at most. It fails the run when the snapshot's `generated_at` is missing,
malformed, more than 48 hours old or over 5 minutes ahead, so the collector must rebuild it at least
daily. It then lists the labeled issues, writes the plan and deletes both inputs. The
agent has no GitHub tools: it reads only that plan, then calls `noop` or records
one `file_error_group_issue` decision. After threat detection passes, a
separate job with `issues: write` fetches and plans again, applies `-decision`,
and creates the recomputed proposal only when the variable
`WAZA_ERROR_TRIAGE_WRITES` is exactly `true`. Otherwise it writes the verdict to
the run summary, with the proposal it would file, or the declined proposal and
its reason. A declined group is proposed again with the next run's counts;
closing its filed issue stops that, because the planner links closed issues.

Maintainers create `telemetry:error-group` and one `error-group:<error_code>`
label per taxonomy code once. `internal/errortriage/labels_test.go` fails if
any tracked file, binary or not, names either label in any letter case without
being listed exactly as one of the planner's files, its schema or these guides,
or if an issue form's decoded labels include one. It scans bytes, so text in
another encoding such as UTF-16 escapes it; workflows and scripts that could
apply the labels also need code-owner review.

## Delivery

Events are kept in memory, capped per process, and sent best-effort over
HTTPS periodically while running and when the process exits. Delivery is bounded by a short shutdown deadline
of about one second, with one retry. Events still queued, in flight, or awaiting
a retry when that deadline expires are written to a spool file,
`telemetry.json.spool`, beside the settings, with user-only permissions. The
spool holds at most 32 already-validated event bodies, drops the oldest first,
and discards entries older than seven days. The next Waza process that may
collect removes the file and sends the spooled bodies, byte for byte, before
its own events; bodies still undelivered at its exit are spooled again. The collector deduplicates the repeated `event_id`. Replay
never creates an installation ID, and the spool is deleted silently without
replay when it is corrupt, collection is disabled, or its installation ID was
reset, revoked, or no longer matches. `waza telemetry disable` and
`waza telemetry reset-id` delete it immediately; a process opted out by
environment or flag skips replay and leaves the spool for a later eligible run. CI runs never spool. Otherwise, slow, failing, or
offline collectors drop events silently. Telemetry never changes results, output, exit status, or
diagnostic tracing.

Known limitation: a CI system that Waza does not detect is treated as a
developer machine. Set `WAZA_TELEMETRY_OPTOUT=1` in such environments.

Source and development builds, including `go build` and `make build`
output, never collect; only release builds stamped with a plain `X.Y.Z`
version do.
