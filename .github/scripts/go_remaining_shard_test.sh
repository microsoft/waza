#!/usr/bin/env bash
set -euo pipefail

scripts="$(cd "$(dirname "$0")" && pwd)"
repository="$(cd "$scripts/../.." && pwd)"
python3 -B "$scripts/go_remaining_shard_plan_test.py"
python3 -B "$scripts/go_remaining_shard_verify_test.py"
python3 -B "$scripts/go_affected_packages_test.py"
(cd "$repository" && python3 -B "$scripts/go_affected_packages.py" --check-read-roots)
python3 -B "$scripts/go_docs_only_classifier_test.py"

scratch="$repository/.ci-go-remaining-script-test-${GITHUB_RUN_ID:-local}-${BASHPID}"
if [ -e "$scratch" ]; then
  echo "Refusing to overwrite existing test workspace: $scratch" >&2
  exit 1
fi
mkdir -p "$scratch/bin" "$scratch/reports"
if [ "${KEEP_TEST_SCRATCH:-false}" = true ]; then
  echo "Keeping remaining-shard test workspace: $scratch"
else
  trap 'rm -rf "$scratch"' EXIT
fi

cat > "$scratch/bin/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

cli=github.com/microsoft/waza/cmd/waza
native=github.com/microsoft/waza/internal/controlledcomparison
if [ "$*" = "version" ]; then
  echo "go version go1.26.4 linux/amd64"
  exit 0
fi
if [ "$*" = "list ./..." ]; then
  printf '%s\n' example/pkg-0 example/pkg-1 example/pkg-2 example/pkg-3 "$cli" "$native"
  exit 0
fi
if [ "$1" != "test" ]; then
  echo "Unexpected Go invocation: $*" >&2
  exit 88
fi

phase=execution
profile=""
run=""
skip=""
packages=()
previous=""
for argument in "$@"; do
  if [ "$argument" = "-list" ]; then phase=discovery; fi
  if [ "$previous" = "-run" ]; then run="$argument"; fi
  if [ "$previous" = "-skip" ]; then skip="$argument"; fi
  if [[ "$argument" = -coverprofile=* ]]; then profile="${argument#-coverprofile=}"; fi
  if [[ "$argument" = example/pkg-* || "$argument" = "$cli" || "$argument" = "$native" ]]; then
    packages+=("$argument")
  fi
  previous="$argument"
done
printf '%s %s\n' "$phase" "${packages[*]}" >> "$GO_CALLS"

tests_for() {
  if [ "$1" = "$cli" ]; then
    printf '%s\n' TestHeavy TestMedium TestSmall TestUnmeasured ExampleUsage
  else
    printf '%s\n' TestObserved
  fi
}

for package in "${packages[@]}"; do
  printf '{"Action":"start","Package":"%s"}\n' "$package"
  if [ "$phase" = discovery ]; then
    while IFS= read -r name; do
      printf '{"Action":"output","Package":"%s","Output":"%s\\n"}\n' "$package" "$name"
    done < <(tests_for "$package")
    printf '{"Action":"pass","Package":"%s","Elapsed":0.001}\n' "$package"
    continue
  fi
  status=pass
  [ "${FAKE_EXECUTION_EXIT:-0}" -eq 0 ] || status=fail
  while IFS= read -r name; do
    if [ -n "$run" ] && [[ ! "$name" =~ $run ]]; then continue; fi
    if [ -n "$skip" ] && [[ "$name" =~ $skip ]]; then continue; fi
    printf '{"Action":"run","Package":"%s","Test":"%s"}\n' "$package" "$name"
    printf '{"Action":"%s","Package":"%s","Test":"%s","Elapsed":0.001}\n' "$status" "$package" "$name"
  done < <(tests_for "$package")
  printf '{"Action":"%s","Package":"%s","Elapsed":0.002}\n' "$status" "$package"
done
if [ "$phase" = execution ]; then
  if [ -z "$profile" ]; then
    echo "Execution omitted its coverage profile." >&2
    exit 88
  fi
  printf 'mode: atomic\n' > "$profile"
  for package in "${packages[@]}"; do
    printf '%s/test.go:1.1,2.1 1 1\n' "$package" >> "$profile"
  done
  exit "${FAKE_EXECUTION_EXIT:-0}"
fi
exit "${FAKE_DISCOVERY_EXIT:-0}"
EOF
chmod +x "$scratch/bin/go"
cat > "$scratch/durations.tsv" <<'EOF'
github.com/microsoft/waza/cmd/waza	100
github.com/microsoft/waza/cmd/waza::TestHeavy	45
github.com/microsoft/waza/cmd/waza::TestMedium	30
github.com/microsoft/waza/cmd/waza::TestRemoved	20
example/pkg-0	10
example/pkg-1	9
example/pkg-2	8
example/pkg-3	7
github.com/microsoft/waza/internal/controlledcomparison	6
EOF

export PATH="$scratch/bin:$PATH"
export WAZA_SHARD_DURATIONS="$scratch/durations.tsv"
export GO_CALLS="$scratch/go-calls"
export GITHUB_REPOSITORY=microsoft/waza
export GITHUB_WORKFLOW="Go Build and Test"
export GITHUB_EVENT_NAME=push
export GITHUB_REF=refs/heads/main
export GITHUB_RUN_ID=12345
export GITHUB_RUN_ATTEMPT=1
export GITHUB_SHA="$(git -C "$repository" rev-parse HEAD)"
export GO_CACHE_HIT=false
export NODE_CACHE_HIT=false
export RUNNER_ARCH=X64

for platform in linux windows; do
  if [ "$platform" = windows ]; then
    export GITHUB_JOB=windows-shard RUNNER_OS=Windows prefix=coverage-windows
  else
    export GITHUB_JOB=remaining RUNNER_OS=Linux prefix=coverage-remaining
  fi
  mkdir -p "$scratch/$platform"
  : > "$GO_CALLS"
  for shard in 0 1 2 3; do
    export WAZA_REMAINING_SHARD="$shard"
    bash "$scripts/go_remaining_test_shard.sh" "$shard" "$scratch/$platform/$prefix-$shard.txt" "$platform"
  done
  # Discovery is limited to each shard's own packages.
  if grep -E '^discovery .*example/pkg-.*github.com/microsoft/waza/cmd/waza' "$GO_CALLS" ||
     [ "$(grep -c '^discovery github.com/microsoft/waza/cmd/waza$' "$GO_CALLS")" -ne 2 ]; then
    cat "$GO_CALLS" >&2
    echo "Shards must discover only their assigned packages." >&2
    exit 1
  fi
  grep -Fx 'github.com/microsoft/waza/cmd/waza::TestHeavy' "$scratch/$platform/$prefix-0.txt.selected" > /dev/null
  grep -Fx 'github.com/microsoft/waza/cmd/waza::TestUnmeasured' "$scratch/$platform/$prefix-1.txt.selected" > /dev/null
  native_selected=0
  if cat "$scratch/$platform"/*.packages.selected | grep -Fx github.com/microsoft/waza/internal/controlledcomparison > /dev/null; then
    native_selected=1
  fi
  if { [ "$platform" = linux ] && [ "$native_selected" -ne 0 ]; } ||
     { [ "$platform" = windows ] && [ "$native_selected" -ne 1 ]; }; then
    echo "Native package placement is wrong for $platform shards." >&2
    exit 1
  fi
  python3 -B "$scripts/go_remaining_shard_verify.py" --platform "$platform" \
    "$scratch/$platform" "$scratch/$platform-merged.txt" "$scratch/$platform-verification.json"
  expected_tests=9
  [ "$platform" = linux ] || expected_tests=10
  grep -F "\"test_count\": $expected_tests," "$scratch/$platform-verification.json" > /dev/null
done
export GITHUB_JOB=remaining RUNNER_OS=Linux WAZA_REMAINING_SHARD=0
expect_status() {
  local expected="$1"
  local actual=0
  shift
  "$@" > "$scratch/failure.log" 2>&1 || actual=$?
  if [ "$actual" -ne "$expected" ]; then
    cat "$scratch/failure.log" >&2
    echo "Expected status $expected, got $actual: $*" >&2
    exit 1
  fi
}
expect_status 7 env FAKE_DISCOVERY_EXIT=7 \
  bash "$scripts/go_remaining_test_shard.sh" 0 "$scratch/discovery-failure.txt"
expect_status 9 env FAKE_EXECUTION_EXIT=9 \
  bash "$scripts/go_remaining_test_shard.sh" 0 "$scratch/execution-failure.txt"

expect_status 2 bash "$scripts/go_remaining_test_shard.sh" 0 "$scratch/usage.txt" macos
expect_status 2 bash "$scripts/go_remaining_test_shard.sh" 4 "$scratch/usage.txt"

echo "Remaining and Windows shard planning, split pieces, exact-once selection, failure handling, and coverage merge: PASS"
