#!/usr/bin/env bash
# Release readiness (#1448, lesson L56). The single open "Release vX.Y.Z" issue
# labeled agent:tracking records the planner's scope and verification in its
# waza-release-scope and waza-release-verified markers, and approval as the
# release:ready label.
#
# Usage:
#   release_readiness.sh tracker VERSION
#     Prints {"number","scope","verified","ready","ready_event_id"}, or null
#     when there is no unique tracker or no unique pair of markers.
#   release_readiness.sh receipt VERSION SOURCE_SHA FILE
#     Writes the readiness receipt of candidate SOURCE_SHA to FILE.
# GITHUB_REPOSITORY must be set and gh authenticated. Exit 2 is a usage or API
# error, or a tracker number or approval event ID that is not a positive integer.
set -euo pipefail

# gh api --paginate prints one array per page; an empty or other response is an API error.
readonly JQ_DEFS='def id: type == "number" and . > 0 and . == floor; def pages: if length > 0 and all(.[]; type == "array") then [.[][]] else error("pages") end;'

usage() {
  echo "Usage: release_readiness.sh tracker VERSION | receipt VERSION SOURCE_SHA FILE (with GITHUB_REPOSITORY set)" >&2
  exit 2
}

fail() {
  echo "::error::Cannot read release readiness: $1" >&2
  exit 2
}

tracker() {
  local version="$1" issues found number events event state
  issues="$(gh api --paginate "repos/$GITHUB_REPOSITORY/issues?state=open&labels=agent:tracking&per_page=100")" ||
    fail "cannot list agent:tracking issues"
  found="$(jq -cs --arg title "Release v$version" "$JQ_DEFS"'
    pages | map(select(.title == $title and .pull_request == null))
    | if length != 1 then null elif (.[0].number | id | not) then error("tracker number") else .[0]
      | [(.body // "") | match("<!-- waza-release-scope:([0-9,]*) -->"; "g") | .captures[0].string] as $scope
      | [(.body // "") | match("<!-- waza-release-verified:(\\S*) -->"; "g") | .captures[0].string] as $verified
      | if ($scope | length) != 1 or ($verified | length) != 1 then null else
          {number, scope: ($scope[0] | split(",") | map(select(. != "") | tonumber) | sort),
           verified: ($verified[0] | split(",") | map(select(. != ""))),
           ready: ([.labels[].name] | index("release:ready") != null)} end end' <<<"$issues")" ||
    fail "cannot read agent:tracking issues"
  if [ "$found" = null ] || [ "$(jq .ready <<<"$found")" = false ]; then
    state="$(jq -c 'if . == null then null else . + {ready_event_id: null} end' <<<"$found")"
  else
    number="$(jq .number <<<"$found")"
    events="$(gh api --paginate "repos/$GITHUB_REPOSITORY/issues/$number/events?per_page=100")" ||
      fail "cannot list events of #$number"
    # The approval is the newest release:ready label change if it added the label; otherwise it is unproven.
    event="$(jq -s "$JQ_DEFS"'
      pages | map(select((.event == "labeled" or .event == "unlabeled") and .label.name == "release:ready"))
      | if all(.[]; .id | id) then max_by(.id) | if .event == "labeled" then .id else null end else error("event ID") end' <<<"$events")" ||
      fail "cannot read events of #$number"
    state="$(jq -c --argjson event "$event" '. + {ready_event_id: $event}' <<<"$found")"
  fi
  # Printing through bash keeps LF even from a native Windows jq, which writes CRLF.
  printf '%s\n' "$state"
}

[ -n "${GITHUB_REPOSITORY:-}" ] || usage
case "${1:-}:$#" in
  tracker:2)
    tracker "$2"
    ;;
  receipt:4)
    [[ "$3" =~ ^[0-9a-f]{40}$ ]] || fail "the source must be a full lowercase 40-character commit SHA"
    state="$(tracker "$2")"
    jq -n --arg repository "$GITHUB_REPOSITORY" --arg sha "$3" --arg version "$2" --argjson tracker "$state" \
      '{kind: "waza.release-readiness", schema_version: "1.0", repository: $repository,
        source_sha: $sha, version: $version, tracker: $tracker}' >"$4"
    logged="$(jq -r '"Recorded readiness for \(.version) at \(.source_sha): " + (.tracker | tojson)' "$4")"
    printf '%s\n' "$logged"
    ;;
  *)
    usage
    ;;
esac
