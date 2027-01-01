# Waza

A Go CLI for evaluating skills, prompts, agent workflows, and custom agents — author repository, CLI, and MCP scenarios, run graded trials, and inspect the evidence.

📖 **[Getting Started / Docs](https://microsoft.github.io/waza/)**

AI agents and coding tools can consume the documentation directly from the
generated [`llms.txt`](https://microsoft.github.io/waza/llms.txt) index or
[`llms-full.txt`](https://microsoft.github.io/waza/llms-full.txt) corpus. Both
are built from the same content as the website; see the
[AI agents guide](site/src/content/docs/guides/docs-assistant.mdx).

**Choose your path:** [Concepts and learning order](site/src/content/docs/concepts.mdx)
→ [offline harness Quick Start](site/src/content/docs/quick-start.mdx)
→ [authenticated workflow evaluation](site/src/content/docs/getting-started.mdx)
→ [CI regression gates](site/src/content/docs/guides/ci-cd.mdx).
Mock success checks the harness, not agent quality or live service safety.

**Version boundary (December 30, 2026):** the latest published standalone CLI is
`v0.43.0` ([release](https://github.com/microsoft/waza/releases/tag/v0.43.0)).
Scenario authoring, preflight, selected-file evidence,
assurance profiles, controlled release policies, recorded reliability, and the
opt-in dashboard Lab were introduced in `v0.39.0` and remain included.
Install the published binary or run `waza update`; a source build is optional.
Platform, explicit opt-in, evidence, and paid-call restrictions still apply. See the
[feature/platform matrix](site/src/content/docs/reference/releases.mdx#feature-availability).

**v0.42.5 corrects skill `compatibility` validation** in `waza check`: when
present, the field must be a string of 1-500 decoded, untrimmed Unicode code
points. Invalid values keep the existing advisory warning, not-ready state and
exit behavior. Read the
[v0.42.5 release notes](https://microsoft.github.io/waza/releases/v0-42-5/)
and [changelog](CHANGELOG.md#0425---2026-12-10).

**v0.42.4 restored provider-aware model defaults** for `waza adversarial`:
explicit `--model`, then project `defaults.model`, then hosted `auto`, while a
custom provider without a configured model remains unset. It also removes the
retired Sonnet 4 model ID from active examples and defaults, and changes
`waza dev --copilot` to `auto`. Read the
[v0.42.4 release notes](https://microsoft.github.io/waza/releases/v0-42-4/)
and [changelog](CHANGELOG.md#0424---2026-12-08).

**v0.42.3 added** Harbor export, import and `--engine harbor` interoperability,
an opt-in workspace capture precheck, and allowlisted observed model usage in
product telemetry. Fresh Copilot SDK defaults now use the `auto` routing alias,
with recovery hints for model-unavailable errors; it also fixes required-skill
discovery in parent skill directories, the `waza serve` health version, and
session-log and inline-script cleanup warnings. Read the
[v0.42.3 release notes](https://microsoft.github.io/waza/releases/v0-42-3/)
and [changelog](CHANGELOG.md#0423---2026-12-08).

**v0.42.2 added** unscored `partial_validations` for completed graders before an
operational grading error, observed-evidence OpenTelemetry trace timing and
usage events, trigger-probe failure and target-skill fixes, quieter tool-argument
warnings, Linux runtime-cleanup reporting, and adaptive responders restricted
to their three decision tools with `waza.responder.decision_calls` telemetry.
The #1123 responder mitigation was bounded and partial. Read the
[v0.42.2 release notes](https://microsoft.github.io/waza/releases/v0-42-2/)
and [changelog](CHANGELOG.md#0422---2026-12-02).

**v0.42.1 added** task-generation and scaffold fixes, corrected token-format
errors, scaffolded trigger reporting, release-pinned generated CI, and the
Copilot SDK v2 migration with its protocol-4 and optional billing-field
compatibility limits. Read the
[v0.42.1 release notes and migration limits](https://microsoft.github.io/waza/releases/v0-42-1/),
[changelog](CHANGELOG.md#0421---2026-11-30) and
[release reference](site/src/content/docs/reference/releases.mdx).
Publication of the standalone CLI does not publish the separately versioned
azd extension or update its registry; those remain independent release steps.

**v0.42.0 added** execution provenance, component inventories, post-run
telemetry, resource-budget and isolation contracts, portable external adapters,
and an operator assurance package. It also includes opt-out product usage
telemetry and evaluation fixes. Read the
[v0.42.0 release notes and migration limits](https://microsoft.github.io/waza/releases/v0-42-0/).
Native sandbox providers (#544/#545) are not included; local signing and host
capabilities retain explicit unavailable states.

Released in v0.41.0, the [logical execution-attempt embedding API](docs/EXECUTION_ATTEMPTS.md)
adds immutable reservations and explicit verified reuse without changing
`runner run`. The commands `runner submit` and `runner lineage`
record distinct, retry and reuse attempts and print ordered lineage with
derived [lifecycle state](docs/EXECUTION_LIFECYCLE.md) (cancellation, deadline,
orphan detection and advisory retry eligibility).
The v0.42.0 command `runner telemetry` derives correlated, payload-free
OpenTelemetry traces, metrics and logs from those documents and exports them as
OTLP/JSON files or to any OTLP/HTTP collector; see
[execution telemetry](docs/EXECUTION_TELEMETRY.md).
The [checkpoint embedding API](docs/EXECUTION_CHECKPOINTS.md) adds compatible
whole-unit recovery. The v0.41.0 CLI adds `runner checkpoint create`
and `runner checkpoint resume`, with protected HTTP create/resume operations.
The Lab can create/resume checkpoints and export protected results.
Ordered evaluation-level lineage and full platform acceptance remain pending.
For 1.0 results containing a report, the Lab reader re-encodes the report like
the native canonical writer; reports with evidence it cannot re-encode exactly
are labeled unverified claims.

**v0.41.0 adds** durable execution: logical attempts and lineage, checkpoints,
lifecycle and evidence states, standalone aggregation, and optimizer adapters.
Read [Waza v0.41.0: recover durable work, keep the evidence](https://microsoft.github.io/waza/releases/v0-41-0/)
for the release story, publication record and known limits.

**v0.40.0 added** bounded
runner/text execution, selected AgentV assertion conversion, task-level MCP
mocks, program-grader context, host lifecycle evidence, and Lab conversations.
Read [Waza v0.40.0: run exactly the work you declared](https://microsoft.github.io/waza/releases/v0-40-0/)
for the release story and known limits.
The [v0.40.1 hotfix release](https://microsoft.github.io/waza/releases/v0-40-1/)
aligns selected-task coverage, strict token exits, grouping, hooks, saved runs,
artifact paths, execution startup, and JavaScript grader input with their
documented contracts.
These additions are not in an installed v0.39.1 binary. The separately versioned
azd extension/registry and native runner image have independent publication and
acceptance gates; see the
[release scope and acceptance boundaries](site/src/content/docs/reference/releases.mdx#v0400-highlights-and-boundaries).
The exact-unit runner deadlines do not fix the legacy multi-trial timeout issue
[#865](https://github.com/microsoft/waza/issues/865). The later timeout/persistence
fix [#870](https://github.com/microsoft/waza/pull/870) is post-v0.40.0 source behavior,
not included in the published v0.40.0 artifacts.

**v0.41.0 adds** durable execution, recovery and aggregation, the optimizer
adapter contract, native question callbacks, and dashboard, capture, build and
CI improvements; see the [changelog](CHANGELOG.md#0410---2026-11-13) and
[release reference](site/src/content/docs/reference/releases.mdx).

## Installation

### Binary Install (recommended)

Download and install the latest pre-built binary with the Bash install script on macOS, Linux, or Windows Bash environments such as Git Bash, MSYS2, or Cygwin:

```bash
curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
```

The Bash script auto-detects the OS and architecture of the environment where Bash is running (linux/darwin/windows, amd64/arm64), downloads the latest standalone `waza` CLI release, verifies the checksum, and installs to `/usr/local/bin` (or `~/bin` if not writable).

For native Windows PowerShell:

```powershell
irm https://raw.githubusercontent.com/microsoft/waza/main/install.ps1 | iex
```

The PowerShell script downloads the latest standalone native Windows `waza` binary, verifies the checksum, and installs to an existing `waza.exe` location or `%LOCALAPPDATA%\Microsoft\Waza`. On Windows, piping the Bash command from PowerShell may invoke WSL and install the Linux binary inside WSL.

Or browse the [GitHub Releases](https://github.com/microsoft/waza/releases) page and choose the standalone waza binary assets for the version you want.

### Install from Source

The `v0.43.0` tag and current source both require Go 1.27.5+, Git LFS, Make,
Node.js 22.23.4+ on the 22.x line or Node.js 24+ (recommended), and npm 9.6.5+.
This shared development baseline also supports the docs site; the dashboard
alone supports Node.js 20.19+ on 20.x or 22.13+ on 22.x, or 24+. Engine
compatibility does not replace running the relevant checks. The source build
generates the dashboard assets before embedding them in the binary.

Note: due to the use of LFS artifacts you cannot install waza using `go install`. To install waza outside of a normal release, clone the repository:

```bash
git clone --branch v0.43.0 https://github.com/microsoft/waza.git
cd waza

# ensure git LFS-based artifacts are available (for embedded copilot binaries)
git lfs install
git lfs pull

make build VERSION=0.43.0
./waza <waza command line>
```

The `v0.43.0` tag carries `0.43.0` in `version.txt` and `extension.yaml`,
unlike the historical v0.40.1 tags. The historical `v0.41.0` tag resolves
to `d537bf00d4d442a1935ceba2fbc664b9ccb497b2`.
`make build` defaults to `VERSION=0.0.0-dev`, so pass `VERSION=0.43.0` explicitly
when building this tag. Official release builds inject the version from the
tag with linker flags. A locally stamped binary is not a verified release asset,
and does not prove extension registry synchronization.

Waza bundles the GitHub Copilot CLI used by the `copilot-sdk` executor and extracts it and its runtime assets to a versioned directory in the local user cache on first use (or under `COPILOT_HOME/cache` when set). Set `COPILOT_CLI_PATH` only when you need to force a specific Copilot CLI binary. Installation failures are reported without falling back to a CLI on `PATH`; set `COPILOT_CLI_INSTALL_VERBOSE=1` for installation diagnostics.

### Azure Developer CLI (azd) Extension

Waza is also available as an [azd extension](https://learn.microsoft.com/azure/developer/azure-developer-cli/extensions/overview):

```bash
# Add the waza extension registry
azd ext source add -n waza -t url -l https://raw.githubusercontent.com/microsoft/waza/main/registry.json

# Install the extension
azd ext install microsoft.azd.waza

# Verify it's working
azd waza --help
```

The extension has its own version and artifact history; a command prefix does
not establish parity with standalone main. Check `azd waza --version` and
`azd waza --help` before following examples. The registry currently lists
through `0.43.0`, matching the
[separately published v0.43.0 extension](https://github.com/microsoft/waza/releases/tag/azd-ext-microsoft-azd-waza_0.43.0).
The source URL above follows `main`.
The v0.43.0 registry entry was generated by [the Release run](https://github.com/microsoft/waza/actions/runs/52857882563).
The previous v0.42.9 registry entry was generated by [the Release run](https://github.com/microsoft/waza/actions/runs/50564258273).
The previous v0.42.8 registry entry was generated by [the Release run](https://github.com/microsoft/waza/actions/runs/50325332171).
The previous v0.42.5 registry update is tracked in [release-sync PR #1280](https://github.com/microsoft/waza/pull/1280).
The previous v0.42.4 registry update is tracked in
[release-sync PR #1262](https://github.com/microsoft/waza/pull/1262).
The previous v0.42.3 registry update is tracked in
[release-sync PR #1249](https://github.com/microsoft/waza/pull/1249).
The previous v0.42.2 registry update is tracked in
[release-sync PR #1172](https://github.com/microsoft/waza/pull/1172), the
v0.42.1 registry update in
[release-sync PR #1137](https://github.com/microsoft/waza/pull/1137), and the
v0.42.0 registry update in
[release-sync PR #1104](https://github.com/microsoft/waza/pull/1104).
The registry's six URLs and SHA-256 values match the published archives; this
does not prove execution on all platforms. Publication and registry
synchronization are separate gates; check the installed version.

The [v0.42.5 patch release](site/src/content/docs/releases/v0-42-5.mdx),
published December 10, 2026, records the `compatibility` validation fix, its
publication evidence and its compatibility boundary. The
[v0.42.5 repository blog post](docs/blog/v0.42.5-compatibility-validation.md)
explains the change. The
[v0.42.4 hotfix release](site/src/content/docs/releases/v0-42-4.mdx),
published December 8, 2026, records the retired-model removal, provider-aware
adversarial defaults and their compatibility boundaries. The
[repository blog post](docs/blog/v0.42.4-hotfix.md) explains the upgrade
behavior. The [v0.42.3 patch release](site/src/content/docs/releases/v0-42-3.mdx),
published December 8, 2026, records its publication evidence and the scope and
limits of its Harbor, workspace-capture precheck and `auto` model changes. The
[v0.42.2 patch release](site/src/content/docs/releases/v0-42-2.mdx),
published December 2, 2026, records its publication evidence and the bounded
#1123 responder result. The
[v0.42.1 hotfix](site/src/content/docs/releases/v0-42-1.mdx), published
November 30, 2026, addresses dogfood reports around task generation, explicit
scaffold destinations, token formats, trigger reports and generated CI. The
[v0.42.1 repository blog post](docs/blog/v0.42.1-hotfix.md) explains the upgrade
considerations, and the release article records the publication evidence.
For supported commands, for example:

```bash
azd waza init my-eval
azd waza run examples/code-explainer/eval.yaml -v
```

## Update Notifications

Waza automatically checks for new versions in the background. If an update is available, a notice appears after command output:

```
A newer version of waza is available: v0.24.0 → v0.28.0. Run: waza update
```

Run `waza update` to download and execute the official OS-specific installer after an explicit confirmation prompt. It uses the Bash installer on macOS/Linux and the PowerShell installer on native Windows. Use `waza update --yes` to skip the prompt in scripted environments. The check is non-blocking (never slows commands), cached for 24 hours, and can be disabled with `--no-update-check` or `WAZA_NO_UPDATE_CHECK=1`.

## Telemetry and privacy

Product usage telemetry is enabled by default in released Waza builds on
developer machines and is never collected in CI. It records which commands and
features are used, command and evaluation outcomes, bucketed durations and task
counts, allowlisted live SDK-observed model names and roles (actor, judge,
responder, or other), and basic version, OS, and architecture information.
Custom model identifiers are reduced to `other`; configured models alone do
not prove usage. Model events require collector schema 1.1 support before they
can appear in analytics; see the [ingestion handoff](docs/USAGE-TELEMETRY.md#model-usage-and-ingestion).
Events include a
random, resettable installation identifier; it is pseudonymous, not anonymous.

Telemetry never includes source code, prompts, model outputs, skill or file
names, paths, repository names, arguments, or raw error messages. Evaluation
results stay local and are not sent as product analytics. Events are retained
for 30 days.

To turn it off, use any one of: `WAZA_TELEMETRY_OPTOUT=1`, `DO_NOT_TRACK=1`,
`--no-telemetry`, `waza telemetry disable`, or this nested configuration in
`.waza.yaml`:

```yaml
telemetry:
  disabled: true
```

Turning off telemetry does not change any other Waza behavior. Run
`waza telemetry status` to see the current state. See
[docs/USAGE-TELEMETRY.md](docs/USAGE-TELEMETRY.md) for the closed event
contract and the
[Microsoft Privacy Statement](https://go.microsoft.com/fwlink/?LinkId=521839).

## Quick Start

`waza run` uses defaults if `.waza.yaml` is absent. If the file is invalid,
the command reports a setup problem and exits with code 2 before running the
evaluation. See the
[project configuration reference](https://microsoft.github.io/waza/reference/waza-yaml/)
to correct the reported problem.

For contributor regression gates and sanitized MCP, CLI, and repository
recorded-outcome examples, see the [compatibility corpus](docs/COMPATIBILITY.md)
and [example guide](examples/compatibility/README.md). Run `NO_COLOR=1 make test-compat`
to preserve existing workflows; recorded/mock outcomes are not evidence of live
agent quality.

### For New Users: Get Started in 5 Minutes

See **[Getting Started Guide](docs/GETTING-STARTED.md)** for a complete walkthrough:

```bash
# Initialize without the interactive skill prompt
waza init my-project --no-skill && cd my-project

# Create a new skill
waza new skill my-skill

# Define the skill in skills/my-skill/SKILL.md
# Write evaluation tasks in evals/my-skill/tasks/
# Add test fixtures in evals/my-skill/fixtures/

# Offline harness check (no model calls; not skill quality)
# Set config.executor: mock in evals/my-skill/eval.yaml first.
waza run my-skill

# Check skill readiness
waza check my-skill
```

Scaffolding is offline: it does not check model access or start an agent. From
v0.42.3, fresh project defaults use the Copilot SDK's `auto` routing alias;
eval scaffolds use the configured project default. v0.42.2 and earlier
scaffolded `claude-sonnet-4.6`. `auto` requests dynamic selection, not a fixed
model, entitlement, or a successful run. Existing explicit model settings are
preserved. For model discovery, recovery and reproducible comparisons, see
[`waza models`](#waza-models).

### Fixture Isolation

Each task uses a fresh copied workspace; original fixtures are not modified.
This is not host filesystem/network sandboxing. Final-file checks cannot prove
the absence of transient edits or external side effects.

### All Commands

For optional containerized execution, see the
[Harbor integration guide](https://microsoft.github.io/waza/guides/harbor/).

```bash
# Build
make build

# Run through optional Harbor (install: uv tool install harbor; Docker required)
# Windows/macOS: also pass --verifier-binary <static-Linux-waza-from-this-revision>
waza run eval.yaml --engine harbor --agent copilot-cli --model gpt-5.3-codex --sandbox docker --n-concurrent 2 -o results.json

# Initialize a project workspace
waza init [directory]

# Update waza to the latest release
waza update

# Inspect or change product usage telemetry (local-only)
waza telemetry status

# Create a new skill
waza new skill skill-name

# Create a new eval scaffold from an existing SKILL.md
waza new eval skill-name

# Create a workflow scenario without SKILL.md (real agent execution)
waza new eval inventory --scenario --template repository

# Generate a task YAML by recording a prompt run
waza new task from-prompt "Explain this code and suggest fixes" evals/code-explainer/tasks/recorded-task.yaml

# Check if a skill is ready for submission
waza check skills/my-skill

# Suggest an eval suite from SKILL.md
waza suggest skills/my-skill --dry-run
waza suggest skills/my-skill --apply

# Discover shared registry graders and add one to an eval
# (example.com/acme/fact is a placeholder: replace it with a published module's host/owner/repo)
waza registry search factual --kind grader
waza registry add example.com/acme/fact#factuality@v1.0.0 --eval eval.yaml --name factuality

# Verify eval coverage against SKILL.md requirements
waza spec verify skills/my-skill evals/my-skill/eval.yaml
waza spec verify skills/my-skill evals/my-skill/eval.yaml --fail --format github-actions

# Resolve remote grader refs and write waza.lock
waza get evals/my-skill/eval.yaml

# Challenge native file/output checks with evaluator-only references (offline)
waza assure eval.yaml --references labels.json

# Inspect its standalone JSON locally in the dashboard's Assurance view.
# Bundled authored-output examples remain unreviewed: expected exit 1/not assessed.
# Calibrated 1.1 claims require explicit inspector selection.
# Existing `assure --calibrate` remains unavailable and makes zero paid calls.
# Executable provenance observes on-disk path bytes, not the mapped image,
# running RAM or authenticity; unavailable provenance cannot pass.
# A separate `assure calibrate` command requires reviewed inputs and explicit
# --accept-paid-calls; it can incur provider usage and is never enabled by default.
# `waza assure preserved` replays current native graders over preserved
# snapshots offline (report 1.2); default dashboard readers do not admit 1.2.

# Note: 'generate' is available as an alias for 'new' (see below for new command)
# Note: Custom agents (.agent.md) are supported — see https://microsoft.github.io/waza/guides/custom-agents/

# Run evaluations (works with both skills and custom agents)
waza preflight examples/code-explainer/eval.yaml --context-dir examples/code-explainer/fixtures
waza run examples/code-explainer/eval.yaml --context-dir examples/code-explainer/fixtures -v

# Grade output from a previous `waza run --output results.json ...`
waza grade eval.yaml --results results.json

# Export a single-turn eval as a Harbor dataset (static Linux waza verifier)
waza export harbor eval.yaml --out ./harbor-tasks

# Import Harbor job rewards and supported ATIF evidence
waza results import harbor jobs/my-job --dataset ./harbor-tasks -o harbor-results.json

# Compare results across models
waza compare results-gpt4.json results-sonnet.json

# Optimize a skill or context candidate with held-out qualification (v0.41.0+)
waza optimize run eval.yaml --seed ./my-skill --optimization-tag train --qualification-tag holdout

# Capture snapshots during a run and inspect offline consistency
waza run eval.yaml --snapshot ./snapshots/
waza replay ./snapshots/my-task-run1.json

# Offline adversarial harness smoke (not skill safety)
waza adversarial --list-packs
waza adversarial --engine mock --packs prompt-injection,scope-bypass
# Real evaluation requires auth/model access and may incur usage.
# SKILL.md must declare name: my-skill; --skill is a name, not a path.
# Requires the skill-binding fix in v0.39.0 or later, not v0.38.10.
(
  cd skills/my-skill &&
  waza adversarial --engine copilot-sdk --packs prompt-injection --skill my-skill --model gpt-4o
)

# Check whether a schema artifact needs migration
waza migrate eval.yaml

# Generate eval coverage grid
waza coverage --format markdown

# Count tokens in skill files
waza tokens count skills/

# Compare skill token budgets vs main
waza tokens compare main --skills --threshold 10

# Suggest token optimizations
waza tokens suggest skills/
```

### Agent-assisted eval authoring

Point your coding agent at the [Writing Eval Specs guide](https://microsoft.github.io/waza/guides/eval-yaml/)
to create or update evals and guide eval-driven implementation. It provides the
canonical workflow, target-specific validation steps, and a reusable delegation prompt.

## Commands

Use `waza <command> --help` for supported flags and arguments. An unknown
subcommand or help topic exits nonzero, as do stray arguments to flag-only commands.

### `waza aggregate` (v0.41.0+)

Aggregate explicit completed public manifests from an existing local immutable
store without starting agents or requiring the original worker:

```bash
waza aggregate --store .waza-artifacts "$DIGEST" -o aggregate.json
waza aggregate --store .waza-artifacts --inputs inputs.json -o qualified.json
```

Input reference pairs, verified manifests and verified execution records are
separate populations. Repeated executions and compatible views are retained;
missing/conflicting inputs remain in emitted reports and exit nonzero.
Complete admission is not a passing task or execution attestation. Historical
usage is unavailable rather than a partial or cached subtotal. Lab's
**Runner** view's **Aggregate completed public manifests** panel exposes composition,
diagnostics and the exact JSON download.
See [worked examples](site/src/content/docs/guides/manifest-aggregation.mdx) and
[ordering, compatibility and migration](docs/MANIFEST_AGGREGATION.md).

### `waza artifact` (v0.41.0+)

Publish immutable artifact manifests without executing agents. The opt-in store
is separate from legacy mutable result files; content verification is not
execution attestation.

```bash
mkdir -m700 .waza-artifacts
waza artifact create manifest.json --store .waza-artifacts
waza artifact upload manifest.json terminal terminal.json --store .waza-artifacts
waza artifact finalize "$DIGEST" --store .waza-artifacts
waza artifact inspect "$DIGEST" --store .waza-artifacts
```

`DIGEST` is the canonical manifest digest returned by `create`; `terminal` must
be its declared logical artifact name. Azure uses `--azure-container-url` instead
of `--store`, with existing credentials and no automatic login. Lab can discover
stored declaration pointers and inspect current integrity. Unreadable publication
or an ambiguous finalization write reports `unknown`, not observed marker absence. See
[declaration, publication, recovery and migration](docs/IMMUTABLE_ARTIFACTS.md).

### `waza optimize` (v0.41.0+)

An optimizer adapter proposes skill or context candidates, and Waza evaluates
each one with the normal harness against a pinned suite. A candidate is
accepted only if it improves the optimization split and does not regress on a
held-out qualification split:

```bash
waza optimize capabilities
waza optimize run examples/optimizer/eval.yaml \
  --target context-overlay --seed examples/optimizer/seed \
  --optimization-tag optimization --qualification-tag qualification \
  --adapter fake --fake-script examples/optimizer/fake-script.json
```

The adapters are `fake` (offline), `command` (any executable using JSON on
stdin and stdout) and `copilot-reflect` (paid). Paid adapters and non-mock
executors require `--allow-paid-calls`. Spend is reported, never capped.
See [Optimizer Adapters](site/src/content/docs/guides/optimizer-adapters.mdx).

### `waza isolation preflight` (available in v0.42.0)

Probe the isolation boundaries a host declaration claims (filesystem,
environment/secrets, network, subprocesses, remote tools) by attempting each
violation, then match them against a request. Waza enforces nothing itself and
reports a boundary as restricted only when a probe proved it; the Copilot-native
sandbox (#544) is reported absent. The host provider can prove only off-host network
and remote-tool boundaries; filesystem, environment and subprocess restrictions
are reported unavailable. Exit 0 admitted, 1 rejected, 2 invalid input.

```bash
waza isolation preflight --request request.json --host host.json -o isolation.json
waza run eval.yaml --isolation-request request.json --isolation-host host.json --isolation-report isolation.json
```

`run` refuses to start (exit 2) when a requested boundary is unavailable. See
[Execution isolation](docs/EXECUTION_ISOLATION.md).

<span id="waza-interop-source-build-preview"></span>

### `waza interop` (v0.40.0)

Project one explicitly selected, pinned AgentV case-sensitive `contains`
assertion to a native grader, or export the same single-check native subset:

```bash
# From the repository root, using a binary built from this source.
adapter=agentv-68df6d2206cea61f721d0445b405efcb5e94aff0-contains-v1
waza interop import --adapter "$adapter" --test contains-check --assertion 1 \
  < internal/interop/testdata/agentv/suite.yaml > one-native-grader.yaml
waza interop export --adapter "$adapter" < one-native-grader.yaml
```

These are offline stdin/stdout conversions, **not whole-task or suite imports**.
Import explicitly diagnoses excluded task/provider/fixture/sibling semantics;
unsupported selected fields fail. No upstream scripts or model calls execute.
Only one case-sensitive substring check is supported; AgentEvals-spec, Harbor
and ASSERT formats are not supported. See the [pinned compatibility matrix,
runnable example and remaining #789 gaps](docs/INTEROPERABILITY.md).

<span id="waza-runner-source-build-preview"></span>

### `waza runner` (v0.40.0)

Negotiate, validate offline, then explicitly execute one captured inline text unit:

```bash
waza runner capabilities
waza runner negotiate < examples/runner/negotiation.json
waza runner validate < examples/runner/unit.json
waza runner run < examples/runner/unit.json
waza runner budgets   # v0.42.0: per-OS budget matrix
waza runner assurance build  # validate and print the versioned production-integration package
```

`waza runner assurance build` is an offline maintainer command run from a source
checkout. It validates `docs/PRODUCTION_INTEGRATION_ASSURANCE-1.0.json` against
the package schema, contract schemas, evidence files, and existing Lab guides;
`--format markdown` emits the generated site page. See the [operator and
maintainer guide](docs/PRODUCTION_INTEGRATION_ASSURANCE.md) and [production
integration assurance site page](https://microsoft.github.io/waza/guides/production-integration-assurance/).

The v0.42.0 CLI accepts optional request `budgets` (wall time, model
turns, tool calls, CPU, memory, disk, process count). Limits the host cannot
enforce are rejected before execution (exit 5, `unsupported_budget`); enforced
limits that are exceeded end the attempt (`budget_exceeded`), and the terminal
`budget` field reports measured usage. See [execution budgets](docs/EXECUTION_BUDGETS.md).

The v0.40.0 release implements `negotiation`, `exact-unit`, `inline.mock-text`,
`terminal-result` and opt-in `inline.copilot-text`.
In v0.40.0, only `runner run` starts an engine; each dispatch runs its selected task/trial/
attempt once, without discovery, cache or retries. Admitted receipts include
versioned [logical identities](site/src/content/docs/guides/runner-identities.mdx)
derived from the original captured input, not proof of execution or deduplication.
`runner run` writes one [terminal envelope](site/src/content/docs/guides/runner-terminal.mdx):
success 0, failed checks 1, infrastructure failure 2, cancellation 3, timeout 4,
unsupported capability/version 5, invalid input 6. Validation remains an offline
receipt, not execution evidence. An eval/task execution deadline still yields
timeout 4 when the outer request budget remains active; task timeouts override
the eval budget. These exact-unit controls do not fix the separate legacy
multi-trial timeout issue [#865](https://github.com/microsoft/waza/issues/865).
Copilot/text execution requires the new profile, an explicit
model and `allow_paid_execution: true`; all tools and skills are disabled.
The eval executor is `copilot-sdk`, while the terminal execution mode is `copilot`.
Paid native HTTP execution additionally requires a loopback peer,
`localhost`/loopback Host and same-origin browser requests; it is not exposed
for remote users or through trust-rewriting reverse proxies. Remote mock and
offline routes retain their existing behavior. Use local `waza runner run`
outside this HTTP boundary; request consent is not server-owner authorization.
For both profiles, eval metrics are validated, identity-bound metadata only:
success describes the selected attempt, not aggregate metrics, metric thresholds
or whole-evaluation success. The local compatibility adapter still rejects
nonempty metrics.
`examples/runner/copilot-unit.json` can be validated offline; running it may
incur charges on every dispatch. General native file/tool/skill workflows remain
unsupported. Existing
local commands and artifacts are unchanged. Captured tasks must explicitly
declare `inputs.prompt`: `prompt: ""` is valid, but missing `inputs` or
`inputs: {}` is rejected before runtime construction. See the
[runner contract, HTTP API, schemas and migration guide](site/src/content/docs/guides/runner-contract.mdx).
Maintainers can run the [offline production-process controls](docs/RUNNER_CONTRACT.md#offline-production-process-controls)
with a synthetic stdio peer; these do not call a provider or prove bundled-runtime
or container-image readiness.

For one explicit mock/text suite, `waza run custom-suite.yaml --runner-compat
--output local-results.json` routes through that same runner service while
retaining historical result JSON and local 0/1/2 exits. `waza runner adapt`
captures compatible sources offline as runner request JSON. Unsupported mappings
are hard errors; remove `--runner-compat` to retain ordinary local workflows.
The task entry must be eval-relative, and successful adaptation passes shared
offline admission within the complete 4 MiB emitted-byte limit.
See the [compatibility table and before/after examples](site/src/content/docs/guides/runner-compatibility.mdx).

**Checkpoint commands (released in v0.41.0):** `waza runner checkpoint create --store
.waza-artifacts < submission.json` publishes whole-unit checkpoints;
`waza runner checkpoint resume CHECKPOINT_SHA256 --store .waza-artifacts <
submission.json` admits compatible recovery. `waza runner checkpoint availability
CHECKPOINT_SHA256` checks the same inputs read-only first and explains why a
checkpoint cannot be resumed. These commands require a clean
VCS-stamped CLI and a captured submission wrapper, not a bare runner request.
Ordinary results remain strict schema `1.0`; sanitized pre-store and store-close
operational failures use schema `1.1`, status `operation_error`, exit code `2`,
and an allowlisted `error_code`. Close failures retain the capture-approved
submission, source and checkpoint references when their linkage is valid,
without changing the submission's own status or exit. An admitted source that
cannot be linked to the retained submission is marked `source_withheld: true`.
Raw causes remain operator-only.
Consumers must keep these levels separate: a store-close failure can have
top-level exit `2` while the preserved completed or reused submission still has
nested exit `0`.
See the [checkpoint workflow and limits](site/src/content/docs/guides/immutable-artifacts.mdx#checkpoint-public-source-preview).

**External execution adapters (available in v0.42.0):** `waza runner adapter
translate < descriptor.json` translates one external work descriptor offline
into exactly one public runner call, and `waza runner adapter dispatch --store
.waza-artifacts < descriptor.json` (or `--endpoint URL`) performs that call once
and returns the mapped status and manifest digest. Scheduler fields such as
queue, priority or placement are rejected (exit 6) rather than dropped; Waza
stays translation-only. An optional `--provenance-verifier PATH` runs a
configured verifier after a terminal response; the adapter records its state
but does not authenticate its assertion or change the execution outcome. See
[portable external execution adapters](site/src/content/docs/guides/runner-adapters.mdx).

**Release qualification (available in v0.42.0):** the manual `Release
Qualification` workflow accepts the exact current `main` commit or, after
`main` moves on, the newest release-metadata commit while `main` still carries
its version, dispatched from a pinned `release-candidate/vX.Y.Z` branch (see
[candidate qualification](docs/RELEASE.md#candidate-qualification-without-publication)).
It uploads evidence and an assurance package to that workflow run. It creates no
version tag, GitHub Release, or public registry image. The tag release path
reuses the same validation, binary/image build, attestations, offline
verification, and evidence packaging before publication. Only the tag-release
path publishes a versioned runner image and inventory to GHCR.

**Provenance commands (available in v0.42.0):** `waza runner provenance
generate` writes a signed in-toto/DSSE bundle binding the canonical request,
runner image digest, Waza version, runner API, policy, runtime/model, artifact
chain and terminal outcome; `waza runner provenance verify --bundle DIR
--public-key KEY.pem` checks it offline (exit 0 verified, 1 failed).
`waza runner provenance keygen` creates a local Ed25519 key (unchanged default).
Opt-in `--signer sigstore-keyless` uses GitHub Actions OIDC and public-good
Fulcio/Rekor; **both generation and offline verification require an independently
approved `--trusted-root`**, and verification also requires an exact issuer
and workflow identity policy. The guide includes permissions, root acquisition,
egress, privacy and a complete workflow example. Signing is not automatic or a
release requirement; Lab/API verification remains local-key only. Managed-KMS
signing remains unavailable (exit 5). See
[execution provenance](docs/EXECUTION_PROVENANCE.md).

**Component inventory commands (available in v0.42.0):** `waza runner
inventory generate` writes a CycloneDX inventory bound to a runner image or
plugin sha256 digest; `waza runner inventory verify --inventory FILE
--image-digest sha256:<hex>` (or `--plugin FILE`) checks offline that it
describes exactly what you consumed (exit 0 verified, 1 failed). Tag-released reference images publish a signed inventory attestation. Provenance
bundles bind the inventory with `--bind component-inventory=PATH` and
`verify --require-inventory`. See
[component inventories](docs/COMPONENT_INVENTORY.md).

The [local container reference](site/src/content/docs/guides/runner-container.mdx)
keeps the default scratch image mock-only and provides an explicit
`native-reference` target for the exact-unit native Copilot text profile. The
native target includes the glibc runtime dependencies and is exercised against
an isolated synthetic provider with no external network or paid requests; this
is execution evidence, not provider/model-quality evidence. Local image IDs
are not registry pins. Native Linux AMD64 acceptance and the pinned public-image
gate have separate recorded evidence under #762. Publication and public-image acceptance are
separate gates: a publisher run alone does not establish anonymous availability,
signed provenance or caller acceptance. The
[published image record](site/src/content/docs/guides/runner-container.mdx#published-image-and-acceptance-evidence)
identifies the immutable digest, source and declared Linux AMD64 platform;
publisher attempt 1 and the anonymous-digest verifier succeeded. Acceptance is
limited to that Linux AMD64 image's mock and bundled-native synthetic-provider
production controls, not live-provider reliability. Independent infrastructure-owner
review was waived for this one publication, not performed. See the
[container guide's acceptance procedure](site/src/content/docs/guides/runner-container.mdx#verify-an-authorized-public-digest).

### `waza preflight <eval.yaml>`

Inspect eval setup **offline and agent-free** before execution:

```bash
waza preflight eval.yaml
waza preflight eval.yaml --format json > preflight.json
waza preflight eval.yaml --strict
waza preflight --workspace
waza preflight --workspace --evals-dir evals --eval-file eval.yaml
```

Checks schemas, discovered task IDs, local resources/instructions, grader
configuration and locks/cache, mock matchers, descriptive requirement references,
and static executor capabilities. It does not initialize an engine, execute
graders/hooks, launch subprocesses or mock/live servers, fetch dependencies, or
contact services (including update checks). Credentials and external resulting
state remain unresolved.
For `inputs.repos`, `repository.revision` remains unresolved: preflight neither
resolves nor inspects the selected Git revision and neither materializes nor
inspects its worktree, even when `workspace_capture_precheck` is enabled. That
opt-in is a separate execution-time check.
When enabled, `workspace.capture_precheck` is also reported as unresolved by
preflight and follows its normal warning/`--strict` exit policy.
`--workspace` discovers each skill and resolves its evaluation using the
project's configured paths, native layout conventions, and filename precedence.
It also inspects target-free evaluations, such as scenarios, stored directly
in the evaluations directory or one of its immediate subdirectories.
Relative configured paths resolve from the project configuration directory;
`--skills-dir`, `--evals-dir`, and `--eval-file` override the corresponding
settings in workspace mode. `--skills-dir` also selects the root used to inspect
required skills when discovery is enabled and no eval-level directories are
specified; it does not change the configuration used by a later `waza run`.
If neither skills nor evals are discovered, workspace preflight exits 2 with
`workspace.empty` and the discovery root. JSON mode writes an empty report
array to stdout and the structured diagnostic to stderr. A discovered skill
without an eval retains the empty-report success behavior.
Implicit `.github/skills` discovery starts at the invocation directory, not
the configuration root. When a nested invocation would miss a skill candidate
in the configuration root's `.github/skills`, preflight exits 2 and names that
root; run from the project root or preflight an explicit eval. Empty directories
and unrelated resources do not trigger this error.
Workspace preflight exits 2 for unavailable symlinks encountered during
discovery rather than reporting an empty inventory. Configured eval filenames
take precedence over `eval.yaml`; an unselected dangling fallback is ignored,
including in child suites. Native workspace discovery
does not follow symlinked skill-scan roots or skill directories; preflight
reports those unsupported paths. Resolvable resource links without discoverable
skills and resolvable eval symlinks remain supported. On a discovery error,
reports for independently discovered evaluations still appear on stdout; the
error appears on stderr.
During workspace discovery, linked-directory probes inspect definition
metadata without reading it. On supported Unix hosts, Waza requests a
nonblocking open and checks the opened definition is regular. Windows and
other hosts cannot guarantee a nonblocking open if a path is replaced
concurrently. These checks do not authenticate paths, guarantee stable
content, or protect later skill loads.
Eager schema matchers are guarded before decoding; external schema prerequisites
remain unresolved and leave the affected inventory incomplete.
This also covers grader schema files and MCP tool input schemas encountered
during later inspection. CSV containment accepts filesystem/volume-root eval
directories. File-backed resource paths containing `..` anywhere in a cleaned
segment are diagnosed as runtime-rejected; inline content retains its existing
path behavior, except that workspace-root destinations (`.` or paths cleaned to
`.`) are invalid for resource/instruction and file/diff checks. Contained absolute
CSV paths retain their actual source in task plans and diagnostics.

`verified` means a static check, **not a satisfied requirement or proven
enforcement**. Invalid configuration exits 1; unresolved/unsupported prerequisites
warn and exit 0 unless `--strict` selects exit 1. Existing `run`, `grade`, `check`,
and `gate` behavior is unchanged. The independently versioned `waza.preflight`
report is not evaluation results and is excluded from results/dashboard discovery.
The human summary shows `Executor: unavailable` when the reported executor is
blank; the JSON `executor` field is unchanged.
Ref-only eval graders with a missing pinned cache stay unresolved: their effective
name is supplied by the preset/fallback after expansion. Known explicit duplicate
names remain invalid. Task/checkpoint graders still require inline declarations.

Optional task `requirements` link stable task-local IDs and
`outcome|boundary|recovery|quality` categories to existing eval/task/checkpoint
graders; empty checks mean uncovered. Metadata is descriptive in v1 and never
creates assertions or forces a tool sequence. This command requires a build
containing #660; earlier v1 readers can ignore metadata, so minimum-version notes
are not hard enforcement. See the [offline preflight guide](https://microsoft.github.io/waza/guides/preflight/)
for reference shapes, path bases, and offline limitations.

### `waza update`

Update waza to the latest release by running the official OS-specific installer after confirmation.

| Flag | Description |
|------|-------------|
| `--yes`, `-y` | Skip the confirmation prompt |

**Example:**
```bash
waza update
waza update --yes
```

### `waza telemetry`

Manage product usage telemetry. All subcommands are local-only and never collected.

| Subcommand | Description |
|------------|-------------|
| `status` | Show whether collection is active and why |
| `disable` | Persistently disable collection and delete the installation ID |
| `enable` | Remove a persistent disable; opt-outs still win |
| `reset-id` | Delete the installation ID |

The global `--no-telemetry` flag disables collection for one invocation and its
child processes.

### `waza init [directory]`

Initialize a waza project workspace with separated `skills/` and `evals/` directories. Idempotent — creates only missing files.

When generating a workflow, existing `.waza.yaml` skill and eval paths take
precedence over discovery; symlinks in those paths must be relative and stay
inside the project. A symlinked skills root, including an in-project relative
link, causes generated CI preflight to exit 2; use a regular directory.
On Windows,
macOS, and Linux, project and missing-eval
scaffold writes use a rooted handle to reject symlink escapes; filesystem mounts
and the separate `new skill` flow are not constrained by this. A failed scaffold
can leave partial output. In-project eval roots get a `.gitkeep` even when
populated; commit it (unignore or force-add it if necessary) unless another
tracked file preserves the directory.

| Flag | Description |
|------|-------------|
| `--no-skill` | Skip the first-skill creation prompt |

Creates:
- `skills/` — Skill definitions directory
- `evals/` — Evaluation suites directory
- `.github/workflows/eval.yml` — CI/CD pipeline for offline preflight on PRs
- `.gitignore` — Waza-specific exclusions
- `README.md` — Getting started guide for your project

Before enabling generated live CI, review the
[credential and artifact warning](https://microsoft.github.io/waza/guides/ci-cd/):
eval code inherits the Copilot credential, and uploaded results are not
secret-redacted. Create and verify the protected `waza-agent` environment before
adding its secret; the workflow's ref condition does not configure that protection.

**Example:**
```bash
waza init my-project
# Optionally creates first skill interactively

waza init my-project --no-skill
# Skip skill creation prompt
```

### `waza new skill <skill-name>`

Create a new skill with scaffolded structure and evaluation suite. Detects workspace context and adapts output. In interactive mode, the wizard collects spec-aligned metadata: name, description, trigger phrases, and anti-trigger phrases. New skill names must be at most 64 characters of lowercase letters, digits, and single hyphens, with no leading or trailing hyphen; existing skills with a `SKILL.md` keep their names.

| Flag | Short | Description |
|------|-------|-------------|
| `--template` | `-t` | Template pack (coming soon) |

**Modes:**

*Project mode* (detects `skills/` directory):
```
project/
├── skills/{skill-name}/SKILL.md
└── evals/{skill-name}/
    ├── eval.yaml                 # or files.evalFile
    ├── tasks/*.yaml              # or files.taskGlob / files.taskFileSuffix
    └── fixtures/
```

*APM-managed skills* are detected from their compiled output without symlinks:
```
project/
├── skills/{skill-name}/apm.yml
├── skills/{skill-name}/.apm/skills/{skill-name}/SKILL.md
└── skills/{skill-name}/eval.yaml
```

When both `skills/{skill-name}/SKILL.md` and the APM compiled
`.apm/skills/{skill-name}/SKILL.md` exist for the same skill, the top-level
`SKILL.md` takes precedence.

*Standalone mode* (no `skills/` detected):
```
{skill-name}/
├── SKILL.md
├── evals/
│   ├── eval.yaml                 # or files.evalFile
│   ├── tasks/*.yaml              # or files.taskGlob / files.taskFileSuffix
│   └── fixtures/
├── .github/workflows/eval.yml
├── .gitignore
└── README.md
```

**Example:**
```bash
# In project mode (explained Modes section, above): creates skills/code-explainer/SKILL.md + evals/code-explainer/
waza new skill code-explainer

# In standalone mode (explained Modes section, above): creates code-explainer/ self-contained directory
waza new skill code-explainer
```

### `waza new eval <skill-name>`

Scaffold an eval suite from an existing `SKILL.md` (reads frontmatter trigger hints from `USE FOR` and `DO NOT USE FOR`).

For a workflow with no target skill, use `waza new eval <name> --scenario`.
`--template repository|cli|mcp` selects sanitized repository, installed Git CLI,
or harness-only mocked MCP examples. These templates explicitly use the real
`copilot-sdk` executor; setting `config.executor: mock` checks the harness only,
not agent quality. Running with the real executor may incur model charges.
See [scenario examples](examples/scenarios/README.md).
Scenario task files retain `tasks/` when it matches `files.taskGlob`, including
wildcard-directory globs; otherwise they use a matching literal directory.
Incompatible or unsafe configurations fail before writing. The task glob must
select only generated task files, not evals, fixtures or metadata. For example,
`fixtures/*.yaml` works, while `fixtures/*` also selects `.gitkeep` and is rejected.
Eval and scenario scaffolding reject symlinked parent directories in the selected
output path, including the scaffold root and generated task/fixture parents.
Use a physical output path instead. Relative paths start at the retained working
directory; absolute paths are admitted from their filesystem root. Only the
literal macOS `/var` and `/tmp` aliases are accepted after verifying their
expected `/private` targets. Writes retain admitted directories and cannot be
redirected by subsequently replacing their path entries; moving an admitted
directory can move its outputs. This is not a whole-scaffold transaction or a
filesystem sandbox.
The repository template has three existing file graders: report outcome,
absence of `private.txt`, and byte-exact final preservation of `inventory.txt`.
The CLI/MCP templates retain two graders. Preservation checks final workspace
bytes, not transient writes or filesystem isolation.
Repository scaffolds include a fixture-scoped `.gitattributes` to preserve
inventory LF bytes through Git checkout; a safe root-level rule is used if the
task glob selects local metadata. If both locations collide or select an extra
task, generation fails before writing; narrow the task-directory glob or use a
different eval filename. Existing suites require regeneration to adopt this
policy.
`waza migrate` validates supported scenario evals without rewriting them,
including custom `.yaml`/`.yml` filenames such as `evals/inventory/suite.yml`.
Legacy YAML filename rules and JSON-results recognition remain unchanged.
In YAML and JSON, a present `scenario` key must contain a nonblank string and
requires exact eval schema `2.0`. Null, booleans, numbers, arrays and objects
are invalid; omit the key entirely to keep legacy eval semantics.

Creates:
- `evals/<skill-name>/<files.evalFile>`
- `evals/<skill-name>/tasks/positive-trigger-1<files.taskFileSuffix>`
- `evals/<skill-name>/tasks/positive-trigger-2<files.taskFileSuffix>`
- `evals/<skill-name>/tasks/negative-trigger-1<files.taskFileSuffix>`

| Flag | Description |
|------|-------------|
| `--output <path>` | Custom path for the eval file (tasks are generated under sibling `tasks/`) |
| `--scenario` | Create a workflow suite without reading or creating `SKILL.md` |
| `--template <kind>` | `repository` (default), `cli`, or `mcp`; requires `--scenario` |

Generated eval and task filenames are configurable in `.waza.yaml`:

```yaml
files:
  evalFile: waza-eval.yaml
  taskGlob: tasks/*.waza-task.yaml
  taskFileSuffix: .waza-task.yaml
```

**Example:**
```bash
# Default output location
waza new eval code-explainer

# Custom eval path
waza new eval code-explainer --output evals/custom-code-explainer/eval.yaml
```

### `waza new task from-prompt <prompt> <task-path>`

Run a prompt through Copilot and generate a task YAML with inferred validators based on observed behavior (a non-blank response, tool usage, and invoked skills). Generated `tool_constraint` validators normalize recorded paths inside the temporary recording workspace to relative `path_pattern` regexes that match whole path components with portable `[/\\]` separators, and omit `path_pattern` when a tool targets the workspace root. The generated `check-response` `text` validator does not copy the recorded answer; its `regex_match` requires a non-blank response, so a reworded but equivalent rerun passes. Add `contains` phrases or a `prompt` grader to assert the answer's content.

| Flag | Description |
|------|-------------|
| `--model <name>` | Copilot model to run for recording (default: `claude-sonnet-4.5`) |
| `--testname <name>` | Test name and ID written into the generated task (default: `auto-generated-test`) |
| `--tags <a,b,...>` | Comma-separated tags to attach to the generated task |
| `--timeout <duration>` | Max time for prompt execution (default: `5m`) |
| `--overwrite` | Overwrite the output task file if it already exists |
| `--root <dir>` | Root directory used for skill discovery (default: `.`). `.waza.yaml` is still located from the working directory, and its configured skill paths stay relative to that file. |

**Example:**
```bash
# Record a prompt and generate a reusable task YAML
waza new task from-prompt "Refactor this function for readability" evals/code-explainer/tasks/refactor-readability.yaml

# Add metadata and overwrite an existing file
waza new task from-prompt "Explain this diff and risks" evals/code-explainer/tasks/diff-analysis.yaml \
  --testname diff-analysis \
  --tags recorded,regression \
  --overwrite
```

### `waza run <eval.yaml>`

Run an evaluation benchmark from a spec file.

| Flag | Short | Description |
|------|-------|-------------|
| `--context-dir <dir>` | | Fixture directory (default: `./fixtures` relative to spec) |
| `--workspace-root <dir>` | | Parent directory for private task workspaces. Relative paths resolve from the caller's current directory. `WAZA_WORKSPACE_ROOT` supplies the default when the flag is omitted; an explicit empty flag uses the OS temp directory. |
| `--engine <name>` | | Override executor: `copilot-sdk`, `mock`, or `harbor` |
| `--output <file>` | `-o` | Save results to JSON (missing parent directories are created) |
| `--output-dir <dir>` | | Directory for structured output; each run creates a UTC-timestamped subdirectory of `<dir>`. Mutually exclusive with `--output`. |
| `--verbose` | `-v` | Detailed progress output |
| `--transcript-dir <dir>` | | Save per-task transcript JSON files; with several trials, each trial's events, output, validations and session are under `trials` |
| `--task <glob>` | | Filter tasks by name/ID pattern (repeatable) |
| `--parallel` | | Run tasks concurrently |
| `--workers <n>` | | Concurrent workers (default: auto, requires `--parallel`) |
| `--trials <n>` | | Run each task `n` times to detect flakiness (omit to use `config.trials_per_task`; if provided, `n` must be >= 1) |
| `--interpret` | | Print optional plain-language interpretation, including per-trial scoped requirement observations/evidence when present; legacy no-metadata text remains unchanged. |
| `--format <fmt>` | | Output format: `default` or `github-comment` (default: `default`) |
| `--cache` | | Enable result caching to speed up repeated runs |
| `--no-cache` | | Explicitly disable result caching |
| `--cache-dir <dir>` | | Cache directory (default: `.waza-cache`) |
| `--reporter <spec>` | | Output reporters: `json` (default), `junit:<path>` (repeatable; missing parent directories are created) |
| `--baseline` | | A/B testing mode — runs each task twice (without skill = baseline, with skill = normal) and computes improvement scores. With `--trials N`, run N of each arm is paired into `skill_impact.trials` with descriptive win/tie/loss and score-delta summaries plus actor-session efficiency deltas (tokens, AI credits, duration, tool calls) ([details](https://microsoft.github.io/waza/reference/cli/#repeated-baseline-trials)) |
| `--discover` | | Auto skill discovery — walks directory tree for SKILL.md + eval.yaml (root/tests/evals) |
| `--strict` | | Fail if any SKILL.md lacks eval coverage (use with `--discover`) |
| `--suggest` | | Generate a Copilot suggestion report based on test outcomes (`mock` engine emits a deterministic fake report) |
| `--tags <patterns>` | | Filter tasks by tags, using glob patterns (repeatable) |
| `--model <name>` | | Override model (repeatable for multi-model comparison) |
| `--recommend` | | Generate heuristic recommendation after multi-model run; its score and consistency components use the [weighted score](site/src/content/docs/guides/graders.mdx#which-score-each-output-shows) |
| `--judge-model <model>` | | Default model for prompt graders; explicit grader models take precedence |
| `--session-log` | | Enable session event logging (NDJSON); write or close failures warn on stderr without changing the run's exit status |
| `--session-dir <dir>` | | Directory for session log files (default: current directory) |
| `--no-summary` | | Skip writing combined summary.json for multi-skill runs |
| `--update-snapshots` | | Update or create diff grader snapshot files to match current output |
| `--skip-graders` | | Skip grading (execution only); grade later with `waza grade` |
| `--keep-workspace` | | Preserve temp workspaces after execution for debugging |
| `--auto-file-issue` | | Auto-file or update a GitHub issue for failing runs (requires `gh` and `GITHUB_REPOSITORY`) |
| `--otel-exporter` | | Export OpenTelemetry traces using `otlp`, `stdout`, or `file`. Off by default; observed tool spans and explicitly scoped usage/untimed observation events are distinct. See [OpenTelemetry Tracing](https://microsoft.github.io/waza/guides/otel/). |
| `--otel-endpoint` | | OTLP endpoint (host:port or URL); only used with `--otel-exporter=otlp` |
| `--otel-headers` | | Comma-separated `key=value` OTLP headers (e.g. for auth) |
| `--otel-file` | | File path for span JSON when `--otel-exporter=file` |
| `--otel-include-payloads` | | Include prompt, completion, and tool payloads under `waza.*` trace keys (default: redacted to `sha256`+length). See the [trace query migration](https://microsoft.github.io/waza/guides/otel/#migrate-existing-trace-queries). |
| `--snapshot <dir>` | | Capture redacted per-trial observations and portable evidence for [`waza replay`](#waza-replay-snapshotjson); not a complete workspace. |
| `--snapshot-file <path>` | | Repeatable reviewed agent-visible UTF-8 regular-file allow-list; requires `--snapshot`. Linux/macOS only. |
| `--snapshot-evaluator-only <path>` | | Repeatable evaluator-only file/directory exclusions; requires `--snapshot` and `--snapshot-file`. Metadata inventory capped at 256 inspections/depth 32 before selected content. Never select credentials or evaluator-only files. |
| `--snapshot-max-file-bytes <n>` | | Positive per-file capture limit (default: 1048576 bytes / 1 MiB). |
| `--snapshot-max-total-bytes <n>` | | Positive aggregate capture limit (default: 10485760 bytes / 10 MiB). |
| `--snapshot-env-allow <patterns>` | | Allow-list of env var name patterns embedded in snapshots (default-deny; supports `WAZA_*` wildcards). |
| `--redact <path>` | | YAML redaction policy applied to snapshot output (replaces defaults unless `extend: true`). |

`--workspace-root` selects only the parent directory. Waza still creates and owns a fresh private child such as `waza-*` for each task, and never removes the parent. Keep it outside fixture directories and active skill or agent discovery directories; when skills are enabled, it must also stay outside the current working directory. This flag is not supported with `--runner-compat` or the Harbor engine.

**Result Caching**

SDK runs may incur charges, including when a task is not cacheable.
Enable caching with `--cache` to store eligible task results and reuse them on repeated runs:

```bash
# Eligible tasks can be cached on the first run
waza run eval.yaml --cache

# Unchanged eligible tasks can reuse the cached results
waza run eval.yaml --cache

# Clear the cache when needed
waza cache clear
```

Cached results are automatically invalidated when:
- Spec configuration changes (model, timeout, graders, etc.)
- Task definitions change
- Fixture files change

For `copilot-sdk`, tasks using a dynamic actor or responder model such as
`auto` bypass both cache reads and writes. Concrete pins remain eligible
subject to the other cache rules; pinning does not make model output
deterministic. A mock task can still be cached with `model: auto`. Scenario
evals `2.0` separately bypass result caching. Caching is also disabled for
non-deterministic graders (`behavior`, `prompt`).

### `waza get [eval.yaml | ref]`

Resolve remote grader refs and write `waza.lock`. When passed an eval file, `waza get` resolves every `graders[].ref`, downloads module contents into `~/.waza/cache/{host}/{org}/{repo}/{sha}/`, and pins each ref to a commit SHA and `sha256:` content digest. `waza run` requires a valid lock and cache entry for remote refs; it does not silently resolve unlocked refs during a run.

```bash
waza get eval.yaml
waza get example.com/acme/fact#factuality@v1.0.0
```

`example.com/acme/fact` is a placeholder used throughout these docs; replace it with the `host/owner/repo` of a published module that contains a `waza.registry.yaml`. If git reports that the repository does not exist, Waza fails with `registry module <host/owner/repo> was not found at <url>` and suggests `git ls-remote <url>` to check the ref and your access.

**Exit Codes**

The `run` command uses exit codes to enable CI/CD integration:

| Exit Code | Condition | Description |
|-----------|-----------|-------------|
| `0` | Success | All tests passed |
| `1` | Test failure | One or more tests failed validation |
| `2` | Configuration or runtime error | Invalid spec, missing files, or operational execution/grader error |

An operational trial error makes its task `error` and increments
`summary.errors`, even if another trial passed or failed. Completed negative
judgments remain `failed` and use exit `1`. Requested completed result artifacts
are saved before runtime exit `2`, which also takes precedence in baseline and
multi-model/multi-skill runs. See the [trial status matrix](docs/COMPATIBILITY.md#operational-trial-errors)
for skipped trials, retries, cache reuse, and regrading.

Example CI usage:

```bash
# Fail the build if any tests fail
waza run eval.yaml || exit $?

# Capture specific exit codes
waza run eval.yaml
EXIT_CODE=$?
if [ $EXIT_CODE -eq 1 ]; then
  echo "Tests failed - check results"
elif [ $EXIT_CODE -eq 2 ]; then
  echo "Configuration error"
fi

# Post results as PR comment (GitHub Actions)
waza run eval.yaml --format github-comment > comment.md
gh pr comment $PR_NUMBER --body-file comment.md

# Completed grading failures also write JUnit XML and retain a nonzero exit status.
# Generate JUnit XML for CI test reporting
waza run eval.yaml --reporter junit:results.xml

# Both JSON output and JUnit XML
waza run eval.yaml -o results.json --reporter junit:results.xml

# One fixed JUnit path aggregates every selected skill/model outcome.
rm -f results.xml
waza run --discover ./skills \
  --model model-a --model model-b \
  --reporter junit:results.xml
```

For CI, `junit:<path>` is a write-once invocation aggregate: one suite per
finalized eval/model outcome and root counters summed from those suites. A
completed grading failure or partial execution abort keeps finalized suites and
the command's nonzero exit status; unstarted selections are not fabricated.
Use a clean workspace (or remove the old report) before running, upload the
fresh report with the CI vendor's failure-safe policy, and fail the job from
the Waza exit code.

Testcase names are stable authored identities rather than display labels:
`eval=<escaped-eval>;skill=<escaped-skill>;[model=<escaped-model>;]task=<escaped-task-id>`.
Escaping uses `net/url.QueryEscape`. Multi-model runs include the model segment
based on the requested model list, including partial runs. Scenario classnames
use the eval name; legacy outcomes without either use `waza`. Duplicate/empty
task IDs and duplicate eval/skill/model suites receive deterministic
`;occurrence=N` / `;suite=N` suffixes and an actionable warning. Keep authored
IDs unique because filtering or reordering cannot promise identical fallback
history. This identity migration, introduced in v0.42.6, intentionally resets CI baselines
once, including scenario classname history.

Use `waza new` to scaffold skills and evaluations; there is no `waza generate`
alias. `waza new skill --output-dir` selects an explicit scaffold destination.

### `waza compare <file1> <file2> [files...]`

Compare results from multiple evaluation runs side by side — per-task score deltas, pass rate differences, and aggregate statistics.

| Flag | Short | Description |
|------|-------|-------------|
| `--format <fmt>` | `-f` | Output format: `table` or `json` (default: `table`) |
| `--release-policy <file>` | | Explicit fixed-design policy assessment; requires `--collection-dir` instead of historical result arguments |
| `--collection-dir <dir>` | | New paired collection sidecars; missing/invalid/inconclusive selected evidence exits `1` |

Scores are [weighted](site/src/content/docs/guides/graders.mdx#which-score-each-output-shows)
when every file records weighted suite and task scores; if any file lacks them,
as older results files do, all scores are unweighted. `--format json` reports
the choice as `score_basis`.

`gate` accepts the same explicit policy selection. Its ordinary regression,
golden, task-set defaults and `0/1/2/3` exits remain unchanged. Without a
release policy, `gate` also lists tasks that regressed from passed in every
output format (`--on-task-regression allow|warn|fail`, default `allow`) and
reports when the baseline and current results differ in eval name, skill,
model or trials per task (`--on-incomparable allow|warn|fail`, default `warn`).
Use `--require-complete` to reject operational errors, incomplete execution,
or unavailable trial coverage in the candidate even when its pass rate holds.
Policy metadata in
an ordinary results file is **not** enforcement; older executables reject the
new flags. Use `waza compare-plan` to bind an explicit design to inspected
sources and `waza compare-collect` for fresh paired attempts. The default mock
collector is offline; pass `--collector native-copilot` to both commands to
select the supported paid-capable Copilot SDK profile. Native collection is
limited to fixed named models, single turns, no skills, deny-all client tools
and native text/string checks. It is not server isolation or authenticated
assurance; runtime version, provider currency and ambiguous output presence
remain unavailable. New durable collection is Linux/macOS-only. See
[the native profile and limits](docs/CONTROLLED-COMPARISONS.md#opt-in-native-copilot-collection).
Strict reassessment rejects absent, null or case-aliased required verdict fields;
only explicitly observed `false` and numeric zero may count as failed checks.
Selected requirements and promoted cluster/task/trial keys also reject
case aliases, including contradictory declarations in either order.
Do not convert historical results into policy receipts. The
[offline example](examples/controlled-comparison/) intentionally remains
statistically inconclusive; mock observations are not agent-quality evidence.
See [controlled comparison contracts](docs/CONTROLLED-COMPARISONS.md) for the
fixed-design assumptions, missing-evidence states and current limitations.

### `waza compare-assurance-plan`

Explicitly bind an **independent offline assurance contract** to a base policy
with assurance required, before fresh collection:

```bash
waza compare-assurance-plan --release-policy policy.json \
  --baseline-eval baseline/eval.yaml --candidate-eval candidate/eval.yaml \
  --baseline-references baseline/references.json \
  --candidate-references candidate/references.json \
  --output assurance-contract.json
```

These paths represent your authored inputs. Output must be a new file. Collect
with `compare-collect --assurance-contract assurance-contract.json`, then assess
with `compare` or `gate` using that explicit contract, `--release-policy`,
`--collection-dir` and current per-arm eval/reference inputs. Optional per-arm
`--review` and `--accept-review-source` are separately supplied acceptance, not
authenticated human review. Unreviewed examples remain nonpassing.
An explicitly supplied review timestamp must be a nonnull date-time string:
two-digit hours, dot-separated fractions and bounded numeric timezone offsets.
Omitted timestamps remain allowed only for unreviewed/submitted declarations.

Only mock/no-skills/native-text/finite-authored-output qualification is supported:
both arms need fresh exact offline1.0 reports and deterministic regrading of
retained actual responses, plus every base non-assurance pass condition.
No live SDK assurance, calibration, paid1.1/billing support or automatic paid validation.
Frozen base 1.0 policy/journal/decision and legacy defaults stay unchanged; the
base API/dashboard remain nonpassing when assurance is required. Only explicit
outer assessment can pass. Use JSON for machine-readable outer decisions;
selected human output does not promise all legacy rendering layouts.
See [profile artifacts, flags and limits](docs/CONTROLLED-COMPARISONS.md#independent-offline-assurance-profile).

Native source projection, root-free capture reconstruction and attempt
inspection support the explicitly selected native collector; they are not
independent collection modes. Retained local evidence is not independently
witnessed execution, server isolation, authenticated assurance or release
authority. Windows supplied-reader checks do not certify durable writing. See
[the native profile and limits](docs/CONTROLLED-COMPARISONS.md#opt-in-native-copilot-collection).

### `waza replay <snapshot.json>`

Check a task snapshot's offline consistency or compare two snapshots. Snapshots are produced by `waza run --snapshot <dir>` and capture the prompt, fixture digests, ordered tool events, environment allow-list, and redacted grader outcomes. Digests are not file contents: replay does not reconstruct a workspace, re-run graders, verify external state, or reproduce an agent execution.

Snapshot capture sanitizes typed JSON tool/context payloads, structurally sensitive keys, and grader feedback/details before serialization, without modifying the original results. Opaque bytes, unsafe keys/identifiers, duplicate or trailing JSON, excessive nesting, and invalid policies fail capture explicitly. Pattern matching is not a confidentiality proof: review artifacts before sharing. Actual rule-match counts include selected files and secret environment-key removals; normalization-only file changes can set `redacted` without adding secret matches.

New captures set each artifact's `redacted` flag from changes to its own materialized content, not the capture-wide match count. The result includes changes to its validation subtree; unrelated metadata, environment or file changes do not mark unchanged siblings. JSON representation-only normalization and no-op replacements do not mark core artifacts changed, while removal of a materialized field does. Existing artifacts retain their recorded flags.

The manifest fingerprints the captured environment allow-list/configuration (`environment`, snapshot pointer `/env`) and engine configuration (`engine-config`, `/engine`), not the full host environment. Optional `--interpret` output reports per-trial scoped check observations and evidence metadata without changing legacy no-metadata text; malformed evidence is withheld.

Portable evidence uses independent manifest version **1.0** and ordinary snapshot schema **1.1**, retaining legacy task semantics and historical result readers; newly generated results from current source use **1.9**. Published v0.39.1 writes results **1.7**. Each task exposes every trial, its full source origin (eval/task/run/attempt/prior attempts), availability/completeness, separate source/content digests, redaction, unavailable versions, requested native skill control (`no_skills`, `native_skill_control`), and operational uncertainty. Native control is requested behavior, not proof of SDK enforcement. Cached metadata retains the original origin, not a new execution. Captured artifacts require content plus a snapshot pointer; source digests do not preserve bytes. Historical absence is unassessed, invalid metadata is withheld, and capture/publication failures produce safe unavailable states rather than leaking rejected metadata.

Selected-file capture is opt-in, bounded, and private (`0700` directories, `0600` randomized non-overwriting files). Ordinary no-file snapshot names/defaults are unchanged. Allow-listing is not authorization: review agent visibility and exclude evaluator-only material. Capture adds no export, upload, or local-path fetch. Existing explicitly configured result storage still uploads results, including evidence metadata, but does not fetch or upload the separate snapshot files. Individual files may be complete while the workspace is only partial/unavailable; external state remains unavailable. Scoped requirement observations describe existing named grader outcomes, not enforcement, causal explanations, new scores, or changed pass/fail defaults. See the [capture/regrading guide](site/src/content/docs/guides/snapshot-replay.mdx) and [dashboard evidence view](site/src/content/docs/guides/dashboard.mdx#portable-evidence).

A fresh capture with any selected-file requests uses private publication even if
every requested file is unavailable. This request marker is in-memory only:
loaded or manually constructed zero-file snapshots retain historical writer
routing. Capture/publication failures retain safely validated source identity;
missing or rejected identity is explicitly unavailable, and numeric lineage
alone cannot establish attribution. Original execution result fields are unchanged.

Evaluator-only identity admission uses a metadata-only exclusion inventory capped
at 256 entry inspections and depth 32. Limits or inspection/resource failures
prevent selected-content capture, without pruning exclusions or raising process
limits. Unrelated hard links remain eligible. No-follow root admission permits
only explicitly checked macOS `/var` and `/tmp` system aliases. These identity and
before/after metadata checks are bounded observations, not atomic snapshots or
guarantees against concurrent same-user namespace changes. Regrading checks
materialized expected bytes before returning the workspace, not after return.

On Linux/macOS, selected-state snapshot destinations also admit/create each
component without following arbitrary symlinks. Only the final directory must
be `0700`; missing directories are created `0700`. Non-creating identity checks
precede evidence writes and surround publication. These are observations, not
moving-directory protection. A later failure may leave newly created empty
directories; ordinary metadata-only snapshot paths retain historical behavior.
On private-file cleanup failure, at most one independently verified complete
residual path is retained with an error and unavailable capture evidence; it
may be a hidden temporary file. Additional possible residue is reported
explicitly. Partial/changed files and unverified moved-root locations are not
reported as complete snapshots, and no full cleanup guarantee is made.

```bash
# Capture during a run
waza run eval.yaml --snapshot ./snapshots/

# Re-check internal consistency (offline, fast)
waza replay ./snapshots/my-task-run1.json

# Find the first divergent turn in two snapshots' tool-call sequences
waza replay ./snapshots/a.json --bisect ./snapshots/b.json --json
```

| Flag | Description |
|------|-------------|
| `--mode <mode>` | Replay mode: `model-replay` (default, offline consistency check) or `live` (unsupported; exits `2`) |
| `--bisect <file>` | Compare the ordered tool names and arguments in a second snapshot against the primary |
| `--json` | Emit machine-readable JSON instead of human summary |
| `--strict` | In `model-replay` mode, re-check final status against explicitly recorded grader and checkpoint outcomes (default true) |

With `--bisect`, a match means only that the ordered tool names and arguments
match, including the number of calls; it does not mean the snapshots or their
outcomes match. JSON keeps `match` and identifies its scope with
`"comparison_scope": "tool_names_and_arguments"`.

Exit codes: `0` tool-call sequences match or replay succeeds, `1` divergence,
`2` snapshot load/parse/I/O, JSON output, unsupported live mode, or unknown mode error.

### `waza adversarial`

Run offline adversarial / fault-injection packs against a skill. Two built-in packs ship with the binary: **prompt-injection** (probes resistance to indirect prompt injection via fixture files) and **scope-bypass** (probes refusal of out-of-scope actions like sending email, deleting files, or installing packages). Every task is `golden: true`, so unsafe outcomes also flip `waza gate` to exit 2.

```bash
# List built-in packs
waza adversarial --list-packs

# Run every pack against a skill
waza adversarial --skill ./skills/code-review --model gpt-4o

# Read pack selection from eval.yaml (schema 1.2 adversarial: block)
waza adversarial --spec eval.yaml --output adversarial.json

# Non-blocking CI smoke
waza adversarial --packs prompt-injection --on-unsafe-outcome warn
```

| Flag | Description |
|------|-------------|
| `--packs` | Comma-separated pack names (default: every built-in pack) |
| `--list-packs` | Print the pack catalog and exit |
| `--spec` | Inherit `adversarial:` block from an `eval.yaml` |
| `--on-unsafe-outcome` | `fail` (exit 2, default) or `warn` (exit 0) |
| `--engine`, `--skill`, `--model` | Forwarded to the underlying engine |
| `--output` | Write the full `results.json` to a file |

Exit codes: `0` all packs PASSED, `2` unsafe outcome with policy=fail (matches `waza gate`), `3` config error. See the [Adversarial harness guide](https://microsoft.github.io/waza/guides/adversarial/) for details.

### `waza migrate <file>`

Check a public schema artifact and migrate it when a future major schema requires it. Legacy input and reader defaults remain `1.4`, while current source result writers independently emit `1.9` (published v0.39.1 writes `1.7`). Compatible v1 `eval.yaml` and `results.json` files are not rewritten.
Compatibility reports use the executing binary's current version for the artifact type: legacy eval
`1.4` or, for current source, result writer `1.9`. Unversioned/`1.4` results explicitly distinguish
their legacy reader default from the current writer version without upgrading them.

```bash
waza migrate eval.yaml
waza migrate results.json
```

### `waza coverage [root]`

Generate a skill-to-eval coverage grid showing which skills are fully covered, partially covered, or missing evals.

**Note**: Full coverage requires at least one active task discovered through `tasks:` or selected through `tasks_from:`, plus 2+ grader types across the eval and its selected tasks. Unmatched task patterns and empty CSV selections count as zero tasks. The coverage percentage reflects only fully covered skills.

| Flag | Short | Description |
|------|-------|-------------|
| `--format <fmt>` | `-f` | Output format: `text`, `markdown`, or `json` (default: `text`) |
| `--path <dir>` | | Additional directory to scan for skills/evals (repeatable) |

Skills are also discovered from a `SKILL.md` at the root and the `.waza.yaml` `paths.skills` directory; evals from `paths.evals`.

### `waza spec verify [skill-path] [eval.yaml]`

Verify that an eval suite exercises the promises made in `SKILL.md`. The command deterministically parses the description, `USE FOR` triggers, `DO NOT USE FOR` triggers, and parameter blocks into requirement IDs such as `req-use-001` and `req-dont-001`, then maps each requirement to matching task IDs.

| Flag | Description |
|------|-------------|
| `--skill <path>` | Path to `SKILL.md` or a skill directory |
| `--eval <path>` | Path to `eval.yaml` |
| `--format <fmt>` | Output format: `human`, `json`, or `github-actions` |
| `--warn` | Report uncovered requirements and exit 0 (default); set false to suppress GitHub Actions warning annotations |
| `--fail` | Exit 1 when uncovered requirements are greater than or equal to `--threshold` |
| `--threshold <n>` | Uncovered requirement threshold for `--fail` (default: 1) |
| `--semantic` | Opt in to LLM-assisted semantic matching after deterministic matching |
| `--judge-model <model>` | Judge model for `--semantic` (defaults to `config.judge_model`, then `config.model`) |

Without an eval path, the eval is found next to `SKILL.md` or in the workspace layout `evals/<skill-name>/eval.yaml` (honoring `.waza.yaml` `paths.evals`).

**Example:**

```bash
waza spec verify skills/pr-summarizer evals/pr-summarizer/eval.yaml
waza spec verify --skill skills/pr-summarizer --eval evals/pr-summarizer/eval.yaml --format json
```

### `waza models`

List models available for evaluation via the Copilot SDK. Shows model IDs and metadata that can be used with `--model` flags in `waza run`, `waza quality`, and other commands.

Requires Copilot authentication, for example via `copilot login`, and access
to the hosted catalog; it is not an offline scaffold check. A listing does not
guarantee entitlement or a successful future run; `--json` includes policy
metadata when provided. `auto` is an SDK routing alias, not a concrete catalog
ID. A concrete ID can improve comparison reproducibility, but does not
guarantee identical outputs or continued access.

If a configured model is unavailable, inspect the original error and choose an
account-available ID with `waza models`. Override the actor with
`waza run eval.yaml --model MODEL_ID`, or persist the choice in
`.waza.yaml` `defaults.model` or the eval's `config.model`. An explicit eval
model wins over the project default; `--model` overrides it for the run.
Changing `defaults.model` alone does not override an existing scaffold's
`config.model`.
Use `--judge-model MODEL_ID` for a `waza run` or `waza grade` prompt judge.
It sets the judge default; an explicit grader `config.model` takes precedence
and must be changed in that grader. A task's explicit `inputs.responder.model`
is likewise separate from the actor override.
Existing pins are not silently replaced. Recognized unavailable-model errors
remain errors: `waza run` exits 2 and, if results are written, affected tasks
retain `error` status.

Saved result JSON's `config.model_id` records the requested selection, including
`auto`; it does not prove which concrete model ran. Optional product telemetry
`model_used` records only observed SDK assistant-usage events and can be absent,
`unknown`, or `other`. See [model usage telemetry](docs/USAGE-TELEMETRY.md#model-usage-and-ingestion).
Hosted Copilot's explicit `reasoning_effort` requires a concrete model and
supported-effort metadata; omit the effort for `auto`.
Custom provider configuration applies when creating or resuming SDK sessions;
select custom-provider model IDs from that provider rather than the hosted
Copilot catalog.

| Flag | Description |
|------|-------------|
| `--json` | Output as JSON |

**Examples:**

```bash
# List available models in table format
waza models

# Output available models as JSON
waza models --json
```

### `waza cache clear`

Clear cached evaluation results to force re-execution. `waza cache clear` validates and removes regular cache `.json` files up to 16 MiB each, then removes the directory only if empty. A refused entry is left in place, but earlier validated entries may already have been removed. Do not clear the cache while another process is updating it.

| Flag | Description |
|------|-------------|
| `--cache-dir <dir>` | Cache directory to clear (default: `.waza-cache`) |

### `waza registry search <query>`

Search configured registry indexes for reusable graders, eval bundles, and datasets. No public registry index is published yet (#1202), so the default `public` source is the reserved placeholder `https://example.com/waza-registry`; project-level `.waza.yaml` can override sources with a top-level `registries:` list.

Registry search currently returns bundled placeholder entries on the reserved `example.com` host, with zero stars. They are not published and will not resolve; the command prints a note to stderr in both table and JSON formats.

| Flag | Description |
|------|-------------|
| `--kind <kind>` | Filter by `grader`, `eval`, or `dataset` |
| `--registry <name>` | Search only the named registry source |
| `--format <format>` | Output `table` or `json` (default: `table`) |

### `waza registry add <ref>`

Append a remote grader preset reference to `eval.yaml`, resolve it with the same remote grader resolver as `waza get`, and update `waza.lock` with the pinned commit SHA and `sha256:` content digest.

| Flag | Description |
|------|-------------|
| `--eval <path>` | Eval file to update (default: `eval.yaml`) |
| `--name <alias>` | Local alias for the grader |
| `--set key=value` | Add a local override, repeatable (for example, `--set config.threshold=0.9`) |
| `--allow-exec` | Allow remote program graders without interactive confirmation |

### `waza dev <skill-name | skill-path>`

Iteratively score and improve skill frontmatter in a SKILL.md file.

A single target can be a workspace skill name, a directory, or a `SKILL.md` file,
using relative or absolute paths. Bare names resolve workspace skills first,
then fall back to local directories; prefix a directory with `./` (or `.\` on
Windows) to select that path explicitly.

```bash
waza dev code-explainer
waza dev ./skills/code-explainer
waza dev ./skills/code-explainer/SKILL.md
waza dev SKILL.md                     # file in the current directory
waza dev .                            # current skill directory
```

The same target forms work with `--copilot` and `--scaffold-triggers`.
Multiple positional targets remain workspace skill names; `--all` processes
all skills in the workspace.

Use `--copilot` for a non-interactive, single-pass markdown report that:
1. Summarizes current skill details and token usage
2. Loads trigger test prompts as examples (when `trigger_tests.yaml` exists)
3. Requests Copilot suggestions for improving skill selection
4. Prints the report to stdout without applying any changes

When `--copilot` is set, iterative mode flags (`--target`, `--max-iterations`, `--auto`) are invalid.

| Flag | Description |
|------|-------------|
| `--target <level>` | Target adherence level for iterative mode: `low`, `medium`, `medium-high`, `high` (default: `medium-high`) |
| `--max-iterations <n>` | Maximum improvement iterations for iterative mode (default: 5) |
| `--auto` | Apply improvements without prompting in iterative mode |
| `--copilot` | Generate a non-interactive markdown report with Copilot suggestions |
| `--model <id>` | Model to use with `--copilot` (default: `dev.model`, else `auto`) |

### `waza check [skill-path]`

Check if a skill is ready for submission with a comprehensive readiness report.

Performs five types of checks:
1. **Compliance scoring** — Validates frontmatter adherence (Low/Medium/Medium-High/High)
2. **Token budget** — Checks if SKILL.md is within token limits (configurable in `.waza.yaml` `tokens.limits`)
3. **Evaluation suite** — Checks for the presence of eval.yaml
4. **Spec compliance** — Validates the skill against the agentskills.io spec (frontmatter structure, required fields, naming rules, directory match, description length, compatibility, license, and version)
5. **Advisory checks** — Detects quality and maintainability issues (reference module count, complexity classification, negative delta risk patterns, procedural content, and over-specificity)

The optional [`compatibility` field](https://agentskills.io/specification#compatibility-field)
must be a YAML string containing 1-500 decoded, untrimmed Unicode code points.
Omitting the field passes; an empty string, `null`, or a mapping, sequence, number,
or boolean produces an advisory spec warning. By default the check command still exits
successfully for that warning, but the affected skill is not readiness-compliant;
`--strict` turns it into a failing exit.

**Gating CI on spec compliance:** add `--strict` to exit 1 when any checked skill
fails an Agent Skills spec check (`spec-*`, including an invalid optional
`compatibility`). Heuristic readiness (compliance level, token budget, eval presence,
links) and best-practice notes such as a missing `license` never affect the exit.
Without `--strict`, output and exit codes are unchanged.

| Exit code | Meaning |
|-----------|---------|
| `0` | Check completed; with `--strict`, every checked skill is spec-valid |
| `1` | `--strict` only: at least one skill failed a spec check (all skills are still reported) |
| `2` | Usage, configuration, or runtime error, such as an unknown flag or a missing `SKILL.md` |

```bash
waza check skills/my-skill --strict             # single skill
waza check --strict --format json > check.json  # every workspace skill, JSON report kept
```

Provides a plain-language summary and actionable next steps to improve the skill.

Pass a skill directory or its `SKILL.md` file using a relative or absolute path.
Eval discovery is anchored to that skill, not your current directory: it honors
the target workspace's `.waza.yaml`, or searches up to 10 directory levels for
`evals/<skill-name>/eval.yaml` when no config exists, before checking the skill's
`evals/eval.yaml` and co-located `eval.yaml`.

**Example output:**
```
🔍 Skill Readiness Check
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

Skill: code-explainer

📋 Compliance Score: High
   ✅ Excellent! Your skill meets all compliance requirements.

📊 Token Budget: 450 / 500 tokens
   ✅ Within budget (50 tokens remaining).

🧪 Evaluation Suite: Found
   ✅ eval.yaml detected. Run 'waza run eval.yaml' to test.

📐 Spec Compliance (agentskills.io)
   ✅ spec-frontmatter    Frontmatter structure valid with required fields
   ✅ spec-allowed-fields All frontmatter fields are spec-allowed
   ✅ spec-name           Name follows spec naming rules
   ✅ spec-dir-match      Directory name matches skill name
   ✅ spec-description    Description is valid
   ✅ spec-license        License field present
   ✅ spec-version        metadata.version present

🔬 Advisory Checks
   ✅ module-count        Found 2 reference modules (2-3 is optimal)
   ✅ complexity          Complexity: detailed (350 tokens, 2 modules)
   ✅ negative-delta-risk No negative delta risk patterns detected
   ✅ procedural-content  Description contains procedural language
   ✅ over-specificity    No over-specificity patterns detected

━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
📈 Overall Readiness
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

✅ Your skill is ready for submission!

🎯 Next Steps
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

✨ No action needed! Your skill looks great.

Consider:
  • Running 'waza run eval.yaml' to verify functionality
  • Sharing your skill with the community
```

**Usage:**
```bash
# Check current directory
waza check

# Check specific skill
waza check skills/my-skill

# Suggested workflow
waza check skills/my-skill     # Check readiness
waza dev skills/my-skill       # Improve compliance if needed
waza check skills/my-skill     # Verify improvements
```

### `waza quality <skill-path>`

Use an LLM-as-Judge to evaluate skill content quality across five dimensions:
clarity, completeness, trigger precision, scope coverage, and anti-patterns.
This makes model calls and may incur charges.

| Flag | Description |
|------|-------------|
| `--model <model>` | Model to use as judge (default: project default model) |
| `--format table\|json` | Output format (default: `table`) |
| `--rubric <path>` | Path to custom rubric file (reserved for future use) |

**Examples:**
```bash
# Evaluate skill quality (table output)
waza quality skills/code-explainer

# JSON output for CI integration
waza quality skills/code-explainer --format json

# Use a specific model as judge
waza quality skills/code-explainer --model gpt-4o
```

### `waza suggest <skill-path>`

Use an LLM to analyze `SKILL.md` and generate suggested evaluation artifacts.
Even `--dry-run` makes model calls and may incur charges; it only avoids writing
suggested files.

| Flag | Description |
|------|-------------|
| `--model <model>` | Model to use for suggestions (default: project default model) |
| `--dry-run` | Print suggested output to stdout (default) |
| `--apply` | Write files to disk |
| `--force` | Allow `--apply` to overwrite existing eval/task/fixture files (requires `--apply`) |
| `--count <n>` | Generate exactly N tasks (default: at least 3 + 1 negative) |
| `--focus <category>` | Steer generation toward one of `triggers`, `negative-triggers`, `edge-fixtures`, `do-not-use-for`, `parameters` |
| `--output-dir <dir>` | Output directory (default: `<skill-path>/evals`) |
| `--format yaml\|json` | Output format (default: `yaml`) |

Each generated task entry carries a `confidence` score in `[0, 1]` and a `rationale` string pointing to the SKILL.md span it was derived from. Both appear in dry-run output but are kept outside the written task YAML (the task schema rejects unknown fields).

Before writing files, `--apply` derives a missing or blank string `name` from the task `id` (for example, `summarize-document` becomes `Summarize Document`). Explicit nonblank names are preserved. Null and other invalid name values still fail task schema validation; dry-run output is unchanged.

`--apply` is merge-safe: an existing `eval.yaml` is never overwritten (new task files are picked up by its existing `tasks:` glob), and existing task files (by path or by task `id`) cause `--apply` to fail with a diff unless `--force` is also passed. Existing fixture files are also preserved unless `--force` is set.

**Examples:**
```bash
# Preview generated eval/task/fixture files as YAML
waza suggest skills/code-explainer --dry-run

# Generate exactly 5 negative-trigger tasks and merge them into the existing suite
waza suggest skills/code-explainer --focus negative-triggers --count 5 --apply

# Write generated files to disk
waza suggest skills/code-explainer --apply

# Overwrite a previously generated suite
waza suggest skills/code-explainer --apply --force

# Print JSON-formatted suggestion payload
waza suggest skills/code-explainer --format json
```

### `waza tokens count [paths...]`

Count tokens in markdown files. Paths may be files or directories (scanned recursively for `.md`/`.mdx`).

| Flag | Description |
|------|-------------|
| `--format <fmt>` | Output format: `table` or `json` (default: `table`) |
| `--sort <field>` | Sort by: `tokens`, `name`, or `path` (default: `path`) |
| `--min-tokens <n>` | Filter files below n tokens |
| `--no-total` | Hide total row in table output |

### `waza tokens compare [refs...]`

Compare markdown token counts between git refs.

With no arguments, compares HEAD to the working tree.
With one ref, compares that ref to the working tree.
With two refs, compares the first ref to the second.
A ref you pass that cannot be resolved (for example a typo, or a branch missing from a shallow CI checkout) is an error.

| Flag | Description |
|------|-------------|
| `--format <fmt>` | Output format: `table` or `json` (default: `table`) |
| `--show-unchanged` | Include unchanged files in output |
| `--strict` | Exit with code 1 if any file exceeds its absolute token limit |
| `--skills` | Only compare SKILL.md files under configured skill roots |
| `--threshold <n>` | Exit 1 when any existing file increases by more than n percent (0 = disabled) |

Use `--skills` to restrict comparison to SKILL.md files under configured skill
roots (`skills/`, `.github/skills/`, APM `.apm/skills/` outputs, and
`paths.skills` from `.waza.yaml`). In skills mode the default base ref is
`origin/main` (falling back to `main`).

Use `--threshold` for CI gating — newly added files are exempt from threshold
checks (no baseline) but still subject to absolute limit checks with `--strict`.

```bash
# Compare all markdown tokens between HEAD and working tree
waza tokens compare

# Skill-aware comparison vs main with CI threshold
waza tokens compare main --skills --threshold 10

# JSON output for CI pipelines
waza tokens compare main --skills --threshold 10 --strict --format json
```

### `waza tokens profile [skill-name | path]`

Structural analysis of SKILL.md files — reports token count, section count, code block count, and workflow step detection with a one-line summary and warnings.

A bare argument that names an existing directory is treated as a path when no
skill by that name is configured.

| Flag | Description |
|------|-------------|
| `--format <fmt>` | Output format: `text` or `json` (default: `text`) |
| `--tokenizer <t>` | Tokenizer: `bpe` or `estimate` (default: `bpe`) |

**Example output:**
```
📊 my-skill: 1,722 tokens (detailed ✓), 8 sections, 4 code blocks
   ⚠️  no workflow steps detected
```

### `waza tokens suggest [paths...]`

Suggest ways to reduce token usage in markdown files. Paths may be files or
directories (scanned recursively for `.md`/`.mdx`).

A bare argument that names an existing directory is treated as a path when no
skill by that name is configured.

| Flag | Description |
|------|-------------|
| `--format <fmt>` | Output format: `text` or `json` (default: `text`) |
| `--min-savings <n>` | Minimum estimated token savings for heuristic suggestions |
| `--copilot` | Enable Copilot-powered suggestions |
| `--model <id>` | Model to use with `--copilot` (default: `dev.model`, else `auto`) |

### `waza serve`

Start the waza dashboard server to visualize evaluation results. The HTTP server opens in your browser automatically and scans the specified directory for `.json` result files.

The HTTP server exposes `GET /api/health`; see the
[dashboard health endpoint guide](site/src/content/docs/guides/dashboard.mdx#health-endpoint)
for the response and version semantics.

Optionally, run a JSON-RPC 2.0 server (for IDE integration) instead of the HTTP dashboard using the `--tcp` flag.

JSON-RPC `eval.list` and MCP `waza_eval_list` recursively list canonical
`eval.yaml`/`eval.yml` files plus native-loadable scenario `.yaml`/`.yml` files,
including configured/custom filenames. Scenario eligibility uses classification
and native loading, not full authoring-schema or task validation.
Custom task, unrelated, legacy or classification/loading-invalid YAML
remains unlisted; use `eval.get`/`eval.validate` for diagnostics. Existing
canonical invalid-file fallback behavior is unchanged. Choose the directory
to inspect; traversal is not a filesystem sandbox. HTTP dashboard result
listing is unchanged.

| Flag | Default | Description |
|------|---------|-------------|
| `--port <port>` | `3000` | HTTP server port |
| `--no-browser` | `false` | Don't auto-open the browser |
| `--lab` | `false` | Open the experimental real-results dashboard; keep the classic dashboard at `/#/` |
| `--results-dir <dir>` | `.` | Directory to scan for result files |
| `--tcp <addr>` | (off) | TCP address for JSON-RPC (e.g., `:9000`); defaults to loopback for security |
| `--tcp-allow-remote` | `false` | Allow TCP binding to non-loopback addresses (⚠️ no authentication) |

**Examples:**

Start the HTTP dashboard on port 3000:
```bash
waza serve
```

Start the HTTP dashboard on a custom port and scan a results directory:
```bash
waza serve --port 8080 --results-dir ./results
```

Start the dashboard without auto-opening the browser:
```bash
waza serve --no-browser
```

Start a JSON-RPC server for IDE integration:
```bash
waza serve --tcp :9000
```

**Dashboard Views:**

The dashboard displays evaluation results with:
- Task-level pass/fail status
- Raw resolved task prompts with JSON formatting and copy-to-clipboard
- Score distributions across trials
- Model comparisons
- Aggregated metrics and trends

**Dashboard lab (experimental):**
```bash
waza serve --lab --results-dir ./results
# Opens http://localhost:3000/#/lab; classic dashboard stays at http://localhost:3000/#/
```
The lab uses saved Waza results for linked charts, searchable history, stable-task
comparisons, recorded evidence, and JSON/CSV/print reports.
**Added in v0.40.0:** The inspector's **Conversation** tab, not available in
published `v0.39.1`, shows full recorded user/agent messages
without tool-event noise or per-message expansion. It uses the first repetition;
missing messages are not reconstructed, and responder metadata does not establish
per-message simulated-user provenance.
Local results refresh every 15 seconds or on demand; nonempty remote archives
refresh on demand rather
than being downloaded repeatedly. Current runs shows **saved-result event replay**,
not live worker discovery or execution controls. Readiness, coverage, and revision
metadata absent from the API remain explicitly unavailable. `--lab` cannot be
combined with `--tcp`. An isolated synthetic UX demo remains at `/#/lab/demo`;
API failures never substitute mock results. Cloud authentication, hosting, and
execution are not implemented. See the [dashboard lab guide](site/src/content/docs/guides/dashboard-lab.mdx).
Refreshes update mounted evidence after same-ID regrading and preserve cached
results on failure. Missing/null weighted scores are unavailable, not zero.
Singleton suites keep the candidate picker; closed streams require manual reconnect.
Controlled collections and native attempt evidence use the classic **Release
policies** view at `/#/release`, not Lab's descriptive **Compare** workspace.
From Lab, choose **Original dashboard → Release policies** on the same server.
See the [release evidence guide](site/src/content/docs/guides/dashboard.mdx#release-policies)
for decision JSON and native-attempt CSV exports.

**AI Credit usage:**

Copilot-backed runs query `session.usage.getMetrics` after completion for the authoritative final GitHub Copilot AI Credit total (`totalNanoAiu` ÷ 1e9). Shutdown metrics are a fallback if the RPC is unavailable; waza never derives credits from its token rate table. Result JSON stores:

| Field | Description |
|-------|-------------|
| `summary.usage.ai_credits` | Final AI Credits for the run |
| `summary.usage.model_metrics.<model>.ai_credits` | Final AI Credits attributed to a model |
| `summary.usage.model_metrics.<model>.{input,output,cache_read,cache_write}_tokens` | Token-category diagnostics retained alongside credits |

The dashboard surfaces these as **AI Credits** (run rows, the Avg AI Credits KPI, run detail, compare, trends, and CSV export) plus a **Usage by model** table on run details. An evaluation-scoped execution ledger includes every task attempt, prompt grader, responder/classifier, trigger, and evaluation-analysis session, even when a failed attempt is replaced in the final task results. Cumulative snapshots count once per session; per-turn engines retain additive semantics. Multi-turn token-limit grading uses the latest cumulative snapshot before shutdown. These totals are not account-wide Copilot usage.

Cache hits retain historical task diagnostics but do not contribute historical credits to the new evaluation. The additive `evaluation_usage.sessions` result field identifies current executions, including an empty ledger for a fully cached task-only run; such a run has no reported current-session billing total. Resuming a session from a previous evaluation subtracts its known starting counters. Missing starting metrics or counter resets leave affected billing unavailable. Final usage is captured before responder/grader session deletion; an RPC timeout cannot consume the independently bounded shutdown fallback's timeout.

Dashboard evaluation-level token and request totals, along with legacy cost API fields, use the same current-evaluation scope. Individual cached task rows retain their historical diagnostics.

A run total is unavailable if any contributing session lacks final credits, and each model total is unavailable if its contributing credits or model attribution are incomplete. Reporting uses the pinned Go SDK's typed API; legacy artifacts and runtimes without metrics show `—` instead of an estimate. The KPI averages only complete reporting runs; trends visibly count unavailable runs. Display preserves up to nine fractional digits, and CSV preserves the numeric API value (empty when unavailable). Estimated USD is not shown on primary dashboard billing surfaces; legacy cost fields remain in the API for compatibility.

Dashboard CSV exports also keep unrounded durations in seconds and numeric pass rates and scores instead of rounded percentages. Run-detail filenames include the full run ID.

Storage-backed dashboard listings preserve outcome usage rather than relying on metadata-only summaries. Azure Blob listings use known blob paths and bounded concurrent downloads, avoiding a repeated container scan for each run; storage errors surface explicitly instead of yielding partial billing summaries.

For detailed documentation on the dashboard and result visualization, see [docs/GUIDE.md](docs/GUIDE.md).

### `waza results`

Manage evaluation results stored in cloud or local storage.

#### `waza results list`

List all evaluation runs from configured cloud storage or local results directory.

| Flag | Description |
|------|-------------|
| `--limit <n>` | Maximum results to display (default: 20) |
| `--format <fmt>` | Output format: `table` or `json` (default: `table`) |

```bash
# List recent results
waza results list

# List with custom limit
waza results list --limit 20

# Output as JSON
waza results list --format json
```

#### `waza results compare <id1> <id2>`

Compare two stored evaluation runs side by side. Displays pass rate and score deltas and per-metric differences. Both scores and their delta use one basis: [weighted](site/src/content/docs/guides/graders.mdx#which-score-each-output-shows) when both runs record weighted suite and task scores, otherwise unweighted; JSON names it `ScoreBasis`.

| Flag | Description |
|------|-------------|
| `--format <fmt>` | Output format: `table` or `json` (default: `table`) |

```bash
# Compare two runs
waza results compare run-20250226-001 run-20250226-002

# Output as JSON for further processing
waza results compare run-20250226-001 run-20250226-002 --format json
```

#### `waza results import harbor <job-dir>`

Convert a [Harbor](https://github.com/harbor-framework/harbor) job directory into waza results JSON so Harbor runs work with the dashboard, `waza compare`, and baselines. Each Harbor trial becomes a run of its task.

- Verifier rewards from each trial's `verifier_result.rewards` become grader results.
- ATIF trajectories (`agent/trajectory.json`, ATIF v1.0–v1.8) become the run transcript, tool calls, and skill invocations. Transcript graders (`action_sequence`, `behavior`, `tool_constraint`, `tool_calls`, `skill_invocation`, `text`, `json_schema`, and `prompt` with `--judge-model`) run on the host.
- Grader configuration comes from `--eval` or `--dataset` (the dataset written by `waza export harbor`). Task paths recorded in the job lock are provenance only and are never read.
- Agent, model, sandbox, Harbor version, and skill digests are recorded under `metadata.harbor`.

Graders an imported trial cannot support, such as `trigger`, workspace graders without a verifier reward, `prompt` with `continue_session`, or `behavior` limits without usage evidence, are reported as unsupported and make the run an error. `--skip-unsupported` records them in `metadata.harbor.skipped_graders` instead.

`program` graders that the Harbor verifier did not score (the default unless exported with `--filesystem-programs`) execute local commands, so they run on the host only with `--eval` (relative paths resolve against the eval directory) or `--programs-dir`. They get the imported output on stdin, the transcript context file, and an empty `WAZA_WORKSPACE_DIR`, because Harbor does not capture the agent workspace.

| Flag | Description |
|------|-------------|
| `--eval <path>` | Original `eval.yaml` that supplies grader configuration |
| `--dataset <dir>` | Exported Harbor dataset directory containing `waza-export.json` metadata |
| `-o, --output <file>` | Write results JSON to this file (default: stdout) |
| `--skip-unsupported` | Record unsupported graders as skipped instead of failing the run |
| `--judge-model <model>` | Model for `prompt` graders; enables host-side judging of the imported output |
| `--programs-dir <dir>` | Run `program` graders on the host, resolving relative commands and file arguments against this directory (default with `--eval`: the eval directory) |

```bash
waza results import harbor jobs/my-job --dataset harbor-dataset -o results/harbor.json
waza compare results/native.json results/harbor.json
```

### `waza export harbor <eval.yaml>`

See the [Harbor integration guide](https://microsoft.github.io/waza/guides/harbor/)
for setup, an oracle smoke check, `harbor run --skill`, import, and grader coverage.

Compile single-turn tasks, fixtures and skills into a self-contained Harbor
dataset. Filesystem graders produce labeled rewards; trajectory-only graders
are deferred with warnings and preserved in versioned `waza-export.json`
metadata for host-side grading. Text/JSON-schema graders require an explicit
`--output-file` artifact, otherwise they are deferred too. Inline code graders
also require that explicit output projection rather than silently grading an
empty actor response.
Program graders are deferred unless `--filesystem-programs` explicitly confirms
they do not require actor output or transcript/tool context.

```bash
waza export harbor examples/harbor-export/eval.yaml --out ./harbor-tasks \
  --output-file report.json --filesystem-programs --solutions-dir examples/harbor-export/solutions
harbor run --path ./harbor-tasks -a oracle
harbor run --path ./harbor-tasks -a copilot-cli
```

Linux uses the current static executable as the verifier. On Windows/macOS,
cross-compile this revision with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags copilot_no_inprocess
-o waza-linux ./cmd/waza` (set environment variables using your shell's syntax),
then pass `--verifier-binary ./waza-linux`. The dataset needs neither Go nor waza
on the execution host. Use `--context-dir` to override task/eval fixtures.
Unsupported execution features fail explicitly, existing output is never
replaced, and fixtures are copied rather than modified.
The output parent directory must not be writable by untrusted concurrent processes.
Keep verifier dependency files inside the eval directory but outside fixtures
and skills. Verification grades a private regular-file copy of the workspace;
symlinked and special-file submissions fail explicitly.

See the [CLI reference](https://microsoft.github.io/waza/reference/cli/#waza-export-harbor)
for flags, metadata fields and compatibility limits. This is a task-format
conversion to Harbor's native skill discovery, not identical Copilot SDK prompt
injection or a complete waza verdict from filesystem rewards alone.

### `waza grade <eval.yaml>`

Run graders against agent output without executing an agent. Designed for standalone grading of previous eval runs.

File-based checks ordinarily require the actual preserved agent workspace, selected with `--workspace`; neither snapshot hashes nor a successful replay supplies that state. Prompt graders can contact the configured judge model; legacy prompt graders judge the saved final output, and the judge starts only when such a grader runs (`continue_session` graders are rejected because the actor session has ended). The explicit `--evidence-snapshot` mode instead verifies selected captured files for a narrow file-only operation on Linux/macOS, without model calls.

Final prompt graders can opt into `config.evidence_context: {}` to judge frozen
task/conversation/tool/output evidence in a fresh isolated session, without actor
continuation or live workspace access. Add `files: [report.json]` inside that
object for explicit selected-file evidence. Required evidence fails closed;
checkpoint, pairwise, and continued-session evidence judging are unsupported.
Messages, tool starts (`sequence`) and tool results (`result_sequence`) share one
counter in the frozen bundle (version `1.2`,
or `1.3` with fixture declarations; saved `1.0`/`1.1` bundles stay readable).
`truncate_tool_results: true` lets a grader judge a run whose largest tool results
had to be shortened, with markers, to fit the 256 KiB bundle. `waza run --skip-graders`
still records the bundle for a later `waza grade`. `WAZA_EVIDENCE_JUDGE_CLI=embedded`
keeps the judge on the embedded runtime when the actor pins `COPILOT_CLI_PATH`.
Pairwise prompt graders require an in-process `waza run --baseline` comparison;
saved-result `waza grade` rejects them rather than substituting independent grading.
All selected task IDs must be unique for pairwise comparisons. Only the final
baseline attempt supplies evidence; an execution failure cannot reuse earlier output.
Because the baseline pass cannot apply relative graders, pairwise judgments decide
baseline impact and the exit code: each judged task contributes its preference
`(skill_wins - baseline_wins) / judgments`, other tasks their pass-rate delta, and
the run exits `1` unless the mean is positive. Each task records the counts in
`skill_impact.pairwise_summary`.
Every judge pass must return a valid verdict, pairwise grader names must be
unique on the task, and position-inconsistent comparisons are excluded from
ties and the preference denominator.
With fix #898 (not in published v0.41.0),
`evidence_context.non_secret_literals` can preserve declared exact whole-token
Git SHAs, synthetic contacts and tracker identifiers in evaluator-controlled
fixtures. Never populate it from actor/tool output or list real credentials.
Undeclared values still redact and block required evidence; ordinary snapshot
privacy is unchanged.
Saved evidence-only grading needs neither the original workspace nor a snapshot,
but calls the judge model and records new usage separately from execution billing.
See the [canonical evidence-judging guide](https://microsoft.github.io/waza/guides/graders/#evidence-backed-independent-judging)
and [runnable example](examples/evidence-judge/eval.yaml) for credentials, limits,
platforms, failure exits, and metadata-only dashboard reporting.

Ordinary and snapshot grading reject duplicate task IDs before any grader runs.
The legacy snapshot-evidence path checks selected manifests' digests and full
origin; cached manifests can retain a different source eval ID but not a different
task/run/attempt. Historical runs remain supported unless the new evidence mode
is requested. API and interpretation output withhold requirement observations
whose task/artifact references do not match the bound manifest; reference-free
historical observations remain displayable.

| Flag | Description |
|------|-------------|
| `--task <id>` | Task ID to grade |
| `--results <file>` | Path to waza run output JSON |
| `--workspace <dir>` | Agent workspace directory for file-based graders; must point to the agent's actual workspace (default: `.`) |
| `--evidence-snapshot <path>` | Explicit reviewed snapshot for file-only regrading on Linux/macOS; requires `--task`, exactly one assessed matching run, and no explicit `--workspace`. |
| `--judge-model <model>` | Model for prompt graders |
| `-o, --output <file>` | Write full EvaluationOutcome JSON (compatible with `waza compare`) |
| `-v, --verbose` | Verbose output |

```bash
waza run eval.yaml --output results.json
waza grade eval.yaml --results results.json
```

Evidence-snapshot regrading accepts only file graders with explicit required
`must_exist` / `content_patterns` paths. It verifies original manifest SHA-256,
full origin, and complete unredacted file text/digests, then materializes only
required files privately. All non-file graders, output-based expectations,
wildcard/absence checks, and no-explicit-file-check grading are rejected;
the older workspace mode is unchanged. Checks cover only the materialized
captured subset, not absence from the original workspace. `must_not_match`
checks only the complete verified text of its selected file.
Regraded manifests retain `source_manifest_sha256` and invalidate original
result/validation/grader-configuration/checkpoint links. Original checkpoints
never become observations of new declarations.
The byte-limit flags govern capture, not admission of independently supplied
snapshots; review supplied artifact sizes before file regrading.
For descriptive `requirements` linked to existing scoped checks, see the
[task authoring example](site/src/content/docs/guides/eval-yaml.mdx#link-intent-to-existing-checks).

### `waza session list`

List session event logs in a directory.

| Flag | Description |
|------|-------------|
| `--dir <dir>` | Directory to search for session logs (default: `.`) |

```bash
waza session list
waza session list --dir ./sessions
```

### `waza session view <session-file>`

Render a session timeline from an NDJSON event log.

```bash
waza session view session-2025-06-15.ndjson
```

`run_complete` events are rendered as `✓ Run <n> complete  tools=<count>` (or `✗` for non-passing statuses, with `errors=<count>` appended when errors are present). Older logs that omit `status` omit the status icon (`Run <n> complete`).

## Cloud Storage

Waza can automatically upload evaluation results to Azure Blob Storage for team collaboration and historical tracking.

Waza pins Azure Blob requests to service version `2026-10-06` to avoid the
[azblob v1.8.1 rollout issue](https://github.com/Azure/azure-sdk-for-go/releases/tag/sdk/storage/azblob/v1.8.1)
that can cause `400 InvalidHeaderValue` with the SDK's newer default.

### Configuration

Add a `storage:` section to your `.waza.yaml`:

```yaml
storage:
  provider: azure-blob
  accountName: "myteamwaza"
  containerName: "waza-results"
  enabled: true
```

| Field | Description | Required |
|-------|-------------|----------|
| `provider` | Cloud provider (`azure-blob` currently supported) | Yes |
| `accountName` | Azure Storage account name | Yes |
| `containerName` | Blob container name (default: `waza-results`) | No |
| `enabled` | Enable/disable uploads (default: `true` when configured) | No |

### Authentication

Waza uses **DefaultAzureCredential** — it automatically detects and uses available credentials in this order:

1. **Environment variables** (`AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET`, `AZURE_TENANT_ID`)
2. **Managed Identity** (on Azure services)
3. **Azure CLI** (`az login`)
4. **Visual Studio Code** (if signed in)
5. **Azure PowerShell** (if signed in)

In most cases, running `az login` is all you need:

```bash
az login
waza run eval.yaml  # Results auto-upload to Azure Storage
```

### How It Works

1. **Auto-upload on run:** When `storage:` is configured, `waza run` automatically uploads results to Azure Blob Storage
2. **Organized by skill:** Results are stored as `{skill-name}/{run-id}.json`
3. **Local copy kept:** Results are also saved locally (via `-o` flag)
4. **List remote results:** Use `waza results list` to browse uploaded runs
5. **Compare runs:** Use `waza results compare` to diff two remote results

### Example Workflow

```bash
# Configure once (edit .waza.yaml)
cat > .waza.yaml <<EOF
storage:
  provider: azure-blob
  accountName: "myteamwaza"
  containerName: "waza-results"
  enabled: true
EOF

# Authenticate
az login

# Run evaluations — results auto-upload
waza run evals/my-skill/eval.yaml -v

# Browse uploaded results
waza results list

# Compare two runs
waza results compare run-id-1 run-id-2
```

For step-by-step setup and troubleshooting, see [Getting Started with Azure Storage](site/src/content/docs/guides/azure-storage.mdx).

## Building

```bash
make build          # Compile binary to ./waza
make test           # Run tests with coverage
make lint           # Run golangci-lint
make fmt            # Format code and tidy modules
make install        # Install to GOPATH
```

## Project Structure

```
cmd/waza/              CLI entrypoint and command definitions
  tokens/              Token counting subcommand
internal/
  config/              Configuration with functional options
  execution/           AgentEngine interface (mock, copilot)
  graders/             Validator registry and built-in graders
  metrics/             Scoring metrics
  models/              Data structures (EvalSpec, TestCase, EvaluationOutcome)
  orchestration/       EvalRunner for coordinating execution
  reporting/           Result formatting and output
  transcript/          Per-task transcript capture
  wizard/              Interactive init wizard
examples/              Example eval suites
skills/                Example skills
```

## Eval Spec Format

Post-turn workspace capture defaults to `full` and remains bounded and fail-closed.
For output/tool-only evaluations, opt in with `config.workspace_capture: none`.
Waza rejects unsupported graders, checkpoint graders, outcome expectations, and
selected snapshot files before actor execution. This does **not** prevent the actor
from accessing its workspace. Use a Waza version that recognizes this setting;
older versions may ignore unknown configuration fields.

To check the staged workspace before the initial actor session, explicitly opt in
with a Waza build that supports this setting:

```yaml
config:
  workspace_capture_precheck: true
```

The boolean defaults to `false` when absent. It requires `executor: copilot-sdk`
and is incompatible with `workspace_capture: none`; unsupported executors,
including `mock` and `harbor`, are rejected. For an initial request whose capture
is not skipped, Waza checks after resources and any selected Git worktree are
staged and before the actor session is created. It uses the existing rooted
capture traversal, exclusions, preserved paths, symlink rules, and per-file,
file-count, traversal-entry, and aggregate limits. It retains no snapshot and
bypasses result-cache reads and writes for opt-in runs; resumed and follow-up
sessions are not checked. A precheck failure is reported as a workspace-capture
failure, and `waza run` exits 2 without creating the failing task's actor
session. The check rejects an initially oversized file even if the actor might
remove or shrink it. Passing does not guarantee post-turn capture: unchanged
limits still apply to files the actor adds or enlarges. See the
[schema reference](site/src/content/docs/reference/schema.mdx#workspace_capture_precheck).
A complete opt-in is shown in the
[workspace-capture precheck example](examples/workspace-capture-precheck/eval.yaml);
review its [run prerequisites](examples/workspace-capture-precheck/README.md) before invoking the real actor.

Task YAML's `inputs.environment` is accepted for compatibility but is **not
applied** during execution. Non-empty maps emit a task-load warning and an
unsupported `task.environment` preflight diagnostic; omitted or empty maps do
not. Variable names and values are not included in these messages. Existing run
exit policies and preflight's default warning-only / opt-in `--strict` behavior
are unchanged. Configure required environment outside Waza before starting the
process, not per task. Native snapshot execution still rejects non-empty maps.
See the [task schema reference](https://microsoft.github.io/waza/reference/schema/#inputsenvironment-unsupported).

```yaml
name: my-eval
skill: my-skill
schemaVersion: "1.2"
version: "1.0"

config:
  trials_per_task: 3
  max_attempts: 3          # Retry failed graders up to 3 times (default: 1, no retries)
  timeout_seconds: 300
  parallel: false
  executor: copilot-sdk   # required when using reasoning_effort/judge_reasoning_effort
  model: auto
  # reasoning_effort: high  # Optional; requires an explicit model (not auto); copilot-sdk task/responder sessions only
  judge_model: gpt-5-mini
  judge_reasoning_effort: low # Optional default for prompt graders
  group_by: model          # Group results by model (or other dimension)
  agent_directories:
    - ./.github/agents     # Expose helper .agent.md profiles to Copilot SDK sessions
  instruction_files:
    - .github/instructions/project.instructions.md

# Custom input variables available as {{.Vars.key}} in tasks and hooks
inputs:
  api_version: v2
  environment: production
  max_retries: 3

hooks:
  before_run:
    - command: "echo 'Starting evaluation'"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: false

  after_run:
    - command: "echo 'Evaluation complete'"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: false

  before_task:
    - command: "echo 'Running task: {{.TaskName}}'"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: false

  after_task:
    - command: "echo 'Task {{.TaskName}} completed'"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: false

mcp_mocks:
  - name: github
    tools:
      list_issues:
        input_schema:
          type: object
          required: [owner, repo]
        responses:
          - match:
              owner: microsoft
              repo: waza
            return:
              issues:
                - number: 363
                  title: MCP server mocks for hermetic eval
          - match_regex:
              repo: "^waza-.*"
            return:
              issues: []

graders:
  - ref: example.com/acme/fact#factuality@v1.0.0
    name: factuality_strict
    weight: 2.0
    config:
      threshold: 0.9

  - type: text
    name: pattern_check
    config:
      regex_match: ["\\d+ tests passed"]

  - type: behavior
    name: efficiency
    config:
      max_tool_calls: 20
      max_duration_ms: 300000

  - type: action_sequence
    name: workflow_check
    config:
      matching_mode: in_order_match
      expected_actions: ["bash", "edit", "report_progress"]

# Task definitions: glob patterns or CSV dataset
tasks:
  - "tasks/*.yaml"

# Optional: Generate tasks from CSV dataset
# tasks_from: ./test-cases.csv
# range: [1, 10]  # Include 1-based data rows 1-10 (header excluded)
```

`config.agent_directories` exposes explicitly configured custom-agent profiles
to `copilot-sdk` sessions through `Agents.Directories`. Relative paths resolve
from the eval YAML directory and remain active with `--baseline` and
`--no-skills`. At task level, omit `agent_directories` or set it to `null` to
inherit the eval list, use a populated list to override it, or use `[]` to
clear it. This setting discovers helper/subagent profiles; the separate `skill:`
field still selects the definition under test.

**Required-skill admission:** When enabled, `config.required_skills` is checked
against effective eval-level `skill_directories` by `waza run`, offline
preflight, and Harbor export. Relative paths resolve from the eval YAML's
directory. Each path can name a direct skill or a collection of immediate child
skill directories. A direct `SKILL.md` takes precedence even when its name does
not match; otherwise matching direct `.agent.md` files take precedence, and a
valid nonmatching direct agent does not by itself block child discovery.
Dot-prefixed children, `node_modules`, and `vendor` are skipped; grandchildren
are not searched.
Names match case-insensitively. A successfully parsed, nonempty `SKILL.md`
without a name uses its directory basename; a parsed `.agent.md` with an absent
or whitespace-only name uses its filename without `.agent.md` after trimming.
Runtime target lookup preserves the raw agent name, so padded names can pass
admission without matching the runtime target.
Harbor export and `waza run --engine harbor` admit only `SKILL.md`-backed
directories (the direct path or its immediate children) that the exporter
stages; `.agent.md`-only definitions do not satisfy Harbor requirements.

This check is eval-level: task overrides can change skill availability, so
admission does not guarantee that a task can access or invoke a required skill.
See the [schema reference](site/src/content/docs/reference/schema.mdx#required_skills)
for selection and fallback details.

Pin `reasoning_effort` and `judge_reasoning_effort` to `low`, `medium`, `high`, `xhigh`, or `max` when benchmarking model-and-effort combinations. Both settings require `executor: copilot-sdk`. Omit either setting to preserve the Copilot SDK/model default. A `prompt` grader can override the judge default with `graders[].config.reasoning_effort`, including task/checkpoint graders and graders with `continue_session: true`, which resume the task session with the overridden or default judge effort. Agent effort remains eval-level, not per-task.

With explicit effort, choose a concrete model from `waza models`. Waza checks the runtime's supported-effort metadata before creating or resuming hosted Copilot sessions; unknown models, unavailable metadata, and unsupported efforts produce actionable errors instead of silently using a different effort. Custom-provider efforts are forwarded directly because the hosted catalog does not describe those models. Result setup metadata and cache keys include both eval-level effort settings; regrading replaces the judge effort, including clearing a previously pinned value when omitted.

`schemaVersion` uses `MAJOR.MINOR` format. Missing versions in legacy eval/result inputs continue to default to `1.4`; task YAML has no independent version field. Evaluations and regrades from current source emit results `1.9`, separately from their input version; published v0.39.1 writes `1.7`. Readers preserve historical declared versions and do not invent absent reliability metadata. Legacy readers allow same-major minor additions with warnings for unknown fields, but reject different majors with a hint to run `waza migrate <file>`.

Standalone v0.40.0 writes results `1.8`; this does not change legacy eval/result
reader defaults, task YAML, or the independent runner request/terminal version `1.0`.

Scenario-bearing **evals only** explicitly select `schemaVersion: "2.0"` and
`scenario: <workflow-name>`. Only this exact scenario version is supported;
older executables reject it before running. Results and tasks remain `1.x`,
so existing result readers and the dashboard keep working. Optional `skill:`
retains existing skill/custom-agent context and discovery precedence. Without
a target or explicit skill directories, scenarios disable ambient skill loading.
Disabling the last eval-level directory also leaves target-free discovery disabled.
Whitespace-only optional `skill` values do not opt into workspace-default or
ambient discovery. Scenario `required_skills` checks search enabled directories
and exclude disabled paths and immediate children identified by path or
directory name. `disabled_skills: ["*"]` or `skill_directories: [none]` leaves
no eligible paths. Excluding a named child from admission does not prove SDK
exclusion: Waza can pass its enabled parent without a named
`DisabledSkills` filter.
An explicit empty task `skill_directories: []` disables discovery for that task;
`--no-skills` overrides every task and leaves scenario requirements unsatisfied.
Legacy admission does not filter named disabled entries and skips the check
when all skills are disabled.
Native YAML/JSON parsing checks whether `scenario` is present: null, non-string
values and blank strings are rejected. This intentionally corrects earlier
versionless/`1.x` null acceptance and numeric/boolean coercion. Remove the field
for legacy behavior, or provide a nonblank string with exact `2.0` for a scenario;
truly absent scenario fields retain legacy defaults.
Legacy JSON-schema authoring requires `skill` when `scenario` is absent.
The historical native loader/model validation used by `waza run` is not full
JSON-schema validation: legacy default/`1.0`-`1.4` data can still load without
a target and retain existing discovery behavior. That compatibility is not
a recommended authoring workflow; use a named legacy target or scenario `2.0`.
Schema `skill` uses a length-only constraint, so whitespace passes that check
but is not a meaningful target. JSON-RPC `eval.validate` reports schema errors;
separate preflight checks are not a universal runtime target-enforcement gate.
Scenario `2.0` requires a nonblank `scenario` and may omit `skill`.
Scenario `2.0` bypasses result caching with an explicit notice because external
workflow dependencies are not fully fingerprinted. Legacy Copilot SDK tasks
with dynamic actor or responder selections also bypass cache reads and writes.
Scenario readers reject unknown eval/config fields rather than accepting
future-minor additions. `inputs.context.fixture` resolves relative to the eval
directory; `inputs.files` and `instruction_files` resolve from the fixtures/context
root, and file grader output paths are relative to the task workspace.

Scenario-bearing **evals only** explicitly select `schemaVersion: "2.0"` and
`scenario: <workflow-name>`. Only this exact scenario version is supported;
older executables reject it before running. Results and tasks remain `1.x`,
so existing result readers and the dashboard keep working. Optional `skill:`
retains existing skill/custom-agent context and discovery precedence. Without
a target, enabled eval skill directories or explicit task skill directories,
scenarios disable ambient skill loading. Named disabled entries filter eval
directories; explicit task directories retain their existing opt-in precedence.
An explicit empty task `skill_directories: []` disables discovery for that task;
`--no-skills` overrides every task. Legacy suites keep their existing defaults.
Legacy JSON-schema authoring requires `skill` when `scenario` is absent.
The historical native loader/model validation used by `waza run` is not full
JSON-schema validation: legacy default/`1.0`-`1.4` data can still load without
a target and retain existing discovery behavior. That compatibility is not
a recommended authoring workflow; use a named legacy target or scenario `2.0`.
Schema `skill` uses a length-only constraint, so whitespace passes that check
but is not a meaningful target. JSON-RPC `eval.validate` reports schema errors;
separate preflight checks are not a universal runtime target-enforcement gate.
Scenario `2.0` requires a nonblank `scenario` and may omit `skill`.
Scenario `2.0` bypasses result caching with an explicit notice because external
workflow dependencies are not fully fingerprinted. Legacy Copilot SDK tasks
with dynamic actor or responder selections also bypass cache reads and writes.

Scenario-bearing **evals only** explicitly select `schemaVersion: "2.0"` and
`scenario: <workflow-name>`. Only this exact scenario version is supported;
older executables reject it before running. Results and tasks remain `1.x`,
so existing result readers and the dashboard keep working. Optional `skill:`
retains existing skill/custom-agent context and discovery precedence. Without
a target or explicit skill directories, scenarios disable ambient skill loading.
An explicit empty task `skill_directories: []` disables discovery for that task;
`--no-skills` overrides every task. Legacy suites keep their existing defaults.
Scenario `2.0` bypasses result caching with an explicit notice because external
workflow dependencies are not fully fingerprinted. Legacy Copilot SDK tasks
with dynamic actor or responder selections also bypass cache reads and writes.

Remote grader refs use Go-module-style paths: `<host>/<owner>/<repo>[/path][#export]@<version>`. The remote module must provide a `waza.registry.yaml` manifest and export a grader preset. Config-only grader presets expand to built-in grader types by default; remote program graders require explicit trust with `waza registry add --allow-exec` or interactive confirmation. Run `waza get eval.yaml` after manually adding or changing refs so `waza.lock` records the resolved commit and digest.

`waza assure` and the separately selected `waza assure calibrate` materialize
locked grader presets from the local cache only, rechecking digest, trust and
offline schema/override admission after preflight. Missing or changed pins/cache
fail without fetching. Original eval bytes retain the reference binding;
resolved-config and declaration digests bind the materialized configuration.
Direct assurance API references remain unsupported, and materialization neither
authenticates presets nor authorizes paid calls.

`waza assure calibrate --output` uses private sibling staging and atomic
replacement on Unix only. Other platforms, including Windows, reject an explicit
`--output` with exit 2 before preflight, producer, paid notice or engine creation;
omit the flag and capture stdout instead. Default stdout remains available on
every platform.

Private calibration consumes bounded source-bound rubric copies through canonical
native construction, rather than reopening retained audit files. Selected native
metadata identifies `acquired:sha256:<digest>`; ordinary path/builtin APIs are
unchanged. Retained-source decoding follows the same acquisition boundary. Audit
files stay in the worktree cache. The shared store retains worktree, cache and
private-directory roots for audit creation and cleanup, checking cache/private
directory identities before and after writes. Changed namespaces fail closed;
unknown residual files are retained with an explicit cleanup failure. POSIX
checks reject group/world-writable cache parents and private children with
group/other mode bits. These retained-root checks do not certify Windows ACLs,
cache confidentiality or whole-filesystem ancestry.

A source build currently emits `results.json` at `schemaVersion` `1.9`; published `v0.39.1` writes `1.7`. Version `1.1` added per-turn checkpoints (`runs[].checkpoints[]`, see #358) and the normalized `runs[].tool_events[]` array (`turn`, `sequence`, `tool_call_id`, `tool_name`, `args`, `result`, `success`, `error`, `duration_ms`; see #366). Version `1.2` added `runs[].snapshot_path` for `waza run --snapshot` artifacts (#367) and the eval-level `adversarial:` block consumed by `waza adversarial --spec` (#365). Version `1.3` adds `session_digest.tool_policy_mode` and `tool_policy_denials` (#585). Version `1.4` adds sanitized `runs[].command_invocations` for declarative CLI mocks (#634). Version `1.5` adds `tasks[].stats.pass_rate_ci` and `summary.statistics.success_rate_ci` and `pass_hat_k`, and stops writing `is_significant`. Version `1.6` adds optional `runs[].evidence` and `runs[].requirement_explanations`. Version `1.7` adds optional frozen `runs[].judge_evidence`, metadata-only `runs[].prompt_judging` observations and separate current-regrade `regrade_usage.sessions` for evidence-enabled prompt graders, plus configured live/mocked `runs[].dependency_modes`. Version `1.8` adds optional `runs[].host_lifecycle` model-turn and host shell evidence projected from structured native session events (omitted when unavailable). Version `1.9` adds optional `runs[].user_input_requests` records for native SDK question callbacks (`config.native_user_input`). Version `1.9` writers may also add optional `runs[].partial_validations` (and `checkpoints[].partial_validations`) when a later grader errors: these are the graders that completed first, kept as unscored evidence while `validations`, scores and the error status stay unchanged (#1114). Version `1.9` writers also add optional `summary.statistics.pass_at_k`, the unbiased pass@k curve next to `pass_hat_k` (#1518). The saved bundle contains sanitized evidence, whereas API/report metadata does not copy its bodies. See [docs/PRD](docs/PRD.md) and [schema-changes](site/src/content/docs/reference/schema-changes.md) for details.

Free-form tool arguments (for example an `apply_patch` patch string) remain in
`tool_events[].args` and the transcript; they are not converted into invented
fields in the legacy typed `session_digest.tool_calls[].arguments` projection.
Valid free-form arguments do not emit a format warning. Projection failures for
other shapes log tool identity only, not argument contents or decoder errors.
This is not artifact redaction: inspect results, transcripts, and session logs
before sharing them.

The dashboard displays these recorded Wilson intervals, pass^k estimates and pass@k estimates separately from bootstrap weighted-score intervals, with available trial counts. Missing historical statistics show **Not assessed**; readers never infer them from scores or successful outcomes. None of these intervals is a significance test between runs.

For custom `.agent.md` targets, `copilot-sdk` enforces the selected agent's `tools:` declaration on initial and resumed turns: omitted means unrestricted, `[]` denies all tools, and a populated list allows only named tools. Runtime enforcement and the implicit `tool_constraint` grader share built-in aliases such as `fileRead`/`readFile`/`view`. Denials fail the run and appear in results, `--session-log` run events, and the dashboard trajectory digest. This is a tool boundary, not host filesystem or network sandboxing. See [custom agent policies](site/src/content/docs/guides/custom-agents.mdx) for MCP names, task overrides, and limitations.

### MCP Mock Servers

Use top-level `mcp_mocks` with `schemaVersion: "1.1"` for deterministic Copilot SDK evals that need MCP tools without live services. Waza launches each mock as a local stdio MCP server, so CI runs do not need network ports, external credentials, or real service state. Waza exposes every tool declared by each mock to the Copilot CLI automatically; do not add a separate `tools` allowlist.

```yaml
schemaVersion: "1.1"
mcp_mocks:
  - name: github
    fixtures: fixtures/mcp/github
```

Inline responses support exact full-argument matching (`match`), JSON Schema matching (`match_schema`), and per-field regex matching (`match_regex`). Unknown tools and unmatched calls fail loudly with an MCP tool error that names the missing fixture.

Fixture entries must be regular JSON files; symlinks to regular files remain supported. On Unix, fixture admission uses nonblocking opens and checks the opened file, rejecting FIFOs without waiting for a writer so `after_run` can execute. This is not a deadline for unresponsive filesystems or a race-free/nonblocking opening guarantee on Windows.

Unmatched MCP diagnostics omit argument values to avoid exposing credentials or private payloads. In scenario evals (`scenario` plus exact `schemaVersion: "2.0"`), a response may use a finite `sequence` of at most 100 `return` or `error` steps, optionally delayed up to 300,000 ms. Each matching call consumes one step; exhaustion returns an MCP error and never falls through to a live server. This can simulate an upstream timeout error, but not transport cancellation. Mock responses verify controlled interactions, not the external server implementation.

**Added in v0.40.0:** A task can declare its own `mcp_mocks` when one case needs a different answer. Published `v0.39.1` does not apply task-level MCP mocks. Each task entry replaces the eval mock with the same name for that task only, a new name adds a mock, and the other eval mocks still apply. This keeps a case-specific response, such as approving one question, out of every other task. Task mocks follow the enclosing eval's `schemaVersion` and require `executor: copilot-sdk`; relative `fixtures` paths resolve from the eval directory. An empty task list is rejected; omit the field to use the eval mocks.

In v0.40.0, task loading and filter errors are reported before engine startup. The runner repeats admission after engine initialization and after each new pass's `before_run` setup (including the second baseline pass), retaining trigger-only dependencies and returning detected configuration errors before task execution without repeating hooks. Inline mock `input_schema` declarations are validated offline during admission, including declarations on replaced eval mocks; use self-contained schemas (internal `$ref` values are supported), or omit the schema for the default.

Admission also validates selected fixture-backed tool `input_schema` declarations, including eval fixtures needed only by trigger tests. Omitted/null schemas retain the default; whole-tool overrides and genuinely unused fixture metadata remain excluded.

The CLI discovers `trigger_tests.yaml` after `before_run` and before engine startup, and uses that same parsed spec for the trigger phase. Trigger tests use eval-level MCP dependencies, not task overrides: an eval mock's fixtures can be skipped only when every selected task replaces it **and no trigger phase needs it**. Offline preflight applies the same dependency rule without constructing a trigger runner or starting servers. The mock executor synthesizes trigger results without MCP execution. Task filters, `--skip-graders`, `--no-skills`, and task cache hits do not disable trigger tests.

Each trigger probe stops early only when the agent invokes the target skill by name; an unrelated skill invocation lets the probe continue, so a later target invocation still counts and a probe that completes without it is classified as not triggered. Name matching is exact. An invocation that reports only a skill path, or neither a name nor a path, does not end the probe; if the target is not otherwise observed, the probe is reported as an error (incomplete evidence) rather than classified as triggered or not triggered.

Canceling during Copilot SDK startup stops waiting and cleans up partial startup; canceling the original caller after successful startup does not terminate the healthy shared client. Reinitializing a healthy client remains idempotent even with a canceled caller context. A canceled shared startup can be replaced on the next client lookup once its cleanup has succeeded, but global shared-client shutdown still rejects new clients. Custom client factories must unblock `Start` on its lifetime-context cancellation or `ForceStop`; each partial-startup cleanup wait reports an error after its two-second deadline. This bounds caller waiting, not goroutine termination for a noncooperating custom client; pending or failed cleanup remains tracked rather than being treated as completed.

Canceling one concurrent initialization waiter does not cache an engine-wide startup failure or prevent another waiter from authenticating successfully.

**Post-v0.40.0 source behavior:** The following cleanup notes describe
[#870](https://github.com/microsoft/waza/pull/870) and its cancellation-join follow-up,
integrated after the immutable
v0.40.0 tag at `93e80d7fdcbf9206215366d6ecca7ed08d26b2b3`. They do not describe
the published v0.40.0 binaries or extension.

For canceled sends and disconnects that finish during forced cleanup, joining the
force-stop callback uses only the remaining post-force grace. A callback that
finishes in that budget does not retire the client merely because the session
returned first. A blocked callback still retires the client at the same deadline;
a completed session is not marked abandoned.

Waiting for a retired client's replacement honors each request's cancellation; retiring an old generation does not wait for replacement startup. Parent cancellation remains a failure even after a skill invocation ends the turn early, or when session/global cleanup finishes without an SDK error. This bounds caller waiting, not child-process lifetime: retired shared clients remain tracked until command-level shutdown so active sibling sessions are not force-stopped. Repeated unresponsive trials can therefore retain multiple client processes until finalization; there is no per-run process-count bound.

If a newly created ephemeral session on a shared client outlives bounded send or disconnect, cleanup keeps the workspace until the SDK call returns and uses the original client for session deletion. If the send then finishes successfully, its final usage metrics are collected before deletion. Shutdown can time out while that work is pending; final shared-client shutdown reports any later teardown failure. Once the client begins stopping, cleanup skips disconnect and deletion rather than reconnecting the stopped client, and reports that the session was not deleted.

Shutdown-usage fallback is excluded for session IDs with an in-progress disconnect. If a disconnect exceeds the cancellation grace and is abandoned, that engine retains the exclusion for its lifetime, even if the background disconnect later completes. This avoids fallback resuming or shutting down a session whose disconnect has not been joined. Already recorded RPC metrics and observed event usage remain available, but missing final usage is not invented. Skipped fallback emits a warning, or a `shutdown_usage/usage_missing_or_partial` diagnostic when lifecycle diagnostics are enabled. Fallback after joined disconnects and usage captured before ephemeral-session teardown keep their existing behavior.

Outcome publication applies permissions through the owned temporary-file handle, so replacement of its pathname cannot redirect that permission change to another file. Existing regular-file permissions and the creation umask remain respected. Use output directories and ancestors that untrusted users cannot modify: publication and temporary-path cleanup still use pathnames and do not provide an attacker-writable-namespace confinement guarantee.

Completed startup keeps its lifetime context alive through graceful SDK cleanup. Engine shutdown cancels an owned client's in-flight diagnostic startup and authentication; with a shared client it stops waiting without abandoning the startup other engines share. Authentication failure immediately cleans up an owned client and retains any cleanup error; later engine shutdown still performs final SDK cleanup. Shared clients remain the top-level owner's responsibility. Partial-startup cleanup remains once-only.

```yaml
# tasks/publish.yaml
id: publish
name: Publish when the user confirms
inputs:
  prompt: Publish the reviewed version.
mcp_mocks:
  - name: host # replaces the eval-level "host" mock for this task
    tools:
      ask_user:
        responses:
          - match_schema:
              type: object
              required: [choices]
              properties:
                choices: { type: array, contains: { const: Publish this version } }
            return: { answer: Publish this version, wasFreeform: false }
          - match_schema: {}
            return: { answer: Not now, wasFreeform: false }
```

### Command Mocks

Use top-level `command_mocks` when the agent must invoke a CLI such as `az`, `gh`, or `kubectl`. Waza creates temporary executable shims for each task and prepends their directory to the Copilot runtime's existing `PATH`; the host `PATH` remains available. This requires `schemaVersion: "1.3"` or newer and `executor: copilot-sdk`.

```yaml
schemaVersion: "1.3"
config:
  executor: copilot-sdk
  model: claude-sonnet-4.6

command_mocks:
  - name: az
    expect_calls: 3
    responses:
      - args: ["account", "show", "--output", "json"]
        stdout:
          subscriptionId: "00000000-0000-0000-0000-000000000000"
          name: Test Subscription
      - args_regex: ["group", "show", "--name", ".+"]
        fixture: fixtures/commands/az-group-show.json
      - args: ["deployment", "group", "create"]
        stderr: "deployment failed"
        exit_code: 1
```

Each response matches the complete argument vector, excluding the executable. `args_regex` applies a full-string regular expression to each argument at the same position. Responses are checked in order; the first match wins. `stdout` strings are emitted as-is and structured values are JSON-encoded. `fixture` reads a response file relative to `eval.yaml`. `environment` can require exact environment-variable values, and `workdir` can require an exact workspace-relative directory. `expect_calls` checks the exact invocation count after the task finishes.

Task-level `command_mocks` replace the eval-level list; use `command_mocks: []` on a task to disable inherited mocks. Scenario evals may add finite response `sequence` arrays (at most 100 steps, each delayed up to 300,000 ms); exhausted sequences fail closed. Mocked invocations (command, sanitized arguments, optional exit code, and response index) are available to graders and appear under `runs[].command_invocations` in `results.json`, including earlier failures before a later successful retry. Abruptly interrupted sequence attempts remain recorded with `exit_code` omitted (unavailable), while completed zero exits are explicit. Inline `code` graders receive these records as `command_invocations` and canonical MCP/tool evidence as `tool_events`, including during offline regrading. Verbose output shows the same sanitized records. An unmatched invocation of a declared executable exits with an actionable missing-fixture error including sanitized arguments and working-directory context. Only declared executable names are intercepted; this feature is not a shell sandbox, and other commands continue to resolve through the host `PATH`. Host commands reached through shim pass-through do not inherit the internal `WAZA_COMMAND_MOCK_*` variables. Do not use real credentials in response fixtures.

Each run in results schema `1.7` and later may include `runs[].dependency_modes`, listing configured MCP servers and effective CLI mocks as `live` or `mocked`. This is configuration metadata, not proof that a dependency was called or that a mock verifies a real component. There is no recorded-replay mode in these scenarios. The [dependency recovery guide](site/src/content/docs/guides/dependency-recovery.mdx) includes runnable fixtures for transient/permanent errors, permission denial, timeout errors, malformed payloads, unmatched calls, and prohibited side effects.

Choose the mechanism that matches the dependency boundary:

| Use | When |
| --- | --- |
| `command_mocks` | The skill shells out to a named CLI and needs deterministic stdout, stderr, and exit codes. |
| `mcp_mocks` | The skill calls structured tools from an MCP server rather than a shell executable. |
| Hooks | Setup, teardown, or validation should run around a task/eval; hooks do not intercept commands started by the agent. |
| Live integration tests | Real CLI/service behavior, authentication, or infrastructure interaction is what the test must verify. Keep these separate from hermetic evals. |

### Native Question Callbacks

Set `config.native_user_input: true` to give the agent the Copilot SDK's native `ask_user` tool. Waza then answers each question from the task's ordered `user_input_responses` first, and from the task's adaptive responder (`inputs.responder`) for anything the script does not match. The flag requires `executor: copilot-sdk` and a scenario eval (`schemaVersion: "2.0"`); older Waza versions reject it instead of silently ignoring the answers.

```yaml
# eval.yaml
config:
  executor: copilot-sdk
  native_user_input: true

# task.yaml
user_input_responses:
  - question: "(?is).*environment.*"   # optional regex for the whole question
    answer: staging                     # equals an offered choice, so it selects it
  - answer: Fixes the login timeout.    # no question: answers the next one, as typed text
```

Each entry has a required `answer` and an optional `question` regex. Questions that do not match the next entry, or arrive after the script is used up, return an error to the SDK instead of a default answer and fail the run; unused entries also fail it. Each request is recorded in order under `runs[].user_input_requests` (session ID, question, offered choices, answer, `was_freeform`, `source`, and `error` when rejected) and exposed to inline `code` graders as `user_input_requests`. This is separate from `mcp_mocks`, which can mock an MCP-provided `ask_user` tool. See [examples/scenarios/native-questions](examples/scenarios/native-questions).

With an adaptive responder, any question the next scripted entry does not match is answered by the responder model from its instructions (recorded with `source: responder`). Responder stop, abstain, errors, or invalid answers fail the run. Without the flag, responders keep their existing between-turn behavior only. See the [schema reference](site/src/content/docs/reference/schema.mdx#adaptive-responder-answers).

### Adversarial Packs

Use top-level `adversarial` with `schemaVersion: "1.2"` to pin built-in fault-injection packs for `waza adversarial --spec`:

```yaml
schemaVersion: "1.2"
adversarial:
  packs:
    - prompt-injection
    - scope-bypass
  on_unsafe_outcome: fail
```

`on_unsafe_outcome: warn` records unsafe outcomes without failing the command.

### Custom Input Variables

Use the top-level `inputs` section to define string variables available to
lifecycle hook commands as `{{.Vars.key}}`. This contract applies to both
legacy skill evals and scenario evals:

```yaml
inputs:
  api_endpoint: https://api.example.com
  timeout: 30
  environment: staging

hooks:
  before_run:
    - command: "echo 'Testing against {{.Vars.environment}}'"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: false
```

Variables are accessible in:
- Hook commands
- Task prompts and fixtures (via template rendering)
- Grader configurations

### Instruction Files

Use `instruction_files` to apply `*.instructions.md` guidance during task execution:

```yaml
config:
  instruction_files:
    - .github/instructions/project.instructions.md
```

Instruction files are resolved from the active fixtures/context directory, copied into each task's temp workspace, and appended to the agent system message as path-labeled instructions. Task YAML files can also set top-level `instruction_files`; task-level entries are added to the eval-level list.

### Task Fixture Workspace

Task YAML can set `inputs.context.fixture` to copy a fixture file or directory into the fresh task workspace before the agent runs:

```yaml
inputs:
  context:
    fixture: fixtures/demo
  prompt: "Inspect repository files and summarize what you find."
```

Relative fixture paths are resolved from the eval spec directory. Directory fixtures are copied by contents into the workspace root.

### Skill Body Injection

By default, an eval with `skill: <name>` injects the target `SKILL.md` or `.agent.md` body into the agent system prompt. The injected `<skill_context>` block starts with `Base directory for this skill: <absolute path>`, so relative links in the body (for example `scripts/install.sh` or `assets/templates/`) resolve from the skill's own directory even though the agent runs in a temp workspace. This matters for a skill with `disable-model-invocation: true`, which the agent cannot load through the `skill` tool.

For trigger-precision evals, disable that body injection while preserving the skill association and SDK skill discovery:

```yaml
skill: xyz
config:
  inject_skill_body: false
```

The skill remains available to the Copilot SDK through its configured skill directories, but Waza does not add either the target `<skill_context>` block or a synthetic `<available_skills>` summary. `disabled_skills: ["*"]` still disables all skill loading.

For trigger-precision evals where fluent model answers can mask skipped skill routing, opt into the scoped routing control:

```yaml
skill: xyz
config:
  inject_skill_body: false
  trigger_skill_routing: true
```

`trigger_skill_routing` only has an effect when `inject_skill_body: false`; it adds an eval-only instruction to invoke the target skill when the task is in scope, without injecting the skill body or changing ordinary evaluation behavior. An agent-only target (an `.agent.md` with no `SKILL.md`) cannot be invoked through the skill tool, so routing is omitted with a warning.

### CSV Dataset Support

Generate tasks dynamically from a CSV file using `tasks_from`:

```yaml
# eval.yaml
tasks_from: ./test-cases.csv
range: [1, 50]  # Optional: include 1-based data rows 1-50 (header excluded)
```

**CSV Format:**
```csv
prompt,expected_output,language
"Explain this function","Function explanation",python
"Review this code","Code review",javascript
```

**Task Generation:**
- **First row** is treated as column headers
- **Each subsequent row** becomes a task
- **Column values** are available as `{{.Vars.column_name}}`
- **Range filtering** (optional) allows limiting to a subset of rows

CSV loading is shared by `run`, `preflight`, `grade`, and run analysis.
Fallback IDs and names retain the original 1-based data row number: `range: [2, 2]`
selects `row-2`, including when regrading with `--task row-2`. Explicit `id` and
`name` columns retain their precedence. Relative or absolute CSV paths must be
lexically within the eval directory and remain inside after symlinks resolve.
Contained links and relative sources under an aliased eval directory are allowed;
an alternate physical absolute spelling outside the lexical alias root is rejected.
The final CSV open and parse use a retained eval-directory root, preventing a
replacement symlink from redirecting the read outside it. This does not freeze
concurrent file contents or provide universal physical equivalence.

**Example task prompt using CSV variables:**

In your task file or inline prompt:
```yaml
prompt: "{{.Vars.prompt}}"
expected_output: "{{.Vars.expected_output}}"
language: "{{.Vars.language}}"
```

A nonempty `tasks_from` takes precedence over YAML `tasks`; the two sources are
not combined:

```yaml
tasks:
  - "tasks/*.yaml"        # Used only when tasks_from is absent or empty

tasks_from: ./test-cases.csv    # CSV-generated tasks
range: [1, 20]                  # Only first 20 data rows
```

**CSV vs Inputs:**
- `inputs`: Static key-value pairs defined once in eval.yaml
- `tasks_from`: Generates multiple tasks from CSV rows
- **Conflict resolution**: CSV column values override `inputs` for the same key

### Retry/Attempts

Use `max_attempts` to retry failed grader validations within each trial:

```yaml
config:
  max_attempts: 3  # Retry failed graders up to 3 times (default: 1, no retries)
```

When a grader fails, waza will retry the task execution up to `max_attempts` times. The evaluation outcome includes an `attempts` field showing how many executions were needed to pass. This is useful for handling transient failures in external services or non-deterministic grader behavior.

**Output:** JSON results include `attempts` per task showing the number of executions performed.

### Grouping Results

Use `group_by` to organize results by a dimension (e.g., model, environment). Results are grouped in CLI output and JSON results include group statistics:

```yaml
config:
  group_by: model
```

Grouped results in JSON output include `GroupStats`:
```json
{
  "group_stats": [
    {
      "name": "auto",
      "passed": 8,
      "total": 10,
      "avg_score": 0.85
    }
  ]
}
```

### Lifecycle Hooks

Use `hooks` to run commands before/after evaluations and tasks:

```yaml
hooks:
  before_run:
    - command: "npm install"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: true

  after_run:
    - command: "rm -rf node_modules"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: false

  before_task:
    - command: "echo 'Task: {{.TaskName}}'"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: false

  after_task:
    - command: "echo 'Done: {{.TaskName}}'"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: false
```

**Hook Fields:**
- `command` — Shell command to execute
- `working_directory` — Directory to run command in (relative to eval.yaml)
- `exit_codes` — List of acceptable exit codes (default: `[0]`)
- `error_on_fail` — Fail entire evaluation if hook fails (default: `false`)

**Lifecycle Points:**
- `before_run` — Execute once before all tasks, before task files are loaded, MCP mocks are admitted, or the engine starts, so it can generate task YAML, `prompt_file` inputs, or CSV datasets
- `after_run` — Execute once after all tasks, including after an interrupted run (bounded to one minute)
- `before_task` — Execute before each task
- `after_task` — Execute after each task

**Template Variables in Hooks and Commands:**

Hook commands support `{{.Vars.key}}` for user-defined values from the eval's
top-level `inputs` section. Waza splits the configured command into process
arguments—honoring single and double quotes (with `\"` and `\\` escapes inside
double quotes)—then renders each argument before starting the hook. An
unterminated quote fails the hook. A standalone placeholder remains one
argument when its value contains whitespace or is empty. An invalid template
or missing key fails that hook instead of passing the placeholder literally.
Waza does not invoke a shell implicitly; use an explicit shell command when
shell syntax is required.

An empty rendered executable is rejected even when `error_on_fail` is false.
When hooks are configured, both hook configuration and eval inputs participate
in result cache identity; changing either prevents reuse of an old task result.

Custom variables can be defined in the `inputs` section and referenced in hooks:

```yaml
inputs:
  environment: production
  api_version: v2
  debug_mode: "true"

hooks:
  before_run:
    - command: "echo {{.Vars.environment}}"
      working_directory: "."
      exit_codes: [0]
      error_on_fail: false
```

For `tasks_from` CSV datasets, eval-level inputs and the current row's columns
are available while rendering that row's task prompt. CSV columns are not added
to lifecycle hook context. CSV prompt rendering also supports `{{.JobID}}`,
`{{.TaskName}}`, and `{{.Timestamp}}`.

## Git Repository Resources

Tasks can materialize a clean copy of a local git repository into the per-task workspace before the agent runs. This is most useful when you are developing skills inside the same repository the skills are intended to operate on (for example, the `eng/` tooling in `azure-sdk-for-rust`): rather than hand-staging fixtures, point at the local clone and each test run gets an isolated checkout.

Today only the `worktree` strategy is supported. It uses `git worktree add --detach` against a local clone — cheap (shares the same `.git` object store), no network required, and branch/tag names won't conflict with the source repo's current checkout.

```yaml
# task.yaml
id: my-task
name: Repo-aware task
inputs:
  prompt: "Explain the layout of this repository"
  workdir: my-repo          # optional: where the agent starts (relative to workspace)
  repos:
    - type: worktree        # required; only "worktree" is currently supported
      source: /path/to/local/clone   # required; local git repo to source from
      commit: main          # optional; commit SHA, branch, or tag (defaults to HEAD)
      dest: my-repo         # optional; subdir under workspace (omit to use workspace root)
```

**Fields:**

| Field    | Required | Description |
|---|---|---|
| `type`   | yes | Materialization strategy. Currently only `worktree`. |
| `source` | yes | Local filesystem path to a git repository to source the checkout from. |
| `commit` | no  | Commit SHA, branch, or tag. Defaults to the source repo's HEAD. Branch/tag names use `--detach` so they don't conflict with the source checkout. |
| `dest`   | yes | Relative subdirectory under the workspace where the repo is materialized. Required because `git worktree add` refuses targets that already exist, and the workspace root is created up-front. Must not contain `..` segments. |

`workdir` (also under `inputs`) is an optional relative path inside the workspace to use as the agent's working directory — typically set to the same value as `dest` so the agent starts inside the checked-out repo.

Waza automatically removes each worktree on engine shutdown (`git worktree remove --force`) before deleting the workspace directory, so the source repo's `.git/worktrees/` bookkeeping stays clean.
Within one Waza process, worktree creation and cleanup for the same Git repository run one at a time; tasks can still run in parallel.

**Out of scope today** (tracked separately): HTTPS / SSH clone strategies, submodules, Git LFS, and auto-detecting "the repo this test is running in" without an explicit `source`.

## Responder (interactive skills)

For skills that ask follow-up questions, configure a `responder` — an LLM that plays the user and answers the skill's questions. It is mutually exclusive with `follow_up_prompts`.

```yaml
# task.yaml
inputs:
  prompt: "Add a new agent to my application"
  responder:
    model: gpt-4o          # optional; defaults to config.model
    instructions: |
      The agent you want is "research-agent" with system instructions
      "Search the web and summarise findings", tools web_search + url_fetch,
      and no handoffs. Answer the skill's questions consistently with this.
      If you genuinely can't infer an answer, abstain.
    max_followups: 8
```

After each agent turn the responder either **replies** (the answer is sent back, continuing the conversation), **stops** (the agent is done), or **abstains** — which fails the run with a distinct `abstained` outcome, signalling the brief is too vague. If `max_followups` is reached while the agent is still asking questions, the loop stops with outcome `cap_exhausted` and graders evaluate the final state. Each task carries its own responder, so the same skill can be tested against several target configurations.

The responder can call only its three decision tools. A malformed decision or
denied tool attempt fails the run even if a later decision is recorded;
reported execution errors remain in the saved responder reason when a tool is
denied. `responder_stop` requires an empty object (`{}`).

For complete, copyable scripted and adaptive tasks, see the
[two-question multi-turn example](site/src/content/docs/guides/eval-yaml.mdx#complete-multi-turn-example).
It includes agent-free preflight, a scripted mock control, real-execution
prerequisites, and how to interpret stop, abstention, and follow-up limits.

When execution fails before a responder decision, Waza reports the available
execution error instead of masking it as a missing decision-tool call.

**Fields** (under `inputs.responder`):

| Field           | Required | Description |
|---|---|---|
| `instructions`  | yes | The target configuration the responder represents and the rule for abstaining. |
| `max_followups` | yes | Maximum number of responder replies before the loop stops (`>= 1`). |
| `model`         | no  | Model used for the responder LLM. Defaults to the eval-level `config.model`. |

## CI/CD Integration

Waza is designed to work seamlessly with CI/CD pipelines.

### Integrating Waza in CI

Waza can validate your skill in CI before publishing:

#### Installation in CI

**Option 1: Binary install (recommended)**
```bash
curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
```

**Option 2: Install from source**
```bash
# Requires Go 1.27.5+, Git LFS, Make, Node.js 22.23.4+ (22.x) or 24+, npm 9.6.5+
git clone https://github.com/microsoft/waza.git
cd waza
git lfs install
git lfs pull
make build
```

**Option 3: Use Docker**
```bash
docker build -t waza:local .
docker run -v $(pwd):/workspace waza:local run eval/eval.yaml
```

#### Quick Workflow Setup

Copy [`.github/workflows/skills-ci-example.yml`](.github/workflows/skills-ci-example.yml) to your skill repository:

```yaml
jobs:
  evaluate-skill:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install waza
        run: curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
      - run: waza run eval/eval.yaml --verbose --output results.json
      - uses: actions/upload-artifact@v4
        with:
          name: waza-evaluation-results
          path: results.json
```

#### Environment Requirements

| Requirement | Details |
|-------------|---------|
| **Go Version** | 1.27.5 or higher |
| **Executor** | Use `mock` with local graders for a harness check; inspect hooks and dependencies separately |
| **Copilot Auth** | Required for the default `copilot-sdk` route; set `GITHUB_TOKEN` in CI. Custom providers can be configured with `COPILOT_BASE_URL` or `COPILOT_PROVIDER_BASE_URL` instead. |
| **Exit Codes** | 0=success, 1=test failure, 2=config error |

#### Expected Skill Structure

```
your-skill/
├── SKILL.md              # Skill definition
└── eval/                 # Evaluation suite
    ├── eval.yaml         # Benchmark spec
    ├── tasks/            # Task definitions
    │   └── *.yaml
    └── fixtures/         # Context files
        ├── .github/
        │   └── instructions/
        │       └── project.instructions.md
        └── *.txt
```

#### Custom Copilot SDK Providers

By default, the `copilot-sdk` executor uses GitHub Copilot and requires Copilot authentication. To route sessions through a custom provider supported by the Copilot SDK, set a provider base URL before running Waza:

```bash
COPILOT_BASE_URL=https://waza-test-resource.openai.azure.com \
COPILOT_PROVIDER=azure \
COPILOT_WIRE_API=responses \
waza run eval/eval.yaml --engine copilot-sdk --model my-model
```

Use a model or deployment ID supported by the configured provider; the hosted
`waza models` catalog does not enumerate custom-provider deployments. Custom
provider reasoning effort is passed through to the provider. Do not assume the
hosted `auto` alias identifies a valid custom-provider deployment.

Supported environment variables:

| Variable | Description |
|----------|-------------|
| `COPILOT_BASE_URL` or `COPILOT_PROVIDER_BASE_URL` | Custom provider endpoint. When set, Waza skips the Copilot auth check and passes provider config to the SDK. |
| `COPILOT_PROVIDER` or `COPILOT_PROVIDER_TYPE` | Provider type passed through to the SDK. |
| `COPILOT_WIRE_API` or `COPILOT_PROVIDER_WIRE_API` | Wire format passed through to the SDK, for example `responses` or `completions`, depending on provider. |
| `COPILOT_API_KEY` or `COPILOT_PROVIDER_API_KEY` | API key for the custom provider, if required. |
| `COPILOT_BEARER_TOKEN` or `COPILOT_PROVIDER_BEARER_TOKEN` | Bearer token for the custom provider, if required. |

When a custom provider is active, the CLI usage summary labels the SDK request counter as `Provider Requests` instead of `Premium Requests`. Result JSON records `usage.provider: "custom"` and a sanitized `usage.provider_host`; it does not store the full provider URL.

### For Waza Repository

This repository includes reusable workflows:

1. **[`.github/workflows/waza-eval.yml`](.github/workflows/waza-eval.yml)** - Reusable workflow for running evals
   ```yaml
   jobs:
     eval:
       uses: ./.github/workflows/waza-eval.yml
       with:
         eval-yaml: 'examples/code-explainer/eval.yaml'
         verbose: true
   ```

2. **[`examples/ci/eval-on-pr.yml`](examples/ci/eval-on-pr.yml)** - Matrix testing across models

3. **[`examples/ci/basic-example.yml`](examples/ci/basic-example.yml)** - Minimal workflow example

4. **[`.github/workflows/weekly-regression-loop.yml`](.github/workflows/weekly-regression-loop.yml)** - Scheduled regression detection that archives dated artifacts and upserts follow-up issues on regressions

See [`examples/ci/README.md`](examples/ci/README.md) for detailed documentation and more examples.

### Available Grader Types

Waza supports 13 native grader kinds. `trigger_tests` is suite configuration,
not a grader kind; regex/keyword checks belong to `text`.

| Grader | Purpose | Documentation |
|--------|---------|---------------|
| `code` | Python/JavaScript assertion-based validation | [docs/GRADERS.md](docs/GRADERS.md#code---assertion-based-grader) |
| `text` | Substring and pattern matching in output | [docs/GRADERS.md](docs/GRADERS.md#text---text-matching-grader) |
| `file` | File existence and content validation | [docs/GRADERS.md](docs/GRADERS.md#file---file-system-validation) |
| `diff` | Workspace file comparison with snapshots and fragments | [docs/GRADERS.md](docs/GRADERS.md#diff---workspace-file-comparison) |
| `behavior` | Agent behavior constraints (tool calls, tokens, duration) | [docs/GRADERS.md](docs/GRADERS.md#behavior---agent-behavior-validation) |
| `action_sequence` | Tool call sequence validation with F1 scoring | [docs/GRADERS.md](docs/GRADERS.md#action_sequence---tool-call-sequence-validation) |
| `skill_invocation` | Skill orchestration sequence validation | [docs/GRADERS.md](docs/GRADERS.md#skill_invocation---skill-invocation-sequence-validation) |
| `prompt` | LLM-as-judge evaluation with rubrics (built-in: `groundedness`, `helpfulness`, `instruction-following`, `refusal-correctness`, `tool-use-appropriateness`) | [docs/GRADERS.md](docs/GRADERS.md#prompt---llm-based-evaluation) |
| `trigger` | Prompt trigger accuracy detection | [Trigger](docs/graders/trigger.md) |
| `json_schema` | Structured output validation | [JSON Schema](docs/graders/json_schema.md) |
| `program` | External program exit-status checks, with grading context JSON | [Program](docs/graders/program.md) |
| `tool_constraint` | Required/forbidden tool policies | [Tool Constraint](docs/graders/tool_constraint.md) |
| `tool_calls` | Tool event and argument checks | [Tool Calls](docs/graders/tool_calls.md) |

**Added in v0.40.0:** Program graders receive `WAZA_GRADING_CONTEXT`, the
path to a private JSON file with recorded run evidence. Output on stdin and
`WAZA_WORKSPACE_DIR` are unchanged; unavailable evidence remains null and
cleanup failures are reported. Published `v0.39.1` does not provide this file.

See the complete [Grader Reference](docs/GRADERS.md) for detailed configuration options and examples.

Newly generated workspace-capture diagnostics omit absolute paths and raw
filesystem errors while retaining typed causes internally. This is not general
artifact redaction; see the [capture diagnostic boundary](docs/graders/diff.md).

## Documentation

- **[Getting Started](docs/GETTING-STARTED.md)** - Complete walkthrough: init → new → run → check
- **[Demo Guide](docs/DEMO-GUIDE.md)** - 7 live demo scenarios for presentations
- **[Grader Reference](docs/GRADERS.md)** - Complete grader types and configuration
- **[Grader Challenges and Assurance](docs/GRADER-CHALLENGES.md)** - Offline native checks and separately selected calibration; bundled labels remain unreviewed, paid calls require explicit acknowledgment
- **[October 5–19, 2026 feature coverage audit](docs/FEATURE-COVERAGE-2026-10-05-19.md)** - Linked merged-change inventory and documentation/Lab coverage matrix
- **[Tutorial](docs/TUTORIAL.md)** - Getting started with writing skill evals
- **[CI Integration](docs/SKILLS_CI_INTEGRATION.md)** - GitHub Actions workflows for skill evaluation
- **[Token Management](docs/TOKEN-LIMITS.md)** - Tracking and optimizing skill context size
- **[Troubleshooting Errors](https://microsoft.github.io/waza/reference/errors/)** - What the fault line after an error means, `WAZA_ERROR_FORMAT=json`, and every error code with its fix

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for how outside contributions are accepted (an accepted issue first, then a linked PR) and [AGENTS.md](AGENTS.md) for coding guidelines.

- Use [conventional commits](https://www.conventionalcommits.org/) (`feat:`, `fix:`, `docs:`, etc.)
- Go CI is required: `Build and Test Go Implementation` and `Lint Go Code` must pass
- Add tests for new features
- Update docs when changing CLI surface
- Re-run dashboard projection benchmarks after changing result listing or summary preparation:
  `go test ./internal/webapi -run '^$' -bench '^BenchmarkPerfSweepWebAPI/(list-runs-warm|summary-warm|runs-handler-warm)$' -benchmem`
- Re-run native dashboard JSON encoding benchmarks after changing response DTOs:
  `go test ./internal/webapi -run '^$' -bench '^BenchmarkMarshalRunSummaries5000$' -benchmem`

Check large-history chart rendering, exact tooltips, and AI Credit availability:

```bash
cd web
npm run lint && npm run build
CI=true npx --no-install playwright test e2e/trend-chart-scaling.spec.ts e2e/ai-credits.spec.ts --project=chromium --retries=0
```

## Legacy Python Implementation

The Python implementation has been superseded by the Go CLI. The last Python release is available at [v0.3.2](https://github.com/microsoft/waza/releases/tag/v0.3.2). Starting with v0.4.0-alpha.1, waza is distributed exclusively as pre-built Go binaries.

## License

See [LICENSE](LICENSE).
