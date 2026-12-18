#!/usr/bin/env bash
# Writes one CHANGELOG version section as bounded extension release notes.
# azd x release passes the notes to gh as a single argument, and Linux caps one
# argument at 131072 bytes (MAX_ARG_STRLEN), so the whole CHANGELOG cannot be used.
set -euo pipefail
export LC_ALL=C

readonly max_bytes=65536

if [ "$#" -ne 3 ] || [ -z "$1" ]; then
  echo "usage: release_notes.sh VERSION CHANGELOG OUTPUT" >&2
  exit 2
fi
version="$1"
changelog="$2"
output="$3"

rm -f -- "$output"
scratch="$(mktemp "${output}.XXXXXX")"
trap 'rm -f -- "$scratch"' EXIT

status=0
awk -v heading="## [$version]" '
  { sub(/\r$/, "") }
  index($0, heading) == 1 && (length($0) == length(heading) || substr($0, length(heading) + 1, 1) == " ") {
    found++
    inside = 1
    next
  }
  inside && (/^## / || /^ ? ? ?\[[^]]+\]:/) { inside = 0 }
  inside {
    lines[++count] = $0
    if ($0 ~ /[^ \t]/) {
      if (!first) first = count
      last = count
    }
  }
  END {
    if (found != 1) exit 3
    if (!first) exit 4
    for (i = first; i <= last; i++) print lines[i]
  }
' "$changelog" > "$scratch" || status=$?

case "$status" in
  0) ;;
  3)
    echo "CHANGELOG $changelog must contain exactly one '## [$version]' section for the extension release notes." >&2
    exit 1
    ;;
  4)
    echo "CHANGELOG section '## [$version]' in $changelog is empty; add release notes before tagging." >&2
    exit 1
    ;;
  *)
    echo "Cannot read CHANGELOG section '## [$version]' from $changelog." >&2
    exit 1
    ;;
esac

size="$(wc -c < "$scratch")"
if [ "$size" -gt "$max_bytes" ]; then
  echo "CHANGELOG section '## [$version]' is $size bytes; extension release notes must not exceed $max_bytes bytes." >&2
  exit 1
fi

mv -- "$scratch" "$output"
trap - EXIT
