#!/usr/bin/env bash
# Runs the HEAD versions of changed Go tests against the merge-base source.
# Review feedback repeatedly found regression tests that still pass without
# their fix; this makes that observable before review. It is an author and
# reviewer aid that trusts the test code, not an adversarial gate.
set -uo pipefail

usage() {
  cat <<'EOF'
Usage: bash .github/scripts/regression_proof.sh [--base <ref>] [--run <go -run regex>] [pkg ...]

Copies changed *_test.go and testdata files from HEAD into a detached
temporary worktree at merge-base(<base>, HEAD) and runs go test there.
The default base is origin/main.

Exit codes:
  0  PROVEN        A changed test failed against the base source.
  1  NOT PROVEN    The changed tests ran and passed against the base source.
  2  INCONCLUSIVE  Usage error, no changed tests, build failure, or no test ran.
EOF
}

inconclusive() {
  printf 'INCONCLUSIVE: %s\n' "$*" >&2
  exit 2
}

base=origin/main
run_regex=
packages=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --base) [ "$#" -ge 2 ] || inconclusive "--base requires a ref"; base=$2; shift 2 ;;
    --run) [ "$#" -ge 2 ] || inconclusive "--run requires a regex"; run_regex=$2; shift 2 ;;
    -h|--help) usage; exit 2 ;;
    -*) usage >&2; inconclusive "unknown option: $1" ;;
    *) packages+=("./${1#./}"); shift ;;
  esac
done

root=$(git rev-parse --show-toplevel 2>/dev/null) || inconclusive "not inside a Git worktree"
cd "$root" || inconclusive "cannot enter repository root"
merge_base=$(git merge-base "$base" HEAD 2>/dev/null) ||
  inconclusive "cannot compute merge-base of $base and HEAD"

tmp_root=$(mktemp -d "${TMPDIR:-/tmp}/waza-regression-proof.XXXXXX") ||
  inconclusive "cannot create temporary directory"
proof_tree="$tmp_root/base"
cleanup() {
  git -C "$root" worktree remove --force "$proof_tree" >/dev/null 2>&1
  rm -rf -- "$tmp_root"
}
trap cleanup EXIT HUP INT TERM
git -C "$root" worktree add --quiet --detach "$proof_tree" "$merge_base" ||
  inconclusive "cannot create base worktree"

declare -A package_set=()
declare -A test_names=()
copied=0
while IFS= read -r -d '' relative; do
  case "$relative" in
    *_test.go|*/testdata/*) ;;
    *) continue ;;
  esac
  mkdir -p "$proof_tree/$(dirname "$relative")"
  git cat-file blob "HEAD:$relative" > "$proof_tree/$relative" ||
    inconclusive "cannot copy $relative"
  copied=$((copied + 1))
  if [[ "$relative" == *_test.go ]]; then
    package_set["./$(dirname "$relative")"]=1
    while IFS= read -r name; do
      test_names["$(dirname "$relative")/$name"]=1
    done < <(sed -n 's/^func \(Test[A-Za-z0-9_]*\)(.*\*testing\.T).*/\1/p' "$proof_tree/$relative")
  fi
done < <(git diff --name-only -z --diff-filter=ACMR "$merge_base" HEAD)

[ "$copied" -gt 0 ] || inconclusive "HEAD changes no *_test.go or testdata files"
if [ "${#packages[@]}" -eq 0 ]; then
  packages=("${!package_set[@]}")
fi
[ "${#packages[@]}" -gt 0 ] || inconclusive "no Go packages derived from changed tests"
[ "${#test_names[@]}" -gt 0 ] || inconclusive "changed test files declare no Test functions"

printf 'Base: %s (%s)\nCopied test inputs: %d\nPackages: %s\n' \
  "$base" "$merge_base" "$copied" "${packages[*]}"

go_args=(test -json -count=1)
[ -n "$run_regex" ] && go_args+=(-run "$run_regex")
log="$tmp_root/go-test.json"
(cd "$proof_tree" && go "${go_args[@]}" "${packages[@]}") >"$log" 2>&1
go_status=$?

# Only top-level tests declared in the changed files count, keyed by package,
# so an unrelated failure elsewhere cannot masquerade as proof.
module=$(sed -n 's/^module[[:space:]]*//p' "$proof_tree/go.mod" | tr -d '"\r')
ran=false
failed=false
event='"Action":"(pass|fail)","Package":"([^"]*)","Test":"([^"/]+)"'
while IFS= read -r line; do
  [[ "$line" =~ $event ]] || continue
  package=${BASH_REMATCH[2]}
  if [ "$package" = "$module" ]; then dir=.; else dir=${package#"$module/"}; fi
  [ "${test_names[$dir/${BASH_REMATCH[3]}]:-}" = 1 ] || continue
  ran=true
  [ "${BASH_REMATCH[1]}" = fail ] && failed=true
done < "$log"

if [ "$failed" = true ]; then
  grep -E '"Action":"output"' "$log" | grep -E -- '--- FAIL|_test\.go:[0-9]+' | head -n 20
  printf 'PROVEN: a changed test failed against the base source.\n'
  exit 0
fi
if [ "$ran" = true ] && [ "$go_status" -eq 0 ]; then
  printf 'NOT PROVEN: the changed tests passed against the base source.\n' >&2
  exit 1
fi
cat "$log" >&2
if grep -Eq 'build failed|setup failed|undefined:' "$log"; then
  inconclusive "the changed tests do not compile against the base source; prove the regression through an API that exists on the base"
fi
inconclusive "no changed test ran against the base source (check --run and package arguments)"
