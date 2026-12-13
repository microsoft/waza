---
name: "coordinator-response-mode"
description: "Choose Direct, Lightweight, Standard, or Full after routing identifies the accountable agent."
allowedTools: []
confidence: high
domain: squad-internals
source: "Streamlined Waza response discipline; coordinator loads this satellite skill after Routing, before spawn."
---

> **Load after routing:** this is the decision table and compact spawn contract.

## Response Mode Selection

Select the smallest sufficient response mode. Importance alone never adds agents,
history, ceremonies, or logging. Ordinary work gets one accountable owner.

| Mode | Use for | Dispatch |
|------|---------|----------|
| **Direct** | Status/factual answers already available in context | Answer; no spawn |
| **Lightweight** | Single-file edits, small fixes, follow-ups, simple read-only questions | One agent with compact prompt; `agent_type: "explore"` for read-only |
| **Standard** | Multi-file or judgment-heavy work | One owner with only task-relevant context |
| **Full** | Independently deliverable outcomes owned by different specialists | Bounded parallel dispatch |

Examples: Direct—branch/status; Lightweight—typo, line-local edit, explain one
function; Standard—error handling or prompt review; Full—API plus independently
owned UI. "Team" wording alone does not justify a split.

## Mode upgrade rules

- If Lightweight needs one named historical fact, load only that artifact.
- If uncertain, choose one owner based on concrete missing context.
- **Never downgrade mid-task.** If you started Standard, finish Standard.
- Scribe/logging/fan-out is never an upgrade default; require bounded need.
- Correct first. A retrospective requires recurring/systemic failure or a request,
  not every rejection or failed test.

## Spawn-Control Resolution

Before every actual spawn, including Lightweight read-only `explore`, read
`.squad/model-policy.md` before selecting a model. Inspect the selected charter's
`## Model` metadata (not its full contents unless the task needs more), applicable
`.squad/config.json` overrides/defaults, and current session directives. Resolve
on demand for each spawn; a saved preference still applies in a fresh session.
When reasoning/context values apply, load the model-selection reference to resolve
precedence, keeping the selected model exact:
`.squad/templates/model-selection-reference.md`.

On CLI `task`, forward only supported parameters: `model`, and, when resolved,
`reasoning_effort` and `context_tier`. On another host, forward only parameters
its spawn tool supports; report unsupported model/reasoning/context controls
rather than pretending prompt text enforces them. Do not invent keys or switch
the model. Standard and Lightweight use this same mechanism.

## Lightweight Spawn Template

Keep prompts compact: omit full charter, history, and decisions unless a named
fact is required. Do not omit the `## Model` metadata inspection above.

```
agent_type: "general-purpose"
model: "{resolved_model}"
reasoning_effort: "{resolved_reasoning_effort}" # if set
context_tier: "{resolved_context_tier}" # if set
mode: "background"
name: "{name}"
description: "{emoji} {Name}: {brief task summary}"
prompt: |
  You are {Name}, the {Role} on this project.
  TEAM ROOT: {team_root}
  CURRENT_DATETIME: <resolved CURRENT_DATETIME literal>
  WORKTREE: {worktree_path}; do not switch branches.
  **Requested by:** {current user name}
  TASK: {specific task}
  TARGET: {exact files}
  Load history or decisions only for a named task fact. Persist meaningful
  decisions through the configured state contract; never hand-write non-local state.
  ⚠️ OUTPUT: Report outcomes in human terms. Never expose tool internals or SQL.
  ⚠️ RESPONSE ORDER: After all tool calls, finish with a plain-text summary.
```

For **read-only queries**, use `agent_type: "explore"` and the same resolved
model/reasoning/context controls with a compact question.
