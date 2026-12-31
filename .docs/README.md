# Learning materials

| File | What it is |
|---|---|
| `waza-explained-simply.pptx` | Beginner deck that explains Waza and every major feature in plain words, with speaker notes and a glossary. |
| `build_deck.py` | Generator for the deck. All slide text and notes live here. |
| `requirements.txt` | Hash-pinned Python dependencies for the generator. |
| `build-deck.sh` | Builds the deck with `.github/scripts/deck_provenance.sh`, the sealed build `Lint` verifies. |

## Regenerate the deck

Edit `build_deck.py`, never the `.pptx` directly, then run from the repository
root with Bash and Docker (on Windows, Git Bash with Docker Desktop):

```bash
bash .docs/build-deck.sh
```

The script installs `requirements.txt` with `--require-hashes` from a
digest-pinned Python 3.12 image, then runs a copy of `build_deck.py` with no
network, a read-only root, and no checkout, and writes
`waza-explained-simply.pptx` here. Set `PIP_INDEX_URL` to install through an
approved proxy feed. The generator writes fixed zip metadata, so every build of
the same source yields the same bytes. To upgrade a dependency or the image,
change its pin and hash together.

The required `Lint` check builds the deck twice and fails if the builds differ
or the committed `.pptx` is not their output, so commit the generator and the
deck together. Independent review judges the generator's diff, not the deck's
bytes.

## Keep it aligned

Update this deck with every release and whenever a user-facing feature is
added, renamed, or removed:

1. Check the actual merged release scope, the release's `CHANGELOG.md` entry,
   and the `waza --help` output built from the intended source revision.
2. Update the matching slides and speaker notes in `build_deck.py`. Every
   command, flag, and feature name must match that CLI build.
3. Regenerate the deck, open it to check layout, and commit the generator and
   `.pptx` together.

A generator-only PR cannot merge: `Lint` fails until the regenerated deck is
committed with it.
