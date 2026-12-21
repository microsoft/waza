#!/usr/bin/env bash
# Runs the HEAD versions of changed Node tests against the merge-base source.
# The Node sibling of regression_proof.sh (#1450), with its interface, exit codes
# and trust model: an author and reviewer aid, not an adversarial gate.
set -uo pipefail

usage() {
  cat <<'EOF'
Usage: bash .github/scripts/regression_proof_node.sh [--base <ref>] [--run <test name regex>] [test-file ...]
Copies changed *.test.cjs and *.test.mjs files and changed fixtures/ or
testdata/ files from HEAD into a temporary worktree at merge-base(<base>, HEAD)
and runs node --test there, limited to the given changed test files; --run is
passed as --test-name-pattern. The default base is origin/main.
Exit codes:
  0  PROVEN        A changed test failed against the base source.
  1  NOT PROVEN    The changed tests ran and passed against the base source.
  2  INCONCLUSIVE  Usage error, no changed tests, load failure, or no test ran.
EOF
}

inconclusive() { printf 'INCONCLUSIVE: %s\n' "$*" >&2; exit 2; }

base=origin/main
run_regex=
requested=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --base) [ "$#" -ge 2 ] || inconclusive "--base requires a ref"; base=$2; shift 2 ;;
    --run) [ "$#" -ge 2 ] || inconclusive "--run requires a regex"; run_regex=$2; shift 2 ;;
    -h|--help) usage; exit 2 ;;
    -*) usage >&2; inconclusive "unknown option: $1" ;;
    *) requested+=("${1#./}"); shift ;;
  esac
done

command -v node >/dev/null 2>&1 || inconclusive "node is not on PATH"
root=$(git rev-parse --show-toplevel 2>/dev/null) || inconclusive "not inside a Git worktree"
cd "$root" || inconclusive "cannot enter repository root"
merge_base=$(git merge-base "$base" HEAD 2>/dev/null) ||
  inconclusive "cannot compute merge-base of $base and HEAD"
head_commit=$(git rev-parse HEAD) || inconclusive "cannot resolve HEAD"

fixture='^(.*/)?(fixtures|testdata)(/|$)'
node_test='\.test\.[cm]js$'

# Renames become delete+add so the base copy of a renamed test cannot linger.
changed=()
deleted=()
declare -A tests=()
while IFS= read -r -d '' status && IFS= read -r -d '' relative; do
  [[ "$relative" =~ $node_test || "$relative" =~ $fixture ]] || continue
  if [ "$status" = D ]; then
    deleted+=("$relative")
    continue
  fi
  changed+=("$relative")
  [[ "$relative" =~ $node_test ]] && tests["$relative"]=1
done < <(git diff --name-status -z --no-renames "$merge_base" HEAD)
[ "${#tests[@]}" -gt 0 ] || inconclusive "HEAD changes no *.test.cjs or *.test.mjs files"

# The overlay copies a symlink, not its target, so a changed target would stay
# at its base version and a fixture-only failure could pass as proof.
while IFS= read -r -d '' tree_entry; do
  relative=${tree_entry#*$'\t'}
  if [ "${tree_entry%% *}" = 120000 ] && [[ "$relative" =~ $node_test || "$relative" =~ $fixture ]]; then
    inconclusive "test and fixture symlinks are not supported: $relative"
  fi
done < <(git ls-tree -r -z --full-tree HEAD)

selected=("${requested[@]}")
[ "${#selected[@]}" -gt 0 ] || selected=("${!tests[@]}")
for file in "${selected[@]}"; do
  [ -n "${tests[$file]:-}" ] || inconclusive "requested file is not a changed Node test: $file"
done

tmp_root=$(mktemp -d "${TMPDIR:-/tmp}/waza-regression-proof.XXXXXX") ||
  inconclusive "cannot create temporary directory"
proof_tree="$tmp_root/base"
cleanup() { git -C "$root" worktree remove --force "$proof_tree" >/dev/null 2>&1; rm -rf -- "$tmp_root"; }
trap cleanup EXIT HUP INT TERM
git -C "$root" worktree add --quiet --detach "$proof_tree" "$merge_base" ||
  inconclusive "cannot create base worktree"

printf 'Base: %s (%s)\nChanged test inputs: %d (deleted %d)\nTests: %s\n' \
  "$base" "$merge_base" "${#changed[@]}" "${#deleted[@]}" "${selected[*]}"

node_args=(--test --test-reporter=tap)
[ -n "$run_regex" ] && node_args+=("--test-name-pattern=$run_regex")

# Tests already failing on the untouched base are not evidence for this change.
existing=()
for file in "${selected[@]}"; do git cat-file -e "$merge_base:$file" 2>/dev/null && existing+=("$file"); done
if [ "${#existing[@]}" -gt 0 ] &&
  ! (cd "$proof_tree" && node "${node_args[@]}" "${existing[@]}") >"$tmp_root/base.tap" 2>&1; then
  cat "$tmp_root/base.tap" >&2
  inconclusive "the untouched base copies of ${existing[*]} did not pass"
fi

[ "${#deleted[@]}" -eq 0 ] || (cd "$proof_tree" && rm -rf -- "${deleted[@]}")
# Checkout keeps executable bits and symlinks that a blob copy would lose.
git -C "$proof_tree" checkout -q "$head_commit" -- "${changed[@]}" ||
  inconclusive "cannot restore changed test inputs from HEAD"

log="$tmp_root/node-test.tap"
(cd "$proof_tree" && node "${node_args[@]}" "${selected[@]}") >"$log" 2>&1
node_status=$?

# Node reports a file that ran no matching test, or threw outside a test, as an
# entry named after its escaped path; that and SKIP or TODO entries are not verdicts.
top_level_count() {
  local line name tests_seen=0 files_seen=0
  while IFS= read -r line; do
    [[ "$line" =~ ^$1\ [0-9]+\ -\ (.*)$ ]] || continue
    name=${BASH_REMATCH[1]//\\\\//}; name=${name//\\#/#}
    [[ "$line" =~ \ \#\ (SKIP|TODO)(\ |$) ]] && continue
    if [ -n "${tests[$name]:-}" ]; then files_seen=$((files_seen + 1)); else tests_seen=$((tests_seen + 1)); fi
  done < <(tr -d '\r' <"$log")
  printf '%s %s' "$tests_seen" "$files_seen"
}
read -r failed _ <<<"$(top_level_count 'not ok')"
read -r _ file_passes <<<"$(top_level_count ok)"
# "# pass" counts executed tests, not suites, skips or TODOs, plus file entries:
# an empty or all-skipped suite still reports a top-level ok.
executed=$(tr -d '\r' <"$log" | sed -n 's/^# pass \([0-9][0-9]*\)$/\1/p' | tail -n 1)

# A test that cannot load, or calls an API the change added, fails for that
# reason alone, which proves nothing about the regression it guards.
if grep -q '^# fail [1-9]' "$log" &&
  grep -Eq "Cannot find module|ERR_MODULE_NOT_FOUND|does not provide an export named|is not a (function|constructor)" "$log"; then
  cat "$log" >&2
  inconclusive "the changed tests do not load against the base source; prove the regression through an API that exists on the base"
fi
if [ "$failed" -gt 0 ]; then
  grep -E '^not ok |^ +(error|expected|actual): ' "$log" | head -n 20
  printf 'PROVEN: a changed test failed against the base source.\n'
  exit 0
fi
if [ "${executed:-0}" -gt "$file_passes" ] && [ "$node_status" -eq 0 ]; then
  printf 'NOT PROVEN: the changed tests passed against the base source.\n' >&2
  exit 1
fi
cat "$log" >&2
inconclusive "no changed test ran or failed on the base source (check --run and test-file arguments)"
