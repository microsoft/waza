---
name: "error-recovery"
description: "Diagnose failures, retry safely, and report blocked or partial work explicitly."
domain: "reliability, agent-coordination"
confidence: "high"
license: MIT
---

# Error recovery

Read the actual error before choosing a recovery path. Preserve the failing
command, relevant diagnostics and attempted fixes without exposing secrets.

| Failure | Response |
|---|---|
| Transient network/API failure | Honor server retry guidance; use bounded backoff only when retry is safe. |
| Ambiguous write/publish result | Inspect remote state before retrying; do not duplicate a potentially successful write. |
| Authentication or permission denial | Report the affected service and required authorization; do not retry unchanged credentials, switch identities or bypass policy silently. |
| Missing tool or dependency | Use an authorized equivalent if it proves the same contract; otherwise report the check as blocked. |
| Build, lint or test failure | Diagnose, make a targeted fix, and rerun the affected check. Do not weaken assertions or retry unchanged code to hide failure. |
| Optional evidence unavailable | Continue independent work, label the missing evidence and limit the conclusion. |

Stop unproductive loops after three unsuccessful recovery attempts and escalate
with the exact error, what changed between attempts, remaining blocker and
smallest actionable next step. Do not call required validation optional or
report partial results as completed work. See `AGENTS.md` for completion gates.
