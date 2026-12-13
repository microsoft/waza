#!/usr/bin/env bash
set -euo pipefail

if ! golangci-lint version | grep -Eq '^golangci-lint has version 2[.]16[.]0( |$)'; then
  echo "Expected golangci-lint v2.16.0; update the workflow version and pinned schema together." >&2
  exit 1
fi

directory="${RUNNER_TEMP:?RUNNER_TEMP must name an existing directory}/waza-lint-$$-$RANDOM"
mkdir "$directory"
trap 'rm -rf -- "$directory"' EXIT
schema="$directory/schema.json"

# Validate against the release schema without the verifier's two-second HTTP timeout.
curl --fail --show-error --silent --location --retry 2 --connect-timeout 10 --max-time 60 \
  --output "$schema" \
  https://raw.githubusercontent.com/golangci/golangci-lint/4142a21e995c290ebc506d2009f7d12be660f01d/jsonschema/golangci.jsonschema.json
printf '%s  %s\n' 06ad80f5b095514fbfa2a6f093cbfea7910e21610fb24214c7b160dc04df2c92 "$schema" | sha256sum --check
golangci-lint config verify --config .golangci.yml --schema "$schema"

go run ./.github/scripts/complexity check
for target in linux windows; do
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
