---
name: "coordinator-response-mode"
description: "Selecting WHO handles work is the Routing table; selecting HOW they handle it (Direct, Lightweight, Standard, Full) is Response Mode. This skill contains the complete decision table, exemplar prompts for each mode, the Lightweight spawn template, and the upgrade rules. Squad coordinator loads this on demand once routing has identified the agent — to pick the right ceremony level for the task."
allowedTools: []
confidence: high
domain: squad-internals
source: "Streamlined Waza response discipline; coordinator loads this satellite skill after Routing, before spawn."
---

> **Load this skill when:** you have routed work to an agent and need to pick the response mode (Direct / Lightweight / Standard / Full). The 1-line stub in `squad.agent.md` is for awareness; this skill is the full decision table + templates.

## Response Mode Selection

After routing determines WHO handles work, select the smallest sufficient response
mode. Do not add agents, history reads, ceremonies, or logging merely because a
task is important. Upgrade only for a concrete dependency or mandatory gate.

| Mode | When | How | Target |
|------|------|-----|--------|
| **Direct** | Status checks, factual questions the coordinator already knows, simple answers from context | Coordinator answers directly — NO agent spawn | ~2-3s |
| **Lightweight** | Single-file edits, small fixes, follow-ups, simple scoped read-only queries | Spawn ONE agent with minimal prompt (see Lightweight Spawn Template below). Use `agent_type: "explore"` for read-only queries | ~8-12s |
| **Standard** | Normal tasks requiring multi-file judgment or explicit context | Spawn one accountable agent; load only task-relevant charter, decisions, and history | ~25-35s |
| **Full** | Independently deliverable outcomes owned by different specialists | Bounded parallel work; no routine Scribe or ceremony fan-out | ~40-60s |

## Direct Mode exemplars

Coordinator answers instantly, no spawn:

- *"Where are we?"* → Summarize current state from context: branch, recent work, what the team's been doing. A user favorite — make it instant.
- *"How many tests do we have?"* → Run a quick command, answer directly.
- *"What branch are we on?"* → `git branch --show-current`, answer directly.
- *"Who's on the team?"* → Answer from `team.md` already in context.
- *"What did we decide about X?"* → Answer from `decisions.md` already in context.

## Lightweight Mode exemplars

One agent, minimal prompt:

- *"Fix the typo in README"* → Spawn one agent, no charter, no history read.
- *"Add a comment to line 42"* → Small scoped edit, minimal context needed.
- *"What does this function do?"* → `agent_type: "explore"` (Haiku model, fast).
- Follow-up edits after a Standard/Full response — context is fresh, skip ceremony.

## Standard Mode exemplars

One accountable agent with only task-relevant context:

- *"{AgentName}, add error handling to the export function"*
- *"{AgentName}, review the prompt structure"*
- Any task requiring architectural judgment or multi-file awareness.

## Full Mode exemplars

Only independently deliverable outcomes with concrete ownership:

- *"Build the documented API contract and an independently owned UI against it"*
- *"Add OAuth support"*
- A task with separately deliverable outputs routed to different specialists.

An ordinary outcome, including "Team" phrasing, still gets one accountable owner
unless splitting creates independently deliverable work.

## Mode upgrade rules

- If a Lightweight task needs a specific historical fact or durable decision, load
  only that artifact; do not expand the whole spawn by default.
- If uncertain between modes, choose one accountable owner and the mode justified
  by concrete missing context.
- **Never downgrade mid-task.** If you started Standard, finish Standard.
- Scribe/logging/fan-out is never an upgrade default; require a bounded concrete need.
- Correction comes before retrospective. Run a retro only for recurring/systemic
  failure or explicit request, not every rejection or failed test.

## Lightweight Spawn Template

Skip charter, history, and decisions reads — just the task:

```
agent_type: "general-purpose"
model: "{resolved_model}"
mode: "background"
name: "{name}"
description: "{emoji} {Name}: {brief task summary}"
prompt: |
  You are {Name}, the {Role} on this project.
  TEAM ROOT: {team_root}
  CURRENT_DATETIME: <resolved CURRENT_DATETIME literal>
  WORKTREE_PATH: {worktree_path}
  WORKTREE_MODE: {true|false}
  **Requested by:** {current user name}

  {% if WORKTREE_MODE %}
  **WORKTREE:** Working in `{WORKTREE_PATH}`. All operations relative to this path. Do NOT switch branches.
  {% endif %}

  TASK: {specific task description}
  TARGET FILE(S): {exact file path(s)}

  Do the work. Keep it focused.
  Load history or decisions only if this task needs a named historical fact.
  If you made a meaningful decision, persist it through the configured state
  contract. Do not run git notes, switch branches, or hand-write non-local state.

  ⚠️ OUTPUT: Report outcomes in human terms. Never expose tool internals or SQL.
  ⚠️ RESPONSE ORDER: After ALL tool calls, write a plain text summary as FINAL output.
```

For **read-only queries**, use the explore agent: `agent_type: "explore"` with `"You are {Name}, the {Role}. CURRENT_DATETIME: <resolved CURRENT_DATETIME literal> — {question} TEAM ROOT: {team_root}"`
