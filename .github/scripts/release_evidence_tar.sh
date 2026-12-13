#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 3 ]; then
  echo "usage: $0 <source-dir> <output.tar.gz> <epoch-seconds>" >&2
  exit 2
fi

src="$1"
out="$2"
epoch="$3"

if [[ ! "$epoch" =~ ^[0-9]+$ ]]; then
  echo "epoch-seconds must be a non-negative integer" >&2
  exit 2
fi
if [ ! -d "$src" ]; then
  echo "source directory does not exist: $src" >&2
  exit 2
fi

export LC_ALL=C
tar --sort=name --mtime=@"$epoch" --owner=0 --group=0 --numeric-owner -cf - -C "$src" . | gzip -n > "$out"
