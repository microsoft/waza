"""Exercise the fixture checkout check with the current index and a new one."""

from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("check-fixture-eol.py").resolve()


def check(repo):
    return subprocess.run(
        [sys.executable, str(SCRIPT)], cwd=repo, capture_output=True, text=True
    )


class FixtureEOLTest(unittest.TestCase):
    def test_repository(self):
        result = check(SCRIPT.parents[2])
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_new_fixture_requires_staged_policy(self):
        with tempfile.TemporaryDirectory() as directory:
            repo = Path(directory)

            def git(*args):
                subprocess.run(["git", *args], cwd=repo, check=True, capture_output=True)

            git("init", "-q")
            git("config", "core.autocrlf", "true")
            git("config", "core.safecrlf", "false")
            attributes = repo / ".gitattributes"
            attributes.write_bytes(b"* text=auto\n")
            expected = b'{"score":1}\n'
            fixture = repo / "new area" / "testdata" / "expected.json"
            fixture.parent.mkdir(parents=True)
            fixture.write_bytes(expected)
            nearby = repo / "testdata-backup.json"
            nearby.write_bytes(expected)
            workflow = repo / ".github" / "workflows" / "source.md"
            workflow.parent.mkdir(parents=True)
            workflow.write_bytes(b"# Workflow source\n")
            git("add", ".")
            fixture.unlink()
            git("checkout-index", "-f", "--", fixture.relative_to(repo).as_posix())
            self.assertEqual(fixture.read_bytes(), expected.replace(b"\n", b"\r\n"))

            # An unstaged policy cannot make the checked tree pass.
            lf_rules = b'* text=auto\n"new area/testdata/**" text eol=lf\n'
            attributes.write_bytes(lf_rules)
            result = check(repo)
            self.assertEqual(result.returncode, 1, result.stderr)
            self.assertIn("'new area/testdata/expected.json'", result.stderr)
            self.assertIn("'.github/workflows/source.md'", result.stderr)
            self.assertNotIn("testdata-backup.json", result.stderr)

            attributes.write_bytes(lf_rules + b".github/workflows/*.md -text\n")
            git("add", ".gitattributes")
            result = check(repo)
            self.assertEqual(result.returncode, 0, result.stderr)
            fixture.unlink()
            git("checkout-index", "-f", "--", fixture.relative_to(repo).as_posix())
            self.assertEqual(fixture.read_bytes(), expected)


if __name__ == "__main__":
    unittest.main()
