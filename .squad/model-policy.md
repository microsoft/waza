# Waza Squad Model Policy

Effective 2026-12-05, superseding the 2026-12-03 and 2026-10-15 assignments. This
project policy takes precedence over the generic model selection and silent
fallback guidance in Squad's managed templates. Earlier model assignments in
histories and decisions are historical, not current instructions.

Waza prefers Copilot Fusion for authoring and configured defaults for bounded
support work.

## Resolve the assignment before selecting its model

1. **Squad delegation:** use `agent_type` `Squad` and explicit model
   `hydrafusion`. If the host rejects `hydrafusion`, retry with explicit
   `mai-code-2`; make this at most one explicit `hydrafusion` probe per
   session/host. Cache only a confirmed model-availability rejection of that exact ID; after that
   rejection, later Squad delegation in the same
   session/host goes directly to explicit `mai-code-2`. Clear the knowledge on
   session/host change. Never silently fall back or omit the model.
2. **Code review:** select from the actual author's model. For MAI-family
   authors (`mai-code-2`, `mai-code-2-flash`, and related IDs), use an available
   `gpt-6*` reviewer. For every other author, prefer `hydrafusion-max`, then
   `hydrafusion`, when available and not the author's exact model; otherwise use
   `mai-code-2`. Do not use GPT for a non-MAI author.
3. **Non-code review:** Saul's bounded editorial review uses `mai-code-2`, and
   Rai and Fact Checker use `mai-code-2`; the MAI-author exception above
   (`gpt-6*`) applies to all three. Retain any other configured defaults.
4. **Other assignments:** use `.squad/config.json`'s `agentModelOverrides` by
   lowercase member ID, then `defaultModel`. Charters document the same choices.
5. An explicit user request to change the policy wins. Do not reinterpret a generic
   request for speed or a larger context window as permission to change providers.

Never review with the author's exact model. Review independence also requires a
different identity from the author and the existing lockouts. If the host does
not report the actual author model, record that limitation; never guess.

| Work | Preferred model | Members |
|------|-----------------|---------|
| Architecture and lead/planning work | `hydrafusion-max` | Rusty |
| Independent code, technical, claim and evidence review | `.squad/model-policy.md` matrix | Rusty or another qualified non-author |
| Go implementation and evaluation runtime | `hydrafusion` | Linus |
| Test design and test implementation | `hydrafusion` | Basher |
| Performance and reliability analysis | `hydrafusion-max` | Turk |
| Web design and frontend implementation | `hydrafusion` | Yen |
| Release and developer infrastructure | `hydrafusion` | Virgil |
| Reproducible browser/CLI media capture, editing automation, exports | `hydrafusion` | Tess |
| Documentation, information architecture, developer relations | `hydrafusion` | Livingston, Saul, Danny |
| Bounded logging and work monitoring | `mai-code-2-flash` | Scribe, Ralph |
| Responsible AI review and evidence verification | `mai-code-2` | Rai, Fact Checker |

`hydrafusion` and `hydrafusion-max` are the Copilot Fusion model IDs advertised
by the Copilot app's per-spawn `task` model parameter. Squad delegation must
never use `auto`; if the host rejects `hydrafusion`, retry with explicit
`mai-code-2` as described in rule 1.
These are host model IDs, not benchmark rankings or promises of account access.
`mai-code-2` and `mai-code-2-flash` are MAI model IDs advertised by the same
per-spawn `task` model parameter.
Do not replace them with older model names from the bundled catalog just because
that catalog predates the host.

## Release-media task routing

For every release, follow `docs/RELEASE-MEDIA.md`. Select the role first, then
pass the existing host's supported explicit model parameter at dispatch:

| Media task | Accountable role | Explicit model | Role-fit rationale |
|------------|------------------|----------------|--------------------|
| Browser/CLI capture, FFmpeg/editing automation, caption timing, reproducible exports and artifact manifest | Tess | `hydrafusion` | Tool-driven implementation and reproducible technical work |
| Narrative, storyboard, opening hook, script, caption copy and draft social copy | Danny | `hydrafusion` | Audience-aware writing grounded in verified features |
| Independent technical, claim and code review | Rusty | Policy matrix | Independent evidence/contract gate; never author self-approval |
| Bounded editorial documentation check, if needed | Saul | `mai-code-2` (MAI-author exception applies) | Documentation consistency; not an automatic second blocking gate |

These are role-fit selections, not empirically benchmarked "best" models.
Use the supported `task` tool's `model` parameter (or the host's supported
equivalent); config retains only `agentModelOverrides` and `defaultModel`.
Do not invent per-task runtime fields or change another member's default for a
media subtask. Report the actual model used or an enforcement limitation.
Capture remains gated on verified release readiness even if a model is available;
no paid evaluations or paid media services are authorized.

## Availability and fallbacks

- Verify against the current host's advertised models. A syntactically valid ID
  does not prove entitlement, availability, or successful execution.
- For later Squad delegation, follow the one-probe/session-host cache rule above.
  For other authoring, try the permitted next advertised Fusion ID under the
   task's configured assignment, then explicit `mai-code-2`.
- For mechanical support work, try advertised `mai-code-2-flash`, then
  `mai-code-1.1-flash`. Do not upgrade routine logging into a Fusion or premium
  implementation assignment.
- Apply the review matrix above; if no permitted reviewer is available, report
  the blocker and obtain a decision. Never silently substitute the author's model.
- Retry only confirmed model-availability failures, not arbitrary task, test,
  permission, tool, or execution errors. Try each candidate at most once, with
  the exact-ID cache scoped to one session/host.
- Record an actual fallback and briefly surface the changed model. Do not
  silently omit the model parameter or switch to a provider outside the Fusion
  and MAI candidates. If they are exhausted, ask before using GPT or another
  provider, except for the permitted `gpt-6*` MAI-author review exception.
- On hosts without per-spawn model control, report that limitation. Do not claim
  that a charter or JSON preference changed the host's actual model.

PR evidence must record actual author and reviewer models, any fallback or
exception, and that Fusion underlying-family independence is unverified when
Fusion is involved. Never invent selector IDs.

## Maintaining the policy

Keep config, active charters, and the roster aligned. Do not add invented
`taskModelOverrides` or other unsupported runtime configuration keys.
After an upgrade, reapply the small Waza policy hook in `squad.agent.md` and
preserve the repository contributor hook in `.github/copilot-instructions.md`.
See `meet-the-squad.md` for upgrade and verification commands.
