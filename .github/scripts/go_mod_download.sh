#!/bin/sh
set -eu

stderr=$(mktemp)
trap 'rm -f "$stderr"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

transient_download_failure() {
    # Ignore Go's download progress; every diagnostic must be a recognized HTTP transfer failure.
    LC_ALL=C awk '
        { sub(/\r$/, "") }
        /^[[:space:]]*$/ { next }
        /^go: downloading [^[:space:]]+ v[0-9][^[:space:]]*$/ { next }
        /^go: [^[:space:]]+: ((Get|Head|read) "https?:\/\/[^"]+": |(reading|Get) https?:\/\/[^[:space:]]+: )/ {
            sub(/^go: [^[:space:]]+: ((Get|Head|read) "https?:\/\/[^"]+": |(reading|Get) https?:\/\/[^[:space:]]+: )/, "")
            if ($0 ~ /^(stream error: stream ID [0-9]+; (INTERNAL_ERROR|REFUSED_STREAM); received from peer|unexpected EOF|EOF|net\/http: TLS handshake timeout|context deadline exceeded( \(Client.Timeout exceeded while awaiting headers\))?)$/ ||
                $0 ~ /^(read|dial) tcp [^[:space:]]+: (read: |connect: )?(connection reset by peer|connection refused|i\/o timeout)$/ ||
                $0 ~ /^50[234] (Bad Gateway|Service Unavailable|Gateway Timeout)$/) {
                matched = 1
                next
            }
        }
        { unknown = 1 }
        END { exit !(matched && !unknown) }
    ' "$stderr"
}

attempt=1
max_attempts=3
while :; do
    status=0
    go mod download "$@" 2>"$stderr" || status=$?
    cat "$stderr" >&2
    if [ "$status" -eq 0 ]; then
        exit 0
    fi
    if [ "$status" -ne 1 ] || [ "$attempt" -eq "$max_attempts" ] || ! transient_download_failure; then
        exit "$status"
    fi

    delay=$((attempt * 2))
    printf 'go mod download: transient HTTP failure on attempt %s/%s; retrying in %ss\n' \
        "$attempt" "$max_attempts" "$delay" >&2
    sleep "$delay"
    attempt=$((attempt + 1))
done
