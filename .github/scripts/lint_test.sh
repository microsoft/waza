#!/usr/bin/env bash
set -euo pipefail

helper="$(cd "$(dirname "$0")" && pwd)/lint.sh"
test_dir="$PWD/.lint-controls-$$-$RANDOM"
mkdir "$test_dir"
trap 'rm -rf -- "$test_dir"' EXIT
mkdir "$test_dir/bin" "$test_dir/runtime" "$test_dir/ambient"

cat > "$test_dir/bin/command" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
name="${0##*/}"
printf '%s\n' "$name" >> "$CALLS"
case "$name" in
  golangci-lint)
    case "$1" in
      version)
        if [ "$CASE" = version-error ]; then exit 9; fi
        version=2.16.0
        if [ "$CASE" = version-mismatch ]; then version=2.12.2; fi
        echo "golangci-lint has version $version built with go1.27.4"
        ;;
      config)
        case "$*" in
          "config verify --config .golangci.yml") ;;
          *) echo "Unexpected config command: $*" >&2; exit 99 ;;
        esac
        if [ "$CASE" = config-error ]; then exit 1; fi
        ;;
      run)
        if [ "$GOARCH" != amd64 ] || [ "$CGO_ENABLED" != 0 ]; then exit 99; fi
        case "$GOOS" in linux|windows) ;; *) exit 99 ;; esac
        if [ -n "${EXPECTED_TARGET:-}" ] && [ "$GOOS" != "$EXPECTED_TARGET" ]; then exit 99; fi
        report=
        text=
        for argument in "$@"; do
          case "$argument" in
            --output.json.path=*) report="${argument#*=}" ;;
            --output.text.path=*) text="${argument#*=}" ;;
            --new*) echo "Revision-scoped lint is forbidden" >&2; exit 99 ;;
          esac
        done
        expected="run --config .golangci.yml --path-mode=abs --timeout=5m --max-issues-per-linter=0 --max-same-issues=0 --uniq-by-line=false --output.json.path=$report --output.text.path=$text . ./.github/scripts ./.github/scripts/complexity"
        if [ "$*" != "$expected" ] || [ -z "$report" ]; then exit 99; fi
        printf '{"Issues":[]}\n' > "$report"
        : > "$text"
        if [ "$CASE" = lint-error ]; then exit 3; fi
        if [ "$CASE" = windows-error ] && [ "$GOOS" = windows ]; then exit 3; fi
        if [ "$CASE" = admitted-gocyclo ] || [ "$CASE" = non-gocyclo ]; then exit 1; fi
        ;;
      *) exit 99 ;;
    esac
    ;;
  go)
    case "$*" in
      "run ./.github/scripts/complexity check")
        if [ "$CASE" = ratchet-error ]; then exit 1; fi
        ;;
      "run ./.github/scripts/complexity packages linux"|"run ./.github/scripts/complexity packages windows")
        if [ "$CASE" = inventory-error ]; then exit 1; fi
        printf '.\n./.github/scripts\n./.github/scripts/complexity\n'
        ;;
      "run ./.github/scripts/complexity filter "*)
        if [ ! -f "$4" ]; then exit 99; fi
        if [ "$CASE" = non-gocyclo ]; then exit 1; fi
        ;;
      *) echo "Unexpected Go command: $*" >&2; exit 99 ;;
    esac
    ;;
  *) echo "Unexpected executable: $name" >&2; exit 99 ;;
esac
EOF
chmod +x "$test_dir/bin/command"
for name in golangci-lint go curl; do
  cp "$test_dir/bin/command" "$test_dir/bin/$name"
done

cat > "$test_dir/ambient/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
: > "${AMBIENT_CURL_CALLED:?}"
exit 0
EOF
chmod +x "$test_dir/ambient/curl"

assert_external_command_rejected() {
  label="$1"
  command_name="$2"
  shift 2
  rm -f "$test_dir/ambient-command-called"
  : > "$test_dir/control-calls"
  status=0
  AMBIENT_CURL_CALLED="$test_dir/ambient-command-called" \
    PATH="$test_dir/bin:$test_dir/ambient:$PATH" CASE=negative-control CALLS="$test_dir/control-calls" \
    "$command_name" "$@" > "$test_dir/control-output" 2>&1 || status=$?
  calls="$(cat "$test_dir/control-calls")"
  if [ "$status" -ne 99 ] || [ "$calls" != "$command_name" ] || \
    [ -e "$test_dir/ambient-command-called" ]; then
    cat "$test_dir/control-output" >&2
    echo "$label: fail-closed command guard did not reject the ambient executable" >&2
    exit 1
  fi
  echo "$label: PASS"
}

assert_external_command_rejected unexpected-curl curl \
  --fail --silent --show-error https://example.invalid/

assert_config_command_rejected() {
  label="$1"
  shift
  : > "$test_dir/control-calls"
  status=0
  PATH="$test_dir/bin:$PATH" CASE=negative-control CALLS="$test_dir/control-calls" \
    golangci-lint "$@" > "$test_dir/control-output" 2>&1 || status=$?
  calls="$(cat "$test_dir/control-calls")"
  if [ "$status" -ne 99 ] || [ "$calls" != golangci-lint ]; then
    cat "$test_dir/control-output" >&2
    echo "$label: config argument matcher unexpectedly accepted the command" >&2
    exit 1
  fi
}

assert_config_command_rejected extra-schema \
  config verify --config .golangci.yml --schema schema.json
assert_config_command_rejected missing-config \
  config verify

while IFS='|' read -r scenario expected_status expected_calls target; do
  : > "$test_dir/calls"
  runner_temp="$test_dir/runtime"
  if [ "$scenario" = missing-directory ]; then runner_temp=""; fi
  if [ "$scenario" = unavailable-directory ]; then runner_temp="$test_dir/missing"; fi
  status=0
  args=()
  if [ -n "$target" ]; then args+=("$target"); fi
  PATH="$test_dir/bin:$PATH" RUNNER_TEMP="$runner_temp" CASE="$scenario" CALLS="$test_dir/calls" EXPECTED_TARGET="$target" \
    bash "$helper" "${args[@]}" > "$test_dir/output" 2>&1 || status=$?
  calls="$(paste -sd, "$test_dir/calls")"
  if [ "$status" -ne "$expected_status" ] || [ "$calls" != "$expected_calls" ]; then
    cat "$test_dir/output" >&2
    echo "$scenario: expected $expected_status/$expected_calls, got $status/$calls" >&2
    exit 1
  fi
  if [ -n "$(find "$test_dir/runtime" -mindepth 1 -print)" ]; then
    echo "$scenario: owned lint scratch was not cleaned up" >&2
    exit 1
  fi
  echo "$scenario: PASS"
done <<'EOF'
full-tree|0|golangci-lint,golangci-lint,go,go,golangci-lint,go,go,golangci-lint,go
linux-only|0|golangci-lint,golangci-lint,go,go,golangci-lint,go|linux
windows-only|0|golangci-lint,golangci-lint,go,go,golangci-lint,go|windows
invalid-target|2||darwin
admitted-gocyclo|0|golangci-lint,golangci-lint,go,go,golangci-lint,go,go,golangci-lint,go
non-gocyclo|1|golangci-lint,golangci-lint,go,go,golangci-lint,go
ratchet-error|1|golangci-lint,golangci-lint,go
inventory-error|1|golangci-lint,golangci-lint,go,go
windows-error|3|golangci-lint,golangci-lint,go,go,golangci-lint,go,go,golangci-lint
version-mismatch|1|golangci-lint
version-error|1|golangci-lint
missing-directory|1|golangci-lint
unavailable-directory|1|golangci-lint
config-error|1|golangci-lint,golangci-lint
lint-error|3|golangci-lint,golangci-lint,go,go,golangci-lint
EOF
