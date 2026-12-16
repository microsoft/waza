#!/usr/bin/env python3
"""Select the Go packages a pull request's fast tier must test.

Fast-tier results do not replace the required full sharded suite. Unresolved
Go package ownership and Go graph errors select every package ("./...").

Usage: go_affected_packages.py PLAN.json OUT_DIR
Writes OUT_DIR/packages.txt (one go test argument per line) and
OUT_DIR/selection.json (mode, reasons and packages).
"""

import json
import os
import posixpath
import re
import subprocess
import sys
from pathlib import PurePosixPath

FULL = "./..."
FULL_PATHS = ("go.mod", "go.sum", "go.work", "go.work.sum", "Makefile", ".gitattributes", ".golangci.yml", ".golangci.yaml")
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
            path = re.compile(r'["`/\\]' + r'[/\\]+'.join(re.escape(part) for part in parts) + r'["`]')
            joined = re.compile(r'["`]' + r'["`]\s*,\s*["`]'.join(re.escape(part) for part in parts) + r'["`]')
            closure = set(self.deps.get(command, ()))
            for _, package, text in sources:
                if package and package != command and (path.search(text) or joined.search(text)):
                    self.deps.setdefault(package, set()).update(closure)

    def package_for_dir(self, directory):
        return self.dirs.get(directory or ".")

    def dependents(self, changed):
        changed = set(changed)
        while True:
            expanded = changed | {owner for owner, reached in self.deps.items() if reached & changed}
            if expanded == changed:
                return sorted(changed & set(self.dirs.values()))
            changed = expanded


def go_sources(root, graph):
    """Yield (relative path, owning package or None, text) for every Go file."""
    for current, directories, files in os.walk(root):
        directories[:] = [d for d in directories if d != "node_modules" and not d.startswith((".", "_"))]
        for name in files:
            if name.endswith(".go"):
                path = os.path.join(current, name)
                with open(path, encoding="utf-8", errors="replace") as handle:
                    rel = relative(root, path)
                    yield rel, graph.package_for_dir(str(PurePosixPath(rel).parent)), handle.read()


def token(segment):
    return re.compile(r'["`/\\]' + re.escape(segment) + r'["`/\\]')


def walks_path(source, path, text, cwd_unstable=False):
    aliases = {"filepath", *re.findall(r'\b(\w+)\s+"path/filepath"', text)}
    literal = r'"(?:[^"\\]|\\.)*"'
    constants = dict(re.findall(
        r'(?m)^[ \t]*const[ \t]+(\w+)[ \t]*(?:string[ \t]*)?=[ \t]*(' + literal + r')[ \t]*(?://[^\r\n]*)?$',
        text,
    ))
    for call in re.finditer(r'(?<![\w.])(?:(\w+)\s*\.\s*)?Walk(?:Dir)?\s*\(', text):
        if call.group(1) not in aliases or not source.endswith("_test.go") or cwd_unstable:
            return True
        argument = text[call.end():].lstrip()
        join = re.match(re.escape(call.group(1)) + r'\s*\.\s*Join\s*\(([^()]*)\)\s*,', argument)
        parts = join.group(1).split(",") if join else [argument.split(",", 1)[0]]
        resolved = []
        for part in parts:
            part = part.strip()
            if part in constants and len(re.findall(r'\b' + re.escape(part) + r'\b', text)) == 2:
                part = constants[part]
            if not re.fullmatch(literal, part):
                return True
            try:
                value = json.loads(part)
            except json.JSONDecodeError:
                return True
            if "\\" in value or posixpath.isabs(value):
                return True
            resolved.append(value)
        directory = PurePosixPath(source).parent.as_posix()
        walk_root = posixpath.normpath(posixpath.join(directory, *resolved))
        if walk_root in (".", "..") or walk_root.startswith("../") or path == walk_root or path.startswith(walk_root + "/"):
            return True
    return False


def without_imports(text):
    # Raw strings can contain import-like lines, which are not Go imports.
    if "`" in text:
        return text
    return re.sub(r'(?m)^[ \t]*import[ \t]*(?:\([^)]*\)|(?:[\w.]+[ \t]+)?"[^"\n]*")', "", text)


def nearest_package(graph, path):
    parent = PurePosixPath(path).parent
    while True:
        directory = parent.as_posix()
        if directory != "." and graph.package_for_dir(directory):
            return graph.package_for_dir(directory)
        if directory == ".":
            return None
        parent = parent.parent


LINT_TESTED_PREFIX = ".github/"


def select(root, paths, graph, sources):
    sources = [(source, package, text, without_imports(text)) for source, package, text in sources
               if not source.startswith(LINT_TESTED_PREFIX)]
    changing_dirs = {package for _, package, text, _ in sources if re.search(r'\.\s*Chdir\s*\(', text)}
    changing_dirs.update(graph.dependents(changing_dirs))
    reasons, changed = [], set()
    if graph.errors:
        return None, [f"go list reported errors: {', '.join(sorted(graph.errors)[:5])}"]
    for path in paths:
        if path in FULL_PATHS or path.startswith(FULL_PREFIXES):
            return None, [f"{path} affects every package"]
        pure = PurePosixPath(path)
        direct = graph.package_for_dir(pure.parent.as_posix())
        hidden = any(part == "testdata" or part.startswith((".", "_")) for part in pure.parts[:-1])
        if path.endswith(".go") and not hidden and (direct is None or not os.path.isfile(os.path.join(root, *pure.parts))):
            return None, [f"{path} is not in a current package (removed or new layout)"]
        owners = set(graph.embeds.get(path, ()))
        nested = nearest_package(graph, path)
        if direct:
            owners.add(direct)
        elif nested:
            owners.add(nested)
        # Computed paths and directory reads may reference any path segment.
        tokens = [token(part) for part in pure.parts if part not in (".", "..")]
        for source, package, text, references in sources:
            if any(pattern.search(references) for pattern in tokens) or walks_path(source, path, text, package in changing_dirs):
                if package is None:
                    return None, [f"{path} may be read by {source}, which is not in a package"]
                owners.add(package)
        if not owners:
            reasons.append(f"{path}: unreferenced by Go sources")
            continue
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
