# Getting Started with Waza

A skill walkthrough within Waza's workflow, skill and custom-agent evaluation
platform. Begin with [Concepts](../site/src/content/docs/concepts.mdx) and the
[offline workflow Quick Start](../site/src/content/docs/quick-start.mdx).
Scenario authoring/preflight are available in published `v0.39.0`
(October 20, 2026). Install the release or run `waza update`; see
[availability and platform limits](../site/src/content/docs/reference/releases.mdx).
Before any real SDK run, read the
[authentication, permissions and possible-cost prerequisites](../site/src/content/docs/getting-started.mdx#authenticate-before-real-execution).
The mock config below checks harness wiring only, not agent quality.

> **Custom Agents:** Waza also supports evaluating VS Code custom agents (`.agent.md` files) with automatic tool constraint validation. This guide focuses on `SKILL.md`-based skills — see the [Custom Agents guide](https://microsoft.github.io/waza/guides/custom-agents/) for `.agent.md` evaluation.

## Prerequisites

- **waza** installed (see [Installation](../README.md#installation))
- **Go 1.27.5+** (if building from source)
- A text editor for SKILL.md and eval configuration

## Two Workflows: Project vs Standalone

For a workflow without a target skill, use `waza new eval inventory --scenario`
then `waza run evals/inventory/eval.yaml`. This runs a real Copilot SDK agent
against sanitized repository fixtures and requires normal runtime/authentication.
Scenario evals explicitly select exact schema `2.0`; tasks/results remain
`1.x`. See [scenario examples](../examples/scenarios/README.md) for CLI/MCP
templates, optional skill/custom-agent context, and offline harness limitations.
The project/standalone skill workflows below remain unchanged.

Waza supports two skill development workflows:

| Workflow | Best For | Structure |
|----------|----------|-----------|
| **Project Mode** | Multiple skills in one repo | `skills/` + `evals/` directories |
| **Standalone Mode** | Single skill, minimal setup | Self-contained skill directory |

Choose **Project Mode** if you're building multiple skills or contributing to [microsoft/skills](https://github.com/microsoft/skills). Use **Standalone** for quick single-skill experiments.

---

## Project Mode: Multi-Skill Workspace

### Step 1: Initialize Your Project

```bash
# Create a project without the interactive skill prompt
waza init my-skills-repo --no-skill
cd my-skills-repo
```

This creates:

```
my-skills-repo/
├── skills/           # Skill definitions
├── evals/            # Evaluation suites
├── .github/workflows/eval.yml  # CI/CD pipeline
├── .gitignore
└── README.md
```

In a TTY, plain `waza init` can prompt for a first skill. This example uses
`--no-skill` so the next command creates it exactly once.

Scaffolding is offline. Current source builds default fresh projects to the
Copilot SDK's dynamic `auto` routing alias; published v0.42.2 scaffolded
`claude-sonnet-4.6`. Existing explicit models are preserved, and `auto` does
not prove model access or successful execution. See
[model selection and recovery](../site/src/content/docs/getting-started.mdx#authenticate-before-real-execution).

### Step 2: Create a New Skill

```bash
waza new skill code-explainer
```

This scaffolds:

```
my-skills-repo/
├── skills/
│   └── code-explainer/
│       └── SKILL.md              # Skill definition
├── evals/
│   └── code-explainer/
│       ├── eval.yaml             # Eval configuration
│       ├── tasks/
│       │   ├── basic-usage.yaml
│       │   ├── edge-case.yaml
│       │   └── should-not-trigger.yaml
│       └── fixtures/
│           └── sample.py
```

### Step 3: Define Your Skill

Edit `skills/code-explainer/SKILL.md`:

```yaml
---
name: code-explainer
description: |
  **ANALYSIS SKILL** - Explains what existing code does by walking through its logic, parameters and return values.
  USE FOR: Explaining code, analyzing code patterns, refactoring suggestions
  DO NOT USE FOR: Running code, generating boilerplate
---

# Code Explainer

## Overview

Helps developers understand existing code by breaking down logic, identifying patterns, and explaining complex sections.

## Usage

**Triggers:**
- "Explain this Python function"
- "What does this code do?"
- "Walk me through this algorithm"

## References

- [Python AST Module](https://docs.python.org/3/library/ast.html)
- [Code Analysis Best Practices](https://example.com)
```

### Step 4: Write Evaluation Tasks

Edit `evals/code-explainer/tasks/basic-usage.yaml`:

```yaml
id: basic-usage-001
name: Basic Usage - Python Function
description: Test that the skill explains a simple Python function correctly.
tags:
  - basic
  - happy-path
inputs:
  prompt: "Read sample.py and explain how the function works, what each parameter means, and how its return value is computed. Include any edge cases."
  files:
    - path: sample.py
expected:
  output_contains:
    - "function"
    - "parameter"
    - "return"
  outcomes:
    - type: task_completed
  behavior:
    max_tool_calls: 5
```

Create additional tasks in `evals/code-explainer/tasks/` as needed:

- `edge-case.yaml` — boundary conditions, error handling
- `should-not-trigger.yaml` — negative tests (prompt doesn't match skill intent)
- `advanced.yaml` — complex scenarios

### Step 5: Add Test Fixtures

Place test files in `evals/code-explainer/fixtures/`:

**fixtures/sample.py:**

```python
def fibonacci(n):
    """Calculate the nth Fibonacci number."""
    if n <= 1:
        return n
    return fibonacci(n - 1) + fibonacci(n - 2)
```

**fixtures/complex.py:**

```python
class DataProcessor:
    def __init__(self, data):
        self.data = data
    
    def transform(self):
        return [x * 2 for x in self.data if x > 0]
```

### Step 6: Configure Your Evaluation

Edit `evals/code-explainer/eval.yaml`:

```yaml
name: code-explainer-eval
description: Evaluation suite for code-explainer skill
skill: code-explainer
version: "1.0"

config:
  trials_per_task: 1           # Run each task once
  timeout_seconds: 300         # 5-minute timeout
  parallel: false              # Run tasks sequentially
  executor: mock               # Mock agent execution
  model: gpt-4o
metrics:
  - name: task_completion
    weight: 1
    threshold: 1

graders:
  - type: code
    name: has_output
    config:
      assertions:
        - "len(output) > 100"
  
  - type: text
    name: explains_concepts
    config:
      regex_match: ["(?i)(function|variable|parameter|return|logic)"]
  
  - type: behavior
    name: reasonable_cost
    config:
      max_tool_calls: 10

tasks:
  - "tasks/basic-usage.yaml"
```

### Step 7: Run Evaluations

```bash
# Run all evaluations
waza run

# Run one skill's evaluations
waza run code-explainer

# Verbose output
waza run code-explainer -v

# Save results
waza run code-explainer -o results.json
```

Expect exit **0** and **1/1 selected tasks passed**: `basic-usage-001`.
Only the explanation task edited above is selected. Other scaffolded tasks
remain on disk; add task-appropriate predicates before selecting them.
This mock result checks harness wiring, not an agent's explanation quality.
The native `code` grader in this example requires Python.

### Step 8: Check Skill Readiness

Check static skill compliance and readiness (not production readiness or safety):

```bash
# Check all skills
waza check

# Check one skill
waza check code-explainer

# Improve compliance interactively
waza dev code-explainer --target high --auto
```

Output for `waza check code-explainer` (middle sections elided):

```
🔍 Skill Readiness Check
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

Skill: code-explainer

📋 Compliance Score: High
   ✅  Excellent! Your skill meets all compliance requirements.

📐 Spec Compliance: 9/9 checks passed
   ✅  Meets agentskills.io specification.

[Links, Token Budget, Evaluation Suite, Schema Validation and Advisory Checks elided]

✅  Your skill is ready for submission!
```

A description under 150 characters scores Low. Readiness needs compliance of
Medium-High or higher with no blocking token, link, schema or spec failures.

### Step 9: Commit and Push

```bash
# Stage changes
git add skills/ evals/

# Commit
git commit -m "feat: add code-explainer skill

- SKILL.md with comprehensive documentation
- 5 evaluation tasks covering basic, edge case, and negative tests
- Eval suite with code, regex, and behavior validators"

# Push to trigger CI
git push -u origin my-feature

# Open PR
# CI automatically runs: waza run code-explainer
# Results posted as workflow artifact
```

---

## Standalone Mode: Single-Skill Repository

Use this for a single skill, quick prototypes, or when you don't need a workspace.

### Step 1: Create a Standalone Skill

```bash
waza new skill my-translator
```

This creates a self-contained directory:

```
my-translator/
├── SKILL.md                    # Skill definition
├── evals/
│   ├── eval.yaml             # Eval spec
│   ├── tasks/
│   │   ├── basic-usage.yaml
│   │   ├── edge-case.yaml
│   │   └── should-not-trigger.yaml
│   └── fixtures/
│       └── sample.txt
├── .github/workflows/
│   └── eval.yml              # Ready-to-use CI
├── .gitignore
└── README.md
```

### Step 2-9: Same as Project Mode

Follow steps 3-9 above, but run commands from the skill root:

```bash
cd my-translator

# Define skill
edit SKILL.md

# Write tasks
edit evals/tasks/basic-usage.yaml

# Add fixtures
echo "Sample text for translation" > evals/fixtures/sample.txt

# Run evaluations
waza run evals/eval.yaml --context-dir evals/fixtures -v

# Check readiness
waza check

# Commit and push
git add .
git commit -m "feat: add my-translator skill"
git push
```

---

## Workspace Auto-Detection

Waza automatically detects your workspace structure and adapts commands:

### Detection Rules

Waza checks for workspace context in this order:

1. **Single-skill (SKILL.md in CWD)** → Use that skill directly
2. **Single-skill (SKILL.md in parent)** → You're inside a skill subdirectory
3. **Multi-skill (skills/ + evals/)** → Use project structure
4. **Standalone child skills** → Find immediate children with SKILL.md

### Examples

```bash
# Project mode: Run from project root
cd my-skills-repo
waza run              # Runs all skills' evals
waza run code-explainer  # Run one skill

# Project mode: Run from subdirectory
cd my-skills-repo/skills/code-explainer
waza check            # Finds SKILL.md in parent, checks readiness

# Standalone mode
cd my-translator
waza run evals/eval.yaml  # Self-contained
waza check               # Checks current skill

# Multi-skill sibling scan
cd sibling-skills
# Scans ./*/SKILL.md and ./evals/*/eval.yaml
waza run              # Run all discovered skills
```

---

## Advanced: Interactive Skill Wizard

Create skills with guided metadata collection:

```bash
waza new skill code-formatter
```

The wizard asks:

- Skill name
- Type (utility, analysis, generation, etc.)
- Triggers (example prompts)
- Description
- References

And generates a complete SKILL.md.

---

## Migration: Old Layout to New Separated Layout

If you have an old co-located layout:

```
my-skills-repo/
└── code-explainer/
    ├── SKILL.md
    └── eval.yaml
```

Migrate to the separated convention:

```bash
# Initialize new structure
cd my-skills-repo
waza init --no-skill

# Move existing skill
mkdir skills
mv code-explainer skills/

# Create eval directory structure
mkdir -p evals/code-explainer
mv skills/code-explainer/eval.yaml evals/code-explainer/
mkdir -p evals/code-explainer/{tasks,fixtures}

# Move tasks and fixtures if you have them
# (This depends on your existing structure)

# Test the new layout
waza run code-explainer
```

---

## Typical Development Workflow

```bash
# 1. Start project
waza init my-project && cd my-project

# 2. Create a skill
waza new skill my-skill

# 3. Define the skill
edit skills/my-skill/SKILL.md

# 4. Write evaluation tasks
edit evals/my-skill/tasks/*.yaml

# 5. Add test fixtures
cp ~/my-fixtures/* evals/my-skill/fixtures/

# 6. Run evaluations locally
waza run my-skill -v

# 7. Improve based on failures
# (edit SKILL.md or tasks as needed)
waza run my-skill -v

# 8. Check readiness
waza check my-skill

# 9. Optimize token usage
waza tokens count skills/my-skill/SKILL.md
waza tokens suggest skills/my-skill/SKILL.md

# 10. Commit and push
git add .
git commit -m "feat: add my-skill"
git push

# 11. CI runs automatically, results posted to PR
```

### Delegate eval work to an agent

The public [Writing Eval Specs guide](https://microsoft.github.io/waza/guides/eval-yaml/)
includes an agent-ready workflow and copyable delegation prompt. Give the agent:

- The target `SKILL.md` or `.agent.md`
- The issue, implementation diff, or behavior being added
- The existing eval directory, when updating an established suite
- The Writing Eval Specs guide

The agent is expected to treat the JSON schemas as authoritative, preserve
stable task IDs and unrelated coverage, use fixtures or `mcp_mocks` instead of
live state where possible, and report the exact verification commands and
results.

For `SKILL.md` targets, verification includes `waza spec verify`. That command
does not accept `.agent.md`; for custom agents, validate `eval.yaml` and task
files against `schemas/eval.schema.json` and `schemas/task.schema.json`, then
run the changed task and the full relevant suite with `waza run`.

---

## Next Steps

- **[Agent-ready Eval Authoring](https://microsoft.github.io/waza/guides/eval-yaml/#agent-ready-workflow)** — Delegate creation and maintenance safely
- **[Grader Reference](GRADERS.md)** — Understand all grader types
- **[Eval Spec Format](../README.md#eval-spec-format)** — Full YAML schema
- **[CI/CD Integration](SKILLS_CI_INTEGRATION.md)** — GitHub Actions setup
- **[Token Management](TOKEN-LIMITS.md)** — Optimize skill size
- **[Demo Guide](DEMO-GUIDE.md)** — Live presentation scenarios

---

## Troubleshooting

### "skill not found in workspace"

Make sure you're in a project with `skills/` directory or a standalone skill with `SKILL.md`.

### "eval.yaml not found"

Check that:

- File is at `evals/{skill-name}/eval.yaml` (project mode)
- Or at `{skill}/evals/eval.yaml` (standalone)
- Or at `{skill}/eval.yaml` (legacy/co-located)

### "No tasks in eval.yaml"

Ensure your `eval.yaml` has:

```yaml
tasks:
  - "tasks/*.yaml"
```

And that you have `.yaml` files in `tasks/` directory.

### "Mock executor always passes"

The `mock` executor is meant for local iteration without API calls. For real evaluation, use `executor: copilot-sdk` with the default Copilot route or configure a custom Copilot SDK provider with `COPILOT_BASE_URL` / `COPILOT_PROVIDER_BASE_URL`.

---

## Support

- **Issues:** [github.com/microsoft/waza/issues](https://github.com/microsoft/waza/issues)
- **Discussions:** [github.com/microsoft/waza/discussions](https://github.com/microsoft/waza/discussions)
