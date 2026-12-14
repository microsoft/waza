import io
from pathlib import Path
import runpy
import subprocess
import sys
import unittest

plan = runpy.run_path(str(Path(__file__).with_name("go_remaining_shard_plan.py")))
assignments = plan["assignments"]
select_tests = plan["select_tests"]
shard_selection = plan["shard_selection"]
CLI = "github.com/microsoft/waza/cmd/waza"
NATIVE = "github.com/microsoft/waza/internal/controlledcomparison"


class RemainingShardPlanTests(unittest.TestCase):
    def test_checked_in_cost_table_is_complete_and_assignable(self):
        source = Path(__file__).with_name("go_remaining_package_durations.tsv")
        history = source.read_text(encoding="utf-8").splitlines()
        packages = [line.split()[0] for line in history
                    if line.strip() and not line.lstrip().startswith("#") and "::" not in line]
        groups = assignments(io.StringIO("\n".join(packages)), io.StringIO("\n".join(history)))
        self.assertEqual(len(packages), 117)
        self.assertTrue(all(groups))
        self.assertEqual(groups[:2], [[CLI], [CLI]])
        self.assertEqual(sorted(package for group in groups[2:] for package in group),
                         sorted(set(packages) - {CLI}))

    def test_checked_in_windows_cost_table_includes_native_package(self):
        source = Path(__file__).with_name("go_windows_package_durations.tsv")
        history = source.read_text(encoding="utf-8").splitlines()
        packages = [line.split()[0] for line in history
                    if line.strip() and not line.lstrip().startswith("#") and "::" not in line]
        self.assertIn(NATIVE, packages)
        groups = assignments(io.StringIO("\n".join(packages)), io.StringIO("\n".join(history)),
                             profile="windows")
        self.assertEqual(groups[:2], [[CLI], [CLI]])
        self.assertEqual(sorted(package for group in groups[2:] for package in group),
                         sorted(set(packages) - {CLI}))
        with self.assertRaises(ValueError):
            assignments(io.StringIO("\n".join(packages)), io.StringIO("\n".join(history)))
        with self.assertRaises(ValueError):
            assignments(io.StringIO("\n".join(set(packages) - {NATIVE})),
                        io.StringIO("\n".join(history)), profile="windows")

    def test_split_package_pieces_are_exhaustive_disjoint_and_complement_new_tests(self):
        packages = [CLI] + [f"example/pkg-{index}" for index in range(3)]
        history = "\n".join([
            f"{CLI} 100", f"{CLI}::TestHeavy 40", f"{CLI}::TestMedium 30",
            f"{CLI}::TestSmall 15", f"{CLI}::TestRemoved 5",
            "example/pkg-0 10", "example/pkg-1 8", "example/pkg-2 6",
        ])
        tests = [f"{CLI}::{name}" for name in
                 ("TestHeavy", "TestMedium", "TestSmall", "TestNew", "ExampleUsage", "TestTiny")]
        tests += [f"example/pkg-{index}::TestCase" for index in range(3)]
        selections = [
            shard_selection(io.StringIO("\n".join(tests)), io.StringIO("\n".join(packages)),
                            io.StringIO(history), shard)
            for shard in range(4)
        ]
        self.assertEqual(selections[0], ([f"{CLI}::TestHeavy"], ["-run", "^(TestHeavy)$"]))
        self.assertEqual(selections[1][1], ["-skip", "^(TestHeavy)$"])
        self.assertIn(f"{CLI}::TestNew", selections[1][0])
        self.assertIn(f"{CLI}::ExampleUsage", selections[1][0])
        self.assertEqual(selections[2][1], [])
        flattened = [target for selected, _ in selections for target in selected]
        self.assertEqual(sorted(flattened), sorted(tests))
        self.assertEqual(len(flattened), len(set(flattened)))
        reordered = shard_selection(io.StringIO("\n".join(reversed(tests))),
                                    io.StringIO("\n".join(reversed(packages))),
                                    io.StringIO("\n".join(reversed(history.splitlines()))), 1)
        self.assertEqual(reordered, selections[1])

    def test_split_requires_measured_heavy_tests_and_literal_names(self):
        packages = [CLI] + [f"example/pkg-{index}" for index in range(3)]
        for history, tests in (
                (f"{CLI} 100\n", [f"{CLI}::TestA"]),
                (f"{CLI} 100\n{CLI}::TestA 40\n", [f"{CLI}::TestA"]),
                (f"{CLI} 100\n{CLI}::TestA 40\n", [f"{CLI}::TestA", f"{CLI}::Test-B"])):
            with self.subTest(history=history, tests=tests), self.assertRaises(ValueError):
                shard_selection(io.StringIO("\n".join(tests)), io.StringIO("\n".join(packages)),
                                io.StringIO(history), 1)

    def test_deterministic_assignment_uses_measured_package_costs(self):
        packages = [f"example/pkg-{index}" for index in range(8)]
        history = "\n".join(f"{package} {100 - index * 10}" for index, package in enumerate(packages))
        expected = assignments(io.StringIO("\n".join(packages)), io.StringIO(history))
        self.assertEqual(expected, assignments(io.StringIO("\n".join(reversed(packages))),
                                               io.StringIO("\n".join(reversed(history.splitlines())))))
        self.assertEqual(
            expected,
            [
                ["example/pkg-0", "example/pkg-7"],
                ["example/pkg-1", "example/pkg-6"],
                ["example/pkg-2", "example/pkg-5"],
                ["example/pkg-3", "example/pkg-4"],
            ],
        )

    def test_exactly_once_selection_includes_unmeasured_tests_and_packages(self):
        packages = [f"example/pkg-{index}" for index in range(5)]
        history = "\n".join(f"{package} {10 + index}" for index, package in enumerate(packages[:4]))
        tests = [
            f"{packages[0]}::TestKnown",
            f"{packages[0]}::TestAddedWithoutTiming",
            f"{packages[1]}::TestB",
            f"{packages[2]}::TestC",
            f"{packages[3]}::TestD",
            f"{packages[4]}::TestNewPackageWithoutTiming",
        ]
        package_groups = assignments(io.StringIO("\n".join(packages)), io.StringIO(history))
        selected_packages = [group for group in package_groups]
        selected_tests = [
            select_tests(io.StringIO("\n".join(tests)), io.StringIO("\n".join(packages)), group)
            for group in selected_packages
        ]
        self.assertEqual(sorted(package for group in selected_packages for package in group), packages)
        self.assertEqual(len([package for group in selected_packages for package in group]), len(packages))
        flattened_tests = [target for group in selected_tests for target in group]
        self.assertEqual(sorted(flattened_tests), sorted(tests))
        self.assertEqual(len(flattened_tests), len(set(flattened_tests)))
        self.assertIn(f"{packages[0]}::TestAddedWithoutTiming", flattened_tests)
        self.assertIn(f"{packages[4]}::TestNewPackageWithoutTiming", flattened_tests)

    def test_rejects_invalid_costs_inventories_and_native_package(self):
        for history in ("example/pkg-a nan\n", "example/pkg-a inf\n", "example/pkg-a -1\n",
                        "example/pkg-a 1\nexample/pkg-a 2\n", "broken\n"):
            with self.subTest(history=history), self.assertRaises(ValueError):
                assignments(io.StringIO("\n".join(f"example/pkg-{i}" for i in range(4))),
                            io.StringIO(history))
        for packages in ("", "example/pkg-a\nexample/pkg-a\n",
                         "github.com/microsoft/waza/internal/controlledcomparison\n" +
                         "\n".join(f"example/pkg-{i}" for i in range(3))):
            with self.subTest(packages=packages), self.assertRaises(ValueError):
                assignments(io.StringIO(packages), io.StringIO(""))

    def test_rejects_unknown_package_references_in_test_inventory(self):
        with self.assertRaisesRegex(ValueError, "unassigned test target"):
            select_tests(
                io.StringIO("example/pkg-a::TestA\nexample/pkg-new::TestNew\n"),
                io.StringIO("\n".join(f"example/pkg-{i}" for i in range(4))),
                ["example/pkg-0"],
            )

    def test_cli_writes_lf_delimited_assignments_on_every_platform(self):
        source = Path(__file__).with_name("go_remaining_shard_plan.py")
        durations = Path(__file__).with_name("go_remaining_package_durations.tsv")
        result = subprocess.run(
            [sys.executable, str(source), str(durations), "0"],
            input=b"example/pkg-0\nexample/pkg-1\nexample/pkg-2\nexample/pkg-3\n",
            capture_output=True,
            check=True,
        )
        self.assertEqual(result.stdout, b"example/pkg-0\n")

    def test_cli_writes_split_filter_arguments(self):
        source = Path(__file__).with_name("go_remaining_shard_plan.py")
        root = Path(__file__).resolve().parents[2]
        scratch = root / ".ci-go-remaining-plan-cli-test"
        scratch.mkdir(exist_ok=True)
        try:
            durations = scratch / "durations.tsv"
            durations.write_text(f"{CLI} 10\n{CLI}::TestHeavy 5\n", encoding="utf-8")
            inventory = scratch / "tests"
            inventory.write_text(f"{CLI}::TestHeavy\n{CLI}::TestLight\n", encoding="utf-8")
            packages = "\n".join([CLI, NATIVE] + [f"example/pkg-{i}" for i in range(2)]).encode()
            result = subprocess.run(
                [sys.executable, str(source), str(durations), "1", "--profile", "windows",
                 "--go-args", str(inventory)],
                input=packages, capture_output=True, check=True,
            )
            self.assertEqual(result.stdout, b"-skip\n^(TestHeavy)$\n")
        finally:
            for item in scratch.iterdir():
                item.unlink()
            scratch.rmdir()


if __name__ == "__main__":
    unittest.main()
