#!/usr/bin/env bash
# Builds the beginner deck in a sealed container, so CI and local runs produce the same bytes.
# Usage: deck_provenance.sh build [output]   builds the working tree's generator (default: the committed deck path)
#        deck_provenance.sh verify           Lint: fails unless two builds of HEAD's generator equal HEAD's deck
# Phase one installs the hash-pinned requirements into a volume. PIP_INDEX_URL, when set, selects the package
# index for that phase only. Phase two runs a copy of build_deck.py with no network, a read-only root and that
# volume read-only; no checkout, .git or host environment is visible to it.
set -euo pipefail

image='mcr.microsoft.com/azurelinux/base/python:3.12.16-2-azl3.0.20261207-amd64@sha256:8c6133f05d3247d5a6ae893737dc5a442c56c8315d5e6bdc2a05882696ef7545'
deck=.docs/waza-explained-simply.pptx
root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)"
output="${2:-$root/$deck}"
case "$output" in /* | [A-Za-z]:*) ;; *) output="$PWD/$output" ;; esac
cd -- "$root"
work="$(mktemp -d)"
volumes=()
export MSYS_NO_PATHCONV=1

cleanup() {
  local volume
  for volume in ${volumes[@]+"${volumes[@]}"}; do
    docker volume rm "$volume" >/dev/null 2>&1 || echo "warning: could not remove docker volume $volume" >&2
  done
  rm -rf -- "$work"
}
trap cleanup EXIT

# Docker Desktop on Windows needs native host paths for bind mounts.
host() {
  if command -v cygpath >/dev/null; then cygpath -w "$1"; else printf '%s' "$1"; fi
}

# build <dir holding build_deck.py and requirements.txt> <output>
build() {
  local volume="waza-deck-$$-$RANDOM-${#volumes[@]}" build="$work/build-${#volumes[@]}" index=()
  if [ -n "${PIP_INDEX_URL:-}" ]; then
    index=(-e PIP_INDEX_URL) # by name, so a feed token stays off the command line
  fi
  volumes+=("$volume")
  docker volume create "$volume" >/dev/null
  docker run --rm --platform linux/amd64 ${index[@]+"${index[@]}"} \
    -v "$(host "$1/requirements.txt"):/requirements.txt:ro" -v "$volume:/deps" "$image" \
    python3 -m pip install --quiet --disable-pip-version-check --no-cache-dir --require-hashes \
    --root-user-action=ignore --only-binary=:all: --target /deps -r /requirements.txt
  mkdir -- "$build"
  cp -- "$1/build_deck.py" "$build/build_deck.py"
  docker run --rm --platform linux/amd64 --network none --read-only --user "$(id -u):$(id -g)" \
    -e TZ=UTC -e LC_ALL=C.UTF-8 -e PYTHONPATH=/deps -e PYTHONDONTWRITEBYTECODE=1 -e PYTHONHASHSEED=0 \
    -v "$volume:/deps:ro" -v "$(host "$build"):/work" -w /work "$image" python3 build_deck.py
  # The container could leave a symlink that the host would follow, so accept only a regular file.
  if [ -L "$build/waza-explained-simply.pptx" ] || [ ! -f "$build/waza-explained-simply.pptx" ]; then
    echo "::error::.docs/build_deck.py must write waza-explained-simply.pptx as a regular file."
    exit 1
  fi
  cp -- "$build/waza-explained-simply.pptx" "$2"
}

# Runs before any other PR code in Lint. The inputs come from HEAD's blobs, not the checkout, and the committed deck is
# hashed before the generator runs.
verify() {
  local source="$work/source" file mode committed first second
  mkdir -- "$source"
  for file in build_deck.py requirements.txt waza-explained-simply.pptx; do
    mode="$(git ls-tree HEAD -- ".docs/$file" | cut -d' ' -f1)"
    if [ "$mode" != 100644 ]; then
      echo "::error::.docs/$file must be a regular non-executable file in HEAD, not mode '$mode'."
      exit 1
    fi
    git cat-file blob "HEAD:.docs/$file" > "$source/$file"
  done
  committed="$(sha256sum < "$source/waza-explained-simply.pptx" | cut -d' ' -f1)"
  build "$source" "$work/deck-1.pptx"
  build "$source" "$work/deck-2.pptx"
  first="$(sha256sum < "$work/deck-1.pptx" | cut -d' ' -f1)"
  second="$(sha256sum < "$work/deck-2.pptx" | cut -d' ' -f1)"
  if [ "$first" != "$second" ]; then
    echo "::error::Nondeterministic deck: two builds of .docs/build_deck.py differ ($first, $second)."
    exit 1
  fi
  if [ "$first" != "$committed" ]; then
    echo "::error::Stale deck: $deck ($committed) is not .docs/build_deck.py's output ($first). Run bash .docs/build-deck.sh and commit the result."
    exit 1
  fi
}

case "${1:-}" in
  build) build "$root/.docs" "$output" ;;
  verify) verify ;;
  *) echo "usage: $0 build [output] | verify" >&2; exit 2 ;;
esac
