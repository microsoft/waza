#!/usr/bin/env bash
set -euo pipefail

if ! golangci-lint version | grep -Eq '^golangci-lint has version 2[.]10[.]1( |$)'; then
  echo "Expected golangci-lint v2.10.1; update the workflow version and pinned schema together." >&2
  exit 1
fi

directory="${RUNNER_TEMP:?RUNNER_TEMP must name an existing directory}/waza-lint-$$-$RANDOM"
mkdir "$directory"
trap 'rm -rf -- "$directory"' EXIT
schema="$directory/schema.json"

# Validate against the release schema without the verifier's two-second HTTP timeout.
curl --fail --show-error --silent --location --retry 2 --connect-timeout 10 --max-time 60 \
  --output "$schema" \
  https://raw.githubusercontent.com/golangci/golangci-lint/5d1e709b7be35cb2025444e19de266b056b7b7ee/jsonschema/golangci.jsonschema.json
printf '%s  %s\n' 692e8da79dc1f110a4a4f3bb841b26ed44e461d3503678eaaae90ae8876e3403 "$schema" | sha256sum --check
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
