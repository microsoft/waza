#!/usr/bin/env bash
# Usage: extension_tag.sh VERSION SOURCE_SHA
# Creates the azd extension tag at SOURCE_SHA through GitHub's create-ref
# endpoint, or reuses it when an earlier attempt already created it at
# SOURCE_SHA and no extension release exists yet, so a rerun can resume
# publication. Prints extension_tag=created or extension_tag=reused. A tag at
# another commit, an annotated tag, an existing release, or a lookup error
# fails without changing any ref.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: extension_tag.sh VERSION SOURCE_SHA" >&2
  exit 2
fi
version="$1"
source_sha="$2"
repo="${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}"
tag="azd-ext-microsoft-azd-waza_${version}"
err="$(mktemp)"
trap 'rm -f "$err"' EXIT

if created_sha="$(gh api --method POST "repos/$repo/git/refs" \
  -f "ref=refs/tags/$tag" -f "sha=$source_sha" --jq '.object.sha' 2>"$err")" &&
  [ "$created_sha" = "$source_sha" ]; then
  echo "extension_tag=created"
  exit 0
fi

# Creation failed or was ambiguous; the tag may exist from an earlier attempt.
if ! existing="$(gh api "repos/$repo/git/ref/tags/$tag" --jq '.object.type + " " + .object.sha' 2>"$err")"; then
  echo "Cannot create or read extension tag $tag: $(tr '\r\n' '  ' < "$err")" >&2
  exit 1
fi
if [ "$existing" != "commit $source_sha" ]; then
  echo "Extension tag $tag is $existing, not commit $source_sha; no existing tag was replaced." >&2
  exit 1
fi
if gh api "repos/$repo/releases/tags/$tag" >/dev/null 2>"$err"; then
  echo "Extension release $tag already exists. Inspect partial publication; a rerun does not resume after the release." >&2
  exit 1
fi
if ! grep -q 'HTTP 404' "$err"; then
  echo "Cannot check for extension release $tag: $(tr '\r\n' '  ' < "$err")" >&2
  exit 1
fi
echo "extension_tag=reused"
