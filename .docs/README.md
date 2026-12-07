# Learning materials

| File | What it is |
|---|---|
| `waza-explained-simply.pptx` | Beginner deck that explains Waza and every major feature in plain words, with speaker notes and a glossary. |
| `build_deck.py` | Generator for the deck. All slide text and notes live here. |
| `requirements.txt` | Pinned Python dependency for the generator. |

## Regenerate the deck

Edit `build_deck.py`, never the `.pptx` directly, then run from the repository root:

```bash
python -m venv .docs/.venv
# Windows: .docs\.venv\Scripts\activate    macOS/Linux: source .docs/.venv/bin/activate
pip install -r .docs/requirements.txt
python .docs/build_deck.py
```

The script writes `waza-explained-simply.pptx` next to itself. Install packages
through your configured package index; pip honors its `index-url` setting, so
networks that allow only an approved proxy feed need no extra flags. Do not
commit the virtual environment.

## Keep it aligned

Update this deck with every release and whenever a user-facing feature is
added, renamed, or removed:

1. Check the actual merged release scope, the release's `CHANGELOG.md` entry,
   and the `waza --help` output built from the intended source revision.
2. Update the matching slides and speaker notes in `build_deck.py`. Every
   command, flag, and feature name must match that CLI build.
3. Regenerate the deck, open it to check layout, and commit the generator and
   `.pptx` together.

When generator work and presentation regeneration are delegated separately,
an authorized linked-PR handoff remains nonblocking and may land them in that
order. The source PR must link the deck task or PR. After the source PR merges,
record its actual full merge SHA in the linked handoff, PR, or task before the
separately delegated deck owner regenerates. The deck owner then starts from
that exact source, regenerates and visually checks the presentation, and links
the resulting artifact PR back to the source PR. Never describe a
generator-only PR as regenerated deck output.
