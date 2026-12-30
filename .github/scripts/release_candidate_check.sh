#!/usr/bin/env bash
# Admits a Release Qualification candidate against main (#1448). A candidate is
# main's head, or the newest first-parent commit on main that changed
# version.txt while main still carries that version. An unrelated merge that
# lands after the release metadata therefore cannot strand its qualification,
# but newer release metadata can never be qualified by an older commit.
#
# Usage: release_candidate_check.sh CANDIDATE_SHA MAIN_REF
# Prints rule=main-head or rule=metadata-commit. Exit 1 refuses the candidate
# with a reason; exit 2 is a usage or repository error.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "Usage: release_candidate_check.sh CANDIDATE_SHA MAIN_REF" >&2
  exit 2
fi
candidate="$1"
main_ref="$2"

refuse() {
  echo "::error::Release candidate $candidate refused: $1" >&2
  exit 1
}

broken() {
  echo "::error::Cannot check release candidate $candidate: $1" >&2
  exit 2
}

[[ "$candidate" =~ ^[0-9a-f]{40}$ ]] || refuse "the candidate must be a full lowercase 40-character commit SHA"
main_sha="$(git rev-parse --verify --quiet "${main_ref}^{commit}")" || broken "$main_ref does not resolve to a commit"
if [ "$candidate" = "$main_sha" ]; then
  echo "rule=main-head"
  exit 0
fi

# Capture the history first: grep -q closing a pipe early would fail pipefail.
history="$(git rev-list --first-parent "$main_sha")" || broken "cannot list $main_ref first-parent history"
grep -qxF "$candidate" <<<"$history" || refuse "it is not on the first-parent history of $main_ref ($main_sha)"

candidate_version="$(git show "$candidate:version.txt")" || refuse "it has no version.txt"
main_version="$(git show "$main_sha:version.txt")" || broken "$main_ref has no version.txt"
[ "$candidate_version" = "$main_version" ] || refuse "its version.txt differs from $main_ref's, so newer release metadata has landed"

last_change="$(git log --first-parent -1 --format=%H "$main_sha" -- version.txt)" || broken "cannot find the last version.txt change"
[ "$candidate" = "$last_change" ] || refuse "it is not the newest first-parent commit that changed version.txt ($last_change)"
echo "rule=metadata-commit"
