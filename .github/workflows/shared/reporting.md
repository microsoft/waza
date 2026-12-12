---
# Adapted from github/gh-aw reporting conventions; Waza adds explicit evidence
# and non-goal requirements in waza-continuous-improvement.md.
---

## Waza reporting contract

- Use `###` or lower headers only.
- Keep the summary and critical actions visible; move long detail into
  `<details>` blocks.
- Structure reports as overview, key evidence, collapsible detail, and next actions.
- Link the current run as `[§${{ github.run_id }}](${{ github.server_url }}/${{ github.repository }}/actions/runs/${{ github.run_id }})`.
- Do not add footer attribution; the safe-output runtime owns the footer.

