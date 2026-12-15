#!/usr/bin/env python3
"""Select the Go packages a pull request's fast tier must test.

The fast tier runs only while the merge queue is active; the queue's
merge_group run still executes the full sharded suite before anything merges.
Selection is conservative: any change whose Go consumers cannot be attributed
selects every package ("./..."), and nothing unresolved becomes an empty set.

Usage: go_affected_packages.py PLAN.json OUT_DIR
Writes OUT_DIR/packages.txt (one go test argument per line) and
OUT_DIR/selection.json (mode, reasons and packages).
"""

import json
import os
import re
import subprocess
import sys
from pathlib import PurePosixPath

FULL = "./..."
# Inputs that change how every package builds or is tested.
FULL_PATHS = ("go.mod", "go.sum", "go.work", "go.work.sum", "Makefile", ".golangci.yml", ".golangci.yaml")
FULL_PREFIXES = (
    ".github/workflows/",
    ".github/scripts/go_",
    ".github/scripts/complexity/",
    "vendor/",
)


def go_list(root):
    command = [
        "go", "list", "-e", "-test",
        "-json=ImportPath,Name,ForTest,Dir,Deps,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,Incomplete,Error,DepsErrors",
        "./...",
    ]
    output = subprocess.run(command, cwd=root, check=True, capture_output=True, text=True, encoding="utf-8").stdout
    decoder = json.JSONDecoder()
    entries, index = [], 0
    while True:
        while index < len(output) and output[index].isspace():
            index += 1
        if index == len(output):
            return entries
        entry, index = decoder.raw_decode(output, index)
        entries.append(entry)


def relative(root, path):
    return PurePosixPath(os.path.relpath(path, root).replace(os.sep, "/")).as_posix()


def owner_of(entry):
    if entry.get("ForTest"):
        return entry["ForTest"]
    name = entry["ImportPath"].split(" [", 1)[0]
    return name[: -len(".test")] if name.endswith(".test") else name


class Graph:
    def __init__(self, root, entries):
        self.dirs = {}
        self.embeds = {}
        self.deps = {}
        self.mains = {}
        self.errors = []
        for entry in entries:
            owner = owner_of(entry)
            if entry.get("Error") or entry.get("DepsErrors") or entry.get("Incomplete"):
                self.errors.append(entry["ImportPath"])
            if not entry.get("ForTest") and not entry["ImportPath"].endswith(".test"):
                self.dirs[relative(root, entry["Dir"])] = owner
                if entry.get("Name") == "main":
                    self.mains[owner] = relative(root, entry["Dir"])
            reached = self.deps.setdefault(owner, set())
            reached.update(dep.split(" [", 1)[0] for dep in entry.get("Deps") or [])
            reached.add(entry["ImportPath"].split(" [", 1)[0])
            base = PurePosixPath(relative(root, entry["Dir"]))
            for key in ("EmbedFiles", "TestEmbedFiles", "XTestEmbedFiles"):
                for embedded in entry.get(key) or []:
                    self.embeds.setdefault((base / embedded).as_posix(), set()).add(owner)

    def add_command_consumers(self, sources):
        """Tests that build or run a command depend on its whole closure."""
        for command, directory in self.mains.items():
            parts = PurePosixPath(directory).parts
            if not parts:
                continue
            path = re.compile(r'["/]' + re.escape(directory) + r'"')
            joined = re.compile(r'"' + r'",\s*"'.join(re.escape(part) for part in parts) + r'"')
            closure = set(self.deps.get(command, ()))
            for _, package, text in sources:
                if package and package != command and (path.search(text) or joined.search(text)):
                    self.deps.setdefault(package, set()).update(closure)

    def package_for_dir(self, directory):
        return self.dirs.get(directory or ".")

    def dependents(self, changed):
        return sorted(owner for owner, reached in self.deps.items() if owner in self.dirs.values() and reached & changed)


def go_sources(root, graph):
    """Yield (relative path, owning package or None, text) for every Go file."""
    for current, directories, files in os.walk(root):
        # The go tool ignores hidden and underscore directories, so their sources
        # are never package tests; .github/ is tested by Lint in every tier.
        directories[:] = [d for d in directories if d != "node_modules" and not d.startswith((".", "_"))]
        for name in files:
            if name.endswith(".go"):
                path = os.path.join(current, name)
                with open(path, encoding="utf-8", errors="replace") as handle:
                    rel = relative(root, path)
                    yield rel, graph.package_for_dir(str(PurePosixPath(rel).parent)), handle.read()


def token(segment):
    return re.compile(r'["/\\]' + re.escape(segment) + r'["/\\]')


def nearest_package(graph, path):
    parent = PurePosixPath(path).parent
    while True:
        directory = parent.as_posix()
        if directory != "." and graph.package_for_dir(directory):
            return graph.package_for_dir(directory)
        if directory == ".":
            return None
        parent = parent.parent


# The Lint job runs these packages' tests in every tier, and ./... excludes them.
LINT_TESTED_PREFIX = ".github/"


def select(root, paths, graph, sources):
    sources = [source for source in sources if not source[0].startswith(LINT_TESTED_PREFIX)]
    reasons, changed = [], set()
    if graph.errors:
        return None, [f"go list reported errors: {', '.join(sorted(graph.errors)[:5])}"]
    for path in paths:
        if path in FULL_PATHS or path.startswith(FULL_PREFIXES):
            return None, [f"{path} affects every package"]
        if path.startswith(LINT_TESTED_PREFIX) and path.endswith(".go"):
            reasons.append(f"{path}: tested by Lint in every tier")
            continue
        pure = PurePosixPath(path)
        direct = graph.package_for_dir(pure.parent.as_posix())
        hidden = any(part == "testdata" or part.startswith((".", "_")) for part in pure.parts[:-1])
        if path.endswith(".go") and not hidden:
            if direct is None:
                return None, [f"{path} is not in a current package (removed or new layout)"]
            changed.add(direct)
            reasons.append(f"{path}: package {direct}")
            continue
        owners = set(graph.embeds.get(path, ()))
        # The repository root package only owns its direct files and embeds.
        nested = nearest_package(graph, path)
        if direct:
            owners.add(direct)
        elif nested:
            owners.add(nested)
        # Readers may compute paths or read whole directories, so any source
        # naming a directory or file on this path below the repository root
        # is treated as a reader, alongside basename references.
        segments = [part for part in pure.parts[:-1] if part not in (".", "..")]
        if owners and segments:
            tokens = [token(part) for part in segments]
            for source, package, text in sources:
                if any(pattern.search(text) for pattern in tokens):
                    if package is None:
                        return None, [f"{path} may be read by {source}, which is not in a package"]
                    owners.add(package)
        if not owners:
            top = token(pure.parts[0])
            if any(top.search(text) for _, _, text in sources):
                return None, [f"{path} is unowned and Go sources reference {pure.parts[0]}/"]
            reasons.append(f"{path}: unreferenced by Go sources")
            continue
        basename = re.compile(r'["/\\]' + re.escape(pure.name) + r'"')
        for source, package, text in sources:
            if basename.search(text):
                if package is None:
                    return None, [f"{path} is read by {source}, which is not in a package"]
                owners.add(package)
        changed.update(owners)
        reasons.append(f"{path}: {', '.join(sorted(owners))}")
    return graph.dependents(changed), reasons


def main(argv):
    if len(argv) != 3:
        raise SystemExit("Usage: go_affected_packages.py PLAN.json OUT_DIR")
    with open(argv[1], encoding="utf-8") as handle:
        plan = json.load(handle)
    paths = plan.get("paths")
    if plan.get("kind") != "waza.pr-completeness" or not isinstance(paths, list) or not all(isinstance(p, str) for p in paths):
        raise SystemExit("Invalid completeness plan")
    root = os.getcwd()
    try:
        graph = Graph(root, go_list(root))
        sources = list(go_sources(root, graph))
        graph.add_command_consumers(sources)
        packages, reasons = select(root, paths, graph, sources)
    except (subprocess.CalledProcessError, json.JSONDecodeError, KeyError) as error:
        packages, reasons = None, [f"package graph unavailable: {error}"]
    mode = "full" if packages is None else ("selected" if packages else "none")
    selected = [FULL] if packages is None else packages
    os.makedirs(argv[2], exist_ok=True)
    with open(os.path.join(argv[2], "packages.txt"), "w", encoding="utf-8", newline="\n") as handle:
        handle.write("".join(f"{package}\n" for package in selected))
    with open(os.path.join(argv[2], "selection.json"), "w", encoding="utf-8", newline="\n") as handle:
        json.dump({"mode": mode, "packages": selected, "reasons": reasons}, handle, indent=2)
        handle.write("\n")
    print(f"Affected Go packages: {mode} ({len(selected)})")
    for reason in reasons:
        print(f"  {reason}")


if __name__ == "__main__":
    main(sys.argv)
