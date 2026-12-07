# Required Skills Validation

This README illustrates how `required_skills` checks names in eval-level skill
directories. **It is not a runnable demo:** no eval, task, or skill definitions
for the examples below are included in this directory.

## Parent collection

Assume an eval directory contains a `skills` collection with no `SKILL.md` or
`*.agent.md` files at its root, and these valid, readable regular definitions:

- `skills/azure-deploy/SKILL.md`, with frontmatter name `azure-deploy`
- `skills/azure-prepare/SKILL.md`, with frontmatter name `azure-prepare`
- `skills/azure-validate/SKILL.md`, with frontmatter name `azure-validate`

This illustrative eval configuration fragment lists the parent directory once:

```yaml
config:
  skill_directories:
    - ./skills
  required_skills:
    - azure-deploy
    - azure-prepare
    - azure-validate
```

The directory resolves relative to the eval file. Given the assumptions above,
required-skill discovery can match the names in eligible immediate child
directories. It does not recursively scan grandchildren; a direct `SKILL.md`
at the collection root takes precedence and prevents scanning its children.
Hidden child directories and those named `node_modules` or `vendor` are
excluded.

## Validation and timing

When the check runs, a missing required name fails validation. An omitted or
empty `required_skills` skips this check, not other validation.

`waza preflight` performs the eval-level check without starting an engine.
`waza run` checks before executing tasks, but run setup (including a configured
`before_run` hook), task admission, and engine initialization can happen first.
A required-skill failure therefore does not mean that no setup has run.

Malformed definitions are warned about and skipped. Preflight reports
unreadable or non-regular definitions as invalid; runtime required-skill
discovery warns and skips them.

## Task overrides

The check uses eval-level paths, not each task's eventual selection. A nonempty
task-level `skill_directories` replaces the eval-level paths. In a scenario,
this illustrative task fragment disables skills for that task:

```yaml
skill_directories: []
```

The eval-level check can pass based on `./skills` even though the task receives
no skills. Admission does not guarantee that a required skill remains available
or can be loaded or invoked after task overrides.
