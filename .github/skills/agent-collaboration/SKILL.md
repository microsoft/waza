---
name: "agent-collaboration"
description: "Standard collaboration patterns for all squad agents — worktree awareness, decisions, cross-agent communication"
domain: "team-workflow"
confidence: "high"
source: "extracted from charter boilerplate, with Waza's governance-aligned reviewer rejection override"
---

## Worktree and state ownership

Make code edits only in the assigned checkout; resolve its root with
`git rev-parse --show-toplevel`. Resolve `.squad/` paths against the
coordinator-supplied `TEAM ROOT`, which may be that checkout, the main checkout,
or external state (see `.squad/templates/worktree-reference.md`). Never use
another agent's workspace. Preserve existing edits.

Follow `.squad/governance.md` and the `coordinator-source-of-truth` skill for
state ownership. Record shared decisions in
`.squad/decisions/inbox/{your-name}-{brief-slug}.md` with date, author, decision
and rationale; do not edit the shared ledger or another agent's history.
Read only task-relevant charters and history.

Request a bounded handoff from the coordinator when required expertise is
missing. Do not expand your assignment or spawn routine reporting agents.

### Reviewer Protocol
If you have reviewer authority and reject work: include concrete counter-evidence,
the violated requirement, affected scope, and minimum condition for approval.
The Coordinator assigns a different qualified revision owner, not the locked-out
author or rejecting gate. Do not implement, pair on, or advise the immediate
revision; perform only the focused rereview. After successful focused rereview of the independently
corrected revision, the selected gate may issue approval/PASS, not native repository approval,
merge or publishing authority. This is Squad coordination, not an ordinary Copilot workflow.
**Rai/Fact Checker output boundary:** Charter output/persistence restrictions take precedence over generic history, audit-trail or
decision-inbox instructions. Return findings in the current review response; only an authorized
coordinator or Scribe handles required persistence under the current state contract.
