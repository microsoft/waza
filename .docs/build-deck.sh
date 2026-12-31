#!/usr/bin/env bash
# Regenerates the beginner deck with the sealed build that Lint verifies; see .docs/README.md.
# Usage: bash .docs/build-deck.sh [output]   (default: .docs/waza-explained-simply.pptx)
set -euo pipefail
exec bash "$(dirname -- "${BASH_SOURCE[0]}")/../.github/scripts/deck_provenance.sh" build "$@"
