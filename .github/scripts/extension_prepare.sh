#!/usr/bin/env bash
# Usage: extension_prepare.sh VERSION SOURCE_SHA NOTES_FILE
# Builds and packs the azd extension into ./artifacts and writes its bounded
# release notes, without creating a tag or release. Release Qualification and
# release.yml call this one entry point so the pre-tag dry run cannot drift
# from publication.
set -euo pipefail

# Review the Kit's release and registry-publish contracts before changing the pin.
readonly kit_version="0.14.0"

if [ "$#" -ne 3 ]; then
  echo "usage: extension_prepare.sh VERSION SOURCE_SHA NOTES_FILE" >&2
  exit 2
fi
version="$1"
source_sha="$2"
notes="$3"
scripts="$(dirname "${BASH_SOURCE[0]}")"

checkout_sha="$(git rev-parse HEAD)"
if [ "$checkout_sha" != "$source_sha" ]; then
  echo "Checkout $checkout_sha is not the release source $source_sha." >&2
  exit 1
fi

# Target metadata must already belong to the source; publication never repairs it.
file_version="$(cat version.txt)"
extension_version="$(sed -n -e 's/^version:[[:space:]]*//p' extension.yaml | sed -e 's/[[:space:]]\{1,\}#.*$//' -e 's/[[:space:]]*$//')"
case "$extension_version" in
  "\"$version\""|"'$version'") extension_version="$version" ;;
esac
if [ "$file_version" != "$version" ] || [ "$extension_version" != "$version" ]; then
  echo "Commit version.txt and extension.yaml for $version before tagging; publication does not repair validated source." >&2
  exit 1
fi

bash "$scripts/release_notes.sh" "$version" CHANGELOG.md "$notes"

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
