# Harbor ATIF trajectory fidelity

Observed: 2026-12-02. Status: schema/converter spike with one live Copilot
capture, not cross-agent runtime parity certification.

Tracks [microsoft/waza#1163](https://github.com/microsoft/waza/issues/1163),
under [microsoft/waza#1161](https://github.com/microsoft/waza/issues/1161).
Consumer: [microsoft/waza#1166](https://github.com/microsoft/waza/issues/1166).

## Recommendation

**Conditional go for #1166:** import results, text transcripts, ordered tool
calls, and explicitly available metrics. Gate each host-side grader on the
evidence required by its configured rules. **No-go for claiming full transcript
grader parity**, inferring invocation from skill installation, or resuming an
imported session for prompt grading.

ATIF can represent most necessary data, but optional fields and agent conversion
losses mean a valid trajectory is not necessarily sufficient grading evidence.
Missing evidence must produce an explicit unsupported/error result, not a pass,
zero usage, or a claim that no skills were invoked.

```mermaid
flowchart LR
  A[Harbor trial result and job lock] --> C[Importer evidence checks]
  B[ATIF trajectory and referenced segments] --> C
  C --> D[waza transcript and session digest]
  C --> E[Explicit unavailable capabilities]
  D --> F[Only eligible host-side graders]
  E --> G[Unsupported or error diagnostics]
```

## Evidence and capture boundary

Harbor sources below are pinned to
[`e4268312d95b1b69734bfe9c74bea21be1ba4858`](https://github.com/laude-institute/harbor/tree/e4268312d95b1b69734bfe9c74bea21be1ba4858).
Waza behavior was inspected at
[`a91317ebc5db43b1823220ab3dcd890096695207`](https://github.com/microsoft/waza/tree/a91317ebc5db43b1823220ab3dcd890096695207).

Authoritative Harbor references:

- [ATIF documentation](https://github.com/laude-institute/harbor/blob/e4268312d95b1b69734bfe9c74bea21be1ba4858/docs-mintlify/agents/atif.mdx)
  ([published docs](https://docs.harborframework.com/agents/atif)):
  trial artifact is normally `agent/trajectory.json`; current format is ATIF-v1.8.
- [Trajectory](https://github.com/laude-institute/harbor/blob/e4268312d95b1b69734bfe9c74bea21be1ba4858/src/harbor/models/trajectories/trajectory.py),
  [step](https://github.com/laude-institute/harbor/blob/e4268312d95b1b69734bfe9c74bea21be1ba4858/src/harbor/models/trajectories/step.py),
  and [remaining Pydantic models](https://github.com/laude-institute/harbor/tree/e4268312d95b1b69734bfe9c74bea21be1ba4858/src/harbor/models/trajectories):
  schema and validation are the contract, not inferred JSON examples.
- [Copilot converter](https://github.com/laude-institute/harbor/blob/e4268312d95b1b69734bfe9c74bea21be1ba4858/src/harbor/agents/installed/copilot_cli.py):
  `_convert_jsonl_to_trajectory`, `_record_tool_result`, `_apply_usage`.
- [Claude converter](https://github.com/laude-institute/harbor/blob/e4268312d95b1b69734bfe9c74bea21be1ba4858/src/harbor/agents/installed/claude_code.py):
  `_convert_events_to_trajectory`, `_convert_event_to_step`, `_build_metrics`.
- [Skills documentation](https://github.com/laude-institute/harbor/blob/e4268312d95b1b69734bfe9c74bea21be1ba4858/docs-mintlify/jobs/skills.mdx)
  ([published docs](https://docs.harborframework.com/jobs/skills)):
  upload/registration and job-lock digests establish availability/provenance,
  not invocation.
- [Trial result model](https://github.com/laude-institute/harbor/blob/e4268312d95b1b69734bfe9c74bea21be1ba4858/src/harbor/models/trial/result.py):
  execution timing and single-/multi-step usage aggregation.

The first Docker probe failed because the `dockerDesktopLinuxEngine` pipe was
absent. After the coordinator started the Linux daemon, a real run succeeded:
Harbor 0.27.0, Docker server 29.10.1 (`linux`), uv 0.13.9, Copilot CLI 1.0.119,
model `gpt-6-luna` selected by the agent. The installed Harbor release is a
separate observation from the pinned main-branch converter analysis above.

The tiny task used `python:3.12-slim`, `/app/example.py` containing
`print('hello')`, this repository's `examples/code-explainer` skill, and the
instruction "Invoke the code-explainer skill to explain /app/example.py. Read
the file and give a one-sentence answer. Do not edit any files."
It was run with `harbor run -p <tiny-task-dir> --skill
.\examples\code-explainer -a copilot-cli --jobs-dir <session-artifacts>`.
Harbor resolved native host authentication through its agent integration;
no credentials were written to the task, command arguments, or committed data.

The verifier reward `fixture_present: 1.0` only confirms that the tiny harness
completed, not explanation quality or grader parity. The job had one trial
and no exceptions. Native logs, job lock, trial result, and ATIF are retained
in the session artifacts under job `2026-12-02__18-16-38`; raw logs are not
committed because they contain environment/session metadata and copied skill text.

| Observed evidence | Result |
| --- | --- |
| Schema and messages | ATIF-v1.6, four steps: one user, two empty-text tool turns, one final assistant answer. Captured JSON also validates against the pinned Harbor `Trajectory` model. |
| Tool calls and results | Ordered `skill` with `{"skill":"code-explainer"}`, then `view` with `{"path":"/app/example.py"}`. Both matched observations retained `extra.success: true`. |
| Skill evidence | Explicit `skill` call survives into ATIF. Native JSONL contained **no `skill.invoked` event** in this run; it therefore does not demonstrate loss or preservation of that event type. |
| Final assistant answer | `` `example.py` prints the text `hello` to the console. `` |
| Usage | Trial agent totals and ATIF final totals agree: input 45,312 (including 29,735 cached), output 58, total 45,370; cost USD 0.001591275. Usage-file metadata also retained 15,568 cache-write tokens and 1 premium request. Do not add cached tokens again. |
| Timing | Trial agent execution: `2026-12-02T23:20:22.818581Z` to `2026-12-02T23:20:36.620791Z`, 13,802.210 ms (13,802 integer milliseconds). Copilot's own summary reported session duration 3,353 ms, demonstrating that timing sources have different scopes. |
| Conversion coverage | Debug log reports 56 unmapped native events (including lifecycle, model events, starts and deltas). Some are redundant with consolidated events; that count alone is not proof of semantic loss. It does establish why complete event parity cannot be assumed. |

No Anthropic API key was available in the process environment; **Claude Code
was not run**. Failed/parallel/repeated tool cases were not exercised in the
live run. Those remain schema/converter-based and synthetic-fixture evidence.
Follow-up capture should repeat the tiny task with `-a claude-code` when
credentials are available and add failure/parallel cases for both agents.

## Field mapping

Waza targets are in [events.go](../../internal/models/events.go),
[outcome.go](../../internal/models/outcome.go),
[engine.go](../../internal/execution/engine.go),
[session_events_collector.go](../../internal/execution/session_events_collector.go),
and [runner.go](../../internal/orchestration/runner.go).
These are proposed import mappings; this spike adds no importer.

| Evidence | ATIF / Harbor field | Waza target | Fidelity and required handling |
| --- | --- | --- | --- |
| Agent/model/session | `agent.name`, `agent.version`, `agent.model_name`, step `model_name`, optional `session_id` / `trajectory_id` | `ExecutionResponse.ModelID`, `SessionID`, result metadata | Keep agent/version and document identity separately. Copilot converter uses constant session ID `copilot-cli`; namespace by trial/document for correlation. Never interpret it as a resumable local SDK session. |
| Tool starts | `steps[].tool_calls[].function_name`, `tool_call_id` | SDK `tool.execution_start`: `Data.ToolName`, `ToolCallID`; `SessionDigest.ToolCalls`, `ToolCallCount`, `ToolsUsed` | One start per call, in step then call-array order. Preserve repeated names: `ToolsUsed` is an ordered list, not a set. For native Copilot parity, filter `report_intent` starts/results just as `SessionEventsCollector.On` does; Harbor's converter does not. Retain raw ATIF separately. Parallel arrays give serialization order, not proven wall-clock execution order. |
| Arguments | `tool_calls[].arguments` (required object) | start `Data.Arguments`; `ToolCall.Arguments` | Raw transcript arguments can retain arbitrary JSON. `ToolCallArgs` retains only `path`, `file_text`, `command`, `description`, `skill`. Claude `Read.file_path` needs an explicit adapter to `Path`; retain original arguments. Copilot non-object args are wrapped as `{"value": ...}` and Claude as `{"input": ...}`, not automatically mapped to `Command`. |
| Tool results | `observation.results[].source_call_id`, `content` | SDK `tool.execution_complete`: `Data.ToolCallID`, `Result.Content`; serialized `tool_result` | Join by ID within its owning step, never result-array position. A source ID must reference a call in that same step per the schema validator. Null source IDs cannot safely complete an arbitrary call. Preserve multiple results or emit a documented aggregation, not last-result-wins. |
| Tool outcome | result `extra.success` (Copilot session stream), `extra.is_error` (Copilot flat stream), `extra.tool_result_is_error` (Claude bundled result) | `Data.Success`, `ToolCall.Success`, diagnostics | No standard ATIF success field. Decode only documented producer keys; absence is unknown. A result body is not proof of success. Waza's digest bool cannot represent unknown: retain that limitation in import diagnostics, do not manufacture a trustworthy success flag. |
| Skill availability/load | Job-lock skill `name`, `digest`, `source`, `git_url`, `git_commit_id`; agent registration; possible `Read`/`view` of `SKILL.md` | Provenance metadata; ordinary tool calls | Installation, reading a file, and loading text are not invocation. Neither a digest nor a `SKILL.md` path populates `SkillInvocations`. |
| Skill invocation | Explicit `Skill`/`skill` tool with `arguments.skill`, or a future documented semantic event in `extra` | `ExecutionResponse.SkillInvocations` / `graders.Context.SkillInvocations` (`Name`, `Path`); SDK `skill.invoked` (`Data.Name`, `Path`, `Content`) | ATIF has no first-class invocation event. Claude's explicit `Skill` call can establish a named invocation under an agent-specific policy; path may be absent. Copilot converter has no `skill.invoked` branch and counts unhandled event types only in debug logs. Generic ATIF cannot certify complete invocation history. |
| Assistant/user text | `steps[].source`, `message`; optional `reasoning_content` | `assistant.message` / `user.message`, `Data.Content`; `ExecutionResponse.FinalOutput` | Agent is the assistant role. Keep reasoning separate. Waza's collector appends all assistant messages/deltas and `copilot.go` concatenates them without separators. Proposed ATIF projection concatenates genuine assistant message text once per step, not just the last answer; exclude identifiable tool-result salvage steps. Consolidated ATIF cannot recover missing native deltas or guarantee byte parity. Generic multimodal parts need explicit text projection with loss diagnostics; never silently stringify media as equivalent text. |
| Token usage | Trial `agent_result.n_input_tokens`, `n_output_tokens`, `n_cache_tokens`; ATIF `final_metrics.total_prompt_tokens`, `total_completion_tokens`, `total_cached_tokens`; step `metrics.prompt_tokens`, `completion_tokens`, `cached_tokens` | `UsageStats.InputTokens`, `OutputTokens`, `CacheReadTokens`; `SessionDigest.Usage` | Prefer complete authoritative trial agent totals, then ATIF final totals, then complete nonduplicated per-step coverage. Multi-step trials use `step_results[].agent_result` instead of root `agent_result`; require coverage for every executed step before summing. Never add alternative sources together; report disagreements. Input totals already include cache reads; null/missing is unknown, not zero. Trial `model_usage` can supply per-model breakdowns, not extra usage to add to totals. |
| Cache writes / cost / requests | Claude final `extra.total_cache_creation_input_tokens`; Copilot final `extra.copilot_usage.cache_write_tokens`, `premium_requests`; `total_cost_usd` | `UsageStats.CacheWriteTokens`, `PremiumRequests`, `ModelMetrics`; import metadata for USD cost | Producer-specific extras are optional. USD is not premium-request count or SDK request-cost units. Copilot `_apply_usage` replaces totals from the usage-output-file when available; JSON stdout alone may omit input usage. Claude includes cache creation in prompt tokens. No generic request-count or premium-request conversion. |
| Turns | optional step `llm_call_count`; `final_metrics.total_steps` | `UsageStats.Turns` | Total steps include user/system/non-LLM dispatch; they are not SDK turns. Preserve unavailable turns unless producer evidence supports the chosen definition. |
| Timing | optional step `timestamp`; trial `result.json.agent_execution.started_at` / `finished_at` (or per-step `step_results[].agent_execution`) | event `Timestamp` in memory; `ExecutionResponse.DurationMs`, `graders.Context.DurationMS`, `RunResult.DurationMs` | Use agent-execution phase duration, not container setup/verifier or first-to-last message span. ATIF lacks standard call start/end/duration fields; matched results are attached to issuing steps and may lose completion time. Missing execution timing cannot establish a duration bound. |

### Serialization and completeness traps

`TranscriptEvent` wraps an SDK `SessionEvent`, but its custom JSON marshaler
only retains `type`, `content`, `message`, `arguments`, `success`, `tool_call_id`,
`tool_name`, and `tool_result`. It **does not serialize** SDK timestamp/ID,
skill name/path, or token fields. In-memory SDK events therefore have greater
fidelity than saved waza transcripts. Populate the separate digest/usage and
skill-invocation grading context before serialization; retain source ATIF and
capability diagnostics if later regrading needs those fields.

Resolve or explicitly reject `continued_trajectory_ref`, external/embedded
subagents, and copied context (`is_copied_context`). Scope call IDs by
trial/trajectory/step. Do not fetch arbitrary external references, traverse
outside the job directory, flatten child calls into parent order, or count
replayed context twice. An unresolved segment, missing ATIF file, malformed
call/result reference, converter salvage, or unknown event loss must be visible;
a complete negative assertion (such as no forbidden tools) needs complete coverage.

## Grader support matrix

**Supported** means the required fields can be mapped for the stated subset,
not that an importer already exists. **Partial** needs producer/configuration
gates. **Unsupported** lacks necessary semantics. All rows assume a complete,
validated trajectory and original eval configuration.

| Grader | ATIF capability | Pinned Copilot / Claude converters | Missing evidence / import gate |
| --- | --- | --- | --- |
| `skill_invocation` | **Partial** with explicit named invocation; **unsupported** from generic messages or installed skills alone | Copilot: explicit `skill` call **observed**; **unsupported** for SDK `skill.invoked`-only evidence in the pinned converter. Claude: **partial** for preserved `Skill` calls (not live-tested). | Grader compares ordered `Context.SkillInvocations[].Name`, including multiplicity (`exact_match`, `in_order`, `any_order`). Requires complete semantic invocation coverage, name normalization and ordering. Never pass an empty list when capture coverage is unknown; path-only evidence cannot satisfy named requirements. |
| `behavior` | **Partial** overall; tool count/required/forbidden rules **supported** with complete call coverage | Both preserve structured tool names; usage optional, Copilot usage-file-dependent; timing outside ATIF | Needs digest count/list, input+output tokens for `max_tokens`, and agent execution duration for `max_duration_ms`. Gate only the configured checks. Current grader skips token checks when `Usage == nil` and accepts zero duration: importer must prevent these false passes when fields are unavailable. |
| `tool_constraint` | **Supported** for tool-name rules and matching argument keys; **partial** across agents | Copilot object args generally map directly; Claude `file_path` needs adaptation; explicit `Skill.skill` can serve `skill_pattern` | `matchesToolCall` reads only name, `Command`, `Path`, `Skill`, not result or success. Preserve regex semantics, raw names and original args; document alias normalization. Reject/mark unsupported configured argument checks when the producer omits that argument, rather than silently accepting missing negative evidence. |
| `action_sequence` | **Supported** for serialized call-name order; **partial** for real-time parallel order | Both emit ordered call arrays; no total wall-clock ordering for parallel calls | Grader compares `Session.ToolsUsed` with duplicates for exact/in-order/any-order modes. No arguments/results required. Preserve call-array order and state parallel semantics; do not sort by completion, deduplicate, or claim concurrency order. |
| `prompt` | **Partial**, depending on mode; session continuation **unsupported** | Neither ATIF session ID reconstructs a local Copilot SDK conversation | Independent mode sends only configured `Prompt` in a new judge session; it does not automatically include `Context.Transcript` or `Output`. Pairwise mode uses `Output` and `BaselineOutput` when provided. `continue_session` calls SDK `ResumeSessionWithOptions`: reject it for imported ATIF. A new transcript-aware judge prompt/replay contract is separate work, not an existing capability. Judge credentials/model access still required. |

Implementation evidence:
[skill_invocation](../../internal/graders/skill_invocation_grader.go),
[behavior](../../internal/graders/behavior_grader.go),
[tool_constraint](../../internal/graders/tool_constraint_grader.go),
[action_sequence](../../internal/graders/action_sequence_grader.go),
[prompt](../../internal/graders/prompt_grader.go).
The prompt grader is not currently a generic saved-transcript consumer despite
the roadmap grouping it with transcript-dependent graders.

## Reusable synthetic fixture

[`atif-claude-synthetic.json`](../../internal/testdata/harbor/atif-claude-synthetic.json)
is original synthetic data, not a captured run or an upstream example.
It uses ATIF-v1.7 to match the pinned Claude converter and is validated against
the pinned Harbor Pydantic `Trajectory` model. Its `extra.synthetic` marker,
agent version, and notes make that boundary explicit.

Expected import assertions for #1166:

- Four starts, in order `Skill`, `Bash`, `Read`, `Bash`; the repeated `Bash`
  must survive. Result order differs from call order and joins by ID.
- One explicit named skill tool call (`code-explainer`), not proof that all
  invocations in arbitrary runs are captured. `Read.file_path` maps to
  `ToolCallArgs.Path` only through a documented Claude adapter.
- The final `Bash` fails (`tool_result_is_error: true`); other explicit outcome
  flags are false. Content alone is insufficient to derive these outcomes.
- Input 380, output 60, cached input 70; behavior token total 440, not 510.
  Final totals equal the three agent steps' totals and are not additive to them.
- Last assistant answer is `The example prints hello.` The proposed native-like
  `FinalOutput` projection is all three agent messages concatenated without
  separators: `I will invoke code-explainer.Inspect the example and check the environment.The example prints hello.`
  Step timestamps do not establish agent execution duration; a
  duration-constrained grader needs trial timing.

Add negative/edge fixtures with the importer: absent metrics/timing, dropped
skill events, missing/duplicate IDs, orphan results, partial segments, multiple
results per call, copied context, and subagent references. In particular test
that unavailable token/duration/invocation evidence cannot yield a passing grade.
This fixture does not test native agent conversion, multimodal projection,
or real execution.

## #1166 gates and upstream asks

Proceed with a capability-aware importer, using original eval/export metadata
to select graders and retaining raw artifacts. Missing required evidence should
be an explicit per-grader unsupported/error diagnostic in results. If the
existing results schema cannot represent unsupported separately, use an explicit
error rather than silently dropping the grader or counting it as passed.
Keep verifier rewards distinguishable from host-side grades. Neither a reward
nor successfully parsing JSON establishes transcript completeness.

Before advertising parity, extend the successful Copilot capture with Claude
on Linux and verify failure/parallel cases against native logs for both agents.
Until then publish the agent/version/capability boundary, not a blanket claim.

Upstream ATIF/Harbor requests (proposals, not fields that exist today):

1. Define semantic skill invocation/load records with name, path, digest,
   event ID, timestamp and phase, preserving repeated invocations. In particular,
   preserve Copilot `skill.invoked` rather than only logging skipped types.
2. Standardize per-result success/error and per-call start/end timestamps.
   Keep unknown explicit; define parallel and partial-result ordering.
3. Emit machine-readable completeness/loss diagnostics, skipped event counts,
   missing segments and per-capability availability in the artifact, not just
   debug logs. This is necessary for trustworthy negative assertions.
4. Document stable token/cache/request units and aggregate scope (including
   subagents/continuations); expose usage availability separately from zero.
   Keep USD, AI credits and premium requests distinct.
5. Add converter fixtures for skill invocation, failed tools, parallel/repeated
   calls and missing usage for both Copilot native/flat streams and Claude.
   Version the producer behavior and preserve execution timing in trial results.

No runtime, CLI, result schema, public feature documentation, or dashboard
behavior changes in this spike.
