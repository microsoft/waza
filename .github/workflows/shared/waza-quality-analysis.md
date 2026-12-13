---
# Bounded repository-quality read tools tailored to Waza.
tools:
  bash:
    - cat README.md
    - cat go.mod
    - cat Makefile
    - find cmd internal schemas docs site/src web/src .github/workflows .github/scripts -type f
    - grep -R -n
    - sed -n
---

## Waza repository quality evidence contract

- Choose one of Waza's cross-cutting standards for the run: wire-contract
  parity, effective-configuration parity, offline-purity, test/reproducer
  completeness, workflow security/reproducibility, or documentation/example
  drift. Rotate deterministically from the ISO week; do not select a focus from
  randomness or cache memory.
- Verify a gap against at least two relevant surfaces when the standard is
  cross-cutting. For example, pair a Go DTO with its schema or TypeScript
  consumer, and pair a workflow claim with the script or receipt that enforces
  it.
- A count, TODO, missing file, or naming difference is not automatically a
  defect. Report it only when Waza's documented standard, a concrete contract,
  or a reproducible failure establishes the consequence.
- Do not issue a broad "repository health" score or unsupported security,
  performance, coverage, accessibility, or compliance claim.

