---
deck: site/public/talk
slides: site/public/talk/slides.md
serve: site/public
url: https://microsoft.github.io/waza/talk/
social-title: "waza: evaluate agent skills"
social-description: An interactive tour of how waza runs, grades and compares agent skill evaluations.
people: mascots
engines: workflow
visualization: analytical
release: v0.2.0
tests: site/e2e/talk.spec.ts
---

# Cracktro deck layout

Generated for the waza-talk companion skill (`skills/waza-talk/`) per the
upstream Cracktro `setup.md`; update when the docs or deployment change.

## Skill

Gitignored; reinstall after a fresh clone. The pinned tag resolves to commit
`d9b2c4ea151978a4ae0d4c1cf69ee0a9e94769cf` (tree
`a9a665f38e35d0a2f8847b43c736c9305c673a8b` for `skills/cracktro`):

    gh skill install githubnext/cracktro skills/cracktro@v0.2.0 --agent universal --force

When the GitHub token cannot reach the githubnext API (SAML enforcement), use
the equivalent verified installer, which clones the public tag anonymously and
rejects any commit other than the pin:

    node skills/waza-talk/scripts/install-cracktro.mjs

CI pins: none. To upgrade, review the new release, change `release` here and
the pin in `skills/waza-talk/scripts/install-cracktro.mjs`, reinstall, rerun
`node .agents/skills/cracktro/scaffold.mjs` and commit the refreshed engine files.

## Docs system

Astro 7 with Starlight (`site/package.json`), configured in
`site/astro.config.mjs`. Static folder: `site/public/` (Astro default
`publicDir`). Published base: `site` + `base` from
`site/scripts/llms-links.mjs` `resolveSiteSettings()`, which is
`https://microsoft.github.io` + `/waza`.

## Deployment

Not published by this change. `.github/workflows/pages.yml` builds `site/` and
uploads its output, so merging the deck under `site/public/talk/` publishes it
at the `url` above with the rest of the documentation. No Cracktro
preparation job is wired: the deck is committed as static files, not
refreshed from the installed skill in CI.

## Preview

- Static: `node .agents/skills/cracktro/serve.mjs --port 0`, then open the
  printed URL (`/talk/`).
- Integrated: `npm --prefix site run build && npm --prefix site run preview`,
  then open `http://localhost:4321/waza/talk/`.

## Integrations

- Captions/JSON-LD: the upstream Astro adapter (`build/integration.js`) is
  not wired. It is dependency-free and uses standard Astro integration hooks,
  but importing it from `site/astro.config.mjs` would make every site build
  and CI job depend on the gitignored skill. Regenerate the committed
  `captions.js` with `node .agents/skills/cracktro/scaffold.mjs --reading`
  after editing `slides.md`.
- Voice: unavailable (no recorded track).
- Tests: `site/e2e/talk.spec.ts` (Playwright, `npm --prefix site run test:e2e`).
- Stories: unavailable.
- Evidence check: `node .agents/skills/cracktro/refresh/evidence.mjs` verifies
  every excerpt against its pinned lines; `repin <ref>` moves them to a new
  commit and updates `tests`.

## Before publishing

Run `node --check` on edited deck scripts, `--reading`, the talk spec and
the site build. Confirm every illustrative figure is still labelled as such.
