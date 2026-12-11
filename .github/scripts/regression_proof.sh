#!/usr/bin/env bash
set -uo pipefail

usage() {
  cat <<'EOF'
Usage: bash .github/scripts/regression_proof.sh [--base <ref>] [--run <go -run regex>] [pkg ...]

Run the HEAD changed Go tests against their merged-base source in a detached
temporary worktree. The default base is origin/main.

Exit codes:
  0  PROVEN      A copied test executed and failed against the base.
  1  NOT PROVEN  The copied tests passed against the base.
  2  INCONCLUSIVE Usage, build, environment, or test-selection failure.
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
    --base)
      [ "$#" -ge 2 ] || { usage >&2; inconclusive "--base requires a ref"; }
      base=$2
      shift 2
      ;;
    --run)
      [ "$#" -ge 2 ] || { usage >&2; inconclusive "--run requires a Go test regex"; }
      run_regex=$2
      shift 2
      ;;
    -h|--help)
      usage
      exit 2
      ;;
    --)
      shift
      packages+=("$@")
      break
      ;;
    -*)
      usage >&2
      inconclusive "unknown option: $1"
      ;;
    *)
      packages+=("$1")
      shift
      ;;
  esac
done

[ -n "$base" ] || inconclusive "base ref is empty"
command -v git >/dev/null 2>&1 || inconclusive "git is unavailable"
command -v go >/dev/null 2>&1 || inconclusive "go is unavailable"

root=$(git rev-parse --show-toplevel 2>/dev/null) ||
  inconclusive "not inside a Git worktree"
cd "$root" || inconclusive "cannot enter repository root"
git rev-parse --verify --quiet "${base}^{commit}" >/dev/null ||
  inconclusive "base ref does not resolve: $base"
merge_base=$(git merge-base "$base" HEAD 2>/dev/null) ||
  inconclusive "cannot compute merge-base for $base and HEAD"

tmp_root=$(mktemp -d "/tmp/waza-regression-proof.XXXXXX") ||
  inconclusive "cannot create temporary directory"
root_physical=$(cd "$root" && pwd -P) || inconclusive "cannot resolve repository root"
tmp_physical=$(cd "$tmp_root" && pwd -P) || inconclusive "cannot resolve temporary directory"
case "$tmp_physical/" in
  "$root_physical/"*) rm -rf -- "$tmp_root"; inconclusive "temporary proof worktree is inside the checkout" ;;
esac
proof_tree="$tmp_root/worktree"
worktree_added=false
cleanup() {
  if [ "$worktree_added" = true ]; then
    git -C "$root" worktree remove --force "$proof_tree" >/dev/null 2>&1 || true
  fi
  rm -rf -- "$tmp_root"
}
trap cleanup EXIT HUP INT TERM

git -C "$root" worktree add --quiet --detach "$proof_tree" "$merge_base" ||
  inconclusive "cannot create detached base worktree"
worktree_added=true

changed_file="$tmp_root/changed-files"
git diff --name-only -z --diff-filter=ACMR "$merge_base" HEAD -- > "$changed_file" ||
  inconclusive "cannot enumerate changed files"

declare -A selected=()
copy_count=0
while IFS= read -r -d '' relative; do
  case "$relative" in
    *_test.go|*/testdata/*)
      if git cat-file -e "HEAD:$relative" 2>/dev/null; then
        mkdir -p "$proof_tree/$(dirname "$relative")"
        git cat-file blob "HEAD:$relative" > "$proof_tree/$relative" ||
          inconclusive "cannot copy $relative into base worktree"
        copy_count=$((copy_count + 1))
        if [[ "$relative" == *_test.go ]]; then
          package_dir=$(dirname "$relative")
          if [ "$package_dir" = "." ]; then
            selected["."]=1
          else
            selected["./$package_dir"]=1
          fi
        fi
      fi
      ;;
  esac
done < "$changed_file"

if [ "${#packages[@]}" -gt 0 ]; then
  for package in "${packages[@]}"; do
    package=${package#./}
    case "$package" in
      ""|/*|*/..|../*|*/../*) inconclusive "invalid package path: $package" ;;
    esac
    if [ "$package" = "." ]; then
      selected["."]=1
    else
      selected["./$package"]=1
    fi
  done
fi

[ "$copy_count" -gt 0 ] || inconclusive "HEAD has no changed *_test.go or testdata files to copy"
[ "${#selected[@]}" -gt 0 ] || inconclusive "no Go packages were derived from changed tests"

selected_packages=()
while IFS= read -r package; do
  selected_packages+=("$package")
done < <(printf '%s\n' "${!selected[@]}" | LC_ALL=C sort)

printf 'Regression proof base: %s (%s)\n' "$base" "$merge_base"
printf 'Copied changed test inputs: %d\n' "$copy_count"
printf 'Selected packages: %s\n' "${selected_packages[*]}"
if [ -n "$run_regex" ]; then
  printf 'Go test selector: %s\n' "$run_regex"
fi

go_args=(-json -count=1)
if [ -n "$run_regex" ]; then
  go_args+=(-run "$run_regex")
fi
go_args+=("${selected_packages[@]}")
output_file="$tmp_root/go-test.log"
(
  cd "$proof_tree"
  go test "${go_args[@]}"
) >"$output_file" 2>&1
go_status=$?
cat "$output_file"

# TestMain output can become a JSON fail event without m.Run. Require a run
# event for the same package and test, not failure-shaped output alone.
declare -A started_tests=()
failed_test=false
completed_test=false
test_event='^\{"Time":"[^"]+","Action":"(run|fail|pass|skip)","Package":("(\\.|[^"\\])*"),"Test":("(\\.|[^"\\])*")'
while IFS= read -r event; do
  if [[ "$event" =~ $test_event ]]; then
    action=${BASH_REMATCH[1]}
    key="${BASH_REMATCH[2]},${BASH_REMATCH[4]}"
    if [ "$action" = run ]; then
      started_tests["$key"]=1
    elif [ "${started_tests[$key]:-}" = 1 ]; then
      completed_test=true
      if [ "$action" = fail ]; then
        failed_test=true
      fi
    fi
  fi
done < "$output_file"

if [ "$failed_test" = true ]; then
  printf 'PROVEN: the changed tests executed and failed against the base source.\n'
  exit 0
fi

if [ "$go_status" -eq 0 ]; then
  if [ "$completed_test" = true ]; then
    printf 'NOT PROVEN: the changed tests passed against the base source.\n' >&2
    exit 1
  fi
  inconclusive "the selected package set executed no applicable tests"
fi

if grep -Eqi 'undefined:|not defined|too (many|few) arguments|cannot use .* as |could not import|build failed|failed to compile|no required module provides package|setup failed' "$output_file"; then
  cat >&2 <<'EOF'
INCONCLUSIVE: the changed tests do not compile against the base source.
If the test requires a newly introduced API, supply an alternative proof that
uses only the base-visible producer/fixture contract and keeps the assertion
observable through a public path.
EOF
  exit 2
fi

inconclusive "go test failed before an observable test failure; no selected test executed or the compiler, selector, or environment prevented execution"
