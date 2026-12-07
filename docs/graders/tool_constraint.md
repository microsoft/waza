### `tool_constraint` - Tool Usage Constraint Grader

Validates which tools an agent used (or avoided).

**Tool spec format** — match tool name and optionally arguments:

```yaml
- type: tool_constraint
  name: guardrails
  config:
    expect_tools:
      - tool: "bash"
        command_pattern: "azd\\s+up"   # optional regex on the command argument
      - tool: "skill"
        skill_pattern: "my-skill"      # optional regex on the skill argument
      - tool: "edit"                   # match tool name only (any args)
        path_pattern: "\\.go$"         # optional regex on the path argument
        args:
          path: { regex: "^src/" }     # structured matcher on arbitrary args
    reject_tools:
      - tool: "bash"
        command_pattern: "rm\\s+-rf"
    allow_only:
      - tool: "bash"                   # exact name, NOT a regex
      - tool: "edit"
      - tool: "view"
```

**Options:**

| Option         | Type | Description                                                                              |
|----------------|------|------------------------------------------------------------------------------------------|
| `expect_tools` | list | Tool specs that MUST have been called (lower bound).                                     |
| `reject_tools` | list | Tool specs that MUST NOT have been called.                                               |
| `allow_only`   | list | Allow-list of tool specs (upper bound). Any observed tool call not matching an entry is a violation. Declared entries do NOT need to be exercised. An empty list denies all tool use. |

At least one option must be configured.

**Tool spec entry fields (structured format):**

| Field             | Type | Required | Description                                                                                                                              |
|-------------------|------|----------|------------------------------------------------------------------------------------------------------------------------------------------|
| `tool`            | str  | yes      | For `expect_tools`/`reject_tools`: regex matched against the tool name (case-insensitive). For `allow_only`: exact tool name (case-insensitive) — an entry `bash` will NOT match `bashful`. |
| `command_pattern` | str  | no       | Regex matched against the `command` argument (e.g. bash/powershell).                                                                     |
| `skill_pattern`   | str  | no       | Regex matched against the `skill` argument (skill invocations).                                                                          |
| `path_pattern`    | str  | no       | Regex matched against the `path` argument (file-based tools).                                                                            |
| `args`            | map  | no       | Structured argument matchers keyed by argument name.                                                                                     |

`args` supports the same structured matchers used by the `tool_calls` grader:

| Matcher | Meaning |
|---------|---------|
| `equals` | Deep equality with the supplied value |
| `regex` | RE2 match against the stringified argument |
| `contains` | Substring match against the stringified argument |
| `range` | Numeric bounds with `gte`, `lte`, `gt`, or `lt` |
| `json_schema` | JSON Schema validation for the argument value |

For an entry qualified by `args`, `command_pattern`, `skill_pattern`, or
`path_pattern`, the grader prefers the matching `tool_events[].args` object over
the typed `session_digest.tool_calls[].arguments` projection. Calls correlate
by unique call ID plus a compatible, source-aware tool name; sequence or
position is used only when it is unambiguous and does not contradict a
nonempty ID. A canonical event is never reused for another call. Name-only
entries do not inspect argument evidence.

An omitted canonical event or omitted `args` uses the established typed-digest
fallback for legacy results. An explicit `{}` overrides that projection and can
therefore make a named argument absent. Live SDK arguments that decode as nil
are omitted. Literal `null` in saved results, scalars, arrays, duplicate or
conflicting identities, and otherwise ambiguous canonical evidence are
operational grading errors rather than a scored failure (or a passing
rejection). Unrelated events that a constraint does not consume do not change
the verdict.

Canonical JSON numbers retain their original decimal tokens through saved-result
loading. Equality, range, regex, and string matching therefore distinguish
adjacent values above JavaScript's exact-integer range. This can correct an
earlier rounded verdict on regrade. Precision already lost by an upstream
engine or saved as a binary floating-point value cannot be recovered. The
shared `tool_calls` grader keeps its historical permissive event correlation;
its argument matchers use the same exact-number behavior.

**Scoring:** `passed_checks / total_checks`

Each `expect_tools` and `reject_tools` entry counts as one check. For `allow_only`, each observed tool call counts as one check and each undeclared call counts as one failure; a session that made no tool calls at all counts as one vacuous pass.

**`allow_only` vs `expect_tools`**

- `expect_tools` is a *lower bound*: each listed tool must appear at least once.
- `allow_only` is an *upper bound*: each observed tool call must match at least one listed spec, but listed specs don't have to be used.
- The two compose. Use `expect_tools` for "the agent must have called X", `allow_only` for "the agent may only have called things in this set".

`allow_only` is also what `.agent.md` frontmatter `tools:` declarations desugar to — see the [custom agents guide](/waza/guides/custom-agents/).

