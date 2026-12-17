#!/bin/sh
set -eu

scratch=$(mktemp -d)
trap 'rm -f "$scratch/go" "$scratch/sleep" "$scratch/attempts" "$scratch/delays" "$scratch/out" "$scratch/err"; rmdir "$scratch"' EXIT
export PATH="$scratch:$PATH" RETRY_TEST_DIR="$scratch"
export GOPROXY=off GOSUMDB=off

cat >"$scratch/go" <<'EOF'
#!/bin/sh
set -eu
test "$#" -eq 3
test "$1" = mod
test "$2" = download
test "$3" = example.org/test
printf '%s\n' "$*" >>"$RETRY_TEST_DIR/attempts"
attempt=$(wc -l <"$RETRY_TEST_DIR/attempts")
if [ "$attempt" -gt "$RETRY_FAILURES" ]; then
    printf 'success\n'
    exit 0
fi
printf '%s\n' "$RETRY_DIAGNOSTIC" >&2
exit "$RETRY_STATUS"
EOF
cat >"$scratch/sleep" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$RETRY_TEST_DIR/delays"
EOF
chmod +x "$scratch/go" "$scratch/sleep"

run_case() {
    name=$1 RETRY_FAILURES=$2 RETRY_DIAGNOSTIC=$3 RETRY_STATUS=$4
    expected_status=$5 expected_attempts=$6 expected_delays=$7
    export RETRY_FAILURES RETRY_DIAGNOSTIC RETRY_STATUS
    : >"$scratch/attempts"
    : >"$scratch/delays"
    status=0
    sh .github/scripts/go_mod_download.sh example.org/test >"$scratch/out" 2>"$scratch/err" || status=$?
    if [ "$status" -ne "$expected_status" ] ||
       [ "$(wc -l <"$scratch/attempts")" -ne "$expected_attempts" ] ||
       [ "$(paste -sd , "$scratch/delays")" != "$expected_delays" ]; then
        printf '%s: unexpected status (%s), attempts, or backoff\n' "$name" "$status" >&2
        cat "$scratch/attempts" "$scratch/delays" "$scratch/err" >&2
        exit 1
    fi
}

stream='go: google.golang.org/protobuf@v1.36.12: read "https://proxy.golang.org/google.golang.org/protobuf/@v/v1.36.12.zip": stream error: stream ID 979; INTERNAL_ERROR; received from peer'
progress='go: downloading google.golang.org/protobuf v1.36.12'
gateway='go: example.org/test@v1.0.0: reading https://proxy.golang.org/example.org/test/@v/v1.0.0.zip: 503 Service Unavailable'
checksum='go: example.org/test@v1.0.0: verifying module: checksum mismatch'
missing='go: example.org/test@v1.0.0: reading https://proxy.golang.org/example.org/test/@v/v1.0.0.mod: 404 Not Found'

run_case immediate-success 0 '' 1 0 1 ''
test "$(cat "$scratch/out")" = success
test ! -s "$scratch/err"
run_case recovers 2 "$(printf '%s\n%s' "$progress" "$stream")" 1 0 3 '2,4'
test "$(cat "$scratch/out")" = success
test "$(grep -Fxc "$stream" "$scratch/err")" -eq 2
test "$(grep -Fxc "$progress" "$scratch/err")" -eq 2
grep -Fq 'attempt 2/3; retrying in 4s' "$scratch/err"
run_case exhausted 3 "$gateway" 1 1 3 '2,4'
test "$(grep -Fxc "$gateway" "$scratch/err")" -eq 3
run_case checksum 3 "$checksum" 1 1 1 ''
test "$(cat "$scratch/err")" = "$checksum"
run_case missing-version 3 "$missing" 1 1 1 ''
run_case mixed 3 "$(printf '%s\n%s' "$stream" "$checksum")" 1 1 1 ''
run_case unrecognized 3 'stream error: INTERNAL_ERROR' 1 1 1 ''
run_case interrupted 3 "$stream" 143 143 1 ''
run_case no-diagnostic 3 '' 1 1 1 ''
run_case progress-only 3 "$progress" 1 1 1 ''
printf 'Go module download retry controls passed\n'
