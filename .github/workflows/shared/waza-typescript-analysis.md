---
# Bounded static-analysis tools for Waza's TypeScript surfaces.
tools:
  bash:
    - cat web/package.json
    - cat web/tsconfig.app.json
    - cat site/package.json
    - cat site/tsconfig.json
    - find web/src web/e2e site/src site/e2e -type f -name "*.ts"
    - find web/src web/e2e site/src site/e2e -type f -name "*.tsx"
    - grep -R -n --include="*.ts" --include="*.tsx"
    - sed -n
---

## Waza TypeScript evidence contract

- Inspect authored TypeScript in `web/src/`, `web/e2e/`, `site/src/`, and
  `site/e2e/`. Ignore `node_modules`, `dist`, generated declarations, build
  output, and unrelated repository TypeScript.
- Check claims against the strict settings in `web/tsconfig.app.json` and
  `site/tsconfig.json` plus the declared React, Astro, Playwright, and TypeScript
  versions in the corresponding package files.
- Distinguish boundary uncertainty from normal internal inference. `unknown`
  paired with a complete guard, test-only casts in controlled fixtures, and a
  domain type at an explicit serialization boundary are not findings by
  themselves.
- Trace wire types to the actual Go DTO/schema or fixture producer when a
  cross-boundary mismatch is alleged. Count and cite every material occurrence;
  do not extrapolate from one file.

