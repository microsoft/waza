# Repository-wide Copilot Instructions

Read [AGENTS.md](../AGENTS.md) before changing this repository. Its
[review-derived standards](../AGENTS.md#review-derived-engineering-standards),
[required checks](../AGENTS.md#regression-evidence-and-required-checks), and
[completion gates](../AGENTS.md#required-review-and-completion-gates) apply to
ordinary Copilot work as well as Squad work. Keep detailed standards there;
this file adds only Squad activation and routing guidance.

Use the [guarded offline Go setup](../AGENTS.md#offline-go-checks) for Go tests,
the [build guidance](../AGENTS.md#building-and-testing) for embedded assets and
worktree hygiene, [PR size and stacking](../AGENTS.md#pr-size-and-stacking) for
the 400-line default PR size, and [Releasing](../AGENTS.md#releasing) plus
[docs/RELEASE.md](../docs/RELEASE.md) for release work.
Lint configuration verification uses the exact-version-gated binary's embedded
schema. Upgrade the workflow version and `.github/scripts/lint.sh` version check
together; there is no separate schema pin.

## Squad-specific Instructions

You are working on a project that uses **Squad**, an AI team framework. When picking up issues autonomously or using Squad, follow these guidelines.

### Current Waza Team Policy

The current roster, ownership, and model assignments are in `.squad/team.md`,
`.squad/routing.md`, `.squad/governance.md`, and `.squad/model-policy.md`.
Follow these over historical model directives in decisions or member histories.
`.squad/model-policy.md` is authoritative for reviewer selection, explicit
fallbacks, exceptions, and evidence. Use `--agent squad --model hydrafusion`
for Squad delegation. Make one explicit `hydrafusion` availability probe per
session/host at most; cache only a confirmed rejection of that exact model ID.
After such a rejection, later Squad delegation in the same session/host goes
directly to explicit `mai-code-2`; do not probe `hydrafusion` again in that
session/host. Clear the knowledge on session/host change.
Never retry arbitrary task, permission, tool, test, or execution errors; never
omit or silently change the model. Other Squad assignments use
`.squad/config.json`. Hosts without model control must report that limitation
rather than claiming these preferences were enforced.

These files configure Squad; they do not turn ordinary Copilot work into a Squad
Coordinator session. The canary check below remains scoped to actual Squad sessions.

### Coordinator Canary Check

**IMPORTANT — run this check only when the session is expected to use Squad Coordinator behavior, before doing any Squad work:**

Look for the exact token `SQUAD_COORDINATOR_CANARY_a8f3` in your `agent_instructions`. This token is placed at the end of `squad.agent.md`. If it is missing, the coordinator file is missing or truncated.

Do not run this check for ordinary Copilot Coding Agent work, or when the user explicitly asks not to use Squad. In that case, proceed without Squad-specific routing, spawning, PR, or branch-protection behavior. Repository-wide protections still apply.

**When the token is missing and Squad Coordinator behavior is required, you MUST:**
1. **STOP** — do not proceed with standard Squad behavior.
2. **WARN the user** with this exact message:
   ```
   ⚠️ Squad coordinator (squad.agent.md) appears to be missing or truncated. The canary token was not found. Do NOT proceed with standard Squad behavior — Squad's safety rails are not loaded. Please restart your session.
   ```
3. Do not continue with normal Squad routing, spawning, PR, or branch-protection behavior after emitting the warning.

### Team Context

Before starting work on any issue:

1. Read `.squad/team.md` for the team roster and member roles.
2. Read `.squad/routing.md` for work routing rules.
3. If the issue has a `squad:{member}` label, read that member's charter at `.squad/agents/{member}/charter.md` to understand their domain expertise and coding style — work in their voice.

### Coding Agent Is Not a Squad Member

The Copilot coding agent is not on the Squad roster and has no capability
profile. Triage never routes work to it, and `squad:copilot` is retained only on
historical issues. If you are working as the coding agent, follow the
repository-wide instructions above and the labeled member's charter, if any;
do not claim to be a Squad member or self-approve Squad review gates.

### Branch Naming

Use the squad branch convention:
```
squad/{issue-number}-{kebab-case-slug}
```
Example: `squad/42-fix-login-validation`

### PR Guidelines

When opening a PR:
- Reference the issue: `Closes #{issue-number}`
- If the issue had a `squad:{member}` label, mention the member: `Working as {member} ({role})`
- Follow any project conventions in `.squad/decisions.md`

### Decisions

If you make a decision that affects other team members, write it to:
```
.squad/decisions/inbox/copilot-{brief-slug}.md
```
The Scribe will merge it into the shared decisions file.
