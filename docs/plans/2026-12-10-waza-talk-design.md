# waza-talk: interactive talks on Cracktro

Date: 2026-12-10
Status: approved design; companion skill and three-scene proof implemented

## Goal

Give Waza a repeatable way to build motion-driven talk decks in the style of
the [gh-aw cracktro deck](https://github.github.com/gh-aw/cracktro/), without
maintaining a presentation engine. Three formats are planned on one scene
library:

| Format | Length | Content |
|---|---|---|
| Product tour | about 5 minutes | Why waza, the pipeline, the evidence it leaves |
| Technical tour | 15 to 20 minutes | Pipeline, grader verdicts, comparison, deeper scenes |
| Release showcase | 3 to 5 minutes | Deltas from one pinned `CHANGELOG.md` version |

This change delivers the companion skill and a three-scene proof only: a
title and the pipeline, grader and evidence scenes, with no tours. The
formats above, their tours and full decks are follow-up work.

## Decisions

1. **Reuse the upstream engine, pinned.** `githubnext/cracktro` tag `v0.2.0`
   (commit `d9b2c4ea151978a4ae0d4c1cf69ee0a9e94769cf`, `skills/cracktro` tree
   `a9a665f38e35d0a2f8847b43c736c9305c673a8b`) provides the runtime, tours,
   reading view, captions, evidence links and verification scripts. Waza does
   not fork it, reimplement it or add a second slide DSL. A custom engine was
   prototyped and rejected; its visuals read as too "disco" for Waza.
2. **Thin companion skill.** `skills/waza-talk` holds only the Waza layout,
   fact and labelling rules, and a pinned installer. Scene mechanics are
   documented by the installed upstream skill.
3. **Pinned installer.** `gh skill install` cannot read `githubnext` with a
   SAML-restricted token. `scripts/install-cracktro.mjs` clones the public
   tag anonymously and rejects any other commit. It also refuses symlinks and
   overwrites, and writes the same provenance metadata as `gh skill install`.
   The installed skill lives in the git-ignored `.agents/skills/cracktro/`.
4. **Deck lives in the site.** `site/public/talk/` contains the engine files
   that upstream scaffolding says to commit, plus Waza's `deck.js` and
   `slides.md`. Astro serves it unchanged at `/waza/talk/`. `.github/cracktro.md`
   records the layout.
5. **No Astro integration yet.** Upstream ships a dependency-free Astro
   adapter, but wiring it would make the site build depend on the git-ignored
   skill. Its compatibility with the site's Astro version is also unverified.
   Captions are generated with `scaffold.mjs --reading` and committed instead.
6. **Evidence over impressions.** Facts come from `README.md`, `CHANGELOG.md`
   and `site/` docs, through evidence links at a full commit SHA. Example
   values carry an "Illustrative values · not measured" tag on stage and an
   illustrative caption in the reading view. No invented gains, no live or
   paid evaluations for a deck.
7. **Accessible by default.** Sound uses upstream's muted synth and stays off
   until the viewer presses `M`. `Q` or the OS reduced-motion setting stills
   every transition. Keyboard stepping and the reading view cover the content.
8. **Authoring is not publishing.** Editing the deck publishes nothing, and
   no telemetry or analytics is enabled. Merging changes under `site/` deploys
   the Pages site, including `/waza/talk/`.

## Proof scenes

```mermaid
flowchart LR
  T[Title] --> P[Pipeline: spec, fixture copy, run, graders, results]
  P --> G[Grader: three verdicts, 0.90 composite, task fails]
  G --> E[Evidence: baseline vs candidate, deltas, missing stays unavailable]
```

- **Pipeline:** a packet moves through each stage, so the motion shows how
  data flows from one stage to the next. Fixture isolation is described as a
  fresh copy, not a sandbox.
- **Grader:** weights change the composite, not the verdict; one failing
  grader fails the task (illustrative values).
- **Evidence:** `waza compare` style per-task deltas. A missing candidate
  score is shown as unavailable rather than zero (illustrative values).

The proof defines no tours; it plays the four slides in order.

## Validation

- Upstream checks: `verify/smoke.mjs`, `verify/overflow.mjs`,
  `verify/diagnose.mjs … --errors`, `scaffold.mjs --validate-sources`.
- Host spec `site/e2e/talk.spec.ts` checks the following:
  - the `/waza` base, the pinned release and no external requests;
  - keyboard steps and the grader gate;
  - no `AudioContext` before `M`;
  - reduced motion, from both the OS setting and `Q`;
  - illustrative labels on stage and in the reading view.
- Skill: `waza check skills/waza-talk` and
  `waza preflight --strict skills/waza-talk/tests/eval.yaml`. The eval uses
  the mock executor; it checks the harness, not deck quality. `waza check`
  does not discover `tests/eval.yaml`, so it reports the suite as not found.

## Follow-up

- Product and technical tours, full decks, and the first release showcase.
- Revisit the Astro adapter once an installed skill is available in CI.
