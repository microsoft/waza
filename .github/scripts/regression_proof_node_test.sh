#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
script="$root/.github/scripts/regression_proof_node.sh"
report="$root/.github/scripts/regression_proof_report.sh"
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
export GIT_AUTHOR_NAME=fixture GIT_AUTHOR_EMAIL=fixture@example.invalid GIT_COMMITTER_NAME=fixture GIT_COMMITTER_EMAIL=fixture@example.invalid

# Each fixture is a fresh repo whose base has value() === 1 and a passing test.
new_repo() {
  local repo=$1
  mkdir -p "$repo/lib/fixtures"
  git -C "$repo" init -q -b main
  git -C "$repo" config core.autocrlf false
  printf 'module.exports = { value: () => 1 };\n' > "$repo/lib/calc.cjs"
  write_test "$repo/lib/calc.test.cjs" existing 'assert.ok(calc)'
  printf 'base\n' > "$repo/lib/fixtures/want.txt"
  git -C "$repo" add . && git -C "$repo" commit -qm base
  git -C "$repo" checkout -qb change
}

# write_test FILE NAME BODY [NAME BODY ...] writes a CommonJS suite.
write_test() {
  local file=$1
  shift
  printf "const test = require('node:test');\nconst assert = require('node:assert/strict');\nconst calc = require('./calc.cjs');\n" > "$file"
  while [ "$#" -gt 0 ]; do
    printf "test('%s', (t) => { %s; });\n" "$1" "$2" >> "$file"
    shift 2
  done
}

fix_value() { printf 'module.exports = { value: () => 2 };\n' > "$1/lib/calc.cjs"; }

commit_change() { git -C "$1" add . && git -C "$1" commit -qm change; }
commit_base() { commit_change "$1" && git -C "$1" branch -f main HEAD; }

fail() { cat "$scratch/out" >&2; printf 'FAIL %s\n' "$*" >&2; exit 1; }

expect() {
  local want=$1 label=$2 repo=$3 got=0
  shift 3
  (cd "$repo" && bash "$script" --base main "$@") >"$scratch/out" 2>&1 || got=$?
  [ "$got" -eq "$want" ] || fail "$label: expected exit $want, got $got"
  printf 'ok %s (exit %s)\n' "$label" "$got"
}

expect_report() {
  (cd "$2" && bash "$report" main) >"$scratch/out" 2>&1 || fail "report $1: nonzero exit"
  grep -q -- "$3" "$scratch/out" || fail "report $1: missing $3"
  printf 'ok report %s\n' "$1"
}

# An ESM test that reads a changed fixture fails on the base: proven.
repo="$scratch/proven"
new_repo "$repo"
fix_value "$repo"
printf 'fixed\n' > "$repo/lib/fixtures/want.txt"
cat > "$repo/lib/fix.test.mjs" <<'EOF'
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import calc from './calc.cjs';
test('value fixed', () => {
  assert.equal(readFileSync(new URL('./fixtures/want.txt', import.meta.url), 'utf8').trim(), 'fixed');
  assert.equal(calc.value(), 2);
});
EOF
commit_change "$repo"
expect 0 proven "$repo"
grep -q '^PROVEN:' "$scratch/out"
grep -q 'actual: 1' "$scratch/out"
git -C "$repo" worktree list | grep -q waza-regression-proof && fail "proven: temporary worktree was not removed"
expect_report proven "$repo" '^PROVEN:'

# A test that does not depend on the fix passes on the base: not proven.
# An unchanged failing suite is not run, so it cannot make this inconclusive.
repo="$scratch/vacuous"
new_repo "$repo"
write_test "$repo/lib/broken.test.cjs" broken 'assert.fail("pre-existing")'
commit_base "$repo"
fix_value "$repo"
write_test "$repo/lib/fix.test.cjs" positive 'assert.ok(calc.value() >= 1)'
commit_change "$repo"
expect 1 vacuous "$repo"
grep -q '^NOT PROVEN:' "$scratch/out"
expect_report vacuous "$repo" '^NOT PROVEN:'
grep -q '### Go tests' "$scratch/out" && fail "report vacuous: ran the Go proof without Go tests"

# A pre-existing failure in the same changed file is not proof.
repo="$scratch/unrelated"
new_repo "$repo"
write_test "$repo/lib/calc.test.cjs" broken 'assert.fail("pre-existing")'
commit_base "$repo"
fix_value "$repo"
write_test "$repo/lib/calc.test.cjs" broken 'assert.fail("pre-existing")' fixed 'assert.equal(calc.value(), 2)'
commit_change "$repo"
expect 2 unrelated-failure "$repo"
grep -q 'untouched base copies of lib/calc.test.cjs did not pass' "$scratch/out"

# File and --run selectors narrow the run to the requested changed tests.
repo="$scratch/selected"
new_repo "$repo"
fix_value "$repo"
write_test "$repo/lib/calc.test.cjs" fixed 'assert.equal(calc.value(), 2)' vacuous 'assert.ok(calc.value() >= 1)' \
  skipped 't.skip(); assert.equal(calc.value(), 2)' todo 't.todo(); assert.equal(calc.value(), 2)'
printf "test.describe('empty', () => {});\n" >> "$repo/lib/calc.test.cjs"
write_test "$repo/lib/other#2.test.cjs" positive 'assert.ok(calc.value() >= 1)'
commit_change "$repo"
expect 0 selected-all "$repo"
expect 1 selected-file "$repo" lib/other#2.test.cjs
expect 1 selected-name "$repo" --run '^vacuous$'
expect 2 selected-no-match "$repo" --run '^missing$'
expect 2 selected-skip-todo "$repo" --run '^(skipped|todo)$'
expect 2 selected-empty-suite "$repo" --run '^empty$'
expect 2 selected-unchanged "$repo" lib/missing.test.cjs
grep -q 'not a changed Node test' "$scratch/out"

# Tests that need a module or export added by the change cannot load on the base.
api_case=0
for api in "require('./added.cjs')" 'calc.added()'; do
  repo="$scratch/api-$((++api_case))"
  new_repo "$repo"
  printf 'module.exports = { value: () => 2, added: () => 2 };\n' > "$repo/lib/calc.cjs"
  printf 'module.exports = 2;\n' > "$repo/lib/added.cjs"
  write_test "$repo/lib/fix.test.cjs" added "assert.equal($api, 2)"
  commit_change "$repo"
  expect 2 "new-api-$api_case" "$repo"
  grep -q 'do not load against the base source' "$scratch/out"
done

# A fixture symlink keeps its base target in the overlay, so refuse proof.
repo="$scratch/symlink"
new_repo "$repo"
fix_value "$repo"
write_test "$repo/lib/fix.test.cjs" fixed 'assert.equal(calc.value(), 2)'
git -C "$repo" add .
blob=$(printf 'want.txt' | git -C "$repo" hash-object -w --stdin)
git -C "$repo" update-index --add --cacheinfo "120000,$blob,lib/fixtures/link.txt"
git -C "$repo" commit -qm change
expect 2 fixture-symlink "$repo"
grep -q 'symlinks are not supported: lib/fixtures/link.txt' "$scratch/out"

# Source-only changes have no test to prove.
repo="$scratch/source-only"
new_repo "$repo"
fix_value "$repo"
commit_change "$repo"
expect 2 source-only "$repo"
grep -q 'changes no \*.test.cjs or \*.test.mjs files' "$scratch/out"
expect_report source-only "$repo" 'No changed Go or Node tests'
