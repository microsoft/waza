#!/usr/bin/env bash
# Builds the beginner deck in a sealed container, so CI and local runs produce the same bytes.
# Usage: bash .docs/build-deck.sh [output]   (default: .docs/waza-explained-simply.pptx)
# Phase one installs the hash-pinned requirements into a volume. PIP_INDEX_URL, when set, selects
# the package index for that phase only. Phase two runs a copy of build_deck.py with no network, a
# read-only root and that volume read-only; no checkout, .git or host environment is visible to it.
set -euo pipefail

image='mcr.microsoft.com/azurelinux/base/python:3.12.16-2-azl3.0.20261207-amd64@sha256:8c6133f05d3247d5a6ae893737dc5a442c56c8315d5e6bdc2a05882696ef7545'
docs="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
output="${1:-$docs/waza-explained-simply.pptx}"
work="$(mktemp -d)"
volume="waza-deck-$$-$RANDOM"
export MSYS_NO_PATHCONV=1

cleanup() {
  docker volume rm "$volume" >/dev/null 2>&1 || echo "warning: could not remove docker volume $volume" >&2
  rm -rf -- "$work"
}
trap cleanup EXIT

# Docker Desktop on Windows needs native host paths for bind mounts.
host() {
  if command -v cygpath >/dev/null; then cygpath -w "$1"; else printf '%s' "$1"; fi
}

index=()
if [ -n "${PIP_INDEX_URL:-}" ]; then
  index=(-e "PIP_INDEX_URL=$PIP_INDEX_URL")
fi
docker volume create "$volume" >/dev/null
docker run --rm --platform linux/amd64 "${index[@]}" \
  -v "$(host "$docs/requirements.txt"):/requirements.txt:ro" -v "$volume:/deps" "$image" \
  python3 -m pip install --quiet --disable-pip-version-check --no-cache-dir --require-hashes \
  --root-user-action=ignore --only-binary=:all: --target /deps -r /requirements.txt

mkdir "$work/build"
cp -- "$docs/build_deck.py" "$work/build/build_deck.py"
docker run --rm --platform linux/amd64 --network none --read-only --user "$(id -u):$(id -g)" \
  -e TZ=UTC -e LC_ALL=C.UTF-8 -e PYTHONPATH=/deps -e PYTHONDONTWRITEBYTECODE=1 -e PYTHONHASHSEED=0 \
  -v "$volume:/deps:ro" -v "$(host "$work/build"):/work" -w /work "$image" python3 build_deck.py
cp -- "$work/build/waza-explained-simply.pptx" "$output"
