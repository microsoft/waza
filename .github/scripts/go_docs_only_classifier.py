#!/usr/bin/env python3
"""Classify an exact tested merge diff as docs-only or full (dormant pilot).

A change is docs-only only when every entry of the exact first-parent merge
diff is an in-place edit of an allowlisted prose file, and both the old and
new contents stay inside a conservative prose subset. Everything else,
including every non-pull_request event such as push, dispatch and
merge_group, is "full". Errors also select "full".

Usage: go_docs_only_classifier.py EVENT TESTED_COMMIT OUT.json
"""

import json
import re
import subprocess
import sys

FULL, DOCS_ONLY = "full", "docs-only"
PILOT_ALLOWLIST = frozenset({
    "docs/FEATURE-COVERAGE-2026-10-05-19.md",
    "docs/EVIDENCE-STATES.md",
})
PROSE_MODE = "100644"
MAX_BLOB_BYTES = 1 << 20
SHA = re.compile(r"[0-9a-f]{40}|[0-9a-f]{64}")
CONTAINER_MARKER = re.compile(r" {0,3}(?:>|[-*+]|\d{1,9}[.)]) ?")
# Content shapes whose meaning is code, markup or tooling input, not prose.
NON_PROSE = (
    (re.compile(r"\t"), "a tab"),
    (re.compile(r"(?:```|~~~)"), "fenced code"),
    (re.compile(r"<[A-Za-z/!?]"), "raw HTML"),
    (re.compile(r"[{}]"), "expression syntax"),
)
# Block shapes, checked both on the physical line and after blockquote/list markers.
NON_PROSE_BLOCK = re.compile(r" {4}| *(?::::|\$\$|(?:import|export)(?![\w$]))")
FRONTMATTER = re.compile(r"(?:---|\+\+\+)[ \t]*")


class Ineligible(Exception):
    pass


def git(*args):
    return subprocess.run(["git", *args], check=True, capture_output=True).stdout


def diff_entries(tested):
    """Yield (old mode, new mode, old sha, new sha, status, paths) of the exact merge diff."""
    commits = git("rev-list", "--parents", "-n", "1", tested).decode("ascii").split()
    if len(commits) != 3:
        raise Ineligible(f"{tested} is not a two-parent pull request merge commit")
    base = commits[1]
    fields = git("diff", "--raw", "-z", "--no-abbrev", "-M", "-C", base, tested).split(b"\0")
    index = 0
    while index < len(fields) and fields[index]:
        meta = fields[index].decode("ascii").lstrip(":").split()
        count = 2 if meta[4][0] in "RC" else 1
        paths = [raw.decode("utf-8", "surrogateescape") for raw in fields[index + 1:index + 1 + count]]
        yield (*meta[:5], paths)
        index += 1 + count


def block_starts(line):
    """Yield the line start and the position after each nested blockquote/list marker."""
    position = 0
    yield position
    while marker := CONTAINER_MARKER.match(line, position):
        position = marker.end()
        yield position


def check_prose(path, sha):
    if int(git("cat-file", "-s", sha)) > MAX_BLOB_BYTES:
        raise Ineligible(f"{path} exceeds {MAX_BLOB_BYTES} bytes")
    data = git("cat-file", "blob", sha)
    if b"\0" in data or b"\r" in data or b"\xef\xbb\xbf" in data:
        raise Ineligible(f"{path} contains NUL, carriage-return or byte-order-mark bytes")
    try:
        lines = data.decode("utf-8").split("\n")
    except UnicodeDecodeError as error:
        raise Ineligible(f"{path} is not valid UTF-8") from error
    if lines and FRONTMATTER.fullmatch(lines[0]):
        raise Ineligible(f"{path} starts with frontmatter")
    for number, line in enumerate(lines, 1):
        if any(NON_PROSE_BLOCK.match(line, start) for start in block_starts(line)):
            raise Ineligible(f"{path}:{number} has indented code, directive or module syntax")
        for pattern, kind in NON_PROSE:
            if pattern.search(line):
                raise Ineligible(f"{path}:{number} has {kind}")


def classify(event, tested):
    if event != "pull_request":
        return FULL, [f"{event} events always run the full required set"], []
    if not SHA.fullmatch(tested):
        return FULL, ["tested commit is not a full lowercase SHA"], []
    try:
        entries = list(diff_entries(tested))
        if not entries:
            raise Ineligible("the merge diff is empty")
        for old_mode, new_mode, old_sha, new_sha, status, paths in entries:
            if status != "M" or old_mode != PROSE_MODE or new_mode != PROSE_MODE:
                raise Ineligible(f"{' -> '.join(paths)}: status {status}, mode {old_mode} -> {new_mode}")
            if paths[0] not in PILOT_ALLOWLIST:
                raise Ineligible(f"{paths[0]} is not an allowlisted prose path")
            check_prose(paths[0], old_sha)
            check_prose(paths[0], new_sha)
    except Ineligible as reason:
        return FULL, [str(reason)], []
    except (OSError, subprocess.CalledProcessError, ValueError, IndexError) as error:
        return FULL, [f"merge diff unavailable: {error}"], []
    paths = sorted(entry[5][0] for entry in entries)
    return DOCS_ONLY, [f"{path}: prose-only edit" for path in paths], paths


def main(argv):
    if len(argv) != 4:
        raise SystemExit("Usage: go_docs_only_classifier.py EVENT TESTED_COMMIT OUT.json")
    mode, reasons, paths = classify(argv[1], argv[2])
    result = {"kind": "waza.docs-only-classification", "mode": mode, "paths": paths, "reasons": reasons}
    with open(argv[3], "w", encoding="utf-8", newline="\n") as handle:
        json.dump(result, handle, indent=2)
        handle.write("\n")
    print(f"docs-only classification: {mode}")
    for reason in reasons:
        print("  " + reason.encode("ascii", "backslashreplace").decode("ascii"))


if __name__ == "__main__":
    main(sys.argv)
