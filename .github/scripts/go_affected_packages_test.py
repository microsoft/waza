#!/usr/bin/env python3
"""Controls for go_affected_packages.py against a real temporary Go module."""

import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

SCRIPT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "go_affected_packages.py")

FILES = {
    "go.mod": "module example.test/m\n\ngo 1.21\n",
    "a/a.go": 'package a\n\nimport _ "embed"\n\n//go:embed embedded.txt\nvar Data string\n\nfunc A() int { return 1 }\n',
    "a/embedded.txt": "data\n",
    "a/testdata/fixture.json": "{}\n",
    "b/b.go": 'package b\n\nimport "example.test/m/a"\n\nfunc B() int { return a.A() }\n',
    "b/b_test.go": 'package b\n\nimport (\n\t"os"\n\t"path/filepath"\n\t"testing"\n)\n\n'
                   'func TestDoc(t *testing.T) { _, _ = os.ReadFile(filepath.Join("..", "docs", "guide.md")) }\n',
    "c/c.go": "package c\n\nfunc C() int { return 3 }\n",
    "c/c_test.go": 'package c\n\nimport (\n\t"os"\n\t"testing"\n)\n\n'
                   'func TestFixture(t *testing.T) { _, _ = os.ReadFile("../a/testdata/fixture.json") }\n',
    "d/d.go": "package d\n",
    "d/d_test.go": 'package d\n\nimport (\n\t"os"\n\t"path/filepath"\n\t"testing"\n)\n\n'
                   'func TestDir(t *testing.T) { _, _ = os.ReadDir(filepath.Join("..", "a", "testdata")) }\n',
    "cmd/tool/main.go": 'package main\n\nimport "example.test/m/a"\n\nfunc main() { _ = a.A() }\n',
    "e/e.go": "package e\n",
    "e/e_test.go": 'package e\n\nimport (\n\t"os/exec"\n\t"testing"\n)\n\n'
                   'func TestCLI(t *testing.T) { _ = exec.Command("go", "build", "../cmd/tool") }\n',
    ".github/scripts/s.go": 'package scripts\n\nconst page = "site/page.md"\nconst docs = "../../docs/guide.md"\n',
    "docs/guide.md": "# guide\n",
    "site/page.md": "# site\n",
}


class AffectedPackagesTest(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.mkdtemp(prefix="waza-affected-")
        self.addCleanup(shutil.rmtree, self.root, True)
        for name, text in FILES.items():
            path = os.path.join(self.root, *name.split("/"))
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "w", encoding="utf-8", newline="\n") as handle:
                handle.write(text)

    def select(self, *paths):
        plan = os.path.join(self.root, "plan.json")
        with open(plan, "w", encoding="utf-8") as handle:
            json.dump({"kind": "waza.pr-completeness", "paths": list(paths)}, handle)
        out = os.path.join(self.root, "out")
        shutil.rmtree(out, True)
        subprocess.run([sys.executable, "-B", SCRIPT, plan, out], cwd=self.root, check=True, capture_output=True)
        with open(os.path.join(out, "selection.json"), encoding="utf-8") as handle:
            selection = json.load(handle)
        with open(os.path.join(out, "packages.txt"), encoding="utf-8") as handle:
            self.assertEqual(handle.read().splitlines(), selection["packages"])
        return selection["mode"], selection["packages"]

    def test_go_change_selects_package_and_reverse_dependents(self):
        self.assertEqual(self.select("a/a.go"),
                         ("selected", ["example.test/m/a", "example.test/m/b", "example.test/m/cmd/tool", "example.test/m/e"]))
        self.assertEqual(self.select("c/c.go"), ("selected", ["example.test/m/c"]))

    def test_tests_that_build_a_command_depend_on_its_closure(self):
        self.assertIn("example.test/m/e", self.select("cmd/tool/main.go")[1])
        self.assertIn("example.test/m/e", self.select("a/a.go")[1])
        self.assertNotIn("example.test/m/e", self.select("b/b.go")[1])

    def test_embedded_and_testdata_inputs_select_owners_and_readers(self):
        readers = ["example.test/m/a", "example.test/m/b", "example.test/m/c", "example.test/m/cmd/tool",
                   "example.test/m/d", "example.test/m/e"]
        self.assertEqual(self.select("a/embedded.txt"), ("selected", readers))
        self.assertEqual(self.select("a/testdata/fixture.json"), ("selected", readers))
        self.assertEqual(self.select("a/testdata/ignored.go"), ("selected", readers))
        # Directory and computed-path readers are selected, not only basename readers.
        self.assertIn("example.test/m/d", self.select("a/testdata/new.json")[1])

    def test_unowned_inputs_read_by_go_select_everything(self):
        self.assertEqual(self.select("docs/guide.md"), ("full", ["./..."]))
        # Sources under .github/ are tested by Lint in every tier, so they do not widen selection.
        self.assertEqual(self.select("site/page.md"), ("none", []))
        self.assertEqual(self.select(".github/scripts/s.go"), ("none", []))
        self.assertEqual(self.select(".github/scripts/s.go", "c/c.go"), ("selected", ["example.test/m/c"]))
        self.assertEqual(self.select("site/page.md", "docs/guide.md"), ("full", ["./..."]))

    def test_build_inputs_removed_packages_and_broken_graphs_select_everything(self):
        for path in ("go.mod", "go.sum", "Makefile", ".github/workflows/go-ci.yml", ".github/scripts/go_affected_packages.py"):
            self.assertEqual(self.select(path), ("full", ["./..."]), path)
        self.assertEqual(self.select("removed/gone.go"), ("full", ["./..."]))
        with open(os.path.join(self.root, "c", "bad.go"), "w", encoding="utf-8") as handle:
            handle.write('package c\n\nimport _ "example.test/m/missing"\n')
        self.assertEqual(self.select("site/page.md"), ("full", ["./..."]))


if __name__ == "__main__":
    unittest.main()
