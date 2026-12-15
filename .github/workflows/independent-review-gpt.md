---
name: Independent Review (GPT)
description: Independent cross-family review of MAI and Auto/Fusion-authored PRs by a pinned GPT reviewer; a deterministic gate decides any approval
# Routing: the PR body's first line is `Author model: <id>`. This workflow
# takes MAI (mai-*) and Auto/Fusion (hydrafusion*, auto, fusion) authors, plus PRs
# with no recorded author model (the gate then refuses to approve). Keep this
# condition the exact complement of the routing in independent-review-mai.md.
if: >-
  ${{ github.repository == 'microsoft/waza'
  && github.event.pull_request.head.repo.full_name == 'microsoft/waza'
  && !github.event.pull_request.draft
  && (!startsWith(github.event.pull_request.body, 'Author model:')
  || startsWith(github.event.pull_request.body, 'Author model: mai-')
  || startsWith(github.event.pull_request.body, 'Author model: `mai-')
  || startsWith(github.event.pull_request.body, 'Author model: hydrafusion')
  || startsWith(github.event.pull_request.body, 'Author model: `hydrafusion')
  || startsWith(github.event.pull_request.body, 'Author model: auto')
  || startsWith(github.event.pull_request.body, 'Author model: `auto')
  || startsWith(github.event.pull_request.body, 'Author model: fusion')
  || startsWith(github.event.pull_request.body, 'Author model: `fusion')) }}
on:
  pull_request:
    types: [opened, ready_for_review, synchronize, reopened, edited]
  reaction: none
concurrency:
  group: independent-review-gpt-${{ github.event.pull_request.number }}
  cancel-in-progress: true
permissions:
  contents: read
  pull-requests: read
  copilot-requests: write
network:
  allowed: [github]
tools:
  edit: false
  github:
    github-token: ${{ secrets.GITHUB_TOKEN }}
    mode: gh-proxy
    allowed-repos: [microsoft/waza]
    min-integrity: approved
    toolsets: [repos, pull_requests]
engine:
  id: copilot
  bare: true
  model-provider: github
model: gpt-6.1-sol
strict: true
timeout-minutes: 20
max-turns: 30
observability:
  otlp: false
imports:
  - shared/independent-review.md
safe-outputs:
  github-token: ${{ secrets.GITHUB_TOKEN }}
  timeout-minutes: 10
  create-issue: false
  report-failed-jobs: false
  report-failure-as-issue: false
  report-missing-tool: false
  report-missing-data: false
  report-incomplete:
    create-issue: false
  noop:
    report-as-issue: false
  threat-detection:
    continue-on-error: false
    report-as-issue: false
  jobs:
    submit-independent-review:
      description: Submit the independent review verdict; a deterministic gate re-reads the live PR and decides APPROVE, REQUEST_CHANGES or COMMENT
      runs-on: ubuntu-latest
      permissions:
        contents: read
        pull-requests: write
      inputs:
        verdict:
          description: JSON object with pr, head_sha, reviewer_model, author_model, verdict and findings
          required: true
          type: string
      steps:
        - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
          timeout-minutes: 3
          with:
            # Run the gate from the base commit, never the PR's own (possibly modified) copy.
            ref: ${{ github.event.pull_request.base.sha }}
            persist-credentials: false
        - uses: actions/github-script@3a2844b7e9c422d3c10d287c895573f7108da1b3 # v9.0.0
          if: needs.detection.outputs.detection_success == 'true'
          timeout-minutes: 5
          env:
            WAZA_REVIEWER_MODEL: gpt-6.1-sol
          with:
            script: |
              const { run } = require('./.github/scripts/independent-review-gate.cjs');
              await core.summary.addRaw(await run(github, context)).write();
---

# Independent review (GPT)

Your reviewer model is `gpt-6.1-sol`. This workflow reviews PRs whose recorded
author model is MAI or Auto/Fusion, so your model family differs from the
author's.
