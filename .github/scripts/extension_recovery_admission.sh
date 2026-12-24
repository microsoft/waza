#!/usr/bin/env bash
# Usage: extension_recovery_admission.sh <vX.Y.Z>
# Admits a main-branch dispatch that recovers the azd extension publication of
# an already published CLI release. The release must be published and be the
# newest published stable CLI release, every CLI binary's source-sha asset must
# record the tag's commit, and no push run of release.yml may still be active
# for it. Prints only version=, tag= and source_sha= lines for $GITHUB_OUTPUT.
# Exit 1 refuses; exit 2 is bad usage, a malformed tag or a failed lookup.
set -euo pipefail

if [ "$#" -ne 1 ]; then
  echo 'usage: extension_recovery_admission.sh <vX.Y.Z>' >&2
  exit 2
fi
tag="$1"
repo="${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}"
scripts="$(dirname "${BASH_SOURCE[0]}")"

refuse() {
  echo "Extension recovery for '$tag' refused: $1" >&2
  exit 1
}

broken() {
  echo "Extension recovery for '$tag' cannot be admitted: $1" >&2
  exit 2
}

if [ "${GITHUB_REF:-}" != refs/heads/main ]; then
  refuse "dispatch from refs/heads/main, not '${GITHUB_REF:-}'"
fi
# release_published.sh exits 1 when the release is not published, and 2 for a
# tag that is not a stable vX.Y.Z or a failed lookup.
published=0
bash "$scripts/release_published.sh" "$tag" >&2 || published=$?
case "$published" in
  0) ;;
  1) refuse "the CLI release is not published" ;;
  *) broken "release_published.sh exited $published, so publication is unconfirmed" ;;
esac

lookup() {
  gh api "repos/$repo/git/$1" --jq '.object.type + " " + .object.sha'
}
object="$(lookup "ref/tags/$tag")" || broken "cannot read the tag"
if [[ "$object" == "tag "* ]]; then
  object="$(lookup "tags/${object#tag }")" || broken "cannot read the annotated tag"
fi
if [[ ! "$object" =~ ^commit\ [0-9a-f]{40}$ ]]; then
  refuse "the tag resolves to '$object', not a commit"
fi
source_sha="${object#commit }"

assets="$(mktemp -d)"
trap 'rm -rf "$assets"' EXIT
mapfile -t binaries < <(sed -e 's/\r$//' -e '/^waza-/!d' "$scripts/../release-published-assets.txt")
if [ "${#binaries[@]}" -eq 0 ]; then
  broken "no CLI binaries are listed in release-published-assets.txt"
fi
gh release download "$tag" --repo "$repo" --pattern 'waza-*.source-sha.txt' --dir "$assets" >&2 ||
  broken "cannot download the CLI source-sha assets"
for binary in "${binaries[@]}"; do
  recorded="$(cat "$assets/$binary.source-sha.txt" 2>/dev/null)" || refuse "$binary.source-sha.txt is missing"
  if [ "$recorded" != "$source_sha" ]; then
    refuse "$binary was built from '$recorded', not the tag commit $source_sha"
  fi
done
for file in "$assets"/*; do
  name="${file##*/}"
  if [[ " ${binaries[*]} " != *" ${name%.source-sha.txt} "* ]]; then
    refuse "$name is not the source-sha asset of a listed CLI binary"
  fi
done
# A newer release's registry entry and guidance would conflict with this one's.
# GitHub's latest release is usually the paired extension release, so compare
# the newest published stable vX.Y.Z tag instead.
releases="$(gh api --paginate "repos/$repo/releases?per_page=100" \
  --jq '.[] | select(.draft == false and .prerelease == false) | .tag_name')" || broken "cannot list releases"
newest="$(printf '%s\n' "${releases//$'\r'/}" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)" || newest=""
if [ "$newest" != "$tag" ]; then
  refuse "the newest published CLI release is '${newest:-none}'; only it can be recovered"
fi
# The tag's own run shares no concurrency group with this dispatch, so it must be finished.
runs="$(gh api "repos/$repo/actions/workflows/release.yml/runs?head_sha=$source_sha&event=push&per_page=100")" ||
  broken "cannot list release.yml runs for $source_sha"
active="$(jq -r '[.workflow_runs[] | select(.status != "completed") | .html_url] | join(" ")' <<<"$runs")" ||
  broken "cannot read release.yml runs for $source_sha"
if [ -n "$active" ]; then
  refuse "release.yml is still running for $tag ($active); wait for it to finish"
fi

printf 'version=%s\ntag=%s\nsource_sha=%s\n' "${tag#v}" "$tag" "$source_sha"
