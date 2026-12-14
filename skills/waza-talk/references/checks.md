# Waza talk checks

Run from the repository root after installing the pinned engine. The verify
scripts need Playwright; point `NODE_PATH` at `site/node_modules` after
`npm --prefix site ci`.

```bash
node .agents/skills/cracktro/serve.mjs --port 0          # serves site/public; open <url>/talk/
node .agents/skills/cracktro/scaffold.mjs --reading           # regenerate captions.js from slides.md
node .agents/skills/cracktro/scaffold.mjs --validate-sources
node .agents/skills/cracktro/verify/smoke.mjs <url>/talk/
node .agents/skills/cracktro/verify/overflow.mjs <url>/talk/
node .agents/skills/cracktro/verify/diagnose.mjs <url>/talk/ scan <slide-id> --errors
node .agents/skills/cracktro/verify/shoot.mjs <url>/talk/ --out <dir>
node .agents/skills/cracktro/refresh/evidence.mjs        # every excerpt matches its pinned lines
```

Write each evidence panel as an inline `CracktroDeck.evidence({ ... })` literal
with a literal `href`; the checker skips variables and helper calls.

Then build the site and run the host spec, which covers the `/waza` base, the
pinned release, keyboard steps, muted-by-default sound, reduced motion and
the illustrative labels:

The offline response-text eval does not infer authored audio behavior from
phrases about sound. Its refusal fixture accepts explicit negated autoplay
language. The browser sound test checks the actual sample deck: no audio
context before opt-in, then an observed context after the viewer enables sound.

```bash
npm --prefix site run build
node --test site/tests/install-cracktro.test.mjs
cd site && npx --no-install playwright test e2e/talk.spec.ts --project=chromium --retries=0
```

On Windows, if the documentation prebuild tests fail only because of CRLF
input, build from an LF `git archive` export as described in `AGENTS.md`.

The installer reserves its destination exclusively after verifying the clone.
Without `--force`, a destination created during cloning is left unchanged.
`SKILL.md` metadata is generated from the verified source and published once
with exclusive creation, so a competing file or symlink is not rewritten.
Copied files also use exclusive leaf creation, preserving files created
between the initial existence check and the copy itself.
Copy failures can leave a partial installation at `.agents/skills/cracktro`;
inspect it before retrying with `--force`, which discards local edits.

Before handing off, confirm that:

- every command, flag and version in `deck.js` appears in the repository;
- every value that isn't from a saved result carries the illustrative tag and
  reading-view caption;
- `slides.md` headings match the rendered slides (smoke checks this).
