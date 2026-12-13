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


head_commit=$(git rev-parse HEAD) || inconclusive "cannot resolve HEAD"
module=$(sed -n 's/^module[[:space:]]*//p' "$proof_tree/go.mod" | tr -d '"\r')
head_module=$(sed -n 's/^module[[:space:]]*//p' "$root/go.mod" | tr -d '"\r')

# Renames become delete+add so the base copy of a renamed test cannot linger.
changed=()
deleted=()
all_changed_paths=()
declare -A package_set=()
declare -A test_names=()
while IFS= read -r -d '' status && IFS= read -r -d '' relative; do
  all_changed_paths+=("$relative")
  case "$relative" in
    *_test.go|testdata|*/testdata|testdata/*|*/testdata/*) ;;
    *) continue ;;
  esac
  if [ "$status" = D ]; then
    deleted+=("$relative")
    continue
  fi
  changed+=("$relative")
  if [[ "$relative" == *_test.go ]]; then
    dir=$(dirname "$relative")
    package_set["./$dir"]=1
    while IFS= read -r name; do
      test_names["$dir/$name"]=1
    done < <(git show "HEAD:$relative" | sed -n 's/^func \(Test[A-Za-z0-9_]*\)(.*\*testing\.T).*/\1/p')
  fi
done < <(git diff --name-status -z --no-renames "$merge_base" HEAD)

normalize_repo_path() {
  local input=$1
  local component
  local normalized=
  local -a components=()
  [[ "$input" != /* && "$input" != *\\* && "$input" != *$'\n'* ]] || return 1
  IFS=/ read -r -a components <<< "$input"
  for component in "${components[@]}"; do
    case "$component" in
      ''|.) ;;
      ..)
        [ -n "$normalized" ] || return 1
        if [[ "$normalized" == */* ]]; then
          normalized=${normalized%/*}
        else
          normalized=
        fi
        ;;
      *)
        if [ -n "$normalized" ]; then
          normalized="$normalized/$component"
        else
          normalized=$component
        fi
        ;;
    esac
  done
  if [ -z "$normalized" ]; then
    printf '.'
  else
    printf '%s' "$normalized"
  fi
}

# A testdata symlink can be unchanged while its target changes, leaving the base
# fixture in the overlay. Inspect all HEAD symlinks under testdata so a stale
# target cannot be mistaken for a production regression.
head_tree="$tmp_root/head-tree"
git -C "$root" ls-tree -r -z --full-tree HEAD >"$head_tree" ||
  inconclusive "cannot inspect HEAD for testdata symlinks"
head_symlinks=()
while IFS= read -r -d '' tree_entry; do
  [ "${tree_entry%% *}" = 120000 ] || continue
  head_symlinks+=("${tree_entry#*$'\t'}")
done <"$head_tree"
for relative in "${head_symlinks[@]}"; do
  case "$relative" in
    testdata|*/testdata|testdata/*|*/testdata/*) ;;
    *) continue ;;
  esac
  link_target_file="$tmp_root/symlink-target"
  git -C "$root" cat-file blob "HEAD:$relative" >"$link_target_file" ||
    inconclusive "cannot read testdata symlink target: $relative"
  [ "$(wc -l <"$link_target_file")" -eq 0 ] ||
    inconclusive "testdata symlink target contains a newline: $relative"
  link_target=$(<"$link_target_file")
  [[ "$link_target" != /* && "$link_target" != [A-Za-z]:* && "$link_target" != *\\* ]] ||
    inconclusive "testdata symlink target is not a repository-relative path: $relative"
  link_parent=$(dirname "$relative")
  [ "$link_parent" = . ] || link_target="$link_parent/$link_target"
  link_path_cursor=
  link_components=()
  IFS=/ read -r -a link_components <<< "$link_target"
  for component in "${link_components[@]}"; do
    case "$component" in
      ''|.) ;;
      ..)
        if [ -n "$link_path_cursor" ]; then
          if [[ "$link_path_cursor" == */* ]]; then
            link_path_cursor=${link_path_cursor%/*}
          else
            link_path_cursor=
          fi
        fi
        ;;
      *)
        if [ -n "$link_path_cursor" ]; then
          link_path_cursor="$link_path_cursor/$component"
        else
          link_path_cursor=$component
        fi
        for symlink_path in "${head_symlinks[@]}"; do
          if [ "$symlink_path" = "$link_path_cursor" ]; then
            inconclusive "testdata symlink target traverses another symlink: $relative -> $link_path_cursor"
          fi
        done
        ;;
    esac
  done
  resolved_target=$(normalize_repo_path "$link_target") ||
    inconclusive "testdata symlink target escapes the repository or cannot be resolved: $relative"
  for symlink_path in "${head_symlinks[@]}"; do
    if [ "$resolved_target" = . ] ||
       [ "$symlink_path" = "$resolved_target" ] ||
       [[ "$symlink_path" == "$resolved_target/"* ]]; then
      inconclusive "testdata symlink target contains another symlink: $relative -> $symlink_path"
    fi
  done
  for changed_path in "${all_changed_paths[@]}"; do
    if [ "$resolved_target" = . ] ||
       [ "$changed_path" = "$resolved_target" ] ||
       [[ "$changed_path" == "$resolved_target/"* ]]; then
      inconclusive "testdata symlink target changed with the tests: $relative -> $resolved_target"
    fi
  done
done

[ "${#changed[@]}" -gt 0 ] || inconclusive "HEAD changes no *_test.go or testdata files"
if [ "${#packages[@]}" -eq 0 ]; then
  packages=("${!package_set[@]}")
fi
[ "${#packages[@]}" -gt 0 ] || inconclusive "no Go packages derived from changed tests"
[ "${#test_names[@]}" -gt 0 ] || inconclusive "changed test files declare no Test functions"

printf 'Base: %s (%s)\nChanged test inputs: %d (deleted %d)\nPackages: %s\n' \
  "$base" "$merge_base" "${#changed[@]}" "${#deleted[@]}" "${packages[*]}"

go_args=(test -json -count=1)
[ -n "$run_regex" ] && go_args+=(-run "$run_regex")

# record_events LOG ARRAY ACTION: stores "dir/Test" for top-level events with ACTION.
record_events() {
  local -n into=$2
  local line package dir
  local event='"Action":"(pass|fail)","Package":"([^"]*)","Test":"([^"/]+)"'
  while IFS= read -r line; do
    [[ "$line" =~ $event ]] || continue
    [ "${BASH_REMATCH[1]}" = "$3" ] || continue
    package=${BASH_REMATCH[2]}
    if [ "$package" = "$module" ]; then dir=.; else dir=${package#"$module/"}; fi
    into["$dir/${BASH_REMATCH[3]}"]=1
  done < "$1"
}

record_package_events() {
  local -n into=$2
  local line action package dir
  local no_test_files='"Action":"output","Package":"([^"]*)","Output":".*\[no test files\]'
  local event='"Action":"(pass|fail)","Package":"([^"]*)"'
  while IFS= read -r line; do
    if [[ "$line" =~ $no_test_files ]]; then
      package=${BASH_REMATCH[1]}
      if [ "$package" = "$module" ]; then dir=.; else dir=${package#"$module/"}; fi
      into["$dir"]=pass
      continue
    fi
    [[ "$line" =~ $event ]] || continue
    [[ "$line" == *'"Test":'* ]] && continue
    action=${BASH_REMATCH[1]}
    package=${BASH_REMATCH[2]}
    if [ "$package" = "$module" ]; then dir=.; else dir=${package#"$module/"}; fi
    into["$dir"]=$action
  done < "$1"
}

# Tests already failing on the untouched base are not evidence for this change.
if ! (cd "$root" && go list -f '{{.ImportPath}}' "${packages[@]}") \
  >"$tmp_root/selected-packages.txt" 2>"$tmp_root/selected-packages.err"; then
  cat "$tmp_root/selected-packages.err" >&2
  inconclusive "cannot resolve the requested package selectors against HEAD"
fi
declare -A selected_packages=()
declare -A base_package_args_seen=()
base_package_args=()
while IFS= read -r import_path; do
  if [ "$import_path" = "$head_module" ]; then
    dir=.
  elif [[ "$import_path" == "$head_module/"* ]]; then
    dir=${import_path#"$head_module/"}
  else
    continue
  fi
  [ -n "${package_set["./$dir"]:-}" ] || continue
  selected_packages["$dir"]=1
  base_import_path=$module
  [ "$dir" = "." ] || base_import_path="$module/$dir"
  if [ -z "${base_package_args_seen[$base_import_path]:-}" ]; then
    base_package_args_seen["$base_import_path"]=1
    base_package_args+=("$base_import_path")
  fi
done < "$tmp_root/selected-packages.txt"
[ "${#base_package_args[@]}" -gt 0 ] ||
  inconclusive "the requested package selectors do not cover a changed test package"

declare -A base_package_outcomes=()
(cd "$proof_tree" && go "${go_args[@]}" "${base_package_args[@]}") >"$tmp_root/base.json" 2>&1
record_package_events "$tmp_root/base.json" base_package_outcomes

declare -A baseline_complete=()
for package in "${!package_set[@]}"; do
  dir=${package#./}
  [ -n "${selected_packages[$dir]:-}" ] || continue
  if [ "${base_package_outcomes[$dir]:-}" != pass ]; then
    inconclusive "the untouched base package $dir did not complete successfully"
  fi
  baseline_complete["$dir"]=1
done

for relative in "${deleted[@]}"; do
  rm -rf -- "${proof_tree:?}/$relative"
done
# Checkout keeps executable bits and symlinks that a blob copy would lose.
git -C "$proof_tree" checkout -q "$head_commit" -- "${changed[@]}" ||
  inconclusive "cannot restore changed test inputs from HEAD"

log="$tmp_root/go-test.json"
(cd "$proof_tree" && go "${go_args[@]}" "${base_package_args[@]}") >"$log" 2>&1
go_status=$?

declare -A passed=() failed_now=()
record_events "$log" passed pass
record_events "$log" failed_now fail

ran=false
proven=false
for identity in "${!test_names[@]}"; do
  dir=${identity%/*}
  [ -n "${selected_packages[$dir]:-}" ] || continue
  if [ -n "${failed_now[$identity]:-}" ]; then
    ran=true
    [ -n "${baseline_complete[$dir]:-}" ] && proven=true
  elif [ -n "${passed[$identity]:-}" ]; then
    ran=true
  fi
done

if [ "$proven" = true ]; then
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
inconclusive "no changed test failed for this change on the base source (pre-existing failures are excluded; check --run and package arguments)"