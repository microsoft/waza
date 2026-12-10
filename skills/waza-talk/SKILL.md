---
name: waza-talk
description: "Author the waza talk deck on the pinned githubnext/cracktro engine: pipeline, grader and evidence scenes at /waza/talk/. USE FOR: waza talk, waza deck, waza presentation, cracktro deck for waza, talk scene edits. DO NOT USE FOR: .pptx files (use pptx), running evals (use waza-interactive), general web pages."
---

# Waza Talk

Companion to the upstream `cracktro` skill, which owns the engine, scene mechanics and checks.

## Workflow

1. Run `node skills/waza-talk/scripts/install-cracktro.mjs`. It installs cracktro v0.2.0 (pinned commit) into the git-ignored `.agents/skills/cracktro/`.
2. Read `.github/cracktro.md`, then the installed cracktro `SKILL.md`.
3. Edit `site/public/talk/deck.js` and `slides.md`. The deck has a title and three scenes: `pipeline`, `grader`, `evidence`. Add scenes or tours only when asked.
4. Verify with [references/checks.md](references/checks.md).

## Rules

- Facts come from `README.md`, `CHANGELOG.md` and `site/` docs, with evidence permalinks at a full SHA.
- Label example values illustrative on stage and in the reading view. Never invent gains or run paid evals.
- Sound stays muted until `M`. `Q` or the OS setting stills motion. Every step works from the keyboard.
- Keep all assets local under `/waza/talk/`. Merging deploys via Pages; authoring alone publishes nothing.

## Examples

- "Tighten the pipeline scene": edit its stage text, then rerun the checks.
- "New numbers on the evidence scene": use saved `results.json` values, or keep the illustrative tag.
- "Mention v0.42.5": cite `## [0.42.5]` from `CHANGELOG.md` exactly.

## Troubleshooting

`gh skill install` returns a SAML error or 403: use the installer, which clones the public tag anonymously.