#!/usr/bin/env bash
# Tag admission for release.yml (#1448). A version tag publishes only a commit
# that candidate Release Qualification already qualified: the commit is still
# a release candidate on main (release_candidate_check.sh: main's head, or the
# newest release-metadata commit while main carries that version), its
# version.txt is the tag's version, and a workflow_dispatch run of
# release-qualification.yml succeeded for exactly it.
#
# Usage: release_tag_admission.sh vX.Y.Z SOURCE_SHA, with GITHUB_REPOSITORY set
# and gh authenticated. Prints the admitting run. Exit 1 refuses the tag, with
# the dispatch command when no qualification run exists; exit 2 is a usage,
# repository or API error.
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
echo "Tag $tag admitted by Release Qualification run $id attempt $attempt: $url"
