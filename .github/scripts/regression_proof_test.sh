#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
script="$root/.github/scripts/regression_proof.sh"
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT HUP INT TERM

new_repo() {
  local target=$1
  mkdir -p "$target"
  git -C "$target" init -q -b main
  git -C "$target" config user.name "Regression Fixture"
  git -C "$target" config user.email "regression-fixture@example.invalid"
  git -C "$target" config core.autocrlf false
  printf 'module example.invalid/proof\n\ngo 1.26\n' > "$target/go.mod"
  mkdir -p "$target/internal/proof/testdata"
  cat > "$target/internal/proof/proof.go" <<'EOF'
package proof

func Value() int { return 1 }
EOF
  cat > "$target/internal/proof/proof_test.go" <<'EOF'
package proof

import "testing"

func TestExisting(t *testing.T) { _ = t }
EOF
  printf 'base\n' > "$target/internal/proof/testdata/case.txt"
  git -C "$target" add .
  git -C "$target" commit -qm "base fixture"
  git -C "$target" branch -M main
  git -C "$target" update-ref refs/remotes/origin/main "$(git -C "$target" rev-parse HEAD)"
}

assert_exit() {
  local expected=$1
  shift
  local actual=0
  (cd "$fixture" && "$@") >/tmp/regression-proof-fixture.out 2>&1 || actual=$?
  if [ "$actual" -ne "$expected" ]; then
    cat /tmp/regression-proof-fixture.out >&2
    printf 'expected exit %s, got %s\n' "$expected" "$actual" >&2
    return 1
  fi
}

prepare_changed_fixture() {
  local target=$1
  git -C "$target" checkout -qb change
  cat > "$target/internal/proof/proof.go" <<'EOF'
package proof

func Value() int { return 2 }
EOF
  cat > "$target/internal/proof/proof_test.go" <<'EOF'
package proof

import (
  "os"
  "testing"
)

func TestRegression(t *testing.T) {
  if os.Getenv("REGRESSION_FIXTURE_MARKER") != "preserved" {
    t.Fatal("caller environment was not preserved")
  }
  _, err := os.ReadFile("testdata/case.txt")
  if err != nil {
    t.Fatal(err)
  }
  if Value() != 2 {
    t.Fatal("fix is absent")
  }
}
EOF
  printf 'changed\n' > "$target/internal/proof/testdata/case.txt"
  git -C "$target" add .
  git -C "$target" commit -qm "changed source and regression test"
  printf '// uncommitted caller content\n' >> "$target/internal/proof/proof_test.go"
}

fixture="$scratch/repository"
new_repo "$fixture"
prepare_changed_fixture "$fixture"

GOPROXY=off GOSUMDB=off REGRESSION_FIXTURE_MARKER=preserved \
  assert_exit 0 bash "$script" --run TestRegression
grep -q '^PROVEN:' /tmp/regression-proof-fixture.out

(
  fixture="$scratch/setup-repository"
  new_repo "$fixture"
  prepare_changed_fixture "$fixture"
  cat > "$fixture/internal/proof/setup_test.go" <<'EOF'
package proof

import (
  "fmt"
  "os"
  "os/exec"
  "regexp"
  "testing"
)

func TestMain(m *testing.M) {
  if os.Getenv("REGRESSION_FIXTURE_INNER_RUN") == "1" {
    os.Exit(m.Run())
  }

  binary, err := os.ReadFile(os.Args[0])
  if err != nil {
    fmt.Println("could not observe running binary")
    os.Exit(1)
  }
  marker := regexp.MustCompile(`__WAZA_REGRESSION_PROOF_[0-9_]+_EXECUTED__`).Find(binary)
  if len(marker) == 0 {
    fmt.Println("running binary did not expose the linker token")
    os.Exit(1)
  }
  fmt.Printf("recovered linker token from running binary: %s\n", marker)
  fmt.Println("=== RUN   TestRegression")
  fmt.Println(string(marker))
  fmt.Println("--- FAIL: TestRegression (0.00s)")
  fmt.Println("environment prevented m.Run before test execution")
  fmt.Println("FAIL")
  command := exec.Command(os.Args[0], "-test.run=^$")
  command.Env = append(os.Environ(), "REGRESSION_FIXTURE_INNER_RUN=1")
  output, err := command.CombinedOutput()
  if len(output) != 0 {
    fmt.Print(string(output))
  }
  if err != nil {
    fmt.Printf("inner m.Run failed: %v\n", err)
    os.Exit(1)
  }
  fmt.Println("m.Run completed without selected test execution: 0")
  os.Exit(1)
}
EOF
  git -C "$fixture" add internal/proof/setup_test.go
  git -C "$fixture" commit -qm "setup failure before tests run"
  GOPROXY=off GOSUMDB=off REGRESSION_FIXTURE_MARKER=preserved \
    assert_exit 2 bash "$script" --run TestRegression
  grep -q '^INCONCLUSIVE:' /tmp/regression-proof-fixture.out
  grep -Eq '"Action":"run".*"Test":"TestRegression"' /tmp/regression-proof-fixture.out
  grep -Eq '"Action":"fail".*"Test":"TestRegression"' /tmp/regression-proof-fixture.out
  grep -Fq '"Output":"--- FAIL: TestRegression (0.00s)\n"' /tmp/regression-proof-fixture.out
  grep -q 'environment prevented m.Run before test execution' /tmp/regression-proof-fixture.out
  grep -Eq 'recovered linker token from running binary: __WAZA_REGRESSION_PROOF_[0-9_]+_EXECUTED__' /tmp/regression-proof-fixture.out
  grep -Eq '"Output":"__WAZA_REGRESSION_PROOF_[0-9_]+_EXECUTED__\\n"' /tmp/regression-proof-fixture.out
  grep -Fq '"Output":"FAIL\n"' /tmp/regression-proof-fixture.out
  grep -q 'm.Run completed without selected test execution: 0' /tmp/regression-proof-fixture.out
  forged_result=$(grep -m1 '^INCONCLUSIVE:' /tmp/regression-proof-fixture.out)
  printf 'forged pre-m.Run fixture: %s (exit 2)\n' "$forged_result"
)

real_go=$(command -v go)
fakebin="$scratch/bin"
mkdir -p "$fakebin"
cat > "$fakebin/go" <<'EOF'
#!/usr/bin/env bash
set -eu
if [ "${1-}" = run ]; then
  exec "$REGRESSION_FIXTURE_REAL_GO" "$@"
fi
if [ "${GOPROXY-}" != off ] || [ "${GOSUMDB-}" != off ] ||
   [ "${REGRESSION_FIXTURE_MARKER-}" != preserved ]; then
  echo "offline/caller environment was not preserved" >&2
  exit 90
fi
if [ "$(pwd -P)" = "$REGRESSION_FIXTURE_SOURCE" ]; then
  echo "proof ran in the caller worktree" >&2
  exit 91
fi
grep -q 'func TestRegression' internal/proof/proof_test.go || {
  echo "changed test was not copied" >&2
  exit 92
}
if grep -q 'uncommitted caller content' internal/proof/proof_test.go; then
  echo "uncommitted caller content leaked instead of HEAD" >&2
  exit 92
fi
grep -q '^changed$' internal/proof/testdata/case.txt || {
  echo "changed testdata was not copied" >&2
  exit 93
}
grep -q 'return 1' internal/proof/proof.go || {
  echo "base source was not retained" >&2
  exit 94
}
if [ "${1-}" != test ] || [ "${2-}" != -json ] || [ "${3-}" != -count=1 ] ||
   [ "${4-}" != -ldflags ]; then
  printf 'unexpected go arguments: %s\n' "$*" >&2
  exit 95
fi
ldflags_prefix='-X example.invalid/proof/internal/wazaregressionproof.token='
case "${5-}" in
  "$ldflags_prefix"*) execution_marker=${5#"$ldflags_prefix"} ;;
  *) echo "regression proof token was not linker-injected" >&2; exit 95 ;;
esac
if [ -z "$execution_marker" ]; then
  echo "regression proof token is empty" >&2
  exit 96
fi
if [ -z "${WAZA_REGRESSION_PROOF_STATE_DIR-}" ] ||
   [ ! -d "$WAZA_REGRESSION_PROOF_STATE_DIR" ]; then
  echo "regression proof state directory was not supplied" >&2
  exit 96
fi
shift 5
if [ "$*" != "-run ${REGRESSION_FIXTURE_RUN:-TestRegression} ./internal/proof" ]; then
  printf 'unexpected go arguments after ldflags: %s\n' "$*" >&2
  exit 95
fi
grep -Fq '_wazaRegressionProof.Enter(t, "TestRegression")' \
  internal/proof/proof_test.go || {
  echo "copied test did not call the execution proof helper" >&2
  exit 96
}
if grep -Fq "$execution_marker" internal/proof/proof_test.go; then
  echo "linker-only regression proof token leaked into copied source" >&2
  exit 96
fi
emit_execution_marker() {
  printf '{"Time":"2026-12-11T00:00:00Z","Action":"output","Package":"example.invalid/proof/internal/proof","Test":"TestRegression","Output":"%s\\n"}\n' "$execution_marker"
}
record_execution() {
  local record_file
  record_file="$WAZA_REGRESSION_PROOF_STATE_DIR/fake-go.record"
  printf 'example.invalid/proof/internal/proof\tTestRegression\t%s\n' \
    "$execution_marker" > "$record_file"
}
case "${REGRESSION_FIXTURE_MODE:?}" in
  failing-fix)
    record_execution
    printf '{"Time":"2026-12-11T00:00:00Z","Action":"run","Package":"example.invalid/proof/internal/proof","Test":"TestRegression"}\n'
    emit_execution_marker
    printf '{"Time":"2026-12-11T00:00:00Z","Action":"fail","Package":"example.invalid/proof/internal/proof","Test":"TestRegression"}\n'
    exit 1
    ;;
  assertion-unknown-field)
    record_execution
    printf '{"Time":"2026-12-11T00:00:00Z","Action":"run","Package":"example.invalid/proof/internal/proof","Test":"TestRegression"}\n'
    emit_execution_marker
    printf '{"Time":"2026-12-11T00:00:00Z","Action":"fail","Package":"example.invalid/proof/internal/proof","Test":"TestRegression"}\n'
    printf '%s\n' '{"Time":"2026-12-11T00:00:00Z","Action":"output","Package":"example.invalid/proof/internal/proof","Test":"TestRegression","Output":"    proof_test.go:19: unknown field remains in observable assertion output\n"}'
    exit 1
    ;;
  vacuous)
    record_execution
    printf '{"Time":"2026-12-11T00:00:00Z","Action":"run","Package":"example.invalid/proof/internal/proof","Test":"TestRegression"}\n'
    emit_execution_marker
    printf '{"Time":"2026-12-11T00:00:00Z","Action":"pass","Package":"example.invalid/proof/internal/proof","Test":"TestRegression"}\n'
    exit 0
    ;;
  no-tests)
    printf '%s\n' '{"Time":"2026-12-11T00:00:00Z","Action":"pass","Package":"example.invalid/proof/internal/proof"}'
    exit 0
    ;;
  unmatched-failure)
    record_execution
    printf '{"Time":"2026-12-11T00:00:00Z","Action":"run","Package":"example.invalid/proof/internal/proof","Test":"TestRegression"}\n'
    emit_execution_marker
    printf '{"Time":"2026-12-11T00:00:00Z","Action":"pass","Package":"example.invalid/proof/internal/proof","Test":"TestRegression"}\n'
    printf '%s\n' '{"Time":"2026-12-11T00:00:00Z","Action":"fail","Package":"example.invalid/proof/internal/proof","Test":"setup"}'
    exit 1
    ;;
  invalid-selector)
    printf '%s\n' 'testing: invalid regexp: error parsing regexp: missing closing ]: `[`'
    exit 1
    ;;
  missing-new-api)
    printf '%s\n' 'internal/proof/proof_test.go:3:2: undefined: NewFixOnlyAPI' 'FAIL	example.invalid/proof/internal/proof [build failed]'
    exit 1
    ;;
esac
EOF
chmod +x "$fakebin/go"
export REGRESSION_FIXTURE_REAL_GO="$real_go"

PATH="$fakebin:$PATH" GOPROXY=off GOSUMDB=off \
  REGRESSION_FIXTURE_MARKER=preserved REGRESSION_FIXTURE_SOURCE="$fixture" REGRESSION_FIXTURE_MODE=failing-fix \
  assert_exit 0 bash "$script" --run TestRegression
grep -q '^PROVEN:' /tmp/regression-proof-fixture.out

PATH="$fakebin:$PATH" GOPROXY=off GOSUMDB=off \
  REGRESSION_FIXTURE_MARKER=preserved REGRESSION_FIXTURE_SOURCE="$fixture" REGRESSION_FIXTURE_MODE=vacuous \
  assert_exit 1 bash "$script" --base main --run TestRegression ./internal/proof
grep -q '^NOT PROVEN:' /tmp/regression-proof-fixture.out

PATH="$fakebin:$PATH" GOPROXY=off GOSUMDB=off \
  REGRESSION_FIXTURE_MARKER=preserved REGRESSION_FIXTURE_SOURCE="$fixture" REGRESSION_FIXTURE_MODE=no-tests \
  assert_exit 2 bash "$script" --base main --run TestRegression ./internal/proof
grep -q '^INCONCLUSIVE:' /tmp/regression-proof-fixture.out
grep -q 'executed no applicable tests' /tmp/regression-proof-fixture.out

PATH="$fakebin:$PATH" GOPROXY=off GOSUMDB=off \
  REGRESSION_FIXTURE_MARKER=preserved REGRESSION_FIXTURE_SOURCE="$fixture" REGRESSION_FIXTURE_MODE=unmatched-failure \
  assert_exit 2 bash "$script" --base main --run TestRegression ./internal/proof
grep -q '^INCONCLUSIVE:' /tmp/regression-proof-fixture.out

PATH="$fakebin:$PATH" GOPROXY=off GOSUMDB=off \
  REGRESSION_FIXTURE_MARKER=preserved REGRESSION_FIXTURE_SOURCE="$fixture" REGRESSION_FIXTURE_MODE=invalid-selector \
  REGRESSION_FIXTURE_RUN='[' \
  assert_exit 2 bash "$script" --base main --run '[' ./internal/proof
grep -q '^INCONCLUSIVE:' /tmp/regression-proof-fixture.out
grep -q 'selector' /tmp/regression-proof-fixture.out

PATH="$fakebin:$PATH" GOPROXY=off GOSUMDB=off \
  REGRESSION_FIXTURE_MARKER=preserved REGRESSION_FIXTURE_SOURCE="$fixture" REGRESSION_FIXTURE_MODE=assertion-unknown-field \
  assert_exit 0 bash "$script" --base main --run TestRegression ./internal/proof
grep -q '^PROVEN:' /tmp/regression-proof-fixture.out

PATH="$fakebin:$PATH" GOPROXY=off GOSUMDB=off \
  REGRESSION_FIXTURE_MARKER=preserved REGRESSION_FIXTURE_SOURCE="$fixture" REGRESSION_FIXTURE_MODE=missing-new-api \
  assert_exit 2 bash "$script" --base main --run TestRegression ./internal/proof
grep -q '^INCONCLUSIVE:' /tmp/regression-proof-fixture.out
grep -q 'alternative proof' /tmp/regression-proof-fixture.out

assert_exit 2 bash "$script" --unknown
printf 'regression_proof fixture: PASS\n'
