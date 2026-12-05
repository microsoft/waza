#!/usr/bin/env bash
set -euo pipefail

helper="$(cd "$(dirname "$0")" && pwd)/lint.sh"
test_dir="$PWD/.lint-controls-$$-$RANDOM"
mkdir "$test_dir"
trap 'rm -rf -- "$test_dir"' EXIT
mkdir "$test_dir/bin" "$test_dir/runtime"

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
        version=2.10.1
        if [ "$CASE" = version-mismatch ]; then version=2.12.2; fi
        echo "golangci-lint has version $version built with go1.26.4"
        ;;
      config)
        case "$*" in
          "config verify --config .golangci.yml --schema "*) ;;
          *) echo "Unexpected config command: $*" >&2; exit 99 ;;
        esac
        if [ "$CASE" = config-error ]; then exit 1; fi
        ;;
      run)
        if [ "$GOARCH" != amd64 ] || [ "$CGO_ENABLED" != 0 ]; then exit 99; fi
        case "$GOOS" in linux|windows) ;; *) exit 99 ;; esac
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
  curl) if [ "$CASE" = download-error ]; then exit 22; fi ;;
  sha256sum)
    cat > /dev/null
    if [ "$CASE" = checksum-error ]; then exit 1; fi
    ;;
  *) echo "Unexpected executable: $name" >&2; exit 99 ;;
esac
EOF
chmod +x "$test_dir/bin/command"
for name in golangci-lint go curl sha256sum; do
  cp "$test_dir/bin/command" "$test_dir/bin/$name"
done

while IFS='|' read -r scenario expected_status expected_calls; do
  : > "$test_dir/calls"
  runner_temp="$test_dir/runtime"
  if [ "$scenario" = missing-directory ]; then runner_temp=""; fi
  if [ "$scenario" = unavailable-directory ]; then runner_temp="$test_dir/missing"; fi
  status=0
  PATH="$test_dir/bin:$PATH" RUNNER_TEMP="$runner_temp" CASE="$scenario" CALLS="$test_dir/calls" \
    bash "$helper" > "$test_dir/output" 2>&1 || status=$?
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
full-tree|0|golangci-lint,curl,sha256sum,golangci-lint,go,go,golangci-lint,go,go,golangci-lint,go
admitted-gocyclo|0|golangci-lint,curl,sha256sum,golangci-lint,go,go,golangci-lint,go,go,golangci-lint,go
non-gocyclo|1|golangci-lint,curl,sha256sum,golangci-lint,go,go,golangci-lint,go
ratchet-error|1|golangci-lint,curl,sha256sum,golangci-lint,go
inventory-error|1|golangci-lint,curl,sha256sum,golangci-lint,go,go
windows-error|3|golangci-lint,curl,sha256sum,golangci-lint,go,go,golangci-lint,go,go,golangci-lint
version-mismatch|1|golangci-lint
version-error|1|golangci-lint
missing-directory|1|golangci-lint
unavailable-directory|1|golangci-lint
download-error|22|golangci-lint,curl
checksum-error|1|golangci-lint,curl,sha256sum
config-error|1|golangci-lint,curl,sha256sum,golangci-lint
lint-error|3|golangci-lint,curl,sha256sum,golangci-lint,go,go,golangci-lint
EOF
