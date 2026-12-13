---
# Waza's common safe-output contract for report-only agentic workflows.
import-schema:
  title-prefix:
    type: string
    required: true
    description: "Stable title prefix for the workflow's issues"
  labels:
    type: array
    required: true
    description: "Fixed labels applied to the workflow's issues"

safe-outputs:
  github-token: ${{ secrets.GITHUB_TOKEN }}
  allowed-github-references: []
  max-bot-mentions: 1
  report-failed-jobs: false
  report-failure-as-issue: false
  timeout-minutes: 15
  create-issue:
    title-prefix: "${{ github.aw.import-inputs.title-prefix }}"
    labels: ${{ github.aw.import-inputs.labels }}
    max: 1
    max-issue-artifacts: 0
    footer: true
---

