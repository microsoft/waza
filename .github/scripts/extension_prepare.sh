#!/usr/bin/env bash
# Usage: extension_prepare.sh SOURCE_SHA
# Builds and packs the azd extension for the exact source into ./artifacts with
# the pinned Extensions Kit, without creating a tag or release.
set -euo pipefail

# Review the Kit's release and registry-publish contracts before changing the pin.
readonly kit_version="0.14.0"

if [ "$#" -ne 1 ]; then
  echo "usage: extension_prepare.sh SOURCE_SHA" >&2
  exit 2
fi
source_sha="$1"

checkout_sha="$(git rev-parse HEAD)"
if [ "$checkout_sha" != "$source_sha" ]; then
  echo "Checkout $checkout_sha is not the release source $source_sha." >&2
  exit 1
fi

azd config set alpha.extensions on
azd extension install microsoft.azd.extensions --source azd --version "$kit_version"
kit_info="$(azd x version)" || {
  printf '%s\n' "$kit_info" >&2
  exit 1
}
printf '%s\n' "$kit_info"
installed="$(printf '%s\n' "$kit_info" | sed -n 's/^Version: //p')"
if [ "$installed" != "$kit_version" ]; then
  echo "Unverified Extensions Kit version: $installed. Review its release and publish contracts before publication." >&2
  exit 1
fi

GITHUB_SHA="$source_sha" REQUIRE_RELEASE_ADMISSION=1 azd x build --all --skip-install
azd x pack -o ./artifacts
shopt -s nullglob
packages=(artifacts/*.zip artifacts/*.tar.gz)
if [ "${#packages[@]}" -eq 0 ]; then
  echo "azd x pack produced no extension packages in ./artifacts." >&2
  exit 1
fi
