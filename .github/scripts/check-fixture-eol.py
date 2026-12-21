"""Require an explicit checkout-byte policy for tracked fixtures."""

import os
import subprocess
import sys


# Byte-sensitive inputs outside testdata must be registered independently of
# their attribute rules, so removing a rule cannot hide the affected paths.
PATHS = (
    ":(glob)**/testdata/**",
    ":(glob).github/workflows/*.md",
    ":(glob).github/workflows/shared/*.md",
    ".github/scripts/fixtures/release-published/gh",
    ":(glob).squad/casting/*.json",
    ".squad/casting/legacy-v0.10.0/",
    ".squad/decisions/archive/2026-12-13-decisions.md",
    ".github/agents/squad.agent.md",
    ".squad/templates/squad.agent.md.template",
    "schemas/grader-assurance-1.0.schema.json",
    "schemas/grader-reference-1.0.schema.json",
    "schemas/evidence-manifest-1.0.schema.json",
    ":(glob)schemas/usage-error-telemetry-*.schema.json",
    ":(glob)schemas/usage-error-taxonomy-*.json",
    "schemas/usage-error-groups-1.0.schema.json",
    "schemas/usage-error-triage-plan-1.0.schema.json",
    "examples/grader-challenges/authored-output/eval.yaml",
    ":(glob)examples/runner/adapter/*.json",
    "examples/harbor-export/",
    "examples/harbor-run/",
    "web/e2e/fixtures/provenance/",
    "web/e2e/fixtures/inventory/",
)


def main():
    paths = subprocess.check_output(["git", "ls-files", "-z", "--", *PATHS])
    output = subprocess.check_output(
        ["git", "check-attr", "--cached", "-z", "--stdin", "eol", "text"],
        input=paths,
    )
    # Git emits path, attribute name, and value for each requested attribute.
    fields = iter(output.split(b"\0")[:-1])
    failed = False
    for path, _, eol, _, _, text in zip(fields, fields, fields, fields, fields, fields, strict=True):
        if eol != b"lf" and text != b"unset":
            print(
                f"{os.fsdecode(path)!r}: eol={eol!r}, text={text!r}; "
                "add an applicable .gitattributes rule: text eol=lf or -text",
                file=sys.stderr,
            )
            failed = True
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
