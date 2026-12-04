# Waza Squad Model Policy

Effective 2026-12-03, superseding the 2026-10-15 GPT-first assignments. This
project policy takes precedence over the generic model selection and silent
fallback guidance in Squad's managed templates. Earlier model assignments in
histories and decisions are historical, not current instructions.

Waza prefers Copilot Fusion for authoring and MAI models for review and bounded
support work.

## Resolve the assignment before selecting its model

1. **Review:** use `mai-code-2` (MAI Code 2) for every Squad review assignment:
   code, technical, claim/evidence, Responsible AI and release-media review,
   including reviews by a member other than Rusty. This review-only assignment
   takes precedence over the member's authoring or analysis model. Pass it
   explicitly to a host that supports per-spawn model selection.
   **Independence principle (disclosed limitation):** a review model should be
   complementary to, and preferably from a different family than, the work's
   author. Copilot Fusion may route to any family, including MAI, so a Fusion
   author's family is unknown. For Fusion or MAI-family authors, proceed with
   `mai-code-2` and state in the review record that family independence is
   unproven; do not claim it. Never review with the author's exact model: if the
   author used `mai-code-2`, review with `hydrafusion-max` and disclose the same
   limitation. Review independence also still requires a different identity from
   the author and the existing lockouts.
2. **Other assignments:** use `.squad/config.json`'s `agentModelOverrides` by
   lowercase member ID, then `defaultModel`. Charters document the same choices.
3. An explicit user request to change the policy wins. Do not reinterpret a generic
   request for speed or a larger context window as permission to change providers.

| Work | Preferred model | Members |
|------|-----------------|---------|
| Architecture and lead/planning work | `hydrafusion-max` | Rusty |
| Independent code, technical, claim and evidence review | `mai-code-2` | Rusty or another qualified non-author |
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
by the Copilot app's per-spawn `task` model parameter. Where a host exposes
Fusion only as an Auto routing tier, select model `auto` with tier `hydrafusion`
and report that `hydrafusion-max` was not selectable.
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
| Independent technical, claim and code review | Rusty | `mai-code-2` | Independent evidence/contract gate; never author self-approval |
| Bounded editorial documentation check, if needed | Saul | `mai-code-2` | Documentation consistency; not an automatic second blocking gate |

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
- For authoring, try the other advertised Fusion ID (`hydrafusion-max` or
  `hydrafusion`), then `mai-code-2`; a `mai-code-2` author then needs the
  `hydrafusion-max` reviewer above.
- For mechanical support work, try advertised `mai-code-2-flash`, then
  `mai-code-1.1-flash`. Do not upgrade routine logging into a Fusion or premium
  implementation assignment.
- If `mai-code-2` is unavailable for review, report the blocker and obtain a
  decision for another complementary reviewer; never silently substitute the
  author's model.
- Retry only confirmed model-availability failures, not arbitrary task, test,
  permission, or tool errors. Try each candidate at most once.
- Record an actual fallback and briefly surface the changed model. Do not
  silently omit the model parameter or switch to a provider outside the Fusion
  and MAI candidates. If they are exhausted, ask before using GPT or another
  provider.
- On hosts without per-spawn model control, report that limitation. Do not claim
  that a charter or JSON preference changed the host's actual model.

## Maintaining the policy

Keep config, active charters, and the roster aligned. Do not add invented
`taskModelOverrides` or other unsupported runtime configuration keys.
After an upgrade, reapply the small Waza policy hook in `squad.agent.md` and
preserve the repository contributor hook in `.github/copilot-instructions.md`.
See `meet-the-squad.md` for upgrade and verification commands.
