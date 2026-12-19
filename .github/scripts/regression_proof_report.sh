#!/usr/bin/env bash
# Writes a Markdown regression-proof report for the changed Go and Node tests.
# It stays report-only until two releases pass without a false NOT PROVEN
# (#1450), so every verdict, timeout and error exits 0.
set -uo pipefail

[ "$#" -eq 1 ] || { echo "Usage: bash .github/scripts/regression_proof_report.sh <base-ref>" >&2; exit 2; }
base=$1
scripts=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
go_timeout=20m
node_timeout=10m

printf '## Regression proof (report only)\n\n'
if ! merge_base=$(git merge-base "$base" HEAD 2>/dev/null); then
  printf 'INCONCLUSIVE: cannot compute merge-base of `%s` and HEAD.\n' "$base"
  exit 0
fi
changed=$(git diff --name-only --no-renames --diff-filter=d "$merge_base" HEAD)
log=$(mktemp "${TMPDIR:-/tmp}/waza-regression-report.XXXXXX")
trap 'rm -f -- "$log"' EXIT

report() {
  local label=$1 limit=$2 script=$3 status=0 verdict
  timeout -k 1m "$limit" bash "$scripts/$script" --base "$base" >"$log" 2>&1 || status=$?
  verdict=$(tr -d '\r' <"$log" | grep -E '^(PROVEN|NOT PROVEN|INCONCLUSIVE):' | tail -n 1)
  case $status in 124|137) verdict="INCONCLUSIVE: timed out after $limit." ;; esac
  printf '### %s tests\n\n%s\n\n<details><summary>Output (last 60 lines)</summary>\n\n```text\n' \
    "$label" "${verdict:-INCONCLUSIVE: the proof exited $status without a verdict.}"
  tail -n 60 "$log" | tr -d '\r' | sed 's/```/` ` `/g'
  printf '```\n\n</details>\n\n'
}

ran=false
grep -q '_test\.go$' <<<"$changed" && { report Go "$go_timeout" regression_proof.sh; ran=true; }
grep -Eq '\.test\.[cm]js$' <<<"$changed" && { report Node "$node_timeout" regression_proof_node.sh; ran=true; }
[ "$ran" = true ] || printf 'No changed Go or Node tests to prove.\n'
exit 0
