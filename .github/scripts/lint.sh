#!/usr/bin/env bash
set -euo pipefail

targets=(linux windows)
if (( $# > 0 )); then
  if (( $# != 1 )) || [[ "$1" != linux && "$1" != windows ]]; then
    echo "Usage: lint.sh [linux|windows]" >&2
    exit 2
  fi
  targets=("$1")
fi

if ! golangci-lint version | grep -Eq '^golangci-lint has version 2[.]16[.]0( |$)'; then
  echo "Expected golangci-lint v2.16.0; the workflow version and this version check move together, with no separate schema pin." >&2
  exit 1
fi

directory="${RUNNER_TEMP:?RUNNER_TEMP must name an existing directory}/waza-lint-$$-$RANDOM"
mkdir "$directory"
trap 'rm -rf -- "$directory"' EXIT

golangci-lint config verify --config .golangci.yml

go run ./.github/scripts/complexity check
for target in "${targets[@]}"; do
  inventory="$(go run ./.github/scripts/complexity packages "$target")"
  mapfile -t packages <<< "$inventory"
  status=0
  GOOS="$target" GOARCH=amd64 CGO_ENABLED=0 golangci-lint run \
    --config .golangci.yml --path-mode=abs --timeout=5m \
    --max-issues-per-linter=0 --max-same-issues=0 --uniq-by-line=false \
    --output.json.path="$directory/$target.json" --output.text.path="$directory/$target.txt" \
    "${packages[@]}" || status=$?
  # Exit 1 reports diagnostics; runtime/configuration failures cannot be admitted.
  if [ "$status" -ne 0 ] && [ "$status" -ne 1 ]; then
    if [ -f "$directory/$target.txt" ]; then cat "$directory/$target.txt" >&2; fi
    exit "$status"
  fi
  go run ./.github/scripts/complexity filter "$directory/$target.json"
  echo "Full-tree $target/amd64 lint and exact gocyclo admission passed."
done
