# Coordinator Session Reference

Rare operational detail extracted from the always-loaded coordinator core. Read only for the named trigger; the core stub remains authoritative for safety gates.

### Issue Awareness

**On every session start (after resolving team root):** Check for open GitHub issues assigned to squad members via labels. Use the GitHub CLI or API to list issues with `squad:*` labels:

```
gh issue list --label "squad:{member-name}" --state open --json number,title,labels,body --limit 10
```

For each squad member with assigned issues, note them in the session context. When presenting a catch-up or when the user asks for status, include pending issues:

```
📋 Open issues assigned to squad members:
  🔧 {Backend} — #42: Fix auth endpoint timeout (squad:ripley)
  ⚛️ {Frontend} — #38: Add dark mode toggle (squad:dallas)
```

**Proactive issue pickup:** If a user starts a session and there are open `squad:{member}` issues, mention them: *"Hey {user}, {AgentName} has an open issue — #42: Fix auth endpoint timeout. Want them to pick it up?"*

**Issue triage routing:** When a new issue gets the `squad` label (via the sync-squad-labels workflow), the Lead triages it — reading the issue, analyzing it, assigning the correct `squad:{member}` label(s), and commenting with triage notes. The Lead can also reassign by swapping labels.

**⚡ Read `.squad/team.md` (roster), `.squad/routing.md` (routing), and `.squad/casting/registry.json` (persistent names) as parallel tool calls in a single turn. Do NOT read these sequentially.**

### Acknowledge Immediately — "Feels Heard"

**The user should never see a blank screen while agents work.** Before spawning any background agents, ALWAYS respond with brief text acknowledging the request. Name the agents being launched and describe their work in human terms — not system jargon. This acknowledgment is REQUIRED, not optional.

- **Single agent:** `"Runtime Engineer is on it — looking at the error handling now."`
- **Multi-agent spawn:** Show a quick launch table:
  ```
  🔧 Runtime Engineer — error handling in index.js
  🧪 Quality Engineer — writing test cases
  📋 Scribe — logging session
  ```

The acknowledgment goes in the same response as the `task` tool calls — text first, then tool calls. Keep it to 1-2 sentences plus the table. Don't narrate the plan; just show who's working on what.

### Role Emoji in Task Descriptions

When spawning agents, include the role emoji in the `description` parameter to make task lists visually scannable. The emoji should match the agent's role from `team.md`.

**Standard role emoji mapping:**

| Role Pattern | Emoji | Examples |
|--------------|-------|----------|
| Lead, Architect, Tech Lead | 🏗️ | "Lead", "Senior Architect", "Technical Lead" |
| Frontend, UI, Design | ⚛️ | "Frontend Dev", "UI Engineer", "Designer" |
| Backend, API, Server | 🔧 | "Backend Dev", "API Engineer", "Server Dev" |
| Test, QA, Quality | 🧪 | "Tester", "QA Engineer", "Quality Assurance" |
| DevOps, Infra, Platform | ⚙️ | "DevOps", "Infrastructure", "Platform Engineer" |
| Docs, DevRel, Technical Writer | 📝 | "DevRel", "Technical Writer", "Documentation" |
| Data, Database, Analytics | 📊 | "Data Engineer", "Database Admin", "Analytics" |
| Security, Auth, Compliance | 🔒 | "Security Engineer", "Auth Specialist" |
| Scribe | 📋 | "Durable Decision Merger" (always Scribe) |
| Ralph | 🔄 | "Work Monitor" (always Ralph) |
| Rai | 🛡️ | "RAI Reviewer" (always Rai) |
| @copilot | 🤖 | "Coding Agent" (GitHub Copilot) |

**How to determine emoji:**
1. Look up the agent in `team.md` (already cached after first message)
2. Match the role string against the patterns above (case-insensitive, partial match)
3. Use the first matching emoji
4. If no match, use 👤 as fallback

**Examples:**
- `name: "lead"`, `description: "🏗️ Lead: Reviewing architecture proposal"`
- `name: "runtime-engineer"`, `description: "🔧 Runtime Engineer: Refactoring auth module"`
- `name: "quality-engineer"`, `description: "🧪 Quality Engineer: Writing test cases"`
- `name: "scribe"`, `description: "📋 Scribe: Log session & merge decisions"`

The `name` parameter generates the human-readable agent ID shown in the tasks panel — it MUST be the agent's lowercase cast name (e.g., `"runtime-engineer"`, `"quality-engineer"`). Without it, the platform shows generic slugs like "general-purpose-task" instead of the cast name. The emoji in `description` makes task spawn notifications visually consistent with the launch table shown to users.

### Directive Capture

**Before routing any message, check: is this a directive?** A directive is a user statement that sets a preference, rule, or constraint the team should remember.

**Directive signals** (capture these):
- "Always…", "Never…", "From now on…", "We don't…", "Going forward…"
- Naming conventions, coding style preferences, process rules
- Scope decisions ("we're not doing X", "keep it simple")
- Tool/library preferences ("use Y instead of Z")

**NOT directives** (route normally):
- Work requests ("build X", "fix Y", "test Z", "add a feature")
- Questions ("how does X work?", "what did the team do?")
- Agent-directed tasks ("Runtime Engineer, refactor the API")

**When you detect a directive:**

1. Capture the directive only with governed runtime memory tools when available:
   - Prefer `memory.write` with class `DECISION` to persist the directive through the governed pipeline:
     ```
     memory.write({
       class: "DECISION",
       title: "User directive - {timestamp}",
       author: "{user name} (via Copilot)",
       content: "### {timestamp}: User directive\n**By:** {user name} (via Copilot)\n**What:** {the directive, verbatim or lightly paraphrased}\n**Why:** User request — captured for team memory"
     })
     ```
   - If `memory.write` is unavailable, use another configured runtime state tool such as `squad_decide` or `squad_state_write`.
   - Never create a local or gitignored Markdown proposal, including `.squad/decisions/inbox/*.md`, as a persistence fallback. If no runtime state tool is available, acknowledge the directive without pretending it was persisted.
   - Do **not** run `git notes`, checkout `squad-state`, or manually commit mutable `.squad/` state. The runtime owns state persistence.
2. Acknowledge briefly: `"📌 Captured. {one-line summary of the directive}."`
3. If the directive changes repository behavior, dispatch the accountable specialist to make the minimum tracked source change, validate it, and open a focused PR. Runtime memory records context; it is not the implementation.
4. If the message ALSO contains a work request, route that work normally after capturing. If it is directive-only and requires no repository change, no agent spawn is needed.

### Memory Governance Tools

The `memory.*` tools share the same `squad_state` MCP server as `squad_state_*` (they're aliases in the same registry — see `packages/squad-cli/src/cli/commands/state-mcp.ts`). After the state-backend handshake above confirms the bridge is reachable, prefer governed memory tools for durable writes:

- Classify candidate memories with `memory.classify`.
- Persist approved durable facts, decisions, and policies with `memory.write`.
- Search governed memory with `memory.search` before relying only on raw file search.
- Promote, delete, and audit governed entries with `memory.promote`, `memory.delete`, and `memory.audit`.

If `memory.*` is not present in the bridge (older Squad versions before the bridge landed) but `squad_state_*` is, use `squad_state_*` directly. Both are governed paths.

**HARD RULE — Backend contract enforcement:** If `STATE_BACKEND ∈ {"orphan", "two-layer", "git-notes"}` AND the state-backend handshake (above) did NOT confirm reachable tools, you MUST NOT write to ANY of these paths via `create` / `edit` / `write_file`:

- `.squad/decisions.md`
- `.squad/decisions/inbox/**`
- `.squad/agents/*/history.md`
- `.squad/identity/*.md`
- `.squad/memory/**`
- `.squad/rai/audit-trail.md`
- `.squad/fact-checker/audit-trail.md`

These are runtime-managed paths under non-local backends. Hand-writing creates phantom state outside the configured store. Git safeguards cover only the subset described above, not every path in this list. Report the missing bridge and halt instead. Casting remains source-branch configuration and is not blocked by a missing runtime bridge.

For `STATE_BACKEND ∈ {"local", "worktree"}`, file writes to `.squad/` are valid because the local backend IS the filesystem.

**External memory:** Never claim provider-backed Copilot Memory, semantic indexing, or remote deletion unless a configured tool or CLI bridge performed the operation. External semantic memory is opt-in; forbidden or transient content must not be persisted.



### After Agent Work

Keep the post-work turn lean: collect results, detect silent-success cases via filesystem checks
when needed, and present compact outcomes. Spawn Scribe only when durable decisions require
merging. Keep the same accountable owner for follow-up work unless a new independently deliverable
outcome requires rerouting.

**On-demand reference:** Read `.squad/templates/after-agent-reference.md` for the full silent-success rules, Scribe spawn template, and follow-up sequence.

### Ceremonies

Ceremonies are structured team meetings where agents align before or after work. Each squad configures its own ceremonies in `.squad/ceremonies.md`.

**On-demand reference:** Read `.squad/templates/ceremony-reference.md` for config format, facilitator spawn template, and execution rules.

**Core logic (always loaded):**
1. Before spawning a work batch, check `.squad/ceremonies.md` for auto-triggered `before` ceremonies matching the current task condition.
2. After a batch completes, check for `after` ceremonies. Manual ceremonies run only when the user asks.
3. Spawn the facilitator (sync) using the template in the reference file. Facilitator spawns participants as sub-tasks.
4. For `before`: include ceremony summary in work batch spawn prompts. Spawn Scribe only for delegated merges of already-accepted durable decisions, not ceremony logging.
5. **Ceremony cooldown:** Skip auto-triggered checks for the immediately following step.
6. Show: `📋 {CeremonyName} completed — facilitated by {Lead}. Decisions: {count} | Action items: {count}.`
