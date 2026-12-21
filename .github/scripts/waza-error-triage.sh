#!/usr/bin/env bash
# Builds the inputs and runs the planner for the error triage workflow.
# `plan DIR` writes DIR/plan.json for the agent. `publish DIR AGENT_OUTPUT`
# fetches both inputs again, so the agent's decision is checked against the
# current plan, and files only the recomputed proposal, and only when
# WAZA_ERROR_TRIAGE_WRITES is true. Anything else is previewed in the summary.
set -euo pipefail

usage="usage: waza-error-triage.sh plan DIR | publish DIR AGENT_OUTPUT"
mode=${1:-} dir=${2:-}
if [[ ! ($mode == plan && $# == 2 || $mode == publish && $# == 3) || -z $dir ]]; then
  echo "$usage" >&2
  exit 2
fi
# Repository variables appear in logs, so the URL must not carry credentials,
# a query such as a SAS token, or a fragment.
if [[ ! ${WAZA_ERROR_GROUPS_URL:-} =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~%/-]*)?$ ]]; then
  echo "WAZA_ERROR_GROUPS_URL must be an https URL without credentials, query or fragment" >&2
  exit 1
fi

mkdir -p "$dir"
# The agent job mounts DIR, so the raw inputs must not outlive planning.
trap 'rm -f -- "$dir/snapshot.json" "$dir/issues.json"' EXIT
curl --fail --silent --show-error --proto =https --max-redirs 0 --max-time 30 --max-filesize 8192 \
  --output "$dir/snapshot.json" "$WAZA_ERROR_GROUPS_URL"
# The collector rebuilds the snapshot daily, so an older one means it stopped and would replay old counts.
# jq quotes a malformed generated_at in its error, and the snapshot is untrusted, so its diagnostics are dropped.
if ! fresh=$(jq --argjson now "$(date -u +%s)" '.generated_at | fromdateiso8601 | . >= $now - 48 * 3600 and . <= $now + 300' \
  "$dir/snapshot.json" 2>/dev/null); then
  echo "WAZA_ERROR_GROUPS_URL served a snapshot without a valid generated_at" >&2
  exit 1
fi
if [[ $fresh != true ]]; then
  echo "WAZA_ERROR_GROUPS_URL served a snapshot built more than 48 hours ago or in the future" >&2
  exit 1
fi
gh issue list --repo "$GITHUB_REPOSITORY" --state all --label telemetry:error-group --limit 1001 \
  --json number,state,labels >"$dir/issues.json"
planner=${WAZA_ERROR_TRIAGE_PLANNER:-$dir/error-triage-plan}
if [[ -z ${WAZA_ERROR_TRIAGE_PLANNER:-} ]]; then
  go build -o "$planner" ./internal/errortriage/cmd/error-triage-plan
fi
inputs=(-snapshot "$dir/snapshot.json" -issues "$dir/issues.json")
if [[ $mode == plan ]]; then
  "$planner" "${inputs[@]}" >"$dir/plan.json"
  exit 0
fi

decision=$dir/decision.json render='"### \(.title)\n\n\(.body)\n\nLabels: \(.labels | join(", "))"'
"$planner" "${inputs[@]}" -decision "$3" >"$decision"
outcome=$(jq -r .outcome "$decision")
echo "error triage outcome: $outcome"
if [[ $outcome != file || ${WAZA_ERROR_TRIAGE_WRITES:-} != true ]]; then
  {
    echo "## Error triage: $outcome"
    if [[ $outcome == file ]]; then
      echo "Writes are off. This issue would be filed:"
      jq -r ".proposal | $render" "$decision"
    elif [[ $outcome == declined ]]; then
      # Approve admitted exactly one decision, with a known reason, about the current proposal.
      jq -r '.items[] | select(.type == "file_error_group_issue") | "Declined as \(.reason). The proposal was:"' "$3"
      "$planner" "${inputs[@]}" | jq -r ".actions[] | select(.action == \"propose\") | .proposal | $render"
    fi
  } >>"${GITHUB_STEP_SUMMARY:-/dev/null}"
  exit 0
fi
args=(--title "$(jq -r .proposal.title "$decision")" --body "$(jq -r .proposal.body "$decision")")
while IFS= read -r label; do
  args+=(--label "$label")
done < <(jq -r '.proposal.labels[]' "$decision")
gh issue create --repo "$GITHUB_REPOSITORY" "${args[@]}"