#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "Usage: bash go_remaining_test_shard.sh <shard 0-3> <coverage profile> [linux|windows]" >&2
  exit 2
}
if [ "$#" -lt 2 ] || [ "$#" -gt 3 ] || [[ ! "$1" =~ ^[0-3]$ ]] || [ -z "$2" ]; then
  usage
fi

shard="$1"
profile="$2"
platform="${3:-linux}"
scripts="$(cd "$(dirname "$0")" && pwd)"
case "$platform" in
  linux) durations="$scripts/go_remaining_package_durations.tsv" ;;
  windows) durations="$scripts/go_windows_package_durations.tsv" ;;
  *) usage ;;
esac
durations="${WAZA_SHARD_DURATIONS:-$durations}"
python=python3
if ! python3 -c '' > /dev/null 2>&1; then
  python=python
fi
native_package=github.com/microsoft/waza/internal/controlledcomparison
node "$scripts/ci-evidence.cjs" init-go "$profile.evidence.json"

packages="$(go list ./...)"
native_count=0
: > "$profile.packages.all"
while IFS= read -r package; do
  [ -n "$package" ] || continue
  if [ "$package" = "$native_package" ]; then
    native_count=$((native_count + 1))
    # Linux runs the native package in its own shards; Windows runs it here.
    [ "$platform" = windows ] || continue
  fi
  printf '%s\n' "$package" >> "$profile.packages.all"
done <<< "$packages"
if [ "$native_count" -ne 1 ] || [ ! -s "$profile.packages.all" ]; then
  echo "Package discovery did not contain exactly one native package and a nonempty remainder." >&2
  exit 1
fi
LC_ALL=C sort "$profile.packages.all" -o "$profile.packages.all"

"$python" -B "$scripts/go_remaining_shard_plan.py" "$durations" "$shard" --profile "$platform" \
  < "$profile.packages.all" > "$profile.packages.selected"
if [ ! -s "$profile.packages.selected" ]; then
  echo "Shard $shard has no assigned packages." >&2
  exit 1
fi
mapfile -t selected_packages < "$profile.packages.selected"

# Each shard discovers only the packages it executes; the merger proves that
# the union of shard inventories is selected exactly once.
set +e
go test -p=4 -race -covermode=atomic -json -list . "${selected_packages[@]}" |
  node "$scripts/ci-evidence.cjs" discover "$profile.all"
discovery_status=("${PIPESTATUS[@]}")
set -e
finalization_status=0
node "$scripts/ci-evidence.cjs" finish-discovery "$profile.evidence.json" \
  "${discovery_status[0]}" "${discovery_status[1]}" || finalization_status=$?
if [ "${discovery_status[0]}" -ne 0 ]; then exit "${discovery_status[0]}"; fi
if [ "${discovery_status[1]}" -ne 0 ]; then exit "${discovery_status[1]}"; fi
if [ "$finalization_status" -ne 0 ]; then exit "$finalization_status"; fi

"$python" -B "$scripts/go_remaining_shard_plan.py" "$durations" "$shard" --profile "$platform" \
  --tests "$profile.all" < "$profile.packages.all" > "$profile.selected"
"$python" -B "$scripts/go_remaining_shard_plan.py" "$durations" "$shard" --profile "$platform" \
  --go-args "$profile.all" < "$profile.packages.all" > "$profile.filters"
if [ ! -s "$profile.selected" ]; then
  echo "Shard $shard has no assigned tests." >&2
  exit 1
fi
mapfile -t filters < "$profile.filters"
rm -f "$profile.filters"

echo "$platform shard $shard/4 selects $(wc -l < "$profile.packages.selected") of $(wc -l < "$profile.packages.all") packages and $(wc -l < "$profile.selected") of $(wc -l < "$profile.all") discovered tests${filters[0]:+ (${filters[0]} split piece)}."
set +e
# Preserve framed test output when spinner writes do not end in a newline.
go test -p=4 -count=1 -json -v=test2json -race -timeout=30m "${filters[@]}" \
  -coverprofile="$profile" -covermode=atomic "${selected_packages[@]}" |
  CI_EVIDENCE_INVENTORY_SCOPE=qualified node "$scripts/ci-evidence.cjs" go \
    "$profile.evidence.json" "$profile.all" "$profile.selected"
status=("${PIPESTATUS[@]}")
set -e
finalization_status=0
node "$scripts/ci-evidence.cjs" finish-go "$profile.evidence.json" \
  "${status[0]}" "${status[1]}" || finalization_status=$?
if [ "${status[0]}" -ne 0 ]; then exit "${status[0]}"; fi
if [ "${status[1]}" -ne 0 ]; then exit "${status[1]}"; fi
exit "$finalization_status"