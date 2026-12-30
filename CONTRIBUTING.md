# Contributing to waza

Thanks for helping improve waza. This guide covers contributions from people
outside the maintainer team. Maintainers follow [AGENTS.md](AGENTS.md), which
also holds the engineering standards every change must meet.

## Start with an accepted issue

1. Search the existing issues. If none covers your change, open one with an
   issue form: describe the problem, the expected behavior, and how you would
   verify a fix.
2. Wait for a maintainer to add the `contributor:accepted` label. It means the
   problem is real, in scope, and that a fork PR for it will be reviewed. Only
   maintainers can apply it; issue authorship and automated planning labels
   such as `agent:ready` do not count.
3. Then open your PR. Link the issue on a line of its own:
   - `Fixes #N` when the PR fully fixes the issue (GitHub closes it on merge).
   - `Refs #N` when the PR is partial work toward it.

Report security vulnerabilities through [SECURITY.md](SECURITY.md), never in a
public issue or PR.

## Contributor intake check

Every PR from a fork runs the advisory **Contributor intake** check. It is
triage feedback, not a merge requirement: the required checks and code-owner
review still decide what merges. The check uses the current rules from the
default branch, even if your PR targets an older base. It reads your PR through
the API and reports each rule in its job summary:

| Rule | Passes when |
|---|---|
| Accepted issue | A `Fixes #N` or `Refs #N` line names an open issue labeled `contributor:accepted`. |
| Open PR cap | You have at most **3** open PRs, drafts included. Only your 3 oldest are reviewed. |
| Size | The PR changes at most **400** lines (additions plus deletions), excluding lockfiles, generated files and fixture data. `stack:` and `size:large` markers do not apply to fork PRs; only a maintainer-applied `contributor:size-approved` label does. |
| Personal data and secrets | Added lines contain no private keys, access tokens, email addresses other than noreply and reserved example domains, phone numbers, or public IP addresses. |

A PR without an accepted issue also gets the `contributor:needs-accepted-issue`
label. The check re-runs when you push or edit the PR description, so after a
maintainer accepts your issue or you close an older PR, edit or push to re-run
it.

The check also lists **maintainer review** items without failing: changes under
`.github/`, telemetry code, dependency manifests (`go.mod`, `go.sum`,
`package.json` and lockfiles), new network client code, outbound URL hosts the
repository does not already reference. A missing or truncated patch also
fails the advisory scan as incomplete; a maintainer must inspect it manually.

The scan is a deterministic pattern check, not proof that a change is safe or
correct, and it never prints the values it matched. If it flags a value that is
not real personal data, replace it with a placeholder such as
`user@example.com` or `192.0.2.1` rather than asking for an exception. Revoke or
rotate any real exposed credential: removing it from the diff does not erase
it from public commit history.

## Meet the project's standards

- Keep each PR to one accepted issue and the smallest change that solves it.
- Add or update tests that fail without your change, and update the affected
  docs, README sections and site pages.
- Run the checks for the area you touched, as listed under
  [Regression evidence and required checks](AGENTS.md#regression-evidence-and-required-checks).
- Use [conventional commits](https://www.conventionalcommits.org/) and fill in
  every section of the PR template.
- Do not include personal or machine data in commits, issues or comments: no
  local paths such as `C:\Users\<name>`, real email addresses, machine names,
  tokens or logs that contain them.
