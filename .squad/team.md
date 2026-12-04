# Team Roster

> CLI tool for evaluating Agent Skills (Go primary, React web UI)

## Project Context

- **Owner:** Shayne Boyer
- **Stack:** Go (primary), TypeScript/React 19, Tailwind CSS v4, Vite, Playwright
- **Description:** waza evaluates how well AI agents can perform complex coding tasks
- **Repository:** microsoft/waza
- **Universe:** Ocean's Eleven (existing names preserved; metadata corrected 2026-10-15)
- **Current team policy:** `.squad/governance.md`
- **Current model policy:** `.squad/model-policy.md`; assignments persist in `.squad/config.json`

## Coordinator

| Name | Role | Notes |
|------|------|-------|
| Squad | Coordinator | Routes work, enforces handoffs and reviewer gates. Does not generate domain artifacts. |

## Members

| Name | Role | Charter | Preferred Model | Status |
|------|------|---------|-----------------|--------|
| Rusty | Lead / Architect | `.squad/agents/rusty/charter.md` | `hydrafusion-max` | ✅ Active |
| Linus | Go Backend & Evaluation Runtime | `.squad/agents/linus/charter.md` | `hydrafusion` | ✅ Active |
| Basher | Test & Evaluation Quality | `.squad/agents/basher/charter.md` | `hydrafusion` | ✅ Active |
| Livingston | Technical Documentation & Examples | `.squad/agents/livingston/charter.md` | `hydrafusion` | ✅ Active |
| Saul | Documentation Lead / Information Architecture | `.squad/agents/saul/charter.md` | `hydrafusion` | ✅ Active |
| Turk | Go Performance & Reliability | `.squad/agents/turk/charter.md` | `hydrafusion-max` | ✅ Active |
| Yen | Web Design & Frontend | `.squad/agents/yen/charter.md` | `hydrafusion` | ✅ Active |
| Danny | Developer Relations & Socialization | `.squad/agents/danny/charter.md` | `hydrafusion` | ✅ Active |
| Tess | Release Media Producer | `.squad/agents/tess/charter.md` | `hydrafusion` | ✅ Active |
| Virgil | Release & Developer Infrastructure | `.squad/agents/virgil/charter.md` | `hydrafusion` | ✅ Active |
| Reuben | Eval Science & Grader Methodology | `.squad/agents/reuben/charter.md` | `hydrafusion` | ✅ Active |
| Frank | Waza Plugin & Canvas | `.squad/agents/frank/charter.md` | `hydrafusion` | ✅ Active |

## Built-in Support

Support identities are not specialist issue-routing destinations. Activate them
only for bounded work under `.squad/governance.md`.

| Name | Role | Charter | Preferred Model |
|------|------|---------|-----------------|
| Scribe | Session Logger | `.squad/agents/scribe/charter.md` | `mai-code-2-flash` |
| Ralph | Work Monitor | `.squad/agents/ralph/charter.md` | `mai-code-2-flash` |
| Rai | Responsible AI Reviewer | `.squad/agents/rai/charter.md` | `mai-code-2` |
| Fact Checker | Evidence & Claim Verification | `.squad/agents/fact-checker/charter.md` | `mai-code-2` |

## AI-only Membership

Squad members and work-routing targets are AI agents only. Do not assign issues
or implementation consultation to humans. Linus covers Copilot SDK and backend
implementation; Rusty covers architecture and independent review, with Basher
covering test strategy. Tess owns release-media capture and exports, not product
implementation or a human overflow handoff.

Shayne Boyer remains the project owner/requester. Repository collaborators,
CODEOWNERS, required native approvals, and historical records are unchanged.
Existing reviewer/author lockouts remain in force.

The @copilot coding agent is not a Squad member or routing destination
(removed 2026-12-03). Historical `squad:copilot` issues and labels are preserved,
but triage, heartbeat, label sync and issue assignment no longer route or assign
work to it. The product's Copilot SDK runtime is unaffected.

## Alumni

Edie and Kobayashi were pre-casting contributors with no charter or active
casting record. Their histories are preserved under `.squad/agents/_alumni/`;
they are not routing destinations.

## Key Decisions

See `.squad/decisions.md` for team decisions. Notable:

- **Models (2026-12-03):** Copilot Fusion (`hydrafusion`, `hydrafusion-max` for Rusty and Turk) for authoring, `mai-code-2` for reviews, `mai-code-2-flash` for Scribe and Ralph. Fusion may route to any family, so review independence is disclosed as unproven rather than claimed. Supersedes the 2026-10-15 GPT-first model assignments.
- **Team and models (2026-10-15):** GPT-first assignments, independent different-family reviews (`mai-code-2` by default), dedicated frontend, DevRel, and release owners. Supersedes earlier model assignments, not historical project decisions.
- **Web UI styling (2026-02-18):** Dashboard colors close to DevEx Token Efficiency Benchmarks, no fancy gradients
