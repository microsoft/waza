## Summary

<!-- 2-4 sentences: what changed, why it changed, and the user-visible outcome. -->

## Related issue

<!-- Use "Fixes #123" if merging this PR completes the issue. Use "Refs #123"
for partial stack layers, umbrella issues, and release trackers. Only the
final layer that completes an issue uses "Fixes #123". -->

## PR size

<!-- Default limit: 400 changed lines (generated, lockfile and fixture data excluded).
For a larger change, add one line outside this comment:
  stack: N/M                 (this is layer N of M; link the other layers)
  size:large: <reason>       (why this cannot be split)
See AGENTS.md "PR size and stacking". -->

## Agent handoff

<!-- Keep this concrete so another human or agent can continue the work if needed.
Describe later layers without closing keywords, e.g. "the final layer completes #123". -->

- Scope:
- Key files changed:
- Important decisions:
- Follow-ups or known gaps:

## Type of change

- [ ] Bug fix
- [ ] New feature
- [ ] Documentation update
- [ ] Refactor or maintenance
- [ ] CI/CD or release change

## Validation

<!-- Check every command or manual check that applies. If skipped, explain why. -->

- [ ] `go test ./...`
- [ ] `make lint` or `golangci-lint run`
- [ ] Docs site checked, if docs changed
- [ ] Web/dashboard checks run, if `web/` changed
- [ ] Manual validation completed:
- [ ] Not applicable; reason:

## Documentation

- [ ] README updated, if user-facing behavior changed
- [ ] `site/` docs updated, if CLI, YAML, dashboard, or validator behavior changed
- [ ] Examples updated, if relevant
- [ ] Not applicable

## Risk and rollback

<!-- Note compatibility risks, migration steps, or how to safely revert if needed. -->

- Risk level: Low / Medium / High
- Rollback plan:

## Notes for reviewers

<!-- Call out tradeoffs, risky areas, or specific files/logic reviewers should focus on. -->
