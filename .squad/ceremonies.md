# Ceremonies

## Design Review

| Field | Value |
|-------|-------|
| **Trigger** | manual |
| **When** | before |
| **Condition** | shared-system change across 2+ agents |
| **Facilitator** | Rusty (Lead) |
| **Participants** | all-relevant |
| **Time budget** | focused |
| **Enabled** | ✅ yes |

**Agenda:**
1. Review task requirements
2. Agree on component contracts
3. Identify risks and edge cases
4. Assign action items

---

## Code Review

| Field | Value |
|-------|-------|
| **Trigger** | manual |
| **When** | before |
| **Condition** | structured code review explicitly requested |
| **Facilitator** | selected reviewer (Rusty only when qualified and not locked out) |
| **Participants** | selected independent reviewer only; author may answer factual questions |
| **Time budget** | focused |
| **Enabled** | ✅ yes |

**Responsibilities:**
- Check code quality, architecture, and tests; for Copilot SDK scope, verify
  contracts and compatibility. Linus keeps implementation ownership.
- Require benchmark evidence for performance-critical paths.
- Approve or request revisions. If Rusty authored the work, select another
  qualified AI reviewer under `.squad/governance.md`.
- This optional meeting never replaces the mandatory selected independent review
  gate. It never pairs a rejecting gate with a locked-out author or revision
  owner; the coordinator preserves all lockouts after rejection.

---

## Retrospective

| Field | Value |
|-------|-------|
| **Trigger** | auto |
| **When** | after |
| **Condition** | explicit request, or recurring/systemic failure after correction |
| **Facilitator** | Rusty (Lead) |
| **Participants** | all-involved |
| **Time budget** | focused |
| **Enabled** | ✅ yes |

**Agenda:**
1. Confirm correction and record facts
2. Identify the recurring/systemic cause
3. Choose one prevention change
4. Record bounded action items
