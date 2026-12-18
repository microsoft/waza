#!/usr/bin/env bash
# Usage: release_published.sh <vX.Y.Z>
# Exit 0 when the GitHub release for the tag is public (not a draft or
# prerelease) and lists every asset in .github/release-published-assets.txt.
# Exit 1 when it is not published; exit 2 on bad usage or a lookup error.
# Both 0 and 1 print a one-line reason to stdout; 2 prints it to stderr.
set -euo pipefail

if [ "$#" -ne 1 ]; then
  echo 'usage: release_published.sh <vX.Y.Z>' >&2
  exit 2
fi
tag="${1:-}"
repo="${GITHUB_REPOSITORY:-microsoft/waza}"
assets_file="$(dirname "${BASH_SOURCE[0]}")/../release-published-assets.txt"
if [[ ! "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo "release_published: not a stable vX.Y.Z tag: '$tag'" >&2
  exit 2
fi
mapfile -t required < <(sed -e 's/\r$//' -e '/^#/d' -e '/^[[:space:]]*$/d' "$assets_file")
if [ "${#required[@]}" -eq 0 ]; then
  echo "release_published: no required assets in $assets_file" >&2
  exit 2
fi

err="$(mktemp)"
trap 'rm -f "$err"' EXIT
if ! release="$(gh api "repos/$repo/releases/tags/$tag" 2>"$err")"; then
  if grep -q 'HTTP 404' "$err"; then
    echo "$tag is not published: no GitHub release"
    exit 1
  fi
  echo "release_published: $tag lookup failed: $(tr '\r\n' '  ' < "$err")" >&2
  exit 2
fi

if ! reason="$(jq -r --arg tag "$tag" '
  . as $r
  | [$ARGS.positional[] as $name
     | select(any(($r.assets // [])[]; .name == $name and .state == "uploaded") | not)
     | $name] as $missing
  | if $r.tag_name != $tag then "release tag is \($r.tag_name)"
    elif $r.draft != false then "release is a draft"
    elif $r.prerelease != false then "release is a prerelease"
    elif ($missing | length) > 0 then "missing assets: \($missing | join(", "))"
    else "" end' --args "${required[@]}" <<< "$release")"; then
  echo "release_published: $tag lookup returned an unreadable release" >&2
  exit 2
fi
if [ -n "$reason" ]; then
  echo "$tag is not published: $reason"
  exit 1
fi
echo "$tag is published"
