# Portable external execution adapters

Waza ships a portable adapter for external schedulers, queues and job systems.
It only translates. It does not schedule anything. An external work descriptor
becomes **exactly one** call to the existing public runner contract
([`RUNNER_CONTRACT.md`](RUNNER_CONTRACT.md)). That call's published reply then
maps to an adapter status and its returned manifest. Waza has no queue,
placement, priority, fleet, lease or retry logic. Those decisions stay with the
external scheduler.

Released schemas:

- [`adapter-work-descriptor-1.0`](../schemas/adapter-work-descriptor-1.0.schema.json)
- [`adapter-translation-1.0`](../schemas/adapter-translation-1.0.schema.json)
- [`adapter-result-1.0`](../schemas/adapter-result-1.0.schema.json)

```mermaid
flowchart LR
    S[External scheduler] -->|work descriptor| T[waza runner adapter translate]
    T -->|exactly one public call or a rejection| C{Public runner contract}
    C -->|runner submit / POST /api/v1/submissions| R[Published reply]
    C -->|runner checkpoint create / resume| R
    C -->|runner lineage / GET /api/v1/lineage| R
    R -->|status + returned manifest| S
```

## Descriptor

```json
{
  "kind": "waza.adapter-work-descriptor",
  "schema_version": "1.0",
  "work_id": "example-queue/item-0001",
  "operation": "submit",
  "request": { "...": "complete runner-request 1.0, forwarded byte-for-byte" }
}
```

| `operation` | Public call | HTTP route | Fields |
|-------------|-------------|------------|--------|
| `submit` | `runner submit` | `POST /api/v1/submissions` | `request`, optional `policy` |
| `checkpoint` | `runner checkpoint create` | `POST /api/v1/checkpoints` | `request`, optional `policy` |
| `resume` | `runner checkpoint resume` | `POST /api/v1/checkpoints/{checkpoint_sha256}/resume` | `request`, `checkpoint_sha256`, optional `policy` |
| `status` | `runner lineage --run --work` | `GET /api/v1/lineage?run=&work=` | `logical` only |

`request` and `policy` are copied as their original bytes. Nothing is
re-encoded, and no default is filled in. If you omit `policy`, it stays
omitted, and the public contract applies its own `distinct` rule. `work_id` is
an opaque correlation ID that is only echoed back. It never selects, derives or
deduplicates work.

### Rejected input (exit 6, never dispatched)

The adapter refuses input that it cannot translate without loss or guessing:

| Code | Cause |
|------|-------|
| `descriptor_field_unsupported` | Unknown fields such as `queue`, `priority`, `placement`, `retry` or `lease`. Translating them would silently drop scheduler intent. |
| `descriptor_ambiguous` | Fields that do not belong to the operation (for example `logical` with `submit`), duplicate keys, trailing data, or a negotiation-only request. |
| `descriptor_incomplete` | A field the operation requires is missing. |
| `descriptor_invalid` / `request_invalid` | Schema violations, including in the embedded runner request. |
| `descriptor_too_large` / `descriptor_unavailable` | The input is too large or cannot be read. |

## Commands

Run these examples from the repository root. The checked-in
`examples/runner/adapter/submit.json` uses the mock executor and does not permit
paid execution.

```bash
# Offline: no store, no engine, no call. Emits adapter-translation 1.0.
waza runner adapter translate < examples/runner/adapter/submit.json

# Create a private filesystem store directory before dispatch; it must exist.
mkdir -m700 ./store
# Exactly one public call. Emits adapter-result 1.0 with the returned manifest.
waza runner adapter dispatch --store ./store < examples/runner/adapter/submit.json

# Alternatives: an existing Azure container, or an already configured API server.
waza runner adapter dispatch --azure-container-url https://ACCOUNT.blob.core.windows.net/CONTAINER < examples/runner/adapter/submit.json
waza runner adapter dispatch --endpoint http://127.0.0.1:3000 < examples/runner/adapter/submit.json
```

The filesystem backend opens an existing directory; dispatch does not create
the store root. If reusing a store, keep its existing contents and verify its
access permissions instead of recreating it. `mkdir -m700` is a POSIX example;
on Windows, create the directory and restrict its ACL to the intended operator.
Azure dispatch requires existing credentials and an accessible container; HTTP
dispatch uses the server's store.

`dispatch` forwards the store flags verbatim to the public subcommand that this
same `waza` binary runs (or to `--waza PATH`). With `--endpoint`, it uses the
public HTTP route and reads the `X-Waza-Exit-Code` header. Combining
`--endpoint` with store flags or `--waza` is rejected.

## Status and returned manifest

| Adapter `status` | Public reply | Exit |
|------------------|--------------|------|
| `terminal` | `completed` or `reused` (submission or checkpoint result) | Public exit code |
| `observed` | Lineage observed | 0 |
| `operation_error` | Published `submission_error`, `checkpoint_error` or `operation_error` | Public exit code |
| `rejected` | Descriptor refused with no call made, or the public reply was `rejected` | 6 or public exit code |
| `contract_error` | Transport failure, an HTTP redirect (never followed), or a reply that does not match its published schema or exit code or contradicts itself (completion and reservation name different executions, or the submission and terminal exit codes differ) | 2 |

A `terminal` result carries `execution_id`, `logical`, `manifest_digest`,
`outcome` and `engine_calls`, plus the complete public reply under `result`. If
a terminal reply is missing any of these, the result is a `contract_error`
rather than a guess.

## Safe retry, resume and aggregation

Retries go through the public submission policy and are never automatic. The
adapter calls the contract once per descriptor.

- **Idempotent retry**: a scheduler that re-delivers the same work sends
  `policy: {"mode": "reuse", "source": {"execution_id", "manifest_digest"}}`.
  The reply is the same manifest with `engine_calls: 0`.
- **New attempt**: `policy: {"mode": "distinct", "parent": ...}` with a new
  `selection.attempt`. The new attempt shares the parent's `logical` identity.
- **Resume**: `operation: "checkpoint"` returns a `checkpoint_sha256`. A later
  `operation: "resume"` sends it with a request for a different attempt. A
  finalized checkpoint returns the original terminal with `engine_calls: 0`.
- **Aggregate**: `waza aggregate` reads the returned manifests independently.
  The adapter is not involved.

`cmd/waza/cmd_runner_adapter_test.go` runs this whole sequence through the
public CLI commands only.

## Container entrypoint

The [reference container](../examples/runner/container/Dockerfile) already has
`/waza` as its entrypoint, so any scheduler that can run a container with stdin
can use it:

```bash
# POSIX hosts: run as the non-root operator who owns the private 0700 store
# created above. The image's default UID 65532 cannot open that store.
if [ "$(id -u)" -eq 0 ]; then
  echo "run as a non-root operator" >&2
else
  docker run --rm -i --network=none --read-only \
    --user "$(id -u):$(id -g)" \
    --tmpfs /tmp:rw,noexec,nosuid,size=32m,mode=1777 \
    --mount type=bind,source="$PWD/store",target=/store \
    IMAGE runner adapter dispatch --store /store < examples/runner/adapter/submit.json
fi
```

The root filesystem stays read-only. The mock executor creates its temporary
workspace under `/tmp`, so the run needs the writable `--tmpfs /tmp` mount used
by `examples/runner/container/test.mjs`. Do not relax the store to `0777` or
change its owner to 65532 to make the default user work; if the container must
run as another UID, provision the store with private ownership or ACLs for
exactly that UID.

`examples/runner/container/test.mjs` runs `translate` and `dispatch` against the
built image, including a refused descriptor that carries a scheduler field.

## Provenance hook

`adapter-result.provenance.state` is one of `not_applicable` (no call made),
`not_configured` (the default), `verified`, `failed` or `unavailable`.
`dispatch` can run an operator-configured verifier without changing the public
runner contract:

```bash
waza runner adapter dispatch \
  --store ./store \
  --provenance-verifier ./verify-manifest \
  --provenance-verifier-arg=--offline \
  --provenance-verifier-arg=--public-key=trusted.pub \
  < examples/runner/adapter/submit.json
```

The verifier receives one JSON object on stdin with `manifest_digest` and the
verbatim `public_result`; it must write exactly one JSON object such as
`{"state":"verified"}` to stdout. Only `verified`, `failed`, and `unavailable`
are accepted. The adapter bounds execution to 30 seconds and the request and
response to 16 KiB, records the validated state, and never retries or changes
the runner outcome. It does not authenticate the verifier's assertion: the
operator must trust and configure the verifier executable and its key source.
Without a configured verifier, the result remains `not_configured`.

## Translation-only guarantee

`internal/runneradapter/architecture_test.go` fails the build if the adapter:

- imports orchestration, execution, storage, checkpoint, manifest or web
  packages
- starts goroutines
- imports `time`, `math/rand` or `os/signal`
- has more than one contract call site, or calls the contract inside a loop

## Lab

**External adapter dispatch** in the Lab **Runner contract** panel translates a
descriptor offline (`POST /api/v1/adapter/translate`). It shows the
diagnostics or the exact public call, dispatches that call once through the
public HTTP route, and shows the status and returned manifest. A translation
reply that violates its published schema shows an error and offers no dispatch.
