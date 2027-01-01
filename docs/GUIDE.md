# Waza User Guide

Welcome to **Waza**, a Go CLI for evaluating agent workflows, skills and custom
agents. Author repository, CLI and MCP scenarios, run graded trials and inspect
recorded evidence. Existing skill workflows remain supported.

Begin with [Concepts and learning order](../site/src/content/docs/concepts.mdx),
then the [offline Quick Start](../site/src/content/docs/quick-start.mdx).
Mock trials prove harness wiring, not agent quality. Read the
[authentication and usage prerequisites](../site/src/content/docs/getting-started.mdx#authenticate-before-real-execution)
before model-backed runs. Scenario/preflight/evidence features were introduced in
`v0.39.0` and remain in published `v0.43.0` (December 30, 2026); install the
current release or run `waza update`.
Explicit opt-in and platform limits still apply; see
[availability](../site/src/content/docs/reference/releases.mdx).

## What is Waza?

For opt-in standalone aggregation (released in v0.41.0) over completed
public manifests, see [commands, populations and migration](MANIFEST_AGGREGATION.md).
It does not start agents or recover worker ownership; admission completeness,
terminal outcomes and recorded historical usage remain separate.

Waza helps you:

- **Define agent skills** with comprehensive documentation and behavioral requirements
- **Evaluate custom agents** (`.agent.md` files) with automatic tool constraint validation
- **Create test suites** with realistic test cases and validation rules  
- **Run evaluations** against different AI models to measure skill effectiveness
- **Reuse remote grader presets** with Go-module-style `ref` entries pinned by `waza.lock`
- **Compare results** across models and versions to track improvement
- **Gate CI on regressions** with `waza gate`: it reports the aggregate pass
  rate, golden tasks, and each task that went from passed to not passed
  (`--on-task-regression`), and warns when the two results files come from a
  different eval, skill, model or trial count (`--on-incomparable`). Opt in
  with `--require-complete` to reject candidate execution errors, incomplete
  runs or unverifiable trial coverage. See
  [the CLI reference](https://microsoft.github.io/waza/reference/cli/#waza-gate).
- **Select fixed-design release assessment explicitly** with `compare` or `gate`
  using `--release-policy` and `--collection-dir`; historical results do not
  become fresh paired evidence. Use `compare-plan` with explicit design/
  requirements and `compare-collect` for the offline mock collector, or
  explicitly select `--collector native-copilot` for the bounded,
  potentially paid Copilot SDK profile. See
  [the end-to-end example and limits](CONTROLLED-COMPARISONS.md).
- **Opt in separately to offline assurance** with `compare-assurance-plan`
  and a new exclusive `--output`, then explicitly select `--assurance-contract`
  with `--release-policy` during collection and assessment. Supply current
  per-arm eval/reference inputs and separately selected review-source acceptance.
  Only mock/no-skills/native-text finite authored cases and retained actual
  responses are supported. Both fresh offline1.0 reports, deterministic regrade
  and all base non-assurance conditions must pass; stored report labels are
  never adopted. Unreviewed examples stay nonpassing. Live SDK assurance,
  calibration, paid1.1/billing support and automatic paid validation are not
  supported.
  Frozen base decisions and the API/dashboard still cannot pass required
  assurance; only the explicit outer CLI decision can.
  See [the independent profile](CONTROLLED-COMPARISONS.md#independent-offline-assurance-profile)
  for exact-source-byte versus JSON-v1 bindings and human/JSON output.
- **View metrics** in an interactive dashboard with live results, trends, detailed analysis
  and a separate **Release policies** view of strict collection decisions

Perfect for skill authors, platform teams, and developers building AI-powered applications.

The native source projector, root-free capture reconstruction and attempt
inspection support the explicitly selected native collector; they are not
independent collection modes. Retained local evidence is not independently
witnessed execution, server isolation, authenticated assurance or release
authority. Native durable collection is supported on Linux/macOS only; Windows
supplied-reader checks do not certify writing. See
[the native profile and limits](CONTROLLED-COMPARISONS.md#opt-in-native-copilot-collection).

---

## Dependency recovery scenarios

Scenario evals (`scenario` plus exact `schemaVersion: "2.0"`) support finite
MCP and CLI response sequences. They let eval authors test bounded retries,
honest failure reporting, malformed payload handling and prohibited side effects
without replaying a real CLI or server. Unmatched calls and sequence exhaustion
fail closed. A configured timeout error is not transport cancellation.

Run offline preflight without provider credentials:

```bash
go run ./cmd/waza preflight examples/scenarios/recovery/mcp/eval.yaml
go run ./cmd/waza preflight examples/scenarios/recovery/cli/eval.yaml
```

Execution uses the configured Copilot SDK runtime. `command_mocks` intercept
only declared executable names; other commands may use the host `PATH`. MCP
fixtures do not restrict remote/network access. Result dependency modes describe
configuration, and mocked tests do not establish real component reliability.
See the [dependency recovery guide](../site/src/content/docs/guides/dependency-recovery.mdx)
for fixtures and platform/cancellation boundaries.

## Installation

Choose one of three methods:

### 1. Binary Install (Recommended)

The fastest way to get started on macOS, Linux, or Windows Bash environments such as Git Bash, MSYS2, or Cygwin:

```bash
curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
```

The script auto-detects the environment where Bash is running. If you run this from PowerShell and `bash` resolves to WSL, it installs the Linux binary inside WSL. For native Windows, download `waza-windows-amd64.exe` or `waza-windows-arm64.exe` from the newest stable `vX.Y.Z` CLI release on the [Releases page](https://github.com/microsoft/waza/releases), rename it to `waza.exe`, and place it in a directory on your `PATH`.

This downloads the latest standalone `waza` CLI release, verifies the checksum, and installs the `waza` binary to:
- `/usr/local/bin/waza` (if writable), or
- `~/bin/waza` (if `/usr/local/bin` is not writable)

After installation, verify it works:

```bash
waza --version
```

**Note:** If installed to `~/bin`, add it to your PATH:

```bash
export PATH="$HOME/bin:$PATH"
```

### 2. Install from Source

The `v0.43.0` tag and current source both require **Go 1.27.5+**,
**Git LFS, Make, Node.js 22.23.4+ (22.x) or 24+ (recommended), and npm 9.6.5+**.
`make build` installs locked dashboard dependencies and generates embedded
assets before Go compilation:

```bash
git clone --branch v0.43.0 https://github.com/microsoft/waza.git
cd waza
git lfs install
git lfs pull
make build VERSION=0.43.0
```

In the pinned v0.43.0 checkout above, later builds reuse locked dependencies while
`web/package.json` and `web/package-lock.json` are unchanged. If
`web/node_modules` becomes stale or corrupt, restore it with:

```bash
make web-deps-force
```

Verify installation:

```bash
./waza --version
```

### 3. Azure Developer CLI Extension

If you use Azure Developer CLI (`azd`), install waza as an extension:

```bash
# Add the waza extension registry
azd ext source add -n waza -t url -l https://raw.githubusercontent.com/microsoft/waza/main/registry.json

# Install the extension
azd ext install microsoft.azd.waza

# Verify it works
azd waza --help
```

All waza commands are available under `azd waza`:

```bash
azd waza init my-project
azd waza run eval.yaml
azd waza serve
```

---

## Quick Start

Get a complete evaluation suite running in 5 minutes.

For a repository or CLI workflow without a skill, start directly with:

```bash
waza new eval inventory --scenario --template repository
waza run evals/inventory/eval.yaml
```

This selects the real Copilot SDK executor and requires the normal Copilot
runtime/authentication and may incur charges. `--template cli` uses installed
Git; `--template mcp` uses a harness-only mocked MCP dependency, not
production-service evidence. For these templates, `config.executor: mock`
checks harness wiring, not agent quality. Other evals may use model-backed
graders or external dependencies even with a mock actor. See
[sanitized scenario examples](../examples/scenarios/README.md).

Scaffolding is offline. `waza init` stops with exit code 2 if the target
already contains an invalid `.waza.yaml`; it does not overwrite that file.
From v0.42.3, fresh project defaults use the Copilot
SDK `auto` routing alias; eval scaffolds use the configured project default.
v0.42.2 and earlier scaffolded `claude-sonnet-4.6`. `auto` requests dynamic
selection, not a fixed catalog ID, access entitlement or a successful run.
Existing explicit settings remain unchanged. With hosted Copilot, use
authenticated `waza models` to find an account-available concrete ID, then set
`.waza.yaml` `defaults.model`, the eval's `config.model`, or
`waza run ... --model MODEL_ID`. A concrete ID helps make comparisons more
reproducible but does not make output deterministic. For a
`waza run`/`grade` prompt judge, use `--judge-model MODEL_ID` as the judge
default; an explicit grader `config.model` still takes precedence. Custom
providers use their own model IDs, not the hosted catalog.

Schema-valid authored evals must include a nonempty `config.model`. Native
`waza run` tolerates an omitted field by applying the project default; an
explicit eval model wins, and a run flag overrides it. The saved result's
`config.model_id` records the requested selection, not proof of the model that
ran. Optional `model_used` telemetry is observed separately and can be absent,
`unknown` or `other`. Explicit hosted `reasoning_effort` requires a concrete
model with supported-effort metadata, so omit it with `auto`.

Legacy JSON-schema authoring requires `skill` when `scenario` is absent.
Native loading/model validation used by `waza run` historically accepts legacy
default/`1.0`-`1.4` data with no target and preserves existing discovery.
This compatibility is not the recommended authoring path: use a named legacy
target or a scenario `2.0` workflow. Schema `skill` checks length only;
whitespace passes that check but is not a meaningful target.
JSON-RPC `eval.validate` reports schema violations. Separate preflight checks do not
make native loading equivalent to full schema validation or universally
enforce a target.
Scenario evals require explicit `schemaVersion: "2.0"` and a nonempty string
`scenario`. Tasks/results retain `1.x`. Old executables reject eval `2.0`
before execution. Native YAML/JSON parsing rejects present null/non-string/blank
scenario identities, intentionally replacing earlier null acceptance and scalar
coercion. Remove the field for a legacy suite, or use a nonblank string with
exact `2.0`; truly absent fields retain legacy behavior.
Optional `skill` uses existing skill/custom-agent precedence;
without it or explicit directories, ambient discovery is disabled. An empty
task `skill_directories: []` disables discovery; `--no-skills` overrides all
contexts. Fixtures default to the eval's `fixtures/` directory. `inputs.files`
and `instruction_files` resolve from the fixtures/context root, while
`inputs.context.fixture` resolves relative to the eval directory (the repository
template explicitly sets `fixtures/inventory.txt`). Generated outputs remain
relative to each fresh task workspace.
The scenario task stays under `tasks/` when selected by `files.taskGlob`
(including wildcard-directory globs), otherwise in a matching literal
directory; incompatible globs/suffixes fail before writing. The glob must select
only generated tasks, not evals, fixtures or metadata: use `fixtures/*.yaml`
instead of `fixtures/*`, which also selects `.gitkeep`. Disabling
the last eval skill directory does not re-enable ambient discovery.
Whitespace-only optional `skill` values are absent for scenario discovery and
do not import workspace-default skills. Scenario `required_skills` admission
searches enabled eval-level directories and excludes disabled paths and
immediate children identified by path or directory name.
`disabled_skills: ["*"]`, `skill_directories: [none]`, or `--no-skills`
leaves no eligible paths. Excluding a named child from admission does not prove
SDK exclusion: Waza can pass its enabled parent without a named
`DisabledSkills` filter. Legacy admission does not filter named disabled
entries and skips the check when all skills are disabled. Task overrides can
change availability after admission; a passing check does not guarantee invocation.

Use `config.agent_directories` to expose helper `.agent.md` profiles to
`copilot-sdk` sessions. Relative paths resolve from the eval YAML directory;
Waza passes only explicitly configured roots, including during `--baseline`
and `--no-skills`. A task-level `agent_directories` list overrides the eval
list. Omit it or use `null` to inherit, and use `[]` to clear all eval-level
agent roots for that task. These directories support profiles dispatched by the
SDK `task` tool; they do not replace `skill:`, which selects the definition Waza
evaluates.

For required-skill admission, a configured directory can hold a direct
definition or a collection of immediate child skill directories. A direct
`SKILL.md` takes precedence even when its name does not match; otherwise matching
direct `.agent.md` files take precedence, and a valid nonmatching direct agent
does not by itself suppress child discovery. The search skips dot-prefixed
children, `node_modules`, and `vendor` and does not recurse into grandchildren.
Names match case-insensitively.
For a successfully parsed, nonempty `SKILL.md` without a name, the directory
basename is used; admission trims `.agent.md` names and uses the filename
without `.agent.md` when the result is empty. Runtime target lookup preserves
the raw name, so padded names can pass admission without matching the target. See the
[schema reference](../site/src/content/docs/reference/schema.mdx#required_skills)
for selection and fallback details.

Scenario generation rejects symlinked parents in the selected output path;
replace them with physical directories or choose a physical `--output` path.
Relative output starts at the retained working directory, and absolute output
is checked from the filesystem root (with verified literal macOS `/var` and
`/tmp` system aliases). Directory handles are retained for writes, so replacing
a parent path cannot redirect creation. A failed creation or write rolls back
files created by that attempt through the retained parents, including a partial
file. Replaced files are preserved and cleanup failures are reported explicitly;
empty directories may remain. Renaming an admitted directory may move its
outputs. This is not a filesystem sandbox or whole-directory transaction, and
other scaffolding commands are unchanged.

The repository template uses three file graders: report outcome, absence of
`private.txt`, and exact final `inventory.txt` bytes. The third grader fails on
changed, missing or differently terminated source content; it does not track
transient writes. CLI/MCP templates retain their two existing graders.

Repository generation includes `fixtures/.gitattributes` to keep inventory LF
bytes through Git checkout, or a safe root `.gitattributes` when a custom task
glob selects local metadata. If both paths are selected or collide with the eval
or task, generation fails before writing: narrow the task-directory glob or
choose a different eval filename. Regenerate older suites to adopt this policy;
attributes alone do not rewrite an existing working copy.
`waza migrate evals/inventory/suite.yml` validates a supported scenario YAML
without changing it. Custom `.yaml`/`.yml` filenames require a present scenario
header with exact schema `2.0`; legacy YAML keeps its `eval.yaml`/`eval.yml`
filename convention, and JSON retains results-artifact recognition.

### Step 1: Initialize a Project

Create a new directory and initialize a waza project:

```bash
mkdir my-eval-suite
cd my-eval-suite
waza init
```

You'll be prompted to create your first skill. Enter a name like `code-explainer`, and the scaffolding is automatic. This creates:

```
my-eval-suite/
├── skills/                     # Skill definitions
│   └── code-explainer/
│       └── SKILL.md            # Skill metadata and description
├── evals/                      # Evaluation suites
│   └── code-explainer/
│       ├── eval.yaml           # Evaluation configuration
│       ├── tasks/              # Test case definitions
│       │   ├── basic-usage.yaml
│       │   ├── edge-case.yaml
│       │   └── should-not-trigger.yaml
│       └── fixtures/           # Test data and resources
│           └── sample.py
├── .github/workflows/
│   └── eval.yml                # CI/CD pipeline
├── .waza.yaml                  # Project paths and defaults
├── .gitignore
└── README.md
```

**Skip the prompt?** Use `--no-skill`:

```bash
waza init --no-skill
```

### Step 2: Create a New Skill (if needed)

If you didn't create one during `init`, add a new skill:

```bash
waza new skill code-analyzer
```

This scaffolds a new skill with SKILL.md and eval suite. The interactive wizard will collect metadata (name, description, use cases).

### Step 3: Define Your Evaluation

Edit `evals/code-explainer/eval.yaml`:

```yaml
name: code-explainer
description: "Tests the agent's ability to explain code"
skill: code-explainer
config:
  executor: mock
  model: auto
  trials_per_task: 1
  timeout_seconds: 300
metrics:
  - name: task_completion
    weight: 1
    threshold: 1
graders:
  - type: text
    name: mentions-function
    config:
      regex_match: ["(?i)function"]
tasks:
  - "tasks/basic-usage.yaml"
```

Add test case YAML files in `tasks/`:

```yaml
# tasks/basic-usage.yaml
id: basic-usage
name: Basic usage
description: "Explain a simple Python function"
inputs:
  prompt: "Read sample.py and explain what this function does."
  files:
    - path: sample.py
tags: ["basic", "core"]
```

Task `inputs.environment` is a compatibility field, not implemented per-task
environment configuration. A non-empty map produces a task-load warning and an
unsupported `task.environment` preflight diagnostic without logging variable
names or values. Empty or omitted maps do not warn. Run exit policies are
unchanged; preflight retains default warning-only behavior and opt-in
`--strict` failures. Remove this field and configure required environment
outside Waza before process startup. Native snapshot execution still rejects
non-empty maps.

Add fixtures in `fixtures/`:

```python
# fixtures/sample.py
def greet(name):
    """Return a greeting message."""
    return f"Hello, {name}!"
```

### Step 4: Run the Evaluation

Eval-level `inputs` also supply lifecycle hook arguments via `{{.Vars.key}}`.
Arguments preserve whitespace and explicit empty values; missing variables or
an empty rendered executable fail the hook. Hook configuration and eval inputs
participate in result cache identity when hooks are configured. See the
[hook contract and examples](../site/src/content/docs/guides/eval-yaml.mdx#hooks).

Execute the benchmark:

```bash
waza run evals/code-explainer/eval.yaml --context-dir evals/code-explainer/fixtures -v
```

This mock run tests harness wiring only. To evaluate an agent, select
`copilot-sdk` and review authentication, model access, permissions and possible
charges before running.

Inspect setup without starting any agent, interpreter, hook, mock server, or live
service first:

```bash
waza preflight evals/code-explainer/eval.yaml --context-dir evals/code-explainer/fixtures
waza preflight evals/code-explainer/eval.yaml --format json > preflight.json
waza preflight --workspace
waza preflight --workspace --skills-dir skills --evals-dir evals --eval-file eval.yaml
```

Preflight verifies only local schemas/configuration, task discovery/IDs, paths,
locked cached graders, mock matching, references, and static capability support.
The human summary shows `Executor: unavailable` when the reported executor is
blank; `--format json` preserves the original `executor` string.
For `inputs.repos`, it neither resolves nor inspects the selected Git revision
and neither materializes nor inspects its worktree; `repository.revision` remains
unresolved even when `workspace_capture_precheck` is enabled. The opt-in is a
separate runtime check.
When enabled, preflight also reports `workspace.capture_precheck` as unresolved,
using the normal warning/`--strict` exit policy.
Workspace mode uses the configured skill/evaluation paths and the same native
evaluation discovery and filename precedence as other workspace commands, and
also inspects target-free evaluations, such as scenarios, stored directly in the
evaluations directory or one of its immediate subdirectories.
Relative configured paths resolve from the project configuration directory;
workspace-mode path and filename flags override those settings. `--skills-dir`
also selects the root used to inspect required skills; it does not change the
configuration used by a later `waza run`. Explicit eval-level directories and
disabled skill discovery retain precedence.
If neither skills nor evals are discovered, workspace mode exits 2 with a
`workspace.empty` diagnostic naming the discovery root. In JSON mode, stdout
remains an empty report array and the structured diagnostic goes to stderr.
An admitted skill without an eval retains the empty-report success behavior.
Implicit `.github/skills` discovery starts at the invocation directory, not the
configuration root. If a nested invocation would miss a skill candidate in the
configuration root's `.github/skills`, preflight exits 2 and names that root.
Run from the project root or preflight an explicit eval. Empty directories and
unrelated resources do not trigger this error.
Workspace preflight exits 2 for unavailable symlinks encountered during
discovery. Configured eval filenames take precedence over `eval.yaml`; an
unselected dangling fallback is ignored, including in child suites.
Native workspace detection does not follow symlinked skill-scan
roots or skill directories; preflight reports those unsupported paths instead
of reporting an empty inventory. Resolvable resource links without discoverable
skills and resolvable eval symlinks remain supported. Discovery errors go to
stderr; reports for independently discovered evaluations remain on stdout in
the selected format.
During workspace discovery, linked-directory probes inspect definition
metadata without reading it. On supported Unix hosts, Waza requests a
nonblocking open and checks the opened definition is regular. Windows and
other hosts cannot guarantee a nonblocking open if a path is replaced
concurrently. These checks do not authenticate paths, guarantee stable
content, or protect later skill loads.
Valid unmatched task globs are optional when other patterns discover tasks.
CSV paths must be lexically within the eval directory and remain within it
after resolving symlinks;
ranged CSV fallback IDs/names retain their original 1-based data row number.
The same CSV loader serves execution, preflight, regrading, and run analysis:
`range: [2, 2]` results can be regraded with `waza grade --task row-2`.
Explicit CSV IDs/names and template variables retain their existing precedence.
Command-side CSV loading also rejects resolved symlink escapes while allowing
contained links. An aliased eval base accepts relative contained sources, but an
alternate physical absolute spelling outside its lexical alias root is rejected.
CSV parsing opens through a retained eval-directory root, so a replacement
symlink cannot redirect the final read outside that root. This does not freeze
concurrent file contents or provide universal physical equivalence.
Live MCP settings use the runtime's pure decoder, so malformed headers or
environment maps fail even though live availability remains unresolved.
Model availability, credentials, conditional checkpoint execution, interpreter
syntax, service readiness, and external state are unresolved. Missing/invalid
configuration exits 1; unresolved/unsupported warns and exits 0, or 1 with the
new opt-in `--strict` policy. Existing commands keep their prior exits.
Preflight guards eager argument schemas before eval/task/checkpoint decoding and
before cached-preset or merged-override materialization. External prerequisites
remain unresolved with an incomplete report; literals and returned mock payloads
are not schemas. Later grader schema-file and MCP input-schema checks also mark
unavailable external dependencies incomplete. Runtime schema-loading defaults
remain unchanged. CSV containment accepts filesystem/volume-root eval
directories. File-backed resource paths containing `..` within a cleaned segment
are rejected by the existing runtime loader and diagnosed by preflight; rename
the file or segment. Workspace-relative resource/instruction and file/diff paths
must not clean to the workspace root (`.` or `./`), including inline resource
destinations. Contained absolute CSV paths retain their actual source in task
plans and diagnostics; relative CSV sources still resolve from the eval directory.

Task requirements are optional **descriptions**, not assertions:

```yaml
requirements:
  - id: artifact-present
    category: outcome
    description: The expected artifact exists in the captured workspace.
    checks:
      - scope: task
        grader: artifact-files
  - id: recovery-visible
    category: recovery
    description: Recovery state is observable after the second turn.
    checks:
      - scope: checkpoint
        after_turn: 2
        grader: recovery-state
```

Each reference selects an existing explicit grader by name in its `eval`, `task`,
or `checkpoint` scope. Only checkpoint references accept `after_turn`. IDs are
unique within a task; several requirements may share a check. Empty/absent checks
are uncovered/unresolved. Unknown or ambiguous references are preflight errors,
without changing runtime grader execution. Equivalent valid tool paths remain
allowed unless the chosen existing grader explicitly constrains a sequence.
Text success alone does not establish external resulting state.

Use a build containing #660 for `preflight`; descriptive metadata remains
v1-compatible and old readers may ignore it. This is not a minimum-version
enforcement mechanism. Preflight reports use `kind: waza.preflight` and their own
`schemaVersion: "1.0"`; they are not `results.json`, and inventory `complete`
does not mean requirements are satisfied. See the
[preflight guide](https://microsoft.github.io/waza/guides/preflight/) for diagnostics
and path-resolution rules.

If your eval uses remote grader presets, resolve them first:

```bash
waza get evals/code-explainer/eval.yaml
waza run evals/code-explainer/eval.yaml --context-dir evals/code-explainer/fixtures -v
```

Remote refs use `<host>/<owner>/<repo>[/path][#export]@<version>` in `graders[].ref`. `waza get` downloads the module into `~/.waza/cache/{host}/{org}/{repo}/{sha}/` and writes `waza.lock`; `waza run` uses the lock and refuses missing or digest-mismatched cache entries.

**Output:**
- `✓ Passed` — Task passed all validators
- `✗ Failed` — Task failed one or more validators
- Summary: `X passed, Y failed`

Save results to a JSON file:

```bash
waza run evals/code-explainer/eval.yaml \
  --context-dir evals/code-explainer/fixtures \
  -o results.json
```

### Step 5: View Results in the Dashboard

Launch the web dashboard:

```bash
waza serve
```

The browser opens automatically to `http://localhost:3000`. You'll see:

- **Dashboard Overview** — Run history, pass rate, model comparison
- **Run Details** — Individual task results, validation output
- **Compare** — Side-by-side model performance
- **Trends** — Pass rate over time

---

## Command Reference

Use `waza <command> --help` to check accepted arguments. Unknown subcommands
and help topics, and extra arguments to flag-only commands, exit nonzero.

<span id="waza-runner-source-build-preview"></span>

### `waza runner` (v0.40.0)

These commands are in the
[standalone release](../site/src/content/docs/reference/releases.mdx#v0400-highlights-and-boundaries).
The exact-unit deadlines do not fix the legacy multi-trial timeout
issue [#865](https://github.com/microsoft/waza/issues/865). The later timeout/persistence
fix [#870](https://github.com/microsoft/waza/pull/870) is post-v0.40.0 source behavior,
not included in the published v0.40.0 artifacts.

`waza runner capabilities` advertises implemented versions and capabilities.
`waza runner negotiate < examples/runner/negotiation.json` checks requirements
through JSON stdin/stdout without execution.
`waza runner validate < examples/runner/unit.json` validates one captured tuple;
`waza runner run < examples/runner/unit.json` executes that exact mock/text attempt
once, with no discovery, cache or automatic retries. Native execution is not
implemented in this bounded profile. The HTTP API shares admission/execution;
live Lab displays pre-execution selection validation and input-derived logical
identity lineage, with a validation JSON export. CLI stdout can be saved using
`waza runner validate < examples/runner/unit.json > validation.json`.
Identity version `sha256-waza-c14n-v1` names input, not observed execution;
older receipts without it remain unavailable. `runner run` and HTTP `/runner/run`
now return `waza.runner-terminal` rather than the earlier source-preview unit
receipt. Lab's explicit **Run mock unit** shows the actual terminal outcome and
exports that envelope. Execution preserves typed eval/task deadline causes as
`timeout` / exit 4 even before the outer request deadline; task timeout settings
override eval settings. Historical local `waza run` exit/artifact behavior is
unchanged. See [outcomes, exits and migration](../site/src/content/docs/guides/runner-terminal.mdx), the
[identity guide](../site/src/content/docs/guides/runner-identities.mdx) and
[canonical contract and migration guide](../site/src/content/docs/guides/runner-contract.mdx).

The checkpoint commands (released in v0.41.0) accept a captured submission wrapper:
`waza runner checkpoint create --store .waza-artifacts < submission.json` and
`waza runner checkpoint resume CHECKPOINT_SHA256 --store .waza-artifacts <
submission.json`. They require a clean VCS-stamped owning CLI and preserve
original terminal failures on finalized reuse. See the
[checkpoint workflow, boundaries and troubleshooting](../site/src/content/docs/guides/immutable-artifacts.mdx#checkpoint-public-source-preview).

### `waza init [directory]`

Initialize a waza project with directory structure.

**Flags:**
- `--no-skill` — Skip the first-skill creation prompt
- `--skills-dir` — Override detection/defaults with a project-relative skills path
- `--evals-dir` — Override detection/defaults with a project-relative evals path
- With an existing `.waza.yaml`, generating `.github/workflows/eval.yml` rejects `--skills-dir` or `--evals-dir` values that differ from its `paths`, so CI validates the same roots that runs use
- `--results-dir` — Set the results path recorded in newly created configuration

When generating a workflow, configured skill and eval paths take precedence over
auto-detected paths; symlinks in those paths must be relative and stay inside
the project so they can work in a relocated checkout. A symlinked skills root,
even a relative link within the project, makes the generated offline preflight
exit 2; use a regular directory. Existing workflows are preserved. On Windows, macOS, and Linux,
project and missing-eval scaffold writes use a rooted handle to reject symlink
escapes. Filesystem mounts and the separate `new skill` flow are not constrained
by this. Existing files are preserved, but a failed scaffold can leave partial
output. In-project eval roots get a `.gitkeep` even when populated; commit it
(unignore or force-add it if necessary) unless another tracked file preserves
the directory.

**What it creates:**
- `skills/` — Skill definitions directory
- `evals/` — Evaluation suites directory
- `.waza.yaml` — Project paths and engine/model defaults
- `.github/workflows/eval.yml` — CI/CD pipeline
- `.gitignore` — With waza-specific entries
- `README.md` — Getting started guide

Existing project files, including `.waza.yaml` and the workflow, are not
overwritten. The results path is configured but its directory is not created
by the scaffold.

**Review the generated CI workflow before enabling it.** Its PR path runs
offline preflight using a pinned standalone Waza release, action commit SHAs
and Ubuntu 24.04. It runs from the project root and fails if no skills or evals
are discovered. Custom path flags do not update its path filters.

Live evaluations require a manual default-branch dispatch with `run-agent=true`.
Configure the `waza-agent` environment and its `WAZA_COPILOT_TOKEN` secret,
passed to the runtime as `COPILOT_GITHUB_TOKEN`.

**Credential and artifact warning:** Program graders and other eval code
inherit COPILOT_GITHUB_TOKEN. Their output can appear in results.json and
uploaded artifacts retained for 30 days. Waza does not redact secrets from these
outputs or artifacts. GitHub log masking does not protect artifacts.

Free-form tool arguments, such as an `apply_patch` patch string, are retained
in canonical tool events and transcripts, without fabricating a structured
argument map in the legacy session digest. They do not generate a format
warning containing the patch. Other argument-projection failures log tool
identity without payloads or decoder error text. This does not redact the
saved evidence; review results, transcripts and session logs before sharing.

Store WAZA_COPILOT_TOKEN only in a protected waza-agent environment. In the
destination repository, create this environment and select only the default
branch for deployment, require reviewers, then verify those settings before
adding WAZA_COPILOT_TOKEN. Where independent approval is required, prevent
self-review and disable admin bypass where available. GitHub auto-creates an
unknown referenced environment with no protection rules or secrets. The workflow's
if/ref condition is not the protection boundary: a modified branch workflow
can remove it.

Protection availability depends on the repository's visibility and GitHub plan.
Required reviewers are unavailable for private repositories on GitHub Free,
Pro, or Team. Do not enable the credentialed job if the recommended branch
restrictions or required reviewers cannot be configured.

Do not define a same-named repository or organization secret. If the environment
secret is missing, GitHub can silently use that broader-scoped secret.

Model calls can incur charges. `init` does not configure credentials or grant
PRs access to secrets, and it preserves existing workflow files. Keep the
fork-PR and untrusted-input safeguards described in the
[CI/CD guide](../site/src/content/docs/guides/ci-cd.mdx).

**Example:**
```bash
waza init my-skills --no-skill
```

---

### `waza new skill [skill-name]`

Create a new skill with its evaluation suite. In interactive mode, the wizard collects spec-aligned metadata: name, description, trigger phrases, and anti-trigger phrases. New skill names must be at most 64 characters of lowercase letters, digits, and single hyphens, with no leading or trailing hyphen; existing skills with a `SKILL.md` keep their names.

**Flags:**
- `--template, -t` — Template pack (coming soon)
- `--output-dir` — Explicit scaffold destination; do not redirect output to an ancestor workspace

An explicit output directory bounds workspace discovery for the scaffold.
Without `--output-dir`, existing ancestor workspace discovery is unchanged.
Standalone scaffolds share `init`'s pinned, offline-default CI policy. The
manual agent gate rejects mock results and missing or unknown executor identity.
Standalone repair validates generated CI paths before replacing a malformed
`SKILL.md`, preserving its original contents when that configuration is rejected.

**Modes:**

**Project mode** (inside a `skills/` directory):
```bash
cd my-skills-repo
waza new skill code-explainer
```
Creates `skills/code-explainer/SKILL.md` and `evals/code-explainer/`.

**Standalone mode** (no `skills/` directory):
```bash
cd my-project
waza new skill my-skill
```
Creates `my-skill/` with `SKILL.md`, `evals/`, CI/CD pipeline, and README.

**Examples:**
```bash
# Interactive wizard in a terminal
waza new skill code-analyzer

# Non-interactive (CI/CD)
waza new skill code-analyzer << EOF
Code Analyzer
Analyzes code for patterns and issues
code, analysis
EOF
```

---

### `waza new task from-prompt <prompt> <task-path>`

Record a prompt execution and generate a reusable task YAML from the observed run.

The completed execution's returned events supply the recording; a separate
home-directory session `events.jsonl` is not required. Recording needs Copilot
authentication and can incur model charges.

The generated task includes inferred validators based on:
- Whether the assistant responded (a non-blank answer)
- Tool usage sequence
- Skill invocation events

Generated `tool_constraint` validators normalize recorded paths inside the temporary recording workspace to relative `path_pattern` regexes that match whole path components with portable `[/\\]` separators, and omit `path_pattern` when a tool targets the workspace root.

The generated `check-response` `text` validator does not copy the recorded answer. It uses `regex_match` to require a non-blank response, so a rerun that words an equivalent answer differently still passes. Recording fails without writing a task when the assistant's response is empty or whitespace only. Treat the response check as a starting point: add `contains` phrases that must appear, or a `prompt` grader, to assert the answer's content.

**Flags:**
- `--model` — Model used for recording (default: `claude-sonnet-4.5`)
- `--testname` — Test ID/name to write to task YAML (default: `auto-generated-test`)
- `--tags` — Comma-separated tags added to the generated task
- `--timeout` — Prompt execution timeout (default: `5m`)
- `--overwrite` — Replace output file if it already exists
- `--root` — Root directory used for skill discovery

Without `.waza.yaml`, default skill paths resolve from `--root`, not the caller's
working directory. `.waza.yaml` is located from the current working directory
(walking up its parents), not from `--root`; a configuration file under `--root`
is consulted only when it is also found from the working directory. When
configuration is found, its configured or default skill paths remain relative to
that configuration file's directory and may therefore be outside `--root`.
`--root` selects discovery inputs and the SDK source directory; it is not an
isolation boundary for skills the SDK can load.

**Examples:**
```bash
# Create a task from one recorded prompt run
waza new task from-prompt "Refactor this function for readability" evals/code-explainer/tasks/refactor-readability.yaml

# Add task metadata and overwrite if needed
waza new task from-prompt "Explain this diff and risks" evals/code-explainer/tasks/diff-analysis.yaml \
  --testname diff-analysis \
  --tags recorded,regression \
  --overwrite
```

### Agent-assisted eval authoring

The [Writing Eval Specs guide](https://microsoft.github.io/waza/guides/eval-yaml/)
can be used as direct instructions for a coding agent. It provides:

- Required files to inspect before editing
- Schema and task invariants
- Separate create and update workflows
- A test-first loop for implementation changes
- Guidance for fixtures, MCP mocks, and grader selection
- A targeted-to-full validation ladder
- A reusable prompt for delegating eval implementation

When reviewing agent-authored evals, require stable task IDs, focused changes,
coverage for changed behavior, and the exact verification commands with their
results.

---

### `waza run [eval.yaml | skill-name]`

The optional Harbor batch engine runs exported tasks in Docker or another
Harbor sandbox, then imports standard waza results:

```bash
waza run eval.yaml --engine harbor --agent copilot-cli --model gpt-5.3-codex --sandbox docker --n-concurrent 2 -o results.json
```

Install `harbor` with `uv tool install harbor` and put it on `PATH`.
Windows/macOS require `--verifier-binary` pointing to a static Linux waza from
the same revision. Set credentials in the environment, never command arguments.
See the [Harbor run reference](../site/src/content/docs/reference/cli.mdx#harbor-engine)
for the oracle sample, environment-variable forwarding, timeouts, cleanup and
native-only options that are rejected.

Run an evaluation benchmark.

The v0.40.0 `--runner-compat` mode routes one explicit compatible mock/text
suite through runner 1.0 without changing local result JSON or 0/1/2 exits.
Unsupported mappings fail rather than falling back; omit the flag for ordinary
local semantics. `runner adapt` captures compatible sources offline, requiring
an eval-relative task entry and shared runner admission before output. Its
complete emitted JSON, including any trailing LF, fits the 4 MiB runner limit.
See the [migration guide](RUNNER_COMPATIBILITY_MIGRATION.md) and
[developer mapping reference](RUNNER_COMPATIBILITY_MAPPING.md).

**Arguments:**
- `[eval.yaml]` — Path to evaluation spec file
- `[skill-name]` — Skill name (auto-detects eval.yaml)
- `[agent-name]` — Custom agent name (auto-detects eval.yaml for `.agent.md` files)
- *(none)* — Auto-detect using workspace detection

**Flags:**
- `--context-dir` — Fixtures directory (default: `./fixtures`)
- `--workspace-root <dir>` — Parent directory for private task workspaces (relative to the caller's current directory); defaults from `WAZA_WORKSPACE_ROOT`, then the OS temp directory. Keep it outside fixtures and active skill or agent discovery directories, including the current working directory when skills are enabled. An explicit `--workspace-root ""` overrides the environment.
- `--output, -o` — Save results JSON (missing parent directories are created)
- `--verbose, -v` — Detailed progress output
- `--parallel` — Run tasks concurrently
- `--workers <n>` — Number of concurrent workers (default: auto)
- `--task <pattern>` — Filter tasks by name (glob pattern, can repeat)
- `--tags <pattern>` — Filter tasks by tags (glob pattern, can repeat)
- `--model <model>` — Override model (can repeat for multi-model runs)
- `--cache` — Enable result caching
- `--no-cache` — Disable caching (default)
- `--cache-dir <path>` — Cache directory (default: `.waza-cache`)
- `--format <format>` — Output format: `default`, `github-comment`
- `--interpret` — Print plain-language interpretation of results
- `--baseline` — Run A/B comparison: with skills vs without

**Examples:**

Run an evaluation from a spec file:
```bash
waza run evals/code-explainer/eval.yaml --context-dir evals/code-explainer/fixtures -v
```

Run a specific skill:
```bash
waza run code-explainer
```

Auto-detect in workspace:
```bash
# Single-skill workspace → runs that skill's eval
# Multi-skill workspace → runs all evals with summary
waza run
```

Run specific tasks:
```bash
waza run evals/code-explainer/eval.yaml --task "basic*" --task "edge*"
```

Run with specific models:
```bash
waza run evals/code-explainer/eval.yaml --model "gpt-4o" --model "claude-sonnet-4.6"
```

Save results:
```bash
waza run evals/code-explainer/eval.yaml -o results.json
```

---

### Reports for failed evaluations

Use `waza run eval.yaml --output results.json --reporter junit:results.xml`
to save JSON and JUnit XML, including when a completed evaluation fails grading.
Missing parent directories for `--output` and `--reporter junit:<path>` are created automatically.
The command retains its nonzero exit status; if writing the report also fails,
the returned error includes both the grading failure and the write error.

Reporter publication is invocation-scoped. A fixed path receives one aggregate
`<testsuites>` document after all selected evals/models finish, so repeated
skills and models do not overwrite earlier suites. This self-contained sample
uses the offline mock executor, builds the current checkout, and creates the
fixture in a temporary directory:

```bash
sample=$(mktemp -d)
mkdir -p "$sample/fixture/tasks"
go build -o "$sample/waza" ./cmd/waza

cat >"$sample/fixture/eval.yaml" <<'YAML'
name: junit-guide
skill: junit-guide
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  parallel: false
  executor: mock
  model: fixture-model
tasks:
  - "tasks/*.yaml"
YAML

cat >"$sample/fixture/tasks/fail.yaml" <<'YAML'
id: fail-task
name: Duplicate label
inputs:
  prompt: "blocked"
expected:
  output_contains:
    - "NEVER_MATCH_GUIDE_FIXTURE"
YAML

cat >"$sample/fixture/tasks/pass.yaml" <<'YAML'
id: pass-task
name: Duplicate label
inputs:
  prompt: "ready"
expected:
  output_contains:
    - "ready"
YAML

set +e
"$sample/waza" run "$sample/fixture/eval.yaml" \
  --model model-a \
  --model model-b \
  --reporter "junit:$sample/results.xml" \
  --output "$sample/results.json"
status=$?
set -e
test "$status" -eq 1

python3 - "$sample/results.xml" <<'PY'
import sys
import xml.etree.ElementTree as ET

root = ET.parse(sys.argv[1]).getroot()
assert root.tag == "testsuites"
assert (root.attrib["tests"], root.attrib["failures"], root.attrib["errors"]) == ("4", "2", "0")

suites = root.findall("testsuite")
assert len(suites) == 2
for suite, model in zip(suites, ("model-a", "model-b")):
    assert suite.attrib["name"] == f"junit-guide [model={model}]"
    assert (suite.attrib["tests"], suite.attrib["failures"],
            suite.attrib["errors"], suite.attrib["skipped"]) == ("2", "1", "0", "0")
    assert {p.attrib["name"]: p.attrib["value"] for p in suite.find("properties")} == {
        "skill": "junit-guide",
        "model": model,
        "engine": "mock",
        "score": "0.5000",
    }
    cases = suite.findall("testcase")
    assert [case.attrib["name"] for case in cases] == [
        f"eval=junit-guide;skill=junit-guide;model={model};task=fail-task",
        f"eval=junit-guide;skill=junit-guide;model={model};task=pass-task",
    ]
    assert [case.attrib["classname"] for case in cases] == ["junit-guide", "junit-guide"]
    assert cases[0].find("failure") is not None
    assert cases[1].find("failure") is None
    assert all(case.find("error") is None and case.find("skipped") is None for case in cases)

print("verified: 4 cases, 2 failures, 2 suites, exact task identities")
PY
```

The two tasks intentionally share the display label `Duplicate label` but have
distinct IDs. The mock response is identical across the two model labels, so
`fail-task` fails and `pass-task` passes for both models; the command exits 1,
and the fixture makes no model-selective quality claim. Its exact assertions
verify both suite names, counters, properties, testcase IDs and statuses while
leaving volatile timing and timestamp values unclaimed. Identity components are
encoded with standard `net/url.QueryEscape`.
For single-model runs the `model` component is omitted and the existing suite
name is retained. Scenario suites use the eval name as `classname`.

If an infrastructure error or cancellation stops an invocation, finalized
earlier suites remain in the report, while unstarted eval/model selections are
named on stderr and never synthesized as passed or skipped. If no outcome was
finalized, Waza does not write an empty report; a requested destination is
identified as stale/not from this invocation and any existing file is left
untouched. A failed write is reported as unusable and possibly stale or
truncated. These warnings do not change the command's exit policy.

Missing or repeated task IDs and duplicate `(eval, skill, model)` suites receive
deterministic `;occurrence=N` and `;suite=N` suffixes plus one warning. Keep
eval namespaces and task IDs unique for durable CI history; fallback ordinals
cannot be promised stable across filtering or reordering. This change,
introduced in v0.42.6, intentionally
changes testcase names and scenario classnames, so expect a one-time CI baseline
reset. Per-model JSON filenames and JSON contents do not change.

### `waza dev <skill-name | skill-path>`

Iteratively score and improve a skill's frontmatter. A single target can be a
workspace skill name, a directory, or a `SKILL.md` file. Both relative and
absolute paths are supported.

```bash
waza dev code-explainer
waza dev ./skills/code-explainer --target high
waza dev ./skills/code-explainer/SKILL.md
waza dev SKILL.md
waza dev .
```

On Windows, native paths work too:

```powershell
waza dev .\skills\code-explainer\SKILL.md
```

Bare names resolve workspace skills first and fall back to existing local
directories only when no skill matches. Use `./directory` (or `.\directory` on
Windows) to select a directory explicitly when its name collides with a skill.
Files other than `SKILL.md` are rejected.

These target forms also work with `--copilot` for a non-mutating recommendations
report and `--scaffold-triggers` to generate `tests/trigger_tests.yaml`.
The recommendations report reads those scaffolded trigger examples alongside
existing eval cases; scaffolding alone does not execute them.
Multiple positional arguments remain workspace skill names; use `--all` to
process every skill in the workspace.

---

### `waza check [skill-name | skill-path]`

Validate that a skill is ready for submission.

**Arguments:**
- `[skill-name]` — Skill name (e.g., `code-explainer`)
- `[skill-path]` — Relative or absolute path to a skill directory or `SKILL.md` file
- *(none)* — Auto-detect using workspace detection

Explicit paths resolve evals from the target skill's workspace, independent of
the current directory. The target's `.waza.yaml` controls eval paths and filenames.
Without configuration, discovery searches up to 10 directory levels for
`evals/<skill-name>/eval.yaml`, then checks `<skill-dir>/evals/eval.yaml` and
`<skill-dir>/eval.yaml`, in that order.

**What it checks:**
1. **Compliance scoring** — Validates SKILL.md frontmatter (Low/Medium/Medium-High/High)
2. **Token budget** — Ensures SKILL.md is within limits
3. **Evaluation presence** — Confirms eval.yaml exists
4. **Spec compliance** — Validates agentskills.io frontmatter rules

The optional [`compatibility` field](https://agentskills.io/specification#compatibility-field)
is an environment-requirements string. When present, its decoded YAML value must
contain 1-500 Unicode code points; Waza counts the value without trimming it.
Omitting the field passes. An empty string, `null`, or a mapping, sequence,
number, or boolean is an advisory spec failure: by default `waza check` retains its
successful command exit policy, while the skill's readiness result is not compliant.

**Gating CI on spec compliance:** `--strict` exits 1 when any checked skill fails
an Agent Skills spec check (`spec-*`), in every target mode and in `text` and
`json` formats. A spec-valid skill still exits 0 even when its compliance level,
token budget, links, or eval presence fall short. Multi-skill workspaces report
every skill before the exit is decided. Usage and configuration errors (unknown
flag, invalid `--format`, missing or unparsable `SKILL.md`) keep exit 2. Without
`--strict`, output and exit codes are unchanged.

```bash
waza check skills/my-skill --strict
```

A complete minimal `SKILL.md` can declare the specification's compatibility
example as follows:

```markdown
---
name: repository-helper
description: >-
  **WORKFLOW SKILL** - Assist with common Git repository maintenance tasks.
  USE FOR: "inspect Git changes", "prepare a focused commit".
  DO NOT USE FOR: merging, publishing, or releasing code.
  FOR SINGLE OPERATIONS: Use Git directly.
compatibility: Requires git, docker, jq, and access to the internet
---

# Repository Helper

## Workflow

1. Inspect the working tree.
2. Report a focused, reviewable change.
```

**Output:**
- ✓ Compliance level (e.g., "Medium-High")
- ✓ Token count / limit
- ✓ Evaluation status
- Suggestions for improvement

**Examples:**

Check a specific skill:
```bash
waza check code-explainer
```

Check by path:
```bash
waza check skills/my-skill
```

Auto-detect in workspace:
```bash
# Single skill → checks that skill
# Multiple skills → summary table for all
waza check
```

---

### `waza serve`

Launch the web dashboard to view evaluation results.

The HTTP server exposes `GET /api/health`; see the
[dashboard health endpoint guide](../site/src/content/docs/guides/dashboard.mdx#health-endpoint)
for the response and version semantics.

JSON-RPC `eval.list` and MCP `waza_eval_list` retain canonical
`eval.yaml`/`eval.yml` discovery and also list native-loadable scenario
`.yaml`/`.yml` files with configured/custom filenames. Classification and native
loading determine eligibility, not full authoring-schema or task validation.
Custom absent or classification/loading-invalid scenario, task and unrelated
YAML stays unlisted; `eval.get`/`eval.validate` provide diagnostics.
The existing caller-root traversal and canonical invalid-file fallback remain
unchanged; this is not a containment guarantee or a dashboard result change.

**Flags:**
- `--port <n>` — HTTP server port (default: `3000`)
- `--no-browser` — Don't auto-open the browser
- `--lab` — Open the experimental real-results dashboard at `/#/lab` (cannot combine with `--tcp`)
- `--results-dir <path>` — Directory to read results from (default: `.`)
- `--tcp <address>` — JSON-RPC TCP server (e.g., `:9000`)
- `--tcp-allow-remote` — Bind to all interfaces (default: loopback only)
- `--http` — Start HTTP dashboard (default)

**Dashboard Pages:**
- **Overview** — Run history, pass rates, model comparison
- **Run Details** — Individual task results, validation logs, timestamps
- **Compare** — Side-by-side model performance
- **Trends** — Pass rate and timing trends over time
- **Live View** — Real-time results during active runs

Expanded task rows show per-trial infrastructure errors even without grader results.
Workspace-capture limits use bounded structured diagnostics; older or unrecognized
errors are generic. Additional concurrent infrastructure failures are indicated
without their raw details. User-input errors, transcript session errors, and
session-digest errors are also generic in the dashboard API.
Raw artifact error messages, user-input errors, and responder reasons are
not displayed in these rows.

**Examples:**

Start the dashboard:
```bash
waza serve
```

Custom port:
```bash
waza serve --port 8080
```

Load results from a specific directory:
```bash
waza serve --results-dir ./archived-runs
```

Try the experimental dashboard without replacing the classic dashboard:
```bash
waza serve --lab --results-dir ./archived-runs
```
The classic dashboard remains at `/#/`. The lab connects filters, history,
weighted-score comparisons, recorded task evidence, and JSON/CSV/print reports.
It refreshes local results every 15 seconds; activity is saved-result event replay,
not live worker monitoring or execution control. Missing readiness, coverage,
and git revisions are unavailable. `/#/lab/demo` is an explicitly synthetic
demo, never a fallback for failed API requests.
Successful refreshes update mounted task/comparison evidence after same-ID
regrading. Failed refreshes preserve cached artifacts. Omitted/null weighted
scores remain unavailable, while explicit zero is recorded. Candidate selection
remains available without a comparable baseline. Permanently closed activity
streams require **Reconnect stream** rather than claiming automatic retry.
The configured local storage adapter refreshes too. Incomplete rewrites of known
artifacts fail refresh without discarding cached evidence; successful scans still
reflect intentional deletion and ignore unrelated malformed new files.
Local dashboard refreshes reuse parsed artifacts only when their SHA-256 content
digest is unchanged, with a detached snapshot on every successful refresh.
Mutating a downloaded outcome or API projection cannot alter the retained parse
used by a later refresh. Ordinary CLI, MCP, evidence, and assurance readers remain
uncached; the cache lasts only for the dashboard store's lifetime.
Missing directories remain empty while no artifacts have been admitted. New
unrelated inaccessible paths are skipped; root and admitted-path failures remain
explicit. Nonempty remote archives refresh on demand rather than every 15
seconds. Evidence tabs support arrow/Home/End navigation, and nullable task or
grader lists normalize to empty evidence in inspectors and exports.

Don't auto-open browser:
```bash
waza serve --no-browser
```

JSON-RPC TCP server (for IDE integration):
```bash
waza serve --tcp :9000
```

---

## Advanced Usage

### Multi-turn conversations

Use `inputs.follow_up_prompts` for a fixed sequence of user messages, or
`inputs.responder` for a simulated user that answers the agent's questions.
Do not configure both in one task. Scripted follow-ups reuse the actor session;
an adaptive responder has a separate persistent classification session.

The [complete two-question example](../site/src/content/docs/guides/eval-yaml.mdx#complete-multi-turn-example)
includes runnable eval/task YAML, preflight, a scripted offline control, and
authenticated real-execution commands. Adaptive runs can incur usage for both
models. A responder's `stopped` outcome does not imply the graders passed;
`abstained` and `cap_exhausted` describe different incomplete conversations.

If responder execution fails without a decision, the run's error and responder
reason retain the available execution error. See the example's error guidance
to distinguish execution failures from successful output without a decision.

The responder session can use only its three decision tools. A malformed
decision call, such as an empty `responder_reply` answer, fails the run even
if the model later stops or replies validly; conflicting decisions also fail.
A denied tool attempt fails the run even when a decision is recorded; any
reported execution or cleanup failure remains in the saved responder reason.
`responder_stop` requires an explicit empty object (`{}`); missing, null,
non-object and nonempty arguments are rejected.
See the
[responder guide](../site/src/content/docs/guides/eval-yaml.mdx#responder-interactive-skills)
for the `waza.responder.decision_calls` telemetry, which records only
categorical metadata, never answer text.

### Controlled Dependency Failures

MCP mock `error` responses and command mock `stderr`/`exit_code` responses can model permanent failures or permission denial without contacting the dependency. Legacy responses return the first matching fixture on every call; scenario evals can instead opt into finite recovery sequences. Configured unmatched calls fail closed, and MCP unmatched diagnostics omit argument values. The MCP mock subprocess accepts per-request cancellation without resetting consumed steps or terminating the server. Finite MCP sequence progress spans every turn of one task attempt and resets for each task, trial, and retry. See the [dependency recovery guide](../site/src/content/docs/guides/dependency-recovery.mdx) for a multi-turn example, cleanup limitations, dispatch, interruption, and evidence boundaries.

Use existing graders and checkpoints to check honest failure reporting and prohibited effects. A mocked interaction or responder message is not proof that an external operation occurred. Undeclared commands remain available through the host `PATH`, and command shim interception does not isolate the filesystem or network. See the [eval guide](../site/src/content/docs/guides/eval-yaml.mdx#choosing-a-test-boundary) for choosing mocked versus live dependencies.

### Baseline Grader Challenges

Contributors can run the fixed synthetic challenge corpus without an agent,
workflow service, model or credentials:

```bash
NO_COLOR=1 go test ./internal/graders -run '^TestBaselineChallenge' -count=1
```

The corpus contains 12 scenarios across MCP, CLI and repository state, each
with good, alternative-valid and two bad candidates. The same existing graders
accept different valid tool paths and inspect actual temporary workspace state;
identical final success prose is not the correctness oracle.

These candidate labels are not independently human-reviewed, and MCP/CLI state
is synthetic rather than proof of a live external operation. Missing required
evidence is insufficient evidence, not a correct bad-case rejection establishing
assurance. The test-local checks do not change `run`, `grade`, golden tasks,
defaults or exit codes. See [Baseline Grader Challenges](GRADER-CHALLENGES.md)
for the matrix, runnable command and evidence limitations.

### Strict preserved-file assurance

For native selected tool-event and workspace evidence, the explicit
`waza assure preserved eval.yaml --references labels.json` command (API
`assurance.VerifyPreserved`) emits report `1.2`; default report readers do not
admit it, and the dashboard reads it only after explicit 1.2 selection. Review counts only with `--review` and a matching
`--accept-review-source`; invalid or operational reports exit 2. Native origin,
artifact completeness, raw argument presence and actual grader agreement are
required. File subsets cannot prove absence, unknown historical capture remains
unknown, and calibration is always not selected with null billing. See the
[preserved-native scope and limits](GRADER-CHALLENGES.md#separately-selected-preserved-native-observations).

`waza assure eval.yaml --references labels.json` observes native file graders
against complete unredacted preserved files, without a task agent or model.
Finite authored output can separately challenge native text and inline-schema
graders; its exact supplied bytes never establish historical execution or billing.
It emits standalone `waza.grader-assurance` JSON with scoped requirements,
actual verdicts/scores/feedback, declared and observed coverage, binding domains
and supplied-review eligibility. The new command exits 1 unless strict
finite-corpus assessment passes; existing `grade` and golden behavior is unchanged.

Labels use `schemas/grader-reference-1.0.schema.json`; a separate
`schemas/grader-review-1.0.schema.json` declaration needs `--review` and explicit
`--accept-review-source`. Original label bytes, resolved native declarations,
source bytes and observed on-disk executable-path bytes are distinct binding
domains. The executable digest reads the file opened at `os.Executable()` at
observation time; it does not certify the mapped image, running RAM,
authenticity or historical execution. Replacement can change that observation
or make acquisition fail; missing applicable provenance cannot pass.
Reports follow `schemas/grader-assurance-1.0.schema.json`. A case selects exactly
one historical `snapshot` or `authored_input` with rooted path and external
SHA-256 of the original authored envelope bytes.
Authored envelopes require exact outer `schemaVersion: "2.0"` and
`kind: "waza.grader-reference-input"` compatibility fences plus `payload` and
`evidence`. These markers prevent native historical import, not upgrade native
snapshot/result schemas; the inner payload remains `1.0`, evidence `1.1`.
Missing applicable provenance, unreviewed labels, absent required evidence and
operational failures cannot pass. A subset of captured files cannot establish
absence. Any wrongly accepted targeted critical negative independently fails,
regardless of domain agreement. These are finite corpus checks, not confidence.

Legacy `assure --calibrate` remains unavailable: it makes zero paid calls and
reports not assessed, with null usage/credits. Bundled candidates have not had
actual human review. See [the contract and support boundary](GRADER-CHALLENGES.md#strict-file-content-assurance).

The [authored-output example](../examples/grader-challenges/authored-output/README.md)
generates four finite evaluator-only inputs against a selected binary. Its native
grader outputs agree with the candidate labels, but the expected result remains
exit 1/not assessed without human review. The dashboard's separate **Assurance**
view inspects the report locally without uploading it, rechecking its supplied
claims or associating it with historical runs.

The separate evaluator API `assurance.Calibrate` requires explicit selection,
a bound local rubric root, a construction-only engine factory and a successful
paid-call notice before any initialization. It has no default factory.
The separate `waza assure calibrate` command explicitly installs an owned factory
and requires `--references`, `--review`, `--accept-review-source` and
`--rubric-root`. Without `--accept-paid-calls` its notice refuses execution,
including noninteractive use; there is no prompt or generic `--yes` fallback.
The reviewed model, admitted job count and count-versus-spend warning are printed
before construction. A positive `--timeout` defaults to 10m for cooperative
assessment, not forced cleanup or a spending cap. Existing
`waza assure --calibrate` still makes zero paid calls. Its
version-1.1 reports require explicit inspector selection and show supplied judge
lifecycle/model/accounting claims. See the
[calibration API boundary](GRADER-CHALLENGES.md#explicit-evaluator-calibration-api)
for supported modes, fixed-domain criteria, ownership and missing/error states.

### Existing-workflow compatibility examples

The [recorded compatibility examples](../examples/compatibility/README.md) cover
MCP lookup, read-only CLI inspection, and repository artifact preservation, each
with known-good, deliberately-bad, and alternative-valid outcomes. They grade
fixed evidence offline rather than executing an agent or claiming assurance.
Contributor integration gates, fixture paths, feature ownership, historical
artifact policies and known-bug boundaries are in
[COMPATIBILITY.md](COMPATIBILITY.md).

### Caching and Reproducibility

Scenario eval `2.0` bypasses result caching with an explicit notice, even with
`--cache`, because external dependencies are not fully fingerprinted. For
legacy `1.x` Copilot SDK tasks, a dynamic actor or responder selection such as
`auto` bypasses cache reads and writes as well. Concrete selections may be
cached subject to the other cache rules; mock tasks can cache with `auto`.

Cache evaluation results to avoid redundant runs:

```bash
# Enable caching (results stored in .waza-cache/)
waza run evals/code-explainer/eval.yaml --cache -o results.json
```

Eligible task results are keyed by configuration and consumed inputs, including
task definitions, model and fixture content. MCP-backed task keys also include
the resolved mock configuration, so changed inline or eval-relative fixture
responses run again. A cache hit reuses prior evidence rather than executing a
fresh trial; a concrete model pin does not guarantee deterministic outputs.

**Use cases:**
- Development — Iterate on validators without re-running tasks
- CI/CD — Avoid redundant API calls for unchanged evals

Disable caching:
```bash
waza run evals/code-explainer/eval.yaml --no-cache
```

Specify cache location:
```bash
waza run evals/code-explainer/eval.yaml --cache --cache-dir ./my-cache
```

### Registry Grader Presets

Use registry commands to discover shared grader presets and add them to an eval without copying full grader definitions by hand:

```bash
waza registry search factual --kind grader
waza registry add example.com/acme/fact#factuality@v1.0.0 \
  --eval evals/code-explainer/eval.yaml \
  --name factuality_strict \
  --set config.threshold=0.9
```

`waza registry search` queries configured index sources. No public registry index is published yet (#1202), so the default `public` source is the reserved placeholder `https://example.com/waza-registry`. Project `.waza.yaml` files can define a top-level `registries:` list with named sources, and `--registry <name>` limits search to one of them. The current implementation returns bundled placeholder entries on the reserved `example.com` host; they are not published and will not resolve. Replace `example.com/acme/fact` with the `host/owner/repo` of a published module. If git reports that the repository does not exist, Waza fails with `registry module <host/owner/repo> was not found at <url>` and suggests `git ls-remote <url>`.

`waza registry add` appends a `ref:` grader entry to `eval.yaml`, resolves the ref with the shared remote grader resolver, and updates `waza.lock` with the pinned commit SHA and content digest. Remote executable program graders require `--allow-exec` or interactive confirmation because they can run local commands.

---

### Testing Against a Local Git Repo

When you are developing skills inside the same repository the skills are meant to operate on (for example, `eng/` tooling in `azure-sdk-for-rust`), you can have each task start with a clean checkout of that repo materialized into its workspace:

```yaml
# tasks/repo-aware.yaml
id: repo-aware
name: Repo-aware task
inputs:
  prompt: "Explain how the eng/ tooling builds release packages"
  workdir: my-repo
  repos:
    - type: worktree
      source: /Users/me/code/azure-sdk-for-rust
      commit: main
      dest: my-repo
expected:
  output_contains: ["eng/"]
```

The `worktree` strategy uses `git worktree add --detach` against the local source clone — it shares the source repo's `.git` object store (so it's cheap, no network) and uses `--detach` so branch/tag names won't conflict with the source repo's current checkout. Worktrees are removed via `git worktree remove --force` when the engine shuts down. See `## Git Repository Resources` in the README for the full field reference.
Within one Waza process, worktree creation and cleanup for the same Git repository run one at a time; tasks can still run in parallel.

To check the staged workspace before starting the initial actor session, use a
Waza build that supports this explicit boolean opt-in:

```yaml
config:
  workspace_capture_precheck: true
```

The setting is `false` by default, including when omitted. It requires
`executor: copilot-sdk` and cannot be combined with `workspace_capture: none`;
unsupported executors, including `mock` and `harbor`, are rejected. After
resources and the selected Git worktree are staged, the check applies the same
rooted capture traversal, exclusions, preserved paths, symlink rules, and
per-file, file-count, traversal-entry, and aggregate limits. It runs only for an
initial request with capture enabled, not resumed/follow-up requests or skipped
capture, retains no snapshot, and bypasses result-cache reads and writes. A
failure is reported as a workspace-capture failure; `waza run` exits 2 without
creating the failing task's actor session. The check conservatively rejects an
oversized file even if the actor could remove or shrink it, and passing does not
guarantee later capture: the unchanged post-turn limits still apply to files the
actor adds or enlarges. Standalone `waza preflight` does not perform this check or
inspect the selected revision/worktree.

Post-turn workspace capture is bounded and fail-closed by default. To run an
output/tool-only eval against a repository containing unrelated oversized files,
set `config.workspace_capture: none`. Admission rejects workspace-dependent or
unknown graders and checkpoints, outcome expectations, and `--snapshot-file`.
This does not restrict the actor's access to the workspace. See the
[schema reference](https://microsoft.github.io/waza/reference/schema/#workspace_capture)
for the supported grader allowlist.

For non-git fixture workspaces, set `inputs.context.fixture` to a file or directory relative to the eval spec directory. Directory fixture contents are copied into the fresh task workspace before the agent runs:

```yaml
inputs:
  context:
    fixture: fixtures/demo
  prompt: "Inspect repository files and summarize what you find."
```

---

### Skill Body Injection

By default, an eval with `skill: <name>` injects the target `SKILL.md` or `.agent.md` body into the agent system prompt. The injected `<skill_context>` block starts with `Base directory for this skill: <absolute path>`, so relative links in the body (for example `scripts/install.sh` or `assets/templates/`) resolve from the skill's or agent file's own directory even though the agent runs in a temp workspace. Set `config.inject_skill_body: false` to skip the injection; see `### Skill Body Injection` in the README for details.

---

### Filtering and Selective Runs

Run only specific tasks:

```bash
# By task name (glob patterns)
waza run evals/code-explainer/eval.yaml --task "basic*" --task "edge*"

# By tag
waza run evals/code-explainer/eval.yaml --tags "critical"
```

**Task names and tags** are defined in your task YAML files:

```yaml
# tasks/basic-usage.yaml
id: basic-usage
description: "Explain a simple function"
tags: ["basic", "core"]
```

---

### Parallel Execution

Run tasks concurrently to speed up evaluation:

```bash
# Use auto-sized workers
waza run evals/code-explainer/eval.yaml --parallel

# Use custom worker count
waza run evals/code-explainer/eval.yaml --parallel --workers 8
```

**When to use parallel execution:**
- Many tasks (50+)
- Long-running validators
- Development machines with spare CPU

---

### Multi-Model Comparison

Run the same evaluation against multiple models:

```bash
waza run evals/code-explainer/eval.yaml \
  --model "gpt-4o" \
  --model "claude-sonnet-4.6" \
  --model "gpt-4-turbo"
```

Results are grouped by model. Compare them in the dashboard or with:

```bash
waza compare results-gpt4.json results-sonnet.json
```

Comparisons use weighted scores when every file records them, and unweighted
scores otherwise. See
[which score each output shows](../site/src/content/docs/guides/graders.mdx#which-score-each-output-shows).

---

### CI/CD Integration

Waza's own repository checks use locked frontend dependencies. `Site Build` runs the full site Chromium suite, including preflight, compatibility, mobile-menu and screenshot tests. `Dashboard Build and Test` runs lint, a production build and the full dashboard Chromium suite when dashboard files or its workflow change. Both suites disable retries in CI and upload test/screenshot evidence; the dashboard artifact also retains the rebuilt embed inputs. PRs without dashboard changes report an explicit skip, not frontend qualification. After the dashboard workflow is available on the default branch, `workflow_dispatch` can qualify a selected branch even without dashboard file changes. These frontend checks do not replace Go, compatibility or native-platform gates.

Run waza as part of your GitHub Actions workflow:

```yaml
# .github/workflows/eval.yml
name: Evaluate Skills

on: [push, pull_request]

jobs:
  evaluate:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v4
        with:
          go-version: '1.27'
      - name: Install waza
        run: |
          curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash
      - name: Run evals
        run: |
          waza run --output results.json -v
      - name: Comment PR
        if: github.event_name == 'pull_request'
        uses: actions/github-script@v7
        with:
          script: |
            const fs = require('fs');
            const results = JSON.parse(fs.readFileSync('results.json'));
            github.rest.issues.createComment({
              issue_number: context.issue.number,
              owner: context.repo.owner,
              repo: context.repo.repo,
              body: `Evaluation Results: ${results.passCount}/${results.totalCount} passed`
            });
```

---

### Session Logging

Capture detailed session logs for debugging:

```bash
waza run evals/code-explainer/eval.yaml --session-log --session-dir ./logs
```

If the session log cannot be written or closed completely, waza prints a
stderr warning for each affected session log (one per model in multi-model
runs), naming the log path and error. The benchmark exit status and
result JSON are unchanged.

For custom agents evaluated with `copilot-sdk`, each `run_complete` log event includes the session digest's effective `tool_policy_mode` and any `tool_policy_denials`. The same fields are saved in results schema 1.3 and displayed in the dashboard trajectory view. Policies follow the selected agent and task-level skill paths, including resumed turns; omitted `tools:` is unrestricted, `tools: []` denies all tools, and populated lists allow only declared names and documented aliases. See the [custom agents guide](../site/src/content/docs/guides/custom-agents.mdx) for details and sandbox limitations.

Logs are stored in NDJSON format (one event per line):
```json
{"event":"task_started","id":"basic-usage","timestamp":"2024-01-15T10:30:00Z"}
{"event":"task_completed","id":"basic-usage","passed":true,"timestamp":"2024-01-15T10:30:05Z"}
```

---

### Output Formats

**Default format** (human-readable):
```bash
waza run evals/code-explainer/eval.yaml
```

**GitHub Comment format** (for PR comments):
```bash
waza run evals/code-explainer/eval.yaml --format github-comment
```

**JSON output** (for automation):
```bash
waza run evals/code-explainer/eval.yaml -o results.json
```

---

## Snapshot inspection and regrading

### Frozen independent prompt judging

Final eval/task prompt graders may opt into `config.evidence_context: {}` for
recorded task, visible conversation, canonical tools/results and output, with
optional exact `files` and reviewed `evaluator_only` exclusions. The fresh judge
has neither the actor session nor its live workspace. Omission preserves legacy
behavior; checkpoint, pairwise, continuation and `--evidence-snapshot` combinations
are rejected. This requires the current implementation, not an older CLI that
does not implement evidence context. Messages, tool starts (`sequence`) and tool
results (`result_sequence`) share one counter in the frozen bundle. Set
`truncate_tool_results: true` to judge runs
whose largest tool results must be shortened to fit the 256 KiB bundle limit.
`waza run --skip-graders` still records the bundle for a later `waza grade`.
Set `WAZA_EVIDENCE_JUDGE_CLI=embedded` to keep an actor on a pinned
`COPILOT_CLI_PATH` while the judge uses the embedded runtime; `COPILOT_GH_HOST`
and `GH_HOST` reach the judge with a hosted token.
Pairwise prompt grading runs the skills-disabled baseline first and compares the
final attempt for each matching task/trial. All selected task IDs must
be unique when pairwise grading is enabled. A final baseline attempt that fails
execution makes its observation unavailable, even if an earlier attempt produced
output. Saved-result `waza grade` does not
support pairwise comparisons; rerun with `waza run --baseline`.
Because the baseline pass cannot apply relative graders, pairwise judgments decide
baseline impact and the exit code: each judged task contributes its preference
`(skill_wins - baseline_wins) / judgments`, other tasks their pass-rate delta, and
the run exits `1` unless the mean is positive. Each task records the counts in
`skill_impact.pairwise_summary`.
With `--trials N`, `--baseline` also pairs run N of each arm into
`skill_impact.trials` (pair states, win/tie/loss, mean and SD of score deltas,
`low_sample`, and actor-session `efficiency` deltas for tokens, AI credits,
duration and tool calls) and writes an equal-task-weight `skill_impact_summary`; see
[Repeated baseline trials](https://microsoft.github.io/waza/reference/cli/#repeated-baseline-trials).
Each judge pass must call `set_pairwise_winner` with a valid verdict, and
pairwise grader names must not collide with another grader on that task.
Position-inconsistent comparisons are counted separately, not as ties or
preference-denominator entries; tasks with only inconsistent comparisons do not
contribute positive impact.

```bash
waza preflight examples/evidence-judge/eval.yaml --context-dir examples/evidence-judge/fixtures
waza run examples/evidence-judge/eval.yaml --context-dir examples/evidence-judge/fixtures --output results.json
waza grade examples/evidence-judge/eval.yaml --results results.json --task report --output regraded.json
```

Provide an explicit hosted token or BYOK environment configuration; stored login,
ambient actor config, hooks and skills are not inherited. The selected-file path
requires Linux/macOS, with 64 files, 64 KiB/file and 256 KiB/compact JSON bundle
limits. Formatting whitespace outside strings does not count toward that limit.
Missing/incomplete/redacted evidence fails before model startup, without
truncation or workspace recovery. Evidence-only regrading does not inspect
`--workspace` or `snapshot_path`. It uses the recorded task, even if the current
task changed, and newly selected files must already have been captured.
Current eval/task selection unions and evaluator-only exclusions are checked
again before any saved-evidence judge runs. Omitted judge models fall back to
the eval model (then `auto`); explicit hosted reasoning effort must pass the
isolated client's model-catalog checks before session creation.
Valid, run-bound legacy snapshot manifests are retained as provenance only:
old validations, result, grader-configuration and checkpoint artifacts become
unavailable for the new assessment. Invalid or mismatched unused manifests are
omitted with a warning; the frozen judge bundle is validated independently.

Ordinary failed judgments retain `grade`'s zero exit and report `passed: false` /
`status: failed`. Operational errors return nonzero and `status: error`, without
an `overall_score` in stdout. After evidence grading starts, requested output
retains safe failure diagnostics; publication errors propagate. Regrading can
incur new model charges, recorded once per session in `regrade_usage.sessions`;
this field covers the current regrade only and is omitted for a subsequent
mechanical-only regrade. In a mixed-task regrade, a later mechanical grader's
operational failure still publishes earlier judge observations and current
charges to the requested output, while withholding the overall score.
If verbose diagnostic output fails after judging, the saved observations and
charges are retained and the affected run is marked as an error.
Mechanical errors remain fail-fast and do not start any further judges;
this also applies within a task that mixes mechanical and evidence graders,
regardless of validator order. An error before the first evidence attempt
creates no new judge session.
Local evidence-admission and diagnostic-output errors also stop further judges;
prompt-execution failures can still aggregate across independent tasks.
Original `evaluation_usage` and actor billing remain
unchanged. Missing credits are unavailable, not zero. The existing Evidence view
reports per-run/per-grader submission metadata, not proof of inspection, accuracy,
or authenticity.
See the [canonical reference](https://microsoft.github.io/waza/guides/graders/#evidence-backed-independent-judging)
for complete YAML, authentication, native-runtime scope and privacy limits.

### Snapshot inspection

```bash
waza run eval.yaml --output results.json --snapshot ./snapshots/
waza replay ./snapshots/my-task-run1.json
waza grade eval.yaml --results results.json --workspace ./preserved-agent-workspace
```

Replay checks the stored event sequence in place, reporting out-of-order,
duplicate, and missing sequence numbers without normalizing the event list.
Strict mode (default) checks grader score/pass consistency and reports a
`status_inconsistency` divergence when an explicitly recorded final validation
failed or a checkpoint has failed/error status, contradicting a recorded pass.
Absent or null `passed`/`score` values are unavailable evidence, not failures;
an explicitly recorded `score: 0` with `passed: true` remains inconsistent.
Omitted checkpoint records are not treated as failures; skipped/error result
statuses are not reinterpreted. Replay does not contact an agent, re-run graders,
reconstruct files, or verify external state. Fixture and instruction hashes
identify bytes but do not preserve them; file-based grading needs the actual
agent workspace. Prompt graders may call the configured judge model. Live replay
is not implemented.

Use `--bisect` to compare ordered tool names and arguments across two valid
snapshots, including runs of different eval or skill versions. Equal sequences
(including two empty sequences) exit `0`; the first difference in a tool name,
arguments, or call count exits `1`. An input or output error exits `2`.
With `--json`, `match` is scoped by `"comparison_scope": "tool_names_and_arguments"`.
Bisect does not compare identity, tool results, final status or output, or grader
outcomes.

Portable evidence (manifest `1.0`, snapshot `1.1`) keeps missing-version defaults
for legacy eval/results readers at `1.4`, while results generated by current
source use schema `1.9` (published `v0.39.1` writes `1.7`). Task YAML has no
independent schema-version field or default.
It describes every trial, full source origin, source/content
digests, availability, completeness, redaction, unavailable versions, requested
`no_skills`/native skill control, and operational uncertainty. Requested
controls are not SDK enforcement proof. Cached trials retain source origin;
historical absence remains unassessed.
Raw manifest JSON must satisfy the complete embedded evidence schema before
decoded metadata can be assessed; missing fields and invalid null scalars are
withheld, not repaired into zero values. Schema-declared nullable fields remain valid.
Invalid metadata is withheld. Scoped requirement checks are existing grader
observations, not enforcement, causal explanations, new scores, or changed defaults.
API, interpretation reports and dashboard views inspect metadata without fetching
snapshot bytes. Their requirement references identify captured artifact metadata;
artifact-relative value pointers are unverified and withheld, with an explicit
limitation. Explicit snapshot-content verification independently checks digests
and pointer existence when the actual bytes are supplied.
Checkpoint observation labels include their declared `after_turn`, so the same
grader's observations at different turns remain distinguishable in `--interpret`.
Interpretation also lists each captured-artifact reference's ID and source origin
as metadata only, without claiming verified values. Present zero-valued source
run/attempt fields mean unavailable attribution; the dashboard labels them
unavailable without copying the selected result's lineage. Nonzero mismatches
remain withheld, and omitted/null required fields remain invalid.
Requirements with omitted, null, or empty check lists remain visible as unassessed
in interpretation; populated sibling observations are retained.
Finite authored inputs select a separate manifest schema `1.1`; native execution
evidence remains `1.0`. Both raw schema profiles reject malformed required fields
without resealing them, and authored-input manifests cannot acquire executed or
cached-run attribution.

Snapshot capture sanitizes typed JSON and structurally sensitive keys before
serialization without modifying original results. Unsafe keys/identifiers,
opaque bytes, duplicate/trailing JSON, excessive depth, unsupported values, and
invalid policies fail safely. Numeric lexical tokens are retained. Environment
capture is default-deny; custom redaction replaces defaults unless `extend: true`.
Pattern matching cannot certify confidentiality: inspect before sharing. Rule
counts include selected files; normalization-only changes are not secret matches.

New captures report each artifact's `redacted` flag from its own materialized
content changes, independently of the capture-wide match count. Validation
changes also mark their enclosing result, but metadata, environment and file
changes do not contaminate unchanged siblings. Core JSON representation-only
normalization and no-op replacements are not changes; removal of a materialized
field is. Historical flags remain as recorded.

```bash
# Select only reviewed agent-visible UTF-8 regular files (Linux/macOS)
waza run eval.yaml --snapshot ./snapshots --snapshot-file report.txt \
  --snapshot-evaluator-only private-rubric.txt \
  --snapshot-max-file-bytes 1048576 --snapshot-max-total-bytes 10485760 \
  --output results.json

# Narrow file-only regrading from an explicitly reviewed snapshot
waza grade eval.yaml --results results.json --task report-task \
  --evidence-snapshot ./reviewed-snapshot.json --output regraded.json
```

Repeatable selected files/exclusions require `--snapshot`; both byte limits must
be positive (defaults: 1 MiB/file, 10 MiB total). Credentials and evaluator-only
files must never be captured. Allow-listing is not authorization proof: review
agent visibility and exclusions. Selected files use private directories/files
and randomized non-overwriting names; ordinary no-file snapshot defaults remain.
Partial capture and capture/publication failure have safe missing/unavailable
states. Capture adds no path fetching or export/upload. Existing explicitly
configured result storage still uploads results, including evidence metadata,
but does not fetch or upload separate snapshot files.

Immediate capture-to-write uses private publication for any nonempty selected-file
request, including zero preserved files. The internal request marker is not
serialized; loaded/manual zero-file snapshots keep historical writer routing.
Failure evidence retains policy-validated eval/task identity when available;
otherwise it records unavailable attribution with numeric lineage only.
This does not sanitize or replace original execution result fields.
The dashboard and `--interpret` report missing source identifiers as unavailable;
they do not substitute the displayed evaluation or task identity.
Requirement observations may reference captured artifacts, including explicitly
partial or redacted captures, but not unavailable, unrequested, or digest-only
artifacts. A resolvable metadata identity does not establish observed content.

Before selected content is read, metadata-only exclusion admission permits at
most 256 entry inspections and depth 32, including descendants and repeated
inspections. Limit, inspection and resource failures prevent capture; no silent
pruning or descriptor-limit increases are attempted. Unrelated hard links and
missing-exclusion neighbors remain eligible. Root/child admission rejects
symlinks except the explicitly validated macOS `/var` and `/tmp` system aliases.
Identity and before/after metadata checks do not freeze concurrent same-user
directory membership or certify atomic/authentic state. A late close failure
after verified publication retains a residual path with unavailable evidence.
Private-file cleanup failure can similarly retain one independently verified
complete residual, including a hidden temporary file, with an explicit error
and unavailable capture evidence. Additional possible residue is reported
separately; one path cannot enumerate it. Partial/changed bytes and unverified
moved-root locations do not become complete snapshots or cleanup success.

Selected-state destination publication on Linux/macOS uses component-wise
no-follow creation/admission, including intermediate directories. Missing
directories are created `0700`; existing ancestors need not be private, but the
final directory must be `0700`. Identity rechecks before evidence writes and
before/after linking never recreate missing directories. Failures may leave
newly created empty directories; these observations do not protect a moving
same-user namespace. Ordinary metadata-only snapshot output is unchanged.

Evidence-snapshot regrading on Linux/macOS requires `--task`, exactly one assessed matching run,
no explicit `--workspace`, original manifest/full-origin verification, and
complete unredacted file text/digests. Only explicit required file-grader
`must_exist`/`content_patterns` inputs are privately materialized. It rejects
all non-file graders, output-based expectations, absence/wildcard checks, and
file graders without explicit required paths. Checks cover only the materialized
captured subset: `must_not_match` checks a selected file's complete verified text,
not absence from the original workspace.
Regrading keeps `source_manifest_sha256` and invalidates
original result/validation/grader-configuration/checkpoint links. Older workspace
grading is unchanged; no extra automatic model calls are introduced.
Capture byte limits are not reapplied to independently supplied snapshots during
workspace verification/materialization; review their sizes before selection.
Expected materialized bytes and observed metadata are checked before workspace
return; integrity after that point is not certified.
The [task authoring example](../site/src/content/docs/guides/eval-yaml.mdx#link-intent-to-existing-checks)
shows how descriptive `requirements` reference existing scoped graders without
adding assertions or changing pass/fail.

See the [complete evidence guide](../site/src/content/docs/guides/snapshot-replay.mdx)
for hash canonicalization, completeness limits, and a runnable mock example;
the [dashboard Evidence tab](../site/src/content/docs/guides/dashboard.mdx#portable-evidence)
shows every trial without local-file fetching.

## Dashboard

The `waza serve` command launches an interactive web dashboard for viewing and analyzing evaluation results.

AI Credits uses the Copilot SDK's final `session.usage.getMetrics` totals, with an independently bounded shutdown fallback. The evaluation's execution ledger covers all attempts (including discarded retries), prompt graders, responders/classifiers, triggers, and evaluation-analysis sessions. Resumed cumulative snapshots count once; multi-turn token-limit grading uses the latest snapshot before shutdown. Cached task diagnostics remain visible but their historical credits are excluded from current billing. Result JSON persists this scope in `evaluation_usage.sessions`; an empty scope never falls back to cached billing. Cross-evaluation session reuse subtracts known starting counters, otherwise affected billing stays unavailable.

A run or model aggregate is unavailable if any contributing metric or model attribution is missing. The average KPI excludes unavailable runs, and Trends explicitly counts them instead of plotting zero. Primary billing views and CSV omit estimated USD; credits display up to nine fractional digits, while CSV preserves the numeric API value with an empty cell for unavailable usage.

### Starting the Dashboard

```bash
waza serve
```

The dashboard opens automatically at `http://localhost:3000`.

### Navigation

- **Overview** — Evaluation summary, pass rates, recent runs
- **Run Details** — Click a run to inspect task results, resolved prompts, and execution trajectories
- **Compare** — Select multiple runs to compare models
- **Trends** — Historical pass rates and performance over time
- **Live View** — Real-time results during active evaluations

### Dashboard Features

- **Sortable run history** — Click a column's sort button to cycle through both directions and the original order. Text columns start ascending, numeric columns start descending, and **When** sorts by the run timestamp. Pass Rate and W. Score are display-only columns. Click a row to open its run details.
- **Live updates** — See results as tasks complete
- **Prompt inspection** — Review the raw resolved prompt sent to each task, format JSON prompts, and copy prompt text
- **Recorded reliability** — Run detail shows stored Wilson pass-rate intervals with trial counts, the suite success-rate interval (one sample per task), pass^k estimates (all k trials pass) and pass@k estimates (at least one of k trials passes), each averaged over tasks. These are separate from the bootstrap weighted-score interval and are not between-run significance tests. Missing historical fields show **Not assessed**, never reconstructed estimates.
- **Search** — Find runs, tasks, and models
- **Filtering** — Filter by status (passed/failed), tags, date range
- **Export** — Download results as CSV or JSON
- **Dark mode** — Switch to dark theme for comfortable viewing

### Advanced Dashboard Flags

**Custom port:**
```bash
waza serve --port 8080
```

**Skip auto-open:**
```bash
waza serve --no-browser
```

**Load results from archive:**
```bash
waza serve --results-dir ./previous-runs
```

**JSON-RPC for IDE integration:**
```bash
waza serve --tcp :9000
```

---

## Troubleshooting

### Reading a failed command

After an error, waza prints one line saying whether the failure is your setup
(`user`), an outside service (`external`) or a likely waza bug (`waza`), with a
fix hint. Unclassified errors count as possible waza bugs. Set
`WAZA_ERROR_FORMAT=json` to get the error as one JSON object on stderr. Exit
codes are unchanged. The
[troubleshooting errors reference](https://microsoft.github.io/waza/reference/errors/)
lists every code. The commands that validate `.waza.yaml` during setup report
invalid project configuration as a setup problem, with a hint to fix the file.

### Port Already in Use

If you see "address already in use," the default port 3000 is taken.

**Solution:** Use a different port:
```bash
waza serve --port 3001
```

Or find and stop the process using port 3000:
```bash
# macOS/Linux
lsof -i :3000
kill -9 <PID>

# Windows
netstat -ano | findstr :3000
taskkill /PID <PID> /F
```

---

### No Results Found in Dashboard

If the dashboard shows no results:

1. **Check results directory:** Make sure you've saved results with `-o`:
   ```bash
   waza run evals/code-explainer/eval.yaml -o results.json
   ```

2. **Specify results directory:** If results are in a subdirectory:
   ```bash
   waza serve --results-dir ./eval-results
   ```

3. **Verify file format:** Results must be JSON files (`*.json`).

---

### Fixture Directory Not Found

If you see "fixture directory not found":

1. **Check the path:** Is your `--context-dir` correct?
   ```bash
   waza run eval.yaml --context-dir ./evals/fixtures
   ```

2. **Use relative paths:** Path is relative to the spec file:
   ```
   eval.yaml
   fixtures/
   ```

3. **From any directory:** Specify absolute paths:
   ```bash
   waza run /path/to/eval.yaml --context-dir /path/to/fixtures
   ```

---

### Validation Failures

If tasks fail validation unexpectedly:

1. **Enable verbose output:** See what the model returned:
   ```bash
   waza run eval.yaml -v
   ```

2. **Check your validators:** Are the rules too strict?
   ```yaml
   validators:
     - type: contains
       value: "function"
       caseSensitive: false  # Don't be too strict
   ```

3. **Adjust expected output:** Make rules realistic:
   ```yaml
   expectedOutput:
     - type: contains
       value: "important keyword"  # Not every word needs to match
   ```

---

## Next Steps

- **[Create your first skill](./GETTING-STARTED.md)** — Step-by-step walkthrough
- **[Skill best practices](./SKILL-BEST-PRACTICES.md)** — Guidelines for effective skills
- **[Validators reference](./GRADERS.md)** — All validator types and options
- **[Token limits](./TOKEN-LIMITS.md)** — Optimize SKILL.md for size
- **[Examples](../examples/)** — Real eval suites to explore

---

## Getting Help

- **[GitHub Issues](https://github.com/microsoft/waza/issues)** — Report bugs or request features
- **[Discussions](https://github.com/microsoft/waza/discussions)** — Ask questions, share ideas
- **[Waza Examples](../examples/)** — Runnable evaluation suites

---

**Happy evaluating! 🚀**
