# Ceremonies

> Team meetings that happen before or after work. Each squad configures their own.

## Design Review

| Field | Value |
|-------|-------|
| **Trigger** | manual |
| **When** | before |
| **Condition** | multi-agent task involving 2+ agents modifying shared systems |
| **Facilitator** | Rusty (Lead) |
| **Participants** | all-relevant |
| **Time budget** | focused |
| **Enabled** | ✅ yes |

**Agenda:**
1. Review the task and requirements
2. Agree on interfaces and contracts between components
3. Identify risks and edge cases
4. Assign action items

---

## Code Review

| Field | Value |
|-------|-------|
| **Trigger** | manual |
| **When** | before |
| **Condition** | explicit request for a structured code-review ceremony |
| **Facilitator** | selected reviewer (Rusty only when qualified and not locked out) |
| **Participants** | selected independent reviewer only; invite the author for factual questions, not review authority |
| **Time budget** | focused |
| **Enabled** | ✅ yes |

**Responsibilities:**
- The selected reviewer checks code quality, architectural alignment, and test coverage
- For Copilot SDK changes, the selected reviewer checks SDK contracts and compatibility evidence; Linus retains implementation ownership. Select another qualified AI reviewer if Rusty authored the work, preserving existing reviewer/author lockouts under `.squad/governance.md`.
- For performance-critical paths, request benchmarking data
- Approve or request revisions
- This optional meeting never replaces the mandatory selected independent review
  gate. It never pairs a rejecting gate with a locked-out author or revision
  owner, and after rejection the selecting coordinator must respect all lockouts.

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
1. Confirm correction is complete and record facts
2. Identify recurring/systemic root cause
3. Decide one prevention change
4. Record bounded action items
