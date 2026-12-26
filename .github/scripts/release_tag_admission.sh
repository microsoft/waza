#!/usr/bin/env bash
# Tag admission for release.yml (#1448). A version tag publishes only a commit
# that candidate Release Qualification already qualified: the commit is still
# a release candidate on main (release_candidate_check.sh: main's head, or the
# newest release-metadata commit while main carries that version), its
# version.txt is the tag's version, and a workflow_dispatch run of
# release-qualification.yml succeeded for exactly it.
# A stable tag also needs its release tracker approved exactly as that run's
# newest readiness receipt up to that attempt recorded it, or an admin or
# maintainer override on the tracker for this commit and scope (lesson L56).
#
# Usage: release_tag_admission.sh vX.Y.Z SOURCE_SHA, with GITHUB_REPOSITORY set
# and gh authenticated. Prints the admitting run and approval. Exit 1 refuses
# the tag, with how to recover when qualification or approval is missing; exit
# 2 is a usage, repository or API error.
set -euo pipefail

if [ "$#" -ne 2 ] || [ -z "${GITHUB_REPOSITORY:-}" ]; then
  echo "Usage: release_tag_admission.sh vX.Y.Z SOURCE_SHA (with GITHUB_REPOSITORY set)" >&2
  exit 2
fi
tag="$1"
sha="$2"
workflow=.github/workflows/release-qualification.yml

refuse() {
  echo "::error::Tag $tag refused: $1" >&2
  exit 1
}

broken() {
  echo "::error::Cannot admit tag $tag: $1" >&2
  exit 2
}

[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || broken "the source must be a full lowercase 40-character commit SHA"
# Refresh origin/main explicitly; a checkout's fetch refspec may not cover it.
# Name it in full: a fetched tag called origin/main would shadow the short name.
git fetch --no-tags --quiet origin +refs/heads/main:refs/remotes/origin/main || broken "cannot fetch main"
# Newer release metadata on main supersedes an older qualified commit. The
# check's last line carries its reason; git may print diagnostics before it.
check=0
candidate="$(bash "$(dirname "${BASH_SOURCE[0]}")/release_candidate_check.sh" "$sha" refs/remotes/origin/main 2>&1)" || check=$?
reason="${candidate##*$'\n'}"
case "$check" in
  0) ;;
  1) refuse "$sha is not a release candidate on main: ${reason#*refused: }" ;;
  *) broken "cannot check $sha against main: ${reason#::error::}" ;;
esac
[ "$(git show "$sha:version.txt")" = "${tag#v}" ] || refuse "version.txt at $sha is not ${tag#v}"

runs="$(gh api "repos/$GITHUB_REPOSITORY/actions/workflows/release-qualification.yml/runs?head_sha=$sha&event=workflow_dispatch&status=success&per_page=100")" ||
  broken "cannot list Release Qualification runs for $sha"
admitted="$(jq -r --arg sha "$sha" --arg path "$workflow" '
  [.workflow_runs[] | select(.head_sha == $sha and .event == "workflow_dispatch"
    and .conclusion == "success" and .path == $path)]
  | if all(.[]; (.run_number | type) == "number") then max_by(.run_number) // empty else error("unnumbered run") end
  | if [.id, .run_number, .run_attempt | type] == ["number", "number", "number"] and (.html_url | type) == "string"
    then "\(.id) \(.run_attempt) \(.html_url)" else error("incomplete run record") end' <<<"$runs")" ||
  broken "cannot read Release Qualification runs for $sha"
if [ -z "$admitted" ]; then
  echo "::error::Tag $tag refused: no successful candidate Release Qualification run exists for $sha" >&2
  cat >&2 <<EOF
Qualify the tag commit, then rerun this workflow run:
  gh workflow run release-qualification.yml --repo $GITHUB_REPOSITORY --ref main -f candidate_sha=$sha
If main has moved on, dispatch from release-candidate/$tag instead; see docs/RELEASE.md.
EOF
  exit 1
fi
read -r id attempt url <<<"$admitted"
echo "Tag $tag qualified by Release Qualification run $id attempt $attempt: $url"
version="${tag#v}"
if [[ "$version" == *-* ]]; then
  echo "Prerelease $tag needs no release tracker approval."
  exit 0
fi

unready() {
  echo "::error::Tag $tag refused: $1" >&2
  cat >&2 <<EOF
Approve release tracker #$number with release:ready, qualify $sha again so its
readiness receipt records the approval, then rerun this workflow run:
  gh workflow run release-qualification.yml --repo $GITHUB_REPOSITORY --ref main -f candidate_sha=$sha
Or an admin or maintainer comments on #$number with a reason and this marker:
  <!-- waza-release-override:v1 sha=$sha scope=$scope -->
If main has moved on, dispatch from release-candidate/$tag instead; see docs/RELEASE.md.
EOF
  exit 1
}

# receipt_matches fails, setting reason, unless the newest readiness receipt of
# run $id for this commit, up to the qualifying attempt, records the tracker as it is now.
receipt_matches() {
  local listing name recorded
  listing="$(gh api --paginate "repos/$GITHUB_REPOSITORY/actions/runs/$id/artifacts?per_page=100")" ||
    broken "cannot list the artifacts of Release Qualification run $id"
  name="$(jq -rs --arg prefix "release-readiness-$sha-$id-" --argjson attempt "$attempt" '
    if length == 0 or any(.[]; (.artifacts | type) != "array") then error("pages") else . end
    | [.[].artifacts[] | select(.expired == false and (.name | startswith($prefix))
      and (.name | ltrimstr($prefix) | test("^[0-9]+$") and tonumber <= $attempt))]
    | max_by(.name | ltrimstr($prefix) | tonumber) | .name // empty' <<<"$listing")" ||
    broken "cannot read the artifacts of Release Qualification run $id"
  reason="Release Qualification run $id has no readiness receipt for $sha"
  [ -n "$name" ] || return 1
  gh run download "$id" --repo "$GITHUB_REPOSITORY" --name "$name" --dir "$receipts" || broken "cannot download $name"
  recorded="$(jq -cs --arg repository "$GITHUB_REPOSITORY" --arg sha "$sha" --arg version "$version" '
    if length != 1 or (.[0] | type) != "object" or (.[0] | has("tracker") | not) then error("receipt") else .[0] end
    | if .kind == "waza.release-readiness" and .schema_version == "1.0" and .repository == $repository
      and .source_sha == $sha and .version == $version then [.tracker] else [] end' "$receipts/release-readiness.json")" ||
    broken "cannot read $name"
  reason="$name does not record $GITHUB_REPOSITORY $version at $sha"
  [ "$recorded" != "[]" ] || return 1
  reason="release tracker #$number changed after $name recorded it"
  jq -e --argjson current "$current" '.[0] == $current' <<<"$recorded" >/dev/null
}

# Override candidates: comments by a user, not a bot, whose visible text
# (outside fenced code and > quotes, less up to three leading spaces) has the
# marker on a line of its own and a reason outside HTML comments, newest first.
# GitHub can report a private organization member as a contributor, so the role
# lookup, not the author association, decides who qualifies. A candidate without a
# positive integer ID, or a node ID, login or link with whitespace, is an error,
# as is a response that is not one or more JSON array pages.
override_candidates='
def visible:
  reduce ((.body // "") | split("\n")[] | rtrimstr("\r")) as $l ({fence: null, lines: []};
    ([$l | capture("^ {0,3}(?<f>`{3,}|~{3,})(?<rest>.*)$")] | .[0]) as $m | .fence as $open
    | if $open != null then
        # Only the same character, at least as long and followed by nothing but spaces, closes a fence.
        (if $m != null and $m.f[0:1] == $open[0:1] and ($m.f | length) >= ($open | length) and ($m.rest | test("^\\s*$"))
         then .fence = null else . end)
      # A backtick fence info string cannot hold a backtick; such a line starts with inline code instead.
      elif $m != null and ($m.f[0:1] == "~" or ($m.rest | test("`") | not)) then .fence = $m.f
      elif ($l | test("^ {0,3}>")) then .
      else .lines += [$l | sub("^ {0,3}"; "") | sub("\\s+$"; "")] end)
  | .lines;
if length == 0 or any(.[]; type != "array") then error("pages") else . end
| [.[][] | select(.user.type == "User")
  | (visible) as $lines
  # An HTML comment, another marker included, does not render, so it is no reason.
  | ([$lines[] | select(. != $marker)] | join("\n") | gsub("<!--[\\s\\S]*?(-->|\\z)"; "") | gsub("^\\s+|\\s+$"; "")) as $note
  | select(any($lines[]; . == $marker) and ($note | test("\\S")))
  | {id, node: .node_id, login: .user.login, url: .html_url, note: $note}]
| if all(.[]; (.id | type == "number" and . > 0 and . == floor) and all(.node, .login, .url; type == "string" and test("^\\S+$")))
  then sort_by(.id) | reverse else error("override comment") end'

# override admits the tag on the newest candidate comment whose author's
# repository role is admin or maintain and that is neither minimized nor edited.
# Each author's role is read once and only their comments' state is read, so
# comments by other accounts cost one lookup per account, not per comment.
override() {
  local marker comments found cid node login link state note
  local -A roles=()
  marker="<!-- waza-release-override:v1 sha=$sha scope=$scope -->"
  comments="$(gh api --paginate "repos/$GITHUB_REPOSITORY/issues/$number/comments?per_page=100")" ||
    broken "cannot list the comments of release tracker #$number"
  found="$(jq -rs --arg marker "$marker" "$override_candidates"' | .[] | "\(.id) \(.node) \(.login) \(.url)"' <<<"$comments")" ||
    broken "cannot read the comments of release tracker #$number"
  [ -n "$found" ] || return 0
  # A native Windows jq ends interior lines with CR.
  while read -r cid node login link; do
    if [ -z "${roles[$login]+set}" ]; then
      roles[$login]="$(gh api "repos/$GITHUB_REPOSITORY/collaborators/$login/permission" --jq .role_name)" ||
        broken "cannot read the repository role of $login"
      # gh prints nothing for a missing role_name; any other role, custom ones included, is not admin or maintain.
      roles[$login]="${roles[$login]//$'\r'/}"
      [ -n "${roles[$login]}" ] || broken "cannot read the repository role of $login"
    fi
    case "${roles[$login]}" in
      admin | maintain) ;;
      *) continue ;;
    esac
    # REST omits whether a comment is minimized or edited. A minimized override is
    # withdrawn, and a writer can edit another user's comment, so an edited one does not count.
    state="$(gh api graphql -f id="$node" -f query='query($id: ID!) { node(id: $id) { ... on IssueComment { isMinimized lastEditedAt } } }' \
      --jq '.data.node | "\(.isMinimized) \(.lastEditedAt != null)"')" || broken "cannot read whether comment $cid is minimized or edited"
    case "${state//$'\r'/}" in
      "false false") ;;
      "true false" | "true true" | "false true") continue ;;
      *) broken "cannot read whether comment $cid is minimized or edited" ;;
    esac
    note="$(jq -rs --arg marker "$marker" --argjson id "$cid" "$override_candidates"' | .[] | select(.id == $id) | .note' <<<"$comments")" ||
      broken "cannot read the comments of release tracker #$number"
    echo "Tag $tag admitted by $login's override on release tracker #$number: $link"
    printf '### Release tracker override\n\nTag `%s` at `%s` was admitted by @%s'"'"'s [override](%s) on #%s although %s.\n\n%s\n' \
      "$tag" "$sha" "$login" "$link" "$number" "$reason" "${note//$'\r'/}" >>"${GITHUB_STEP_SUMMARY:-/dev/null}"
    exit 0
  done <<<"${found//$'\r'/}"
}

receipts="$(mktemp -d)"
trap 'rm -rf "$receipts"' EXIT
current="$(bash "$(dirname "${BASH_SOURCE[0]}")/release_readiness.sh" tracker "$version")" ||
  broken "cannot read the release tracker"
[ "$current" != null ] ||
  refuse "no single open Release v$version issue labeled agent:tracking records its scope and verification; see docs/RELEASE.md"
number="$(jq .number <<<"$current")"
scope="$(jq -r '.scope | map(tostring) | join(",")' <<<"$current")"
# Every open issue the planner would scope (not a pull request, agent:tracking or
# type:roadmap) in milestone v$version must be in the tracker's scope, so an issue
# added to the milestone after the last planner pass cannot ship unapproved.
milestones="$(gh api --paginate "repos/$GITHUB_REPOSITORY/milestones?state=all&per_page=100")" || broken "cannot list milestones"
milestone="$(jq -rs --arg title "v$version" '
  if length > 0 and all(.[]; type == "array") then [.[][] | select(.title == $title)] else error("pages") end
  | if length == 0 then empty elif length == 1 and (.[0].number | type == "number" and . > 0 and . == floor)
    then .[0].number else error("milestone") end' <<<"$milestones")" || broken "cannot read milestones"
[ -n "$milestone" ] || refuse "no v$version milestone holds the scope of release tracker #$number; see docs/RELEASE.md"
issues="$(gh api --paginate "repos/$GITHUB_REPOSITORY/issues?milestone=$milestone&state=open&per_page=100")" ||
  broken "cannot list the open issues of milestone v$version"
unscoped="$(jq -rs --argjson current "$current" '
  if length > 0 and all(.[]; type == "array") then [.[][]] else error("pages") end
  | map(select(.pull_request == null and ([.labels[].name] | any(. == "agent:tracking" or . == "type:roadmap") | not)) | .number)
  | if all(.[]; type == "number" and . > 0 and . == floor) then . else error("issue number") end
  | map(. as $n | select(any($current.scope[]; . == $n) | not) | "#\(.)") | join(", ")' <<<"$issues")" ||
  broken "cannot read the open issues of milestone v$version"
[ -z "$unscoped" ] || refuse "open issues $unscoped in milestone v$version are outside the scope of release \
tracker #$number; run the release planner, then approve and qualify again; see docs/RELEASE.md"
if [ "$(jq .ready_event_id <<<"$current")" = null ]; then
  reason="release tracker #$number is not approved with release:ready"
elif receipt_matches; then
  echo "Tag $tag admitted: release tracker #$number is approved as Release Qualification run $id recorded it"
  exit 0
fi
override
unready "$reason"
