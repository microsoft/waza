#!/usr/bin/env python3
"""Controls for go_docs_only_classifier.py against real temporary merge commits."""

import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

SCRIPT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "go_docs_only_classifier.py")
COVERAGE, EVIDENCE = "docs/FEATURE-COVERAGE-2026-10-05-19.md", "docs/EVIDENCE-STATES.md"
FILES = {
    COVERAGE: "# Coverage\n\n| Area | State |\n|---|---|\n| run | covered |\n",
    EVIDENCE: "# Evidence states\n\n- **observed**: recorded by the run.\n",
    "docs/GUIDE.md": "# Guide\n",
    "main.go": "package main\n\nfunc main() {}\n",
}


class DocsOnlyClassifierTest(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.mkdtemp(prefix="waza-docs-only-")
        self.addCleanup(shutil.rmtree, self.root, True)
        self.git("init", "-q", "-b", "main")
        for key, value in (("user.email", "ci@example.test"), ("user.name", "CI"), ("core.autocrlf", "false")):
            self.git("config", key, value)
        for name, text in FILES.items():
            self.write(name, text)
        self.commit("base")
        self.base = self.git("rev-parse", "HEAD")

    def git(self, *args):
        return subprocess.run(["git", *args], cwd=self.root, check=True, capture_output=True, text=True).stdout.strip()

    def write(self, name, data):
        path = os.path.join(self.root, *name.split("/"))
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "wb") as handle:
            handle.write(data.encode("utf-8") if isinstance(data, str) else data)

    def commit(self, message):
        self.git("add", "-A")
        self.git("commit", "-q", "--allow-empty", "-m", message)

    def advance_base(self, change):
        self.git("checkout", "-q", "-f", "-B", "main", self.base)
        change()
        self.commit("base change")
        self.base = self.git("rev-parse", "HEAD")

    def merge(self, change, base_change=None):
        """Return the --no-ff merge into a fresh main of a PR branch carrying change."""
        self.git("checkout", "-q", "-f", "-B", "pr", self.base)
        self.git("clean", "-qfdx")
        change()
        self.commit("pr")
        self.git("checkout", "-q", "-f", "-B", "main", self.base)
        if base_change:
            base_change()
            self.commit("base advance")
        self.git("merge", "-q", "--no-ff", "-m", "merge", "pr")
        return self.git("rev-parse", "HEAD")

    def classify(self, tested, event="pull_request"):
        out = os.path.join(self.root, "..", os.path.basename(self.root) + ".json")
        self.addCleanup(lambda: os.path.exists(out) and os.remove(out))
        subprocess.run([sys.executable, "-B", SCRIPT, event, tested, out], cwd=self.root, check=True, capture_output=True)
        with open(out, encoding="utf-8") as handle:
            result = json.load(handle)
        return result["mode"], result["paths"]

    def append(self, name, text):
        return lambda: self.write(name, FILES[name] + text)

    def prose_edit_made_executable(self):
        # Without core.filemode=false, commit()'s `git add -A` restores the working-tree mode on Unix.
        self.append(EVIDENCE, "\nProse.\n")()
        self.git("config", "core.filemode", "false")
        self.git("add", EVIDENCE)
        self.git("update-index", "--chmod=+x", EVIDENCE)

    def test_prose_edits_to_allowlisted_paths_are_docs_only(self):
        self.assertEqual(self.classify(self.merge(self.append(EVIDENCE, "- **missing**: unavailable.\n> Quoted prose.\n"))),
                         ("docs-only", [EVIDENCE]))
        both = self.merge(lambda: (self.append(COVERAGE, "| grade | partial |\n")(), self.append(EVIDENCE, "\nMore prose.\n")()))
        self.assertEqual(self.classify(both), ("docs-only", sorted([COVERAGE, EVIDENCE])))

    def test_exact_first_parent_diff_excludes_base_side_changes(self):
        tested = self.merge(self.append(EVIDENCE, "\nProse.\n"), base_change=lambda: self.write("main.go", "package main\n"))
        self.assertEqual(self.classify(tested)[0], "docs-only")

    def test_mixed_and_nonallowlisted_changes_are_full(self):
        for extra in ("main.go", "docs/GUIDE.md", "docs/graders/grader.md", ".github/workflows/go-ci.yml", "site/page.mdx"):
            with self.subTest(extra=extra):
                tested = self.merge(lambda: (self.append(EVIDENCE, "\nProse.\n")(), self.write(extra, "changed\n")))
                self.assertEqual(self.classify(tested), ("full", []))

    def test_code_test_workflow_and_deployment_paths_are_never_docs_only(self):
        # In-place prose edits with an unchanged 100644 mode, so only the path decides.
        paths = ("main.go", "internal/cache/cache_test.go", ".github/workflows/go-ci.yml",
                 ".github/scripts/go_docs_only_classifier.py", "web/src/App.tsx", "Dockerfile",
                 "infra/main.bicep", "azure.yaml", "extension.yaml", "version.txt", "docs/graders/grader.md",
                 "docs/EVIDENCE-STATES.md.go", "docs/EVIDENCE-STATES.txt")
        self.advance_base(lambda: [self.write(path, "Prose.\n") for path in paths])
        for path in paths:
            for mixed in (False, True):
                with self.subTest(path=path, mixed=mixed):
                    tested = self.merge(lambda: (mixed and self.append(EVIDENCE, "\nProse.\n")(),
                                                 self.write(path, "Prose.\n\nMore prose.\n")))
                    entry = self.git("diff", "--raw", "--no-abbrev", f"{tested}^1", tested, "--", path)
                    self.assertRegex(entry, r"^:100644 100644 [0-9a-f]{40} [0-9a-f]{40} M\t")
                    self.assertEqual(self.classify(tested), ("full", []))

    def test_pilot_allowlist_names_only_top_level_markdown_docs(self):
        spec = importlib.util.spec_from_file_location("classifier", SCRIPT)
        classifier = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(classifier)
        self.assertEqual(classifier.PILOT_ALLOWLIST, {COVERAGE, EVIDENCE})
        for path in classifier.PILOT_ALLOWLIST:
            self.assertRegex(path, r"\Adocs/[A-Z0-9-]+\.md\Z")

    def test_non_prose_content_in_either_blob_is_full(self):
        for text in ("```go\nx\n```\n", "~~~\nx\n~~~\n", "- item\n  ```sh\n  x\n  ```\n", "> ```\n", "    indented code\n",
                     "\tcode\n", "<details>open</details>\n", "<!-- comment -->\n", ":::note\n", "{expression}\n",
                     "import X from 'y'\n", "$$\nmath\n$$\n", ">     print(1)\n", "- :::note\n", " \tcode\n",
                     "Text {(() => 123)()}\n", "- import X from 'y'\n", "1.     code\n", ">  >     print(1)\n",
                     "-   >     print(2)\n", ">  - :::note\n", "import\"x\";\n", "export*from \"x\";\n"):
            with self.subTest(text=text):
                self.assertEqual(self.classify(self.merge(self.append(EVIDENCE, text)))[0], "full")
        self.assertEqual(self.classify(self.merge(lambda: self.write(EVIDENCE, "---\ntitle: x\n---\n" + FILES[EVIDENCE])))[0], "full")
        self.advance_base(lambda: self.write(EVIDENCE, FILES[EVIDENCE] + "```\nold code\n```\n"))
        self.assertEqual(self.classify(self.merge(lambda: self.write(EVIDENCE, "# Prose only\n")))[0], "full")

    def test_unsafe_bytes_are_full(self):
        for data in (b"# Evidence\n\xff\n", b"# Evidence\r\n", b"# Evidence\0\n", b"\xef\xbb\xbf---\ntitle: x\n---\n# Evidence\n", b"#" * (1 << 20) + b"\n"):
            with self.subTest(data=data[:20]):
                self.assertEqual(self.classify(self.merge(lambda: self.write(EVIDENCE, data)))[0], "full")

    def test_structural_changes_are_full(self):
        changes = {
            "delete": lambda: os.remove(os.path.join(self.root, *EVIDENCE.split("/"))),
            "rename": lambda: self.git("mv", EVIDENCE, "docs/EVIDENCE.md"),
            "executable": self.prose_edit_made_executable,
        }
        for name, change in changes.items():
            with self.subTest(change=name):
                tested = self.merge(change)
                self.assertNotEqual(self.git("diff", "--raw", f"{tested}^1", tested), "")
                self.assertEqual(self.classify(tested)[0], "full")
        self.assertTrue(self.git("ls-tree", "pr", EVIDENCE).startswith("100755 "))
        self.advance_base(lambda: self.git("rm", "-q", EVIDENCE))
        self.assertEqual(self.classify(self.merge(lambda: self.write(EVIDENCE, FILES[EVIDENCE])))[0], "full")

    def test_empty_unmerged_and_malformed_inputs_are_full(self):
        self.assertEqual(self.classify(self.merge(lambda: None))[0], "full")
        self.advance_base(self.append(EVIDENCE, "\nProse.\n"))
        for tested in (self.base, self.base[:12], self.base.upper(), "0" * 40):
            self.assertEqual(self.classify(tested)[0], "full", tested)

    def test_only_pull_request_events_can_be_docs_only(self):
        tested = self.merge(self.append(EVIDENCE, "\nProse.\n"))
        self.assertEqual(self.classify(tested)[0], "docs-only")
        for event in ("merge_group", "push", "workflow_dispatch", "pull_request_target", ""):
            self.assertEqual(self.classify(tested, event)[0], "full", event)


if __name__ == "__main__":
    unittest.main()
