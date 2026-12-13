#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
script="$root/.github/scripts/regression_proof.sh"
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
export GOPROXY=off GOSUMDB=off

# Each fixture is a fresh repo whose base has Value() == 1 and an existing test.
new_repo() {
  local repo=$1
  mkdir -p "$repo/calc/testdata"
  git -C "$repo" init -q -b main
  git -C "$repo" config user.name fixture
  git -C "$repo" config user.email fixture@example.invalid
  git -C "$repo" config core.autocrlf false
  printf 'module example.invalid/proof\n\ngo 1.26\n' > "$repo/go.mod"
  printf 'package calc\n\nfunc Value() int { return 1 }\n' > "$repo/calc/calc.go"
  printf 'package calc\n\nimport "testing"\n\nfunc TestExisting(t *testing.T) {}\n' > "$repo/calc/calc_test.go"
  printf 'base\n' > "$repo/calc/testdata/want.txt"
  git -C "$repo" add .
  git -C "$repo" commit -qm base
  git -C "$repo" checkout -qb change
}

commit_change() {
  git -C "$1" add .
  git -C "$1" commit -qm change
}

expect() {
  local want=$1 label=$2 repo=$3
  shift 3
  local got=0
  (cd "$repo" && bash "$script" --base main "$@") >"$scratch/out" 2>&1 || got=$?
  if [ "$got" -ne "$want" ]; then
    cat "$scratch/out" >&2
    printf 'FAIL %s: expected exit %s, got %s\n' "$label" "$want" "$got" >&2
    exit 1
  fi
  printf 'ok %s (exit %s)\n' "$label" "$got"
}

# A fix whose test reads changed testdata fails on the base: proven.
repo="$scratch/proven"
new_repo "$repo"
printf 'package calc\n\nfunc Value() int { return 2 }\n' > "$repo/calc/calc.go"
printf 'fixed\n' > "$repo/calc/testdata/want.txt"
cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os"
	"strings"
	"testing"
)

func TestValueFixed(t *testing.T) {
	data, err := os.ReadFile("testdata/want.txt")
	if err != nil || strings.TrimSpace(string(data)) != "fixed" {
		t.Fatalf("changed testdata was not copied: %q %v", data, err)
	}
	if Value() != 2 {
		t.Fatalf("Value() = %d, want 2", Value())
	}
}
EOF
commit_change "$repo"
expect 0 proven "$repo"
grep -q '^PROVEN:' "$scratch/out"
grep -q 'Value() = 1, want 2' "$scratch/out"
git -C "$repo" worktree list | grep -q waza-regression-proof &&
  { echo "FAIL proven: temporary worktree was not removed" >&2; exit 1; }

# A compiling package with no prior tests is a complete baseline.
repo="$scratch/first-test"
new_repo "$repo"
git -C "$repo" rm -q calc/calc_test.go
git -C "$repo" commit -qm "remove baseline test"
git -C "$repo" branch -f main HEAD
printf 'package calc\n\nimport "testing"\n\nfunc TestNewRegression(t *testing.T) {\n\tif Value() != 2 {\n\t\tt.Fatalf("Value() = %%d, want 2", Value())\n\t}\n}\n' > "$repo/calc/fix_test.go"
commit_change "$repo"
expect 0 first-test "$repo"
grep -q '^PROVEN:' "$scratch/out"
grep -q 'TestNewRegression' "$scratch/out"

# A test that does not depend on the fix passes on the base: not proven.
repo="$scratch/vacuous"
new_repo "$repo"
printf 'package calc\n\nfunc Value() int { return 2 }\n' > "$repo/calc/calc.go"
printf 'package calc\n\nimport "testing"\n\nfunc TestValuePositive(t *testing.T) {\n\tif Value() < 1 {\n\t\tt.Fatal("negative")\n\t}\n}\n' > "$repo/calc/fix_test.go"
commit_change "$repo"
expect 1 vacuous "$repo"
grep -q '^NOT PROVEN:' "$scratch/out"

# An unrelated pre-existing failure in the package is not proof.
repo="$scratch/unrelated"
new_repo "$repo"
printf 'package calc\n\nimport "testing"\n\nfunc TestBroken(t *testing.T) { t.Fatal("pre-existing") }\n' > "$repo/calc/broken_test.go"
git -C "$repo" add . && git -C "$repo" commit -qm "pre-existing failure" -q
git -C "$repo" branch -f main HEAD
printf 'package calc\n\nimport "testing"\n\nfunc TestValuePositive(t *testing.T) {\n\tif Value() < 1 {\n\t\tt.Fatal("negative")\n\t}\n}\n' > "$repo/calc/fix_test.go"
commit_change "$repo"
expect 2 unrelated-failure "$repo"
grep -q '^INCONCLUSIVE:' "$scratch/out"

# A same-named failing test in an unchanged package is not run as evidence.
repo="$scratch/samename"
new_repo "$repo"
mkdir -p "$repo/other"
printf 'package other\n\nimport "testing"\n\nfunc TestValuePositive(t *testing.T) { t.Fatal("unrelated") }\n' > "$repo/other/other_test.go"
git -C "$repo" add . && git -C "$repo" commit -qm "unrelated failing package" -q
git -C "$repo" branch -f main HEAD
printf 'package calc\n\nimport "testing"\n\nfunc TestValuePositive(t *testing.T) {\n\tif Value() < 1 {\n\t\tt.Fatal("negative")\n\t}\n}\n' > "$repo/calc/fix_test.go"
commit_change "$repo"
expect 1 same-name-other-package "$repo" ./calc ./other
grep -q '^NOT PROVEN:' "$scratch/out"

# Selective package arguments only require baseline results for changed test
# packages covered by the requested selector.
repo="$scratch/selected-package"
new_repo "$repo"
mkdir -p "$repo/other"
printf 'package other\n\nfunc Value() int { return 1 }\n' > "$repo/other/other.go"
printf 'package other\n\nimport "testing"\n\nfunc TestExisting(t *testing.T) {}\n' > "$repo/other/other_test.go"
git -C "$repo" add . && git -C "$repo" commit -qm "add second package"
git -C "$repo" branch -f main HEAD
printf 'package calc\n\nimport "testing"\n\nfunc TestCalcRegression(t *testing.T) {\n\tif Value() != 2 {\n\t\tt.Fatalf("Value() = %%d, want 2", Value())\n\t}\n}\n' > "$repo/calc/fix_test.go"
printf 'package other\n\nimport "testing"\n\nfunc TestOtherRegression(t *testing.T) {\n\tif Value() != 2 {\n\t\tt.Fatalf("Value() = %%d, want 2", Value())\n\t}\n}\n' > "$repo/other/fix_test.go"
commit_change "$repo"
expect 0 selected-package "$repo" ./calc
grep -q 'PROVEN: a changed test failed' "$scratch/out"
grep -q 'TestCalcRegression' "$scratch/out"
if grep -q 'TestOtherRegression' "$scratch/out"; then
  echo "FAIL selected-package: unselected package test was run" >&2
  exit 1
fi

# Scoped recursive selectors still require complete baselines for their
# matching changed packages, while excluding matching tests outside the scope.
repo="$scratch/selected-recursive-package"
new_repo "$repo"
printf 'package calc\n\nimport "testing"\n\nfunc TestUnchangedFailure(t *testing.T) { t.Fatal("pre-existing") }\n' > "$repo/calc/calc_test.go"
mkdir -p "$repo/other"
printf 'package other\n\nfunc Value() int { return 1 }\n' > "$repo/other/other.go"
printf 'package other\n\nimport "testing"\n\nfunc TestExisting(t *testing.T) {}\n' > "$repo/other/other_test.go"
git -C "$repo" add . && git -C "$repo" commit -qm "add second package with baseline failure"
git -C "$repo" branch -f main HEAD
printf 'package calc\n\nimport "testing"\n\nfunc TestCalcRegression(t *testing.T) {\n\tif Value() != 2 {\n\t\tt.Fatalf("Value() = %%d, want 2", Value())\n\t}\n}\n' > "$repo/calc/fix_test.go"
printf 'package other\n\nimport "testing"\n\nfunc TestOtherRegression(t *testing.T) {\n\tif Value() != 2 {\n\t\tt.Fatalf("Value() = %%d, want 2", Value())\n\t}\n}\n' > "$repo/other/fix_test.go"
commit_change "$repo"
expect 2 selected-recursive-package "$repo" ./calc/...
grep -q 'untouched base package calc did not complete successfully' "$scratch/out"
expect 2 selected-recursive-trailing-slash "$repo" ./calc/.../
grep -q 'untouched base package calc did not complete successfully' "$scratch/out"

# A package with an existing failure cannot establish that the changed test
# actually ran against a complete baseline, even if the package emitted a
# test-failure event.
repo="$scratch/partial-base-package"
new_repo "$repo"
printf 'package calc\n\nimport "testing"\n\nfunc TestUnchangedFailure(t *testing.T) { t.Fatal("pre-existing") }\n' > "$repo/calc/calc_test.go"
git -C "$repo" add . && git -C "$repo" commit -qm "pre-existing failure" -q
git -C "$repo" branch -f main HEAD
printf 'package calc\n\nimport "testing"\n\nfunc TestValueMismatch(t *testing.T) {\n\tif Value() != 3 {\n\t\tt.Fatalf("Value() = %d, want 3", Value())\n\t}\n}\n' > "$repo/calc/fix_test.go"
commit_change "$repo"
expect 2 partial-base-package "$repo"
grep -q 'untouched base package calc did not complete successfully' "$scratch/out"

# Go excludes testdata packages from recursive selectors. Their changed test
# files must not become required baseline packages or block a valid proof.
repo="$scratch/testdata-package-excluded"
new_repo "$repo"
printf 'package calc\n\nimport "testing"\n\nfunc TestCalcRegression(t *testing.T) {\n\tif Value() != 2 {\n\t\tt.Fatalf("Value() = %%d, want 2", Value())\n\t}\n}\n' > "$repo/calc/fix_test.go"
mkdir -p "$repo/calc/testdata/helper"
printf 'package helper\n\nimport "testing"\n\nfunc TestNotSelected(t *testing.T) { t.Fatal("excluded by recursive selector") }\n' > "$repo/calc/testdata/helper/helper_test.go"
commit_change "$repo"
expect 0 testdata-package-excluded "$repo" ./calc/...
grep -q 'PROVEN: a changed test failed' "$scratch/out"
grep -q 'TestCalcRegression' "$scratch/out"
if grep -q 'TestNotSelected' "$scratch/out"; then
  echo "FAIL testdata-package-excluded: Go's recursive selector ran testdata package" >&2
  exit 1
fi

# Direct root and package testdata symlinks are changed inputs too.
repo="$scratch/testdata-symlink"
new_repo "$repo"
rm -rf "$repo/calc/testdata"
mkdir -p "$repo/shared-fixtures"
printf 'shared\n' > "$repo/shared-fixtures/want.txt"
git -C "$repo" add -A && git -C "$repo" commit -qm "add shared fixture"
git -C "$repo" branch -f main HEAD
git -C "$repo" config core.symlinks true
if ln -s shared-fixtures "$repo/testdata" 2>/dev/null &&
   ln -s ../shared-fixtures "$repo/calc/testdata" 2>/dev/null &&
   [ -L "$repo/testdata" ] && [ -L "$repo/calc/testdata" ]; then
  cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os"
	"testing"
)

func TestSharedFixtures(t *testing.T) {
	for _, path := range []string{"testdata/want.txt", "../testdata/want.txt"} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "shared\n" {
			t.Fatalf("read %s: %q, %v", path, data, err)
		}
	}
}
EOF
  commit_change "$repo"
  expect 1 testdata-symlink "$repo"
  grep -q '^NOT PROVEN:' "$scratch/out"
else
  printf 'skip testdata-symlink (symlinks unavailable)\n'
fi

# A newly added symlink target cannot be supplied by the base checkout. Do not
# let its absence turn a fixture-only failure into regression proof.
repo="$scratch/testdata-symlink-new-target"
new_repo "$repo"
git -C "$repo" branch -f main HEAD
git -C "$repo" config core.symlinks true
mkdir -p "$repo/shared-fixtures"
printf 'shared\n' > "$repo/shared-fixtures/want.txt"
rm -rf "$repo/calc/testdata"
cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os"
	"testing"
)

func TestNewSharedFixture(t *testing.T) {
	if _, err := os.ReadFile("testdata/want.txt"); err != nil {
		t.Fatal(err)
	}
}
EOF
if ln -s ../shared-fixtures "$repo/calc/testdata" 2>/dev/null &&
   [ -L "$repo/calc/testdata" ]; then
  commit_change "$repo"
else
  git -C "$repo" add shared-fixtures/want.txt calc/fix_test.go
  git -C "$repo" update-index --force-remove calc/testdata/want.txt
  target_blob=$(printf '../shared-fixtures' | git -C "$repo" hash-object -w --stdin)
  git -C "$repo" update-index --add --cacheinfo "120000,$target_blob,calc/testdata"
  git -C "$repo" commit -qm change
fi
expect 2 testdata-symlink-new-target "$repo"
grep -q 'testdata symlink target changed with the tests' "$scratch/out"

# A new symlink below testdata cannot make its newly added target look like a
# production regression when the base overlay cannot reproduce the target.
repo="$scratch/testdata-nested-symlink-new-target"
new_repo "$repo"
git -C "$repo" branch -f main HEAD
git -C "$repo" config core.symlinks true
mkdir -p "$repo/shared-fixtures"
printf 'shared\n' > "$repo/shared-fixtures/want.txt"
rm -f "$repo/calc/testdata/want.txt"
cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os"
	"testing"
)

func TestNewNestedSharedFixture(t *testing.T) {
	if _, err := os.ReadFile("testdata/want.txt"); err != nil {
		t.Fatal(err)
	}
}
EOF
if ln -s ../../shared-fixtures/want.txt "$repo/calc/testdata/want.txt" 2>/dev/null &&
   [ -L "$repo/calc/testdata/want.txt" ]; then
  commit_change "$repo"
else
  git -C "$repo" add shared-fixtures/want.txt calc/fix_test.go
  git -C "$repo" update-index --force-remove calc/testdata/want.txt
  target_blob=$(printf '../../shared-fixtures/want.txt' | git -C "$repo" hash-object -w --stdin)
  git -C "$repo" update-index --add --cacheinfo "120000,$target_blob,calc/testdata/want.txt"
  git -C "$repo" commit -qm change
fi
expect 2 testdata-nested-symlink-new-target "$repo"
grep -q 'testdata symlink target changed with the tests' "$scratch/out"

# An unchanged testdata symlink still makes its changed target unavailable to
# the base overlay, so fixture-only failures cannot prove a production fix.
repo="$scratch/testdata-existing-symlink-changed-target"
new_repo "$repo"
rm -rf "$repo/calc/testdata"
mkdir -p "$repo/shared-fixtures"
printf 'base\n' > "$repo/shared-fixtures/want.txt"
if ln -s ../shared-fixtures "$repo/calc/testdata" 2>/dev/null &&
   [ -L "$repo/calc/testdata" ]; then
  git -C "$repo" add -A && git -C "$repo" commit -qm "add shared fixture symlink"
else
  git -C "$repo" add shared-fixtures/want.txt
  git -C "$repo" update-index --force-remove calc/testdata/want.txt
  target_blob=$(printf '../shared-fixtures' | git -C "$repo" hash-object -w --stdin)
  git -C "$repo" update-index --add --cacheinfo "120000,$target_blob,calc/testdata"
  git -C "$repo" commit -qm "add shared fixture symlink"
fi
git -C "$repo" branch -f main HEAD
printf 'changed\n' > "$repo/shared-fixtures/want.txt"
cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os"
	"testing"
)

func TestChangedSharedFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/want.txt")
	if err != nil || string(data) != "changed\n" {
		t.Fatalf("read fixture: %q, %v", data, err)
	}
}
EOF
git -C "$repo" add shared-fixtures/want.txt calc/fix_test.go
git -C "$repo" commit -qm change
expect 2 testdata-existing-symlink-changed-target "$repo"
grep -q 'testdata symlink target changed with the tests' "$scratch/out"

# Chained symlinks are not resolved through the base overlay. Refuse proof
# rather than treating a stale fixture behind the chain as a production fix.
repo="$scratch/testdata-chained-symlink-changed-target"
new_repo "$repo"
rm -rf "$repo/calc/testdata"
mkdir -p "$repo/shared-fixtures"
printf 'base\n' > "$repo/shared-fixtures/want.txt"
if ln -s ../fixture-alias "$repo/calc/testdata" 2>/dev/null &&
   ln -s shared-fixtures "$repo/fixture-alias" 2>/dev/null &&
   [ -L "$repo/calc/testdata" ] && [ -L "$repo/fixture-alias" ]; then
  git -C "$repo" add -A && git -C "$repo" commit -qm "add chained fixture symlinks"
else
  git -C "$repo" add shared-fixtures/want.txt
  git -C "$repo" update-index --force-remove calc/testdata/want.txt
  target_blob=$(printf '../fixture-alias' | git -C "$repo" hash-object -w --stdin)
  git -C "$repo" update-index --add --cacheinfo "120000,$target_blob,calc/testdata"
  target_blob=$(printf 'shared-fixtures' | git -C "$repo" hash-object -w --stdin)
  git -C "$repo" update-index --add --cacheinfo "120000,$target_blob,fixture-alias"
  git -C "$repo" commit -qm "add chained fixture symlinks"
fi
git -C "$repo" branch -f main HEAD
printf 'changed\n' > "$repo/shared-fixtures/want.txt"
cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os"
	"testing"
)

func TestChangedChainedSharedFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/want.txt")
	if err != nil || string(data) != "changed\n" {
		t.Fatalf("read fixture: %q, %v", data, err)
	}
}
EOF
git -C "$repo" add shared-fixtures/want.txt calc/fix_test.go
git -C "$repo" commit -qm change
expect 2 testdata-chained-symlink-changed-target "$repo"
grep -q 'testdata symlink target traverses another symlink' "$scratch/out"

# A directory target containing a file symlink can also hide changed fixture
# bytes from the base overlay; reject that layout instead of claiming proof.
repo="$scratch/testdata-directory-target-child-symlink"
new_repo "$repo"
rm -rf "$repo/calc/testdata"
mkdir -p "$repo/shared-fixtures" "$repo/payload"
printf 'base\n' > "$repo/payload/want.txt"
if ln -s ../shared-fixtures "$repo/calc/testdata" 2>/dev/null &&
   ln -s ../payload/want.txt "$repo/shared-fixtures/want.txt" 2>/dev/null &&
   [ -L "$repo/calc/testdata" ] && [ -L "$repo/shared-fixtures/want.txt" ]; then
  git -C "$repo" add -A && git -C "$repo" commit -qm "add fixture symlinks"
else
  git -C "$repo" add payload/want.txt
  git -C "$repo" update-index --force-remove calc/testdata/want.txt
  target_blob=$(printf '../shared-fixtures' | git -C "$repo" hash-object -w --stdin)
  git -C "$repo" update-index --add --cacheinfo "120000,$target_blob,calc/testdata"
  target_blob=$(printf '../payload/want.txt' | git -C "$repo" hash-object -w --stdin)
  git -C "$repo" update-index --add --cacheinfo "120000,$target_blob,shared-fixtures/want.txt"
  git -C "$repo" commit -qm "add fixture symlinks"
fi
git -C "$repo" branch -f main HEAD
printf 'changed\n' > "$repo/payload/want.txt"
cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os"
	"testing"
)

func TestChangedFixtureBehindDirectorySymlink(t *testing.T) {
	data, err := os.ReadFile("testdata/want.txt")
	if err != nil || string(data) != "changed\n" {
		t.Fatalf("read fixture: %q, %v", data, err)
	}
}
EOF
git -C "$repo" add payload/want.txt calc/fix_test.go
git -C "$repo" commit -qm change
expect 2 testdata-directory-target-child-symlink "$repo"
grep -q 'testdata symlink target contains another symlink' "$scratch/out"

# Reject a symlink component before collapsing a later `..` that changes its
# filesystem destination.
repo="$scratch/testdata-symlink-before-parent-collapse"
new_repo "$repo"
git -C "$repo" config core.symlinks true
mkdir -p "$repo/shared-fixtures/nested"
printf 'base\n' > "$repo/shared-fixtures/want.txt"
printf 'nested\n' > "$repo/shared-fixtures/nested/placeholder.txt"
rm -f "$repo/calc/testdata/want.txt"
if ln -s shared-fixtures/nested "$repo/fixture-alias" 2>/dev/null &&
   ln -s ../../fixture-alias/../want.txt "$repo/calc/testdata/want.txt" 2>/dev/null &&
   [ -L "$repo/fixture-alias" ] && [ -L "$repo/calc/testdata/want.txt" ]; then
  git -C "$repo" add -A && git -C "$repo" commit -qm "add parent-collapse fixture symlinks"
else
  git -C "$repo" add shared-fixtures/want.txt shared-fixtures/nested/placeholder.txt
  git -C "$repo" update-index --force-remove calc/testdata/want.txt
  target_blob=$(printf 'shared-fixtures/nested' | git -C "$repo" hash-object -w --stdin)
  git -C "$repo" update-index --add --cacheinfo "120000,$target_blob,fixture-alias"
  target_blob=$(printf '../../fixture-alias/../want.txt' | git -C "$repo" hash-object -w --stdin)
  git -C "$repo" update-index --add --cacheinfo "120000,$target_blob,calc/testdata/want.txt"
  git -C "$repo" commit -qm "add parent-collapse fixture symlinks"
fi
git -C "$repo" branch -f main HEAD
printf 'changed\n' > "$repo/shared-fixtures/want.txt"
cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os"
	"testing"
)

func TestChangedFixtureAfterParentCollapse(t *testing.T) {
	data, err := os.ReadFile("testdata/want.txt")
	if err != nil || string(data) != "changed\n" {
		t.Fatalf("read fixture: %q, %v", data, err)
	}
}
EOF
git -C "$repo" add shared-fixtures/want.txt calc/fix_test.go
git -C "$repo" commit -qm change
expect 2 testdata-symlink-before-parent-collapse "$repo"
grep -q 'testdata symlink target traverses another symlink' "$scratch/out"

# A pre-existing failure in the same changed file is not proof.
repo="$scratch/samefile"
new_repo "$repo"
printf 'package calc\n\nimport "testing"\n\nfunc TestExisting(t *testing.T) { t.Fatal("pre-existing") }\n' > "$repo/calc/calc_test.go"
git -C "$repo" add . && git -C "$repo" commit -qm "pre-existing failure" -q
git -C "$repo" branch -f main HEAD
printf 'package calc\n\nimport "testing"\n\nfunc TestExisting(t *testing.T) { t.Fatal("pre-existing") }\n\nfunc TestValuePositive(t *testing.T) {\n\tif Value() < 1 {\n\t\tt.Fatal("negative")\n\t}\n}\n' > "$repo/calc/calc_test.go"
commit_change "$repo"
expect 2 same-file-pre-existing "$repo"
grep -q 'untouched base package calc did not complete successfully' "$scratch/out"
expect 2 same-file-pre-existing-recursive "$repo" ./...
grep -q 'untouched base package calc did not complete successfully' "$scratch/out"

# A new repository-root fixture is copied, so its absence cannot fake proof.
repo="$scratch/roottestdata"
new_repo "$repo"
mkdir -p "$repo/testdata"
printf 'shared\n' > "$repo/testdata/shared.txt"
cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os"
	"testing"
)

func TestSharedFixture(t *testing.T) {
	if _, err := os.ReadFile("../testdata/shared.txt"); err != nil {
		t.Fatal(err)
	}
}
EOF
commit_change "$repo"
expect 1 root-testdata "$repo"

# A renamed test file replaces its base copy instead of duplicating declarations.
repo="$scratch/rename"
new_repo "$repo"
git -C "$repo" mv calc/calc_test.go calc/renamed_test.go
printf 'package calc\n\nimport "testing"\n\nfunc TestExisting(t *testing.T) {\n\tif Value() != 2 {\n\t\tt.Fatal("fix is absent")\n\t}\n}\n' > "$repo/calc/renamed_test.go"
printf 'package calc\n\nfunc Value() int { return 2 }\n' > "$repo/calc/calc.go"
commit_change "$repo"
expect 0 rename "$repo"

# Executable testdata keeps its mode (POSIX only; Windows has no exec bit).
case "$(uname -s)" in
  MINGW*|MSYS*|CYGWIN*) printf 'skip executable-testdata (no POSIX exec bit)\n' ;;
  *)
    repo="$scratch/exec"
    new_repo "$repo"
    printf '#!/bin/sh\necho 2\n' > "$repo/calc/testdata/value.sh"
    chmod +x "$repo/calc/testdata/value.sh"
    printf 'package calc\n\nfunc Value() int { return 2 }\n' > "$repo/calc/calc.go"
    cat > "$repo/calc/fix_test.go" <<'EOF'
package calc

import (
	"os/exec"
	"strings"
	"testing"
)

func TestValueMatchesHelper(t *testing.T) {
	out, err := exec.Command("./testdata/value.sh").Output()
	if err != nil {
		t.Skipf("helper not runnable: %v", err)
	}
	if strings.TrimSpace(string(out)) != "2" || Value() != 2 {
		t.Fatalf("Value() = %d", Value())
	}
}
EOF
    git -C "$repo" add .
    git -C "$repo" update-index --chmod=+x calc/testdata/value.sh
    git -C "$repo" commit -qm change
    expect 0 executable-testdata "$repo"
    grep -q 'Value() = 1' "$scratch/out"
    ;;
esac

# A test that needs an API added by the change cannot build on the base.
repo="$scratch/newapi"
new_repo "$repo"
printf 'package calc\n\nfunc Value() int { return 1 }\n\nfunc Double() int { return 2 }\n' > "$repo/calc/calc.go"
printf 'package calc\n\nimport "testing"\n\nfunc TestDouble(t *testing.T) {\n\tif Double() != 2 {\n\t\tt.Fatal("bad")\n\t}\n}\n' > "$repo/calc/fix_test.go"
commit_change "$repo"
expect 2 new-api "$repo"
grep -q 'do not compile against the base' "$scratch/out"

# A base setup failure without test results cannot establish that a head failure
# is a regression. Fail the first go invocation, then run the changed test.
repo="$scratch/base-setup-failure"
new_repo "$repo"
printf 'package calc\n\nfunc Value() int { return 2 }\n' > "$repo/calc/calc.go"
printf 'package calc\n\nimport "testing"\n\nfunc TestValueMismatch(t *testing.T) {\n\tif Value() != 3 {\n\t\tt.Fatalf(\"Value() = %d, want 3\", Value())\n\t}\n}\n' > "$repo/calc/fix_test.go"
commit_change "$repo"
fake_bin="$scratch/fake-go"
mkdir -p "$fake_bin"
real_go=$(command -v go)
cat > "$fake_bin/go" <<'EOF'
#!/usr/bin/env bash
if [ "$1" = test ] && [ ! -e "$GO_CALL_MARKER" ]; then
  : > "$GO_CALL_MARKER"
  printf '{"Action":"fail","Package":"example.invalid/proof/calc","Elapsed":0.0}\n'
  exit 1
fi
exec "$REAL_GO" "$@"
EOF
chmod +x "$fake_bin/go"
got=0
(cd "$repo" && PATH="$fake_bin:$PATH" REAL_GO="$real_go" \
  GO_CALL_MARKER="$scratch/go-call-marker" bash "$script" --base main) \
  >"$scratch/out" 2>&1 || got=$?
if [ "$got" -ne 2 ]; then
  cat "$scratch/out" >&2
  printf 'FAIL base-setup-failure: expected exit 2, got %s\n' "$got" >&2
  exit 1
fi
grep -q 'untouched base package calc did not complete successfully' "$scratch/out"
if grep -q '^PROVEN:' "$scratch/out"; then
  echo "FAIL base-setup-failure: baseline setup failure was treated as proof" >&2
  exit 1
fi
printf 'ok base-setup-failure (exit %s)\n' "$got"

# Source-only changes have no test to prove.
repo="$scratch/notests"
new_repo "$repo"
printf 'package calc\n\nfunc Value() int { return 3 }\n' > "$repo/calc/calc.go"
commit_change "$repo"
expect 2 no-tests "$repo"
grep -q 'no \*_test.go' "$scratch/out"

repo="$scratch/usage"
new_repo "$repo"
expect 2 usage "$repo" --unknown

printf 'regression_proof_test: PASS\n'
