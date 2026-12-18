#!/usr/bin/env bash
# Usage: preceding_published_release.sh <vX.Y.Z> <stable-tags-file>
# Prints the newest stable tag before <vX.Y.Z> whose release is published
# according to release_published.sh. Tags in the file must be sorted with sort -V.
# Exits 1 when no earlier tag is published and 2 when a lookup fails.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo 'usage: preceding_published_release.sh <vX.Y.Z> <stable-tags-file>' >&2
  exit 2
fi
to_tag="$1"
mapfile -t tags < <(tr -d '\r' < "$2")
predicate="$(dirname "${BASH_SOURCE[0]}")/release_published.sh"
earlier=()
found=false
for tag in "${tags[@]}"; do
  if [ "$tag" = "$to_tag" ]; then
    found=true
    break
  fi
  earlier+=("$tag")
done
if [ "$found" != true ]; then
  echo "$to_tag is not in the stable tag list" >&2
  exit 2
fi
for ((i = ${#earlier[@]} - 1; i >= 0; i--)); do
  status=0
  bash "$predicate" "${earlier[$i]}" >&2 || status=$?
  case "$status" in
    0) printf '%s\n' "${earlier[$i]}"; exit 0 ;;
    1) ;;
    *) exit 2 ;;
  esac
done
echo "No published stable release precedes $to_tag" >&2
exit 1
