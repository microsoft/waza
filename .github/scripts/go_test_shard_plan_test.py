import io
from pathlib import Path
import runpy
import unittest

plan = runpy.run_path(str(Path(__file__).with_name("go_test_shard_plan.py")))
select = plan["select"]
SHARD_COUNT = plan["SHARD_COUNT"]


class ShardPlanTests(unittest.TestCase):
    def plans(self, names, history):
        return [select(io.StringIO(names), io.StringIO(history), shard) for shard in range(SHARD_COUNT)]

    def test_balances_durations_not_test_counts(self):
        costs = [100 - 5 * index for index in range(2 * SHARD_COUNT)]
        names = [f"Test{index:02d}" for index in range(len(costs))]
        history = "".join(f"{name} {cost}\n" for name, cost in zip(names, costs))
        plans = self.plans("\n".join(names), history)
        self.assertEqual(plans, [[names[index], names[len(names) - 1 - index]] for index in range(SHARD_COUNT)])
        durations = dict(zip(names, costs))
        loads = [sum(durations[name] for name in plan) for plan in plans]
        self.assertEqual(set(loads), {costs[0] + costs[-1]})
        self.assertEqual(plans, self.plans("\n".join(reversed(names)), history))
        self.assertEqual(sorted(name for plan in plans for name in plan), names)

    def test_unknown_stale_zero_unicode_examples_and_fuzz(self):
        names = ["ExampleComparison", "FuzzBytes", "TestNew", "TestZero", "Test\u03a9mega"]
        names += [f"TestExtra{index}" for index in range(SHARD_COUNT - len(names))]
        plans = self.plans("\n".join(names), "TestRemoved 100\nTestZero 0\n")
        self.assertEqual(sorted(name for plan in plans for name in plan), sorted(names))
        self.assertTrue(all(plans))
        self.assertEqual(plans, self.plans("\n".join(names), "TestZero 0\nTestRemoved 100\n"))

    def test_without_history(self):
        names = [f"Test{index:02d}" for index in range(SHARD_COUNT + 1)]
        plans = self.plans("\n".join(names), "# no history\n")
        self.assertEqual(plans[0], [names[0], names[-1]])
        self.assertEqual(plans[1:], [[name] for name in names[1:-1]])

    def test_unknown_cost_uses_only_positive_timings_for_discovered_tests(self):
        names = [f"TestMeasured{i}" for i in range(8)] + ["TestNew", "TestSkipped"]
        rows = [f"TestMeasured{i} {10 * (i + 1)}" for i in range(8)]
        rows += ["TestSkipped 0"] + [f"TestRemoved{i} 1000" for i in range(9)]
        plans = self.plans("\n".join(names), "\n".join(rows))
        self.assertEqual(plans[4], ["TestNew"])
        self.assertEqual(plans[8], ["TestMeasured0", "TestSkipped"])
        self.assertCountEqual([name for group in plans for name in group], names)
        self.assertEqual(plans, self.plans("\n".join(reversed(names)), "\n".join(reversed(rows))))

    def test_equal_loads_use_test_count_then_shard_index(self):
        names = [f"Test{index:02d}" for index in range(SHARD_COUNT + 2)]
        history = "".join(f"{name} {1 if index < SHARD_COUNT else 0}\n" for index, name in enumerate(names))
        plans = self.plans("\n".join(names), history)
        self.assertEqual(plans[0], [names[0], names[SHARD_COUNT]])
        self.assertEqual(plans[1], [names[1], names[SHARD_COUNT + 1]])
        self.assertEqual(plans[2:], [[name] for name in names[2:SHARD_COUNT]])

    def test_checked_in_history_keeps_every_shard_within_budget(self):
        history = Path(__file__).with_name("go_test_shard_durations.tsv").read_text(encoding="utf-8")
        durations = {
            line.split()[0]: float(line.split()[1])
            for line in history.splitlines() if line.strip() and not line.startswith("#")
        }
        plans = self.plans("\n".join(durations), history)
        loads = [sum(durations[name] for name in plan) for plan in plans]
        self.assertTrue(all(plans))
        self.assertLess(max(loads), 780)

    def test_rejects_bad_inputs(self):
        for history in ("TestA nan\n", "TestA inf\n", "TestA -1\n", "TestA 1\nTestA 2\n", "broken\n"):
            with self.subTest(history=history), self.assertRaises(ValueError):
                self.plans("TestA\n", history)
        for inventory in ("", "TestA\nTestA\n"):
            with self.subTest(inventory=inventory), self.assertRaises(ValueError):
                self.plans(inventory, "")


if __name__ == "__main__":
    unittest.main()