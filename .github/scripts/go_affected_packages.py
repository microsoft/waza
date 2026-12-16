#!/usr/bin/env python3
"""Select the Go packages a pull request's fast tier must test.

Fast-tier results do not replace the required full sharded suite. Unresolved
Go package ownership and Go graph errors select every package ("./...").
Directory readers with uncertain roots are attributed conservatively. Deleted
root-package embed matches use the static prefix of current embed patterns.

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
        "-json=ImportPath,Name,ForTest,Dir,Deps,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,"
        "EmbedPatterns,TestEmbedPatterns,XTestEmbedPatterns,Incomplete,Error,DepsErrors",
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


GLOB_META = re.compile(r'[*?\[\\]')


def static_glob_prefix(path):
    match = GLOB_META.search(path)
    return path if match is None else path[:match.start()].rpartition("/")[0]


class Graph:
    def __init__(self, root, entries):
        self.dirs = {}
        self.embeds = {}
        self.root_embed_prefixes = set()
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
            if base == PurePosixPath("."):
                for key in ("EmbedPatterns", "TestEmbedPatterns", "XTestEmbedPatterns"):
                    self.root_embed_prefixes.update(static_glob_prefix(pattern.removeprefix("all:"))
                                                    for pattern in entry.get(key) or ())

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


TRAVERSALS = {"Walk": {"path/filepath"}, "WalkDir": {"path/filepath"}, "Glob": {"path/filepath"},
              "ReadDir": {"os", "io/ioutil"}}
TRAVERSAL_NAMES = r'\b(?:' + "|".join(TRAVERSALS) + r')\b'
TRAVERSAL_CALL = re.compile(r'\b(\w+)\s*\.\s*(' + TRAVERSAL_NAMES + r')\s*\(')
CHAINED_RECEIVER = re.compile(r'\.\s*(?:(?://[^\n]*\n|/\*[\s\S]*?\*/)\s*)*$')
CWD_CHANGE = re.compile(r'\.\s*Chdir\b|\.\s*Dir\s*(?:,|=(?!=))|\bDir\s*:')
GO_IMPORT = re.compile(r'(?m)^[ \t]*import[ \t]*(?:\([^)]*\)|(?:[\w.]+[ \t]+)?"[^"\n]*")')
IMPORT_SPEC = re.compile(r'(?:^|[;(])\s*(?:(\w+|\.)\s+)?"(path/filepath|os|io/ioutil)"', re.M)


def traversal_roots(source, text, cwd_unstable=False):
    """Return the repository roots a source traverses, or None if any root is unresolved."""
    mentions = re.findall(TRAVERSAL_NAMES, text)
    if not mentions:
        return []
    calls = list(TRAVERSAL_CALL.finditer(text))
    # Function values, chained receivers and non-test callers are unresolved.
    if len(calls) != len(mentions) or not source.endswith("_test.go") or cwd_unstable:
        return None
    aliases = {}
    for statement in GO_IMPORT.findall(text):
        for alias, package in IMPORT_SPEC.findall(statement.lstrip()[len("import"):]):
            aliases[alias or package.rsplit("/", 1)[-1]] = package
    body = GO_IMPORT.sub("", text)
    aliases = {alias: package for alias, package in aliases.items()
               if not re.search(r'\b' + re.escape(alias) + r'\b(?!\s*\.)', body)}
    literal = r'"(?:[^"\\]|\\.)*"'
    constants = dict(re.findall(
        r'(?m)^[ \t]*const[ \t]+(\w+)[ \t]*(?:string[ \t]*)?=[ \t]*(' + literal + r')[ \t]*(?://[^\r\n]*)?$',
        text,
    ))
    joins = "|".join(re.escape(alias) for alias, package in aliases.items() if package == "path/filepath")
    roots = []
    for call in calls:
        receiver, operation = call.groups()
        if CHAINED_RECEIVER.search(text, 0, call.start()) or aliases.get(receiver) not in TRAVERSALS[operation]:
            return None
        argument = text[call.end():].lstrip()
        join = joins and re.match(r'(?:' + joins + r')\s*\.\s*Join\s*\(([^()]*)\)\s*[,)]', argument)
        parts = join.group(1).split(",") if join else [re.split(r'[,)]', argument, maxsplit=1)[0]]
        resolved = []
        for part in parts:
            part = part.strip()
            if part in constants and len(re.findall(r'\b' + re.escape(part) + r'\b', text)) == 2:
                part = constants[part]
            if not re.fullmatch(literal, part):
                return None
            try:
                value = json.loads(part)
            except json.JSONDecodeError:
                return None
            if "\\" in value or posixpath.isabs(value) or re.match(r'[A-Za-z]:', value):
                return None
            resolved.append(value)
        # filepath.Join cleans the path before Glob interprets pattern syntax.
        path = posixpath.normpath(posixpath.join(*resolved)) if join else resolved[0]
        if not join and ".." in re.sub(r'^(?:\.\.?/)*', '', path).split("/") and path != "..":
            return None
        if operation == "Glob":
            path = static_glob_prefix(path)
        root = posixpath.normpath(posixpath.join(PurePosixPath(source).parent.as_posix(), path))
        if root in (".", "..") or root.startswith("../"):
            return None
        roots.append(root)
    return roots


def includes_path(root, path):
    return not root or path == root or path.startswith(root + "/")


def traverses(roots, path):
    return roots is None or any(includes_path(root, path) for root in roots)


def without_imports(text):
    # Raw strings can contain import-like lines, which are not Go imports.
    if "`" in text:
        return text
    return GO_IMPORT.sub("", text)


def nearest_package(graph, path):
    parent = PurePosixPath(path).parent
    while True:
        directory = parent.as_posix()
        if directory == ".":
            return None
        if graph.package_for_dir(directory):
            return graph.package_for_dir(directory)
        parent = parent.parent


LINT_TESTED_PREFIX = ".github/"


def select(root, paths, graph, sources):
    if graph.errors:
        return None, [f"go list reported errors: {', '.join(sorted(graph.errors)[:5])}"]
    for path in paths:
        if path in FULL_PATHS or path.startswith(FULL_PREFIXES):
            return None, [f"{path} affects every package"]
    if not paths:
        return [], []

    sources = [(source, package, text, without_imports(text)) for source, package, text in sources
               if not source.startswith(LINT_TESTED_PREFIX)]
    changing_dirs = {package for _, package, text, _ in sources if CWD_CHANGE.search(text)}
    changing_dirs.update(graph.dependents(changing_dirs))
    readers = [(source, package, references, traversal_roots(source, text, package in changing_dirs))
               for source, package, text, references in sources]
    root_package = graph.package_for_dir(".")
    reasons, changed = [], set()
    for path in paths:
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
        if (root_package and root_package not in owners
                and any(includes_path(prefix, path) for prefix in graph.root_embed_prefixes)
                and not os.path.isfile(os.path.join(root, *pure.parts))):
            owners.add(root_package)
        # Computed paths and directory reads may reference any path segment.
        tokens = [token(part) for part in pure.parts if part not in (".", "..")]
        for source, package, references, roots in readers:
            if any(pattern.search(references) for pattern in tokens) or traverses(roots, path):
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
