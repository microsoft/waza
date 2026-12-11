---
name: waza-talk
description: "Plan and author waza talk decks on the pinned githubnext/cracktro engine at /waza/talk/: scope intake, slide plan, bands and scenes. USE FOR: waza talk, waza deck, waza presentation, cracktro deck for waza, release showcase, talk scope or slide plan. DO NOT USE FOR: .pptx files (use pptx), running evals (use waza-interactive), general web pages."
---

# Waza Talk

Companion to the upstream `cracktro` skill, which owns the engine, mechanics and checks.

## Workflow

1. **Scope first.** Settle audience, length, goal, bands, release and fact sources with [references/scope.md](references/scope.md), asking only for what the request leaves open. Show the slide plan; build after approval.
2. Run `node skills/waza-talk/scripts/install-cracktro.mjs` to install pinned cracktro v0.2.0 into the git-ignored `.agents/skills/cracktro/`.
3. Read `.github/cracktro.md`, then the installed cracktro `SKILL.md`.
4. Build the plan in `site/public/talk/deck.js` and `slides.md`: one `group` and `bands` entry per band, stable slide ids.
5. Verify with [references/checks.md](references/checks.md).

## Rules

- Facts come from `README.md`, `CHANGELOG.md` and `site/` docs, with evidence permalinks at a full SHA.
- Label example values illustrative on stage and in the reading view. Never invent gains or run paid evals.
- Sound stays muted until `M`. `Q` or the OS setting stills motion. Every step works from the keyboard.
- Keep all assets local under `/waza/talk/`. Merging deploys via Pages; authoring publishes nothing.

## Examples

- "5-minute talk on graders only": plan the `grade` band at 5-7 slides; ask only for the audience.
- "Release showcase for v0.42.4": read `## [0.42.4]` in `CHANGELOG.md`; confirm it is published.

## Troubleshooting

`gh skill install` returns SAML or 403 errors: use the installer, which clones the public tag anonymously.
