#!/usr/bin/env bash
set -euo pipefail

helper="$(cd "$(dirname "$0")" && pwd)/lint.sh"
test_dir="$(mktemp -d "${TMPDIR:-/tmp}/waza-lint-test.XXXXXX")"
trap 'rm -rf "$test_dir"' EXIT
mkdir "$test_dir/bin" "$test_dir/tmp"

cat > "$test_dir/bin/command" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
name="${0##*/}"
printf '%s\n' "$name" >> "$CALLS"
head=1111111111111111111111111111111111111111
base=2222222222222222222222222222222222222222
before=3333333333333333333333333333333333333333
tag=4444444444444444444444444444444444444444
case "$name" in
  git)
    case "$*" in
      "rev-parse --verify HEAD^{commit}") printf '%s\n' "$head" ;;
      "rev-parse --verify $before^{commit}")
        if [ "$CASE" = main-push-missing-before ]; then exit 1; fi
        if [ "$CASE" = main-push-baseline-head ]; then printf '%s\n' "$head"; else printf '%s\n' "$before"; fi
        ;;
      "rev-parse --verify refs/remotes/origin/main^{commit}")
        if [ "$CASE" = workflow-dispatch-missing-origin-main ]; then exit 1; fi
        printf '%s\n' "$base"
        ;;
      "merge-base $head $base")
        if [ "$CASE" = workflow-dispatch-main ] || [ "$CASE" = workflow-dispatch-root ]; then
          printf '%s\n' "$head"
        else
          printf '%s\n' "$base"
        fi
        ;;
      "rev-parse --verify $head^")
        if [ "$CASE" = release-shallow ] || [ "$CASE" = workflow-dispatch-root ]; then exit 1; fi
        printf '%s\n' "$tag"
        ;;
      "merge-base --is-ancestor $base $head"|"merge-base --is-ancestor $before $head"|"merge-base --is-ancestor $tag $head")
        if [ "$CASE" = main-push-non-ancestor ]; then exit 1; fi
        ;;
      *) echo "Unexpected git command: $*" >&2; exit 99 ;;
    esac
    ;;
  golangci-lint)
    case "$1" in
      version)
        if [ "$CASE" = version-error ]; then exit 9; fi
        version=2.10.1
        if [ "$CASE" = version-mismatch ]; then version=2.12.2; fi
        echo "golangci-lint has version $version built with go1.26.0"
        ;;
      config)
        case "$*" in
          "config verify --config .golangci.yml --schema "*) ;;
          *) echo "Unexpected configuration command: $*" >&2; exit 99 ;;
        esac
        if [ "$CASE" = config-error ]; then exit 1; fi
        ;;
      run)
        case "$CASE" in
          pull-request|workflow-dispatch-feature) baseline="$base" ;;
          workflow-dispatch-main) baseline="$tag" ;;
          release-ready) baseline="$tag" ;;
          *) baseline="$before" ;;
        esac
        if [ "$*" != "run --config .golangci.yml --path-mode=abs --timeout=5m --new-from-rev=$baseline" ]; then
          echo "Unexpected lint command: $*" >&2
          exit 99
        fi
        if [ "$CASE" = lint-error ]; then exit 3; fi
        ;;
      *) echo "Unexpected linter command: $*" >&2; exit 99 ;;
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
for name in git golangci-lint curl sha256sum; do
  ln -s command "$test_dir/bin/$name"
done

while IFS='|' read -r scenario expected_status expected_calls; do
  : > "$test_dir/calls"
  status=0
  runner_temp="$test_dir/tmp"
  if [ "$scenario" = missing-temp ]; then runner_temp=""; fi
  if [ "$scenario" = unavailable-temp ]; then runner_temp="$test_dir/missing"; fi
  event_name=push
  event_before=3333333333333333333333333333333333333333
  base_ref=
  baseline_mode=event
  case "$scenario" in
    pull-request) event_name=pull_request; base_ref=main ;;
    workflow-dispatch-*) event_name=workflow_dispatch; event_before= ;;
    main-push-zero-before) event_before=0000000000000000000000000000000000000000 ;;
    release-ready|release-shallow) baseline_mode=release; event_name=; event_before= ;;
  esac
  if PATH="$test_dir/bin:$PATH" RUNNER_TEMP="$runner_temp" \
    CASE="$scenario" CALLS="$test_dir/calls" \
    LINT_BASELINE_MODE="$baseline_mode" LINT_EVENT_NAME="$event_name" \
    LINT_EVENT_BEFORE="$event_before" LINT_BASE_REF="$base_ref" \
    bash "$helper" > "$test_dir/output" 2>&1; then
    status=0
  else
    status=$?
  fi
  calls="$(paste -sd, "$test_dir/calls")"
  if [ "$status" -ne "$expected_status" ] || [ "$calls" != "$expected_calls" ]; then
    cat "$test_dir/output" >&2
    echo "$scenario: expected $expected_status/$expected_calls, got $status/$calls" >&2
    exit 1
  fi
  if [ "$event_name" = workflow_dispatch ] && [ "$status" -eq 0 ] &&
    ! grep -Fq "new-issues-only check against baseline" "$test_dir/output"; then
    cat "$test_dir/output" >&2
    echo "$scenario: missing new-issues-only baseline message" >&2
    exit 1
  fi
  remaining="$(find "$test_dir/tmp" -mindepth 1 -print)"
  if [ -n "$remaining" ]; then
    echo "$scenario: schema temporary file was not cleaned up: $remaining" >&2
    exit 1
  fi
  echo "$scenario: PASS"
done <<'EOF'
main-push-valid-before|0|golangci-lint,git,git,git,curl,sha256sum,golangci-lint,golangci-lint
pull-request|0|golangci-lint,git,git,git,git,curl,sha256sum,golangci-lint,golangci-lint
workflow-dispatch-feature|0|golangci-lint,git,git,git,git,curl,sha256sum,golangci-lint,golangci-lint
workflow-dispatch-main|0|golangci-lint,git,git,git,git,git,curl,sha256sum,golangci-lint,golangci-lint
workflow-dispatch-missing-origin-main|1|golangci-lint,git,git
workflow-dispatch-root|1|golangci-lint,git,git,git,git
release-ready|0|golangci-lint,git,git,git,curl,sha256sum,golangci-lint,golangci-lint
main-push-baseline-head|1|golangci-lint,git,git
main-push-missing-before|1|golangci-lint,git,git
main-push-zero-before|1|golangci-lint,git
main-push-non-ancestor|1|golangci-lint,git,git,git
release-shallow|1|golangci-lint,git,git
version-mismatch|1|golangci-lint
version-error|1|golangci-lint
missing-temp|1|golangci-lint,git,git,git
unavailable-temp|1|golangci-lint,git,git,git
download-error|22|golangci-lint,git,git,git,curl
checksum-error|1|golangci-lint,git,git,git,curl,sha256sum
config-error|1|golangci-lint,git,git,git,curl,sha256sum,golangci-lint
lint-error|3|golangci-lint,git,git,git,curl,sha256sum,golangci-lint,golangci-lint
EOF
