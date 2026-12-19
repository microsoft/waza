#!/usr/bin/env python3
"""Controls for go_affected_packages.py against a real temporary Go module."""

import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

import go_affected_packages as selector

SCRIPT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "go_affected_packages.py")
FILES = {
    "go.mod": "module example.test/m\n\ngo 1.21\n",
    "a/a.go": 'package a\n\nimport _ "embed"\n\n//go:embed embedded.txt\nvar Data string\n\nfunc A() int { return 1 }\n',
    "a/embedded.txt": "data\n",
    "a/testdata/fixture.json": "{}\n",
    "b/b.go": 'package b\n\nimport "example.test/m/a"\n\nfunc B() int { return a.A() }\n',
    "b/b_test.go": 'package b\n\nimport (\n\t"os"\n\t"path/filepath"\n\t"testing"\n)\n\n'
                   'func TestDoc(t *testing.T) { _, _ = os.ReadFile(filepath.Join("..", `docs`, `guide.md`)) }\n',
    "c/c.go": "package c\n\nfunc C() int { return 3 }\n",
    "c/c_test.go": 'package c\n\nimport (\n\t"os"\n\t"testing"\n)\n\n'
                   'func TestFixture(t *testing.T) { _, _ = os.ReadFile("../a/testdata/fixture.json") }\n',
    "d/d.go": "package d\n",
    "d/d_test.go": 'package d\n\nimport (\n\t"os"\n\t"path/filepath"\n\t"testing"\n)\n\n'
                   'func TestDir(t *testing.T) { _, _ = os.ReadDir(filepath.Join("..", "a", "testdata")) }\n',
    "cmd/tool/main.go": 'package main\n\nimport "example.test/m/a"\n\nfunc main() { _ = a.A() }\n',
    "e/e.go": "package e\n",
    "e/e_test.go": 'package e\n\nimport (\n\t"os/exec"\n\t"testing"\n)\n\n'
                   'func TestCLI(t *testing.T) { _ = exec.Command("go", "build", `../cmd/tool`) }\n',
    ".github/scripts/s.go": 'package scripts\n\nconst page = "site/page.md"\nconst docs = "../../docs/guide.md"\n',
    "docs/guide.md": "# guide\n",
    "site/page.md": "# site\n",
}


class AffectedPackagesTest(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.mkdtemp(prefix="waza-affected-")
        self.addCleanup(shutil.rmtree, self.root, True)
        for name, text in FILES.items():
            self.write(name, text)

    def write(self, name, text):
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
                         ("selected", ["example.test/m/a", "example.test/m/b", "example.test/m/c", "example.test/m/cmd/tool", "example.test/m/d", "example.test/m/e"]))
        self.assertEqual(self.select("c/c.go"), ("selected", ["example.test/m/c"]))

    def test_tests_that_build_a_command_depend_on_its_closure(self):
        self.assertIn("example.test/m/e", self.select("cmd/tool/main.go")[1])
        self.assertIn("example.test/m/e", self.select("a/a.go")[1])
        self.assertNotIn("example.test/m/e", self.select("b/b.go")[1])

    def test_command_consumers_propagate_to_importers(self):
        for name, text in {
            "helper/helper.go": 'package helper\n\nimport "path/filepath"\n\nvar command = filepath.Join("..", `cmd`, "tool")\n',
            "consumer/consumer_test.go": 'package consumer\n\nimport _ "example.test/m/helper"\n',
            "win/win_test.go": 'package win\n\nconst command = `..\\cmd\\tool`\n',
        }.items():
            self.write(name, text)
        self.assertTrue({"example.test/m/consumer", "example.test/m/win"} <= set(self.select("a/a.go")[1]))

    def test_go_readers_and_deleted_go_files(self):
        self.write("c/reader_test.go", 'package c\n\nconst source = "../a/a.go"\n')
        self.assertIn("example.test/m/c", self.select("a/a.go")[1])
        os.remove(os.path.join(self.root, "a", "a.go"))
        self.assertEqual(self.select("a/a.go"), ("full", ["./..."]))

    def test_unowned_paths_match_basename_and_directory(self):
        self.write("c/reader_test.go", 'package c\n\nconst template = "input.json"\n')
        self.assertIn("example.test/m/c", self.select("assets/templates/input.json")[1])

    def test_repository_walker_is_selected_for_hidden_and_unowned_inputs(self):
        self.write("c/reader_test.go", 'package c\n\nimport ("os"; "path/filepath")\n\nfunc scan() { _ = filepath.WalkDir(os.Getenv("ROOT"), nil) }\n')
        for path in (".docs/README.md", ".github/scripts/s.go", "a/a.go"):
            self.assertIn("example.test/m/c", self.select(path)[1], path)
        self.write("c/reader_test.go", 'package c\n\nimport ("io/fs"; "os")\n\nfunc scan() { _ = fs.WalkDir(os.DirFS(os.Getenv("ROOT")), ".", nil) }\n')
        self.assertIn("example.test/m/c", self.select(".docs/README.md")[1])
        self.write("c/reader_test.go", 'package c\n\nimport ("os"; fp "path/filepath")\n\nfunc scan() { _ = fp.WalkDir(os.Getenv("ROOT"), nil) }\n')
        self.assertIn("example.test/m/c", self.select(".docs/README.md")[1])
        self.write("c/reader_test.go", 'package c\n\nimport "path/filepath"\n\nconst assetRoot = "../assets" + "/.."\n'
                   '\nfunc scan() { _ = filepath.WalkDir(assetRoot, nil) }\n')
        self.assertIn("example.test/m/c", self.select(".docs/README.md")[1])

    def test_declared_roots_narrow_only_while_source_evidence_matches(self):
        source = "c/reader_test.go"
        self.write(source, 'package c\n\nimport "path/filepath"\n\n'
                   'func scan() { root, _ := filepath.Abs("../assets"); _ = filepath.WalkDir(root, nil) }\n')
        sources = list(selector.go_sources(self.root))
        declaration = {
            "walkers": selector.walker_inventory(sources)[source],
            "roots": ["assets"],
            "package": selector.package_fingerprint(source, sources),
            "evidence": "scan resolves the assets directory before walking it",
        }
        self.write(selector.WALK_INVENTORY, json.dumps({source: declaration}))

        self.assertIn("example.test/m/c", self.select("ASSETS/input.json")[1])
        self.assertNotIn("example.test/m/c", self.select("assets-extra/input.json")[1])
        self.assertIn("example.test/m/c", self.select("c/c.go")[1])
        self.write(selector.WALK_INVENTORY, json.dumps({source: {**declaration, "roots": ["../assets"]}}))
        self.assertIn("example.test/m/c", self.select("assets-extra/input.json")[1])
        self.write(selector.WALK_INVENTORY, json.dumps({source: declaration}))
        self.write("c/c.go", "package c\n\nfunc C() int { return 4 }\n")
        self.assertIn("example.test/m/c", self.select("assets-extra/input.json")[1])

    def test_new_walker_fails_the_inventory_check(self):
        source = "c/reader_test.go"
        text = ('package c\n\nimport fp "path/filepath"\n\n'
                'func scan(root string) { _ = fp.WalkDir(root, nil) }\n')
        self.write(source, text)
        self.write(selector.WALK_INVENTORY, json.dumps({source: {"walkers": selector.walker_signature(text)}}))
        command = [sys.executable, "-B", SCRIPT, "--check-read-roots"]
        subprocess.run(command, cwd=self.root, check=True, capture_output=True)
        self.write(source, text + "var walker = fp.Walk\n")
        result = subprocess.run(command, cwd=self.root, capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(f"{source}: declare reviewed walkers", result.stderr)
        self.assertIn("example.test/m/c", self.select("elsewhere/unrelated.md")[1])

    def test_stale_package_fingerprint_warns_and_selects_conservatively(self):
        source = "c/reader_test.go"
        self.write(source, 'package c\n\nimport "path/filepath"\n\n'
                   'func scan() { root, _ := filepath.Abs("../assets"); _ = filepath.WalkDir(root, nil) }\n')
        sources = list(selector.go_sources(self.root))
        declaration = {
            "walkers": selector.walker_inventory(sources)[source],
            "roots": ["assets"],
            "package": selector.package_fingerprint(source, sources),
            "evidence": "scan resolves the assets directory before walking it",
        }
        self.write(selector.WALK_INVENTORY, json.dumps({source: declaration}))
        command = [sys.executable, "-B", SCRIPT, "--check-read-roots"]
        environment = {**os.environ, "GITHUB_ACTIONS": "true"}
        fresh = subprocess.run(command, cwd=self.root, capture_output=True, text=True, env=environment)
        self.assertEqual((fresh.returncode, fresh.stdout, fresh.stderr), (0, "", ""))
        self.assertNotIn("example.test/m/c", self.select("elsewhere/unrelated.md")[1])

        self.write("c/c.go", "package c\n\nfunc C() int { return 4 }\n")
        stale = selector.package_fingerprint(source, list(selector.go_sources(self.root)))
        self.assertNotEqual(stale, declaration["package"])
        result = subprocess.run(command, cwd=self.root, capture_output=True, text=True, env=environment)
        self.assertEqual((result.returncode, result.stderr), (0, ""))
        self.assertEqual(result.stdout, f"::warning file={selector.WALK_INVENTORY}::{source}: package changed since "
                         f"its read roots were reviewed; using conservative selection until they are rechecked ({stale})\n")
        self.assertIn("example.test/m/c", self.select("elsewhere/unrelated.md")[1])

        for name, broken in (("package", {**declaration, "package": declaration["package"].upper()}),
                             ("roots", {**declaration, "roots": ["../assets"]}),
                             ("evidence", {**declaration, "evidence": " "})):
            with self.subTest(broken=name):
                self.write(selector.WALK_INVENTORY, json.dumps({source: broken}))
                result = subprocess.run(command, cwd=self.root, capture_output=True, text=True, env=environment)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(f"{source}: recheck the read roots or use conservative selection ({stale})", result.stderr)
                self.assertEqual(result.stdout, "")

    def test_temporary_walk_does_not_hide_other_reads(self):
        source = "c/reader_test.go"
        self.write(source, 'package c\n\nimport ("os"; "path/filepath"; "testing")\n\n'
                   'func TestScan(t *testing.T) { _, _ = os.ReadFile("../assets/seed.json");'
                   ' _ = filepath.WalkDir(t.TempDir(), nil) }\n')
        sources = list(selector.go_sources(self.root))
        declaration = {
            "walkers": selector.walker_inventory(sources)[source],
            "roots": [],
            "package": selector.package_fingerprint(source, sources),
            "evidence": "TestScan walks its temporary directory",
        }
        self.write(selector.WALK_INVENTORY, json.dumps({source: declaration}))
        self.assertIn("example.test/m/c", self.select("assets/seed.json")[1])
        self.assertNotIn("example.test/m/c", self.select("elsewhere/unrelated.md")[1])

    def test_static_walker_roots_limit_attribution(self):
        for expression, declaration in (('"../assets"', ""), ("assetRoot", 'const assetRoot = "../assets"\n'),
                                        ('filepath.Join("..", "assets")', ""), ('fp.Join("..", "assets")', "")):
            qualifier = "fp" if expression.startswith("fp.") else "filepath"
            self.write("c/reader_test.go", 'package c\n\nimport ' + ('fp ' if qualifier == "fp" else '') + '"path/filepath"\n' + declaration +
                       '\nfunc scan() { _ = ' + qualifier + '.WalkDir(' + expression + ', nil) }\n')
            self.assertIn("example.test/m/c", self.select("assets/input.json")[1], expression)
            self.assertNotIn("example.test/m/c", self.select("elsewhere/unrelated.md")[1], expression)

        self.write("c/reader_test.go", 'package c\n\nimport "path/filepath"\n\nfunc scan() { _ = filepath.WalkDir(".", nil) }\n')
        self.write("c/chdir_test.go", 'package c\n\nimport "testing"\n\nfunc TestChdir(t *testing.T) { t.Chdir("..") }\n')
        self.assertIn("example.test/m/c", self.select(".docs/README.md")[1])
        self.write("helper/helper.go", 'package helper\n\nimport "os"\n\nfunc Chdir() { _ = os.Chdir("..") }\n')
        self.write("c/chdir_test.go", 'package c\n\nimport ("testing"; "example.test/m/helper")\n\nfunc TestChdir(t *testing.T) { helper.Chdir() }\n')
        self.assertIn("example.test/m/c", self.select(".docs/README.md")[1])

    def test_walker_function_value(self):
        self.write("c/reader_test.go", 'package c\n\nimport "path/filepath"\n\nvar walk = filepath.WalkDir\n')
        self.assertIn("example.test/m/c", self.select("README.md")[1])

    def test_walker_chained_receiver(self):
        source = "c/reader_test.go"
        self.write("c/reader_types_test.go", 'package c\n\nimport "io/fs"\n\n'
                   'type walker struct { WalkDir func(string, fs.WalkDirFunc) error }\n'
                   'type scanner struct { filepath walker }\n')
        for separator in (".", ". /* comment */ ", ". // comment\n "):
            with self.subTest(separator=separator):
                text = ('package c\n\nimport "path/filepath"\n\nfunc scan(s scanner) {\n'
                        ' _ = filepath.Separator\n'
                        f' _ = s{separator}filepath.WalkDir("../assets", nil)\n}}\n')
                self.assertIsNone(selector.traversal_roots(source, text))
        self.write(source, text)
        self.assertIn("example.test/m/c", self.select("README.md")[1])

    def test_windows_drive_walk_roots(self):
        for root in ("C:/", "C:assets"):
            with self.subTest(root=root):
                self.write("c/reader_test.go", 'package c\n\nimport "path/filepath"\n\n'
                           f'func scan() {{ _ = filepath.WalkDir("{root}", nil) }}\n')
                self.assertIn("example.test/m/c", self.select("README.md")[1])

    def test_child_working_directory(self):
        for command in ('cmd := exec.Command("child"); cmd.Dir = ".."',
                        'cmd := &exec.Cmd{Path: "child", Dir: ".."}'):
            with self.subTest(command=command):
                self.write("c/reader_test.go", 'package c\n\nimport ("os/exec"; "path/filepath")\n\n'
                           f'func scan() {{ {command}; _ = cmd; _ = filepath.WalkDir(".", nil) }}\n')
                self.assertIn("example.test/m/c", self.select("README.md")[1])

    def test_readdir_and_glob_readers(self):
        for package, expression, target in (
                ('"os"', 'os.ReadDir("..")', "README.md"),
                ('files "os"', 'files.ReadDir("../assets")', "assets/input.json"),
                ('"path/filepath"', 'filepath.Glob("../*.md")', "README.md"),
                ('"path/filepath"', 'filepath.Glob("../assets/*.json")', "assets/input.json"),
                ('"path/filepath"', 'filepath.Glob("../assets/*/../../*.md")', "README.md")):
            with self.subTest(expression=expression):
                self.write("c/reader_test.go", f'package c\n\nimport {package}\n\n'
                           f'func scan() {{ _, _ = {expression} }}\n')
                self.assertIn("example.test/m/c", self.select(target)[1])
                if target == "assets/input.json":
                    self.assertNotIn("example.test/m/c", self.select("elsewhere/unrelated.md")[1])

    def test_shadowed_reader_is_not_a_package_call(self):
        self.write("c/reader_test.go", 'package c\n\nimport ("io/fs"; "os")\n\nvar _ = os.ErrNotExist\n'
                   'func scan(os fs.ReadDirFS) { _, _ = os.ReadDir("../assets") }\n')
        self.assertIn("example.test/m/c", self.select("README.md")[1])

    def test_root_package_owns_deleted_embed_matches(self):
        self.write("root.go", 'package m\n\nimport "embed"\n\n//go:embed data/*.txt\nvar Data embed.FS\n')
        self.write("data/one.txt", "one\n")
        self.write("data/two.txt", "two\n")
        self.assertIn("example.test/m", self.select("data/two.txt")[1])
        os.remove(os.path.join(self.root, "data", "two.txt"))
        self.assertIn("example.test/m", self.select("data/two.txt")[1])
        self.assertNotIn("example.test/m", self.select("elsewhere/two.txt")[1])

    def test_static_root_is_resolved_once_per_source(self):
        text = 'package c\n\nimport "path/filepath"\n\nfunc scan() { _ = filepath.WalkDir("../assets", nil) }\n'
        graph = selector.Graph(self.root, [
            {"ImportPath": "example.test/m/c", "Dir": os.path.join(self.root, "c")},
        ])
        with mock.patch.object(selector.json, "loads", wraps=json.loads) as decode:
            packages, reasons = selector.select(self.root, ["assets/in.json", "elsewhere/out.json", "other/file.json"], graph,
                                                [("c/reader_test.go", "example.test/m/c", text)])
        self.assertEqual(packages, ["example.test/m/c"])
        self.assertEqual(reasons, ["assets/in.json: example.test/m/c", "elsewhere/out.json: unreferenced by Go sources",
                                   "other/file.json: unreferenced by Go sources"])
        decode.assert_called_once_with('"../assets"')

    def test_imports_are_not_filesystem_references(self):
        name = "web/testdata/external_test.go"
        self.write(name, 'package external\n\nimport _ "example.test/m/a"\n')
        self.assertEqual(self.select("a/a.go")[0], "selected")
        self.write(name, 'package external\n\nimport _ "example.test/m/a"\n\nvar raw = `\nimport "example.test/m/a"\n`\n')
        self.assertEqual(self.select("a/a.go"), ("full", ["./..."]))
        self.write(name, 'package external\n\nimport ("testing"; "path/filepath")\n\nfunc TestWalk(t *testing.T) { t.Chdir("../../.."); _ = filepath.WalkDir(".", nil) }\n')
        self.assertEqual(self.select(".docs/README.md"), ("full", ["./..."]))

    def test_embedded_and_testdata_inputs_select_owners_and_readers(self):
        readers = ["example.test/m/a", "example.test/m/b", "example.test/m/c", "example.test/m/cmd/tool",
                   "example.test/m/d", "example.test/m/e"]
        self.assertEqual(self.select("a/embedded.txt"), ("selected", readers))
        self.assertEqual(self.select("a/testdata/fixture.json"), ("selected", readers))
        self.assertEqual(self.select("a/testdata/ignored.go"), ("selected", readers))
        self.assertIn("example.test/m/d", self.select("a/testdata/new.json")[1])

    def test_unowned_inputs_read_by_go_select_everything(self):
        self.assertIn("example.test/m/b", self.select("docs/guide.md")[1])
        self.assertEqual(self.select("site/page.md"), ("none", []))
        self.assertEqual(self.select(".github/scripts/s.go"), ("none", []))
        self.assertEqual(self.select(".github/scripts/s.go", "c/c.go"), ("selected", ["example.test/m/c"]))
        self.assertIn("example.test/m/b", self.select("site/page.md", "docs/guide.md")[1])

    def test_build_inputs_removed_packages_and_broken_graphs_select_everything(self):
        for path in ("go.mod", "go.sum", "Makefile", ".gitattributes", ".github/workflows/go-ci.yml", ".github/scripts/go_affected_packages.py"):
            self.assertEqual(self.select(path), ("full", ["./..."]), path)
        self.assertEqual(self.select("removed/gone.go"), ("full", ["./..."]))
        with open(os.path.join(self.root, "c", "bad.go"), "w", encoding="utf-8") as handle:
            handle.write('package c\n\nimport _ "example.test/m/missing"\n')
        self.assertEqual(self.select("site/page.md"), ("full", ["./..."]))


if __name__ == "__main__":
    unittest.main()
