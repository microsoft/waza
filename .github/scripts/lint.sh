#!/usr/bin/env bash
set -euo pipefail

if ! golangci-lint version | grep -Eq '^golangci-lint has version 2[.]10[.]1( |$)'; then
  echo "Expected golangci-lint v2.10.1; update the workflow version and pinned schema together." >&2
  exit 1
fi

resolve_commit() {
  git rev-parse --verify "$1^{commit}" 2>/dev/null
}

head="$(resolve_commit HEAD)" || {
  echo "Unable to resolve HEAD; prepare a non-shallow checkout before running lint." >&2
  exit 1
}

case "${LINT_BASELINE_MODE:-event}" in
  event)
    case "${LINT_EVENT_NAME:-}" in
      pull_request)
        base_ref="${LINT_BASE_REF:-}"
        if [ -z "$base_ref" ]; then
          echo "Pull-request lint is missing LINT_BASE_REF; pass github.base_ref and fetch its remote-tracking ref." >&2
          exit 1
        fi
        base="$(resolve_commit "refs/remotes/origin/$base_ref")" || {
          echo "Pull-request lint cannot resolve origin/$base_ref; fetch the PR base into refs/remotes/origin/$base_ref." >&2
          exit 1
        }
        baseline="$(git merge-base "$head" "$base")" || {
          echo "Pull-request lint cannot compute a merge-base with origin/$base_ref; fetch complete base history." >&2
          exit 1
        }
        ;;
      push)
        before="${LINT_EVENT_BEFORE:-}"
        case "$before" in
          ''|0000000000000000000000000000000000000000)
            echo "Push lint has no previous SHA; provide a valid github.event.before or replace the all-zero new-branch baseline with prepared history." >&2
            exit 1
            ;;
        esac
        baseline="$(resolve_commit "$before")" || {
          echo "Push lint cannot resolve before SHA $before; fetch github.event.before before running lint." >&2
          exit 1
        }
        ;;
      workflow_dispatch)
        base="$(resolve_commit refs/remotes/origin/main)" || {
          echo "Workflow-dispatch lint cannot resolve origin/main; fetch main into refs/remotes/origin/main." >&2
          exit 1
        }
        baseline="$(git merge-base "$head" "$base")" || {
          echo "Workflow-dispatch lint cannot compute a merge-base with origin/main; fetch complete main history." >&2
          exit 1
        }
        if [ "$baseline" = "$head" ]; then
          baseline="$(git rev-parse --verify "${head}^" 2>/dev/null)" || {
            echo "Workflow-dispatch lint on main cannot resolve HEAD's first parent; fetch complete main history." >&2
            exit 1
          }
        fi
        echo "Workflow-dispatch lint is a new-issues-only check against baseline $baseline; it does not certify the full release backlog." >&2
        ;;
      *)
        echo "Unsupported lint event ${LINT_EVENT_NAME:-<unset>}; set LINT_EVENT_NAME to pull_request, push, or workflow_dispatch, or select an explicit baseline mode." >&2
        exit 1
        ;;
    esac
    ;;
  release)
    baseline="$(git rev-parse --verify "${head}^" 2>/dev/null)" || {
      echo "Release lint cannot resolve the source commit's first parent; fetch complete release-candidate history." >&2
      exit 1
    }
    ;;
  *)
    echo "Unsupported lint baseline mode ${LINT_BASELINE_MODE}; select event or release." >&2
    exit 1
    ;;
esac

if [ "$baseline" = "$head" ]; then
  echo "Lint baseline $baseline equals HEAD; fetch a prior event/release baseline before running lint." >&2
  exit 1
fi
if ! git merge-base --is-ancestor "$baseline" "$head"; then
  echo "Lint baseline $baseline is not an ancestor of HEAD; fetch the matching event or release history." >&2
  exit 1
fi

schema="$(mktemp "${RUNNER_TEMP:?RUNNER_TEMP must be set}/golangci-schema.XXXXXX")"
trap 'rm -f "$schema"' EXIT

# Validate against the release schema without the verifier's two-second HTTP timeout.
curl --fail --show-error --silent --location --retry 2 --connect-timeout 10 --max-time 60 \
  --output "$schema" \
  https://raw.githubusercontent.com/golangci/golangci-lint/5d1e709b7be35cb2025444e19de266b056b7b7ee/jsonschema/golangci.jsonschema.json
printf '%s  %s\n' 692e8da79dc1f110a4a4f3bb841b26ed44e461d3503678eaaae90ae8876e3403 "$schema" | sha256sum --check
golangci-lint config verify --config .golangci.yml --schema "$schema"
golangci-lint run --config .golangci.yml --path-mode=abs --timeout=5m --new-from-rev="$baseline"
