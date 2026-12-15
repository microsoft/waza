#!/usr/bin/env python3
"""Assign remaining Go packages, and pieces of heavy packages, using measured costs.

Whole packages are balanced across shards by measured race/atomic cost. Packages
listed in a profile's split table are divided at top-level test granularity into
dedicated shards: every piece but the last runs an explicit, measured set of
heavy tests with an anchored ``-run`` pattern, and the last piece runs the
complement with the same anchored ``-skip`` pattern. New or unmeasured tests
therefore always land in the complement, so selection stays exhaustive and
exactly once without depending on timing history.
"""

import math
import re
import statistics
import sys

SHARD_COUNT = 4
NATIVE_PACKAGE = "github.com/microsoft/waza/internal/controlledcomparison"
CLI_PACKAGE = "github.com/microsoft/waza/cmd/waza"
PROFILES = {
    # Linux runs the native package in its own native shards.
    "linux": {"native": False, "split": {CLI_PACKAGE: 2}},
    # Windows has no separate native shards, so every package runs here.
    "windows": {"native": True, "split": {CLI_PACKAGE: 2}},
}
TEST_NAME = re.compile(r"^(?:Test|Example|Fuzz)\w*$")


def profile_config(profile):
    if profile not in PROFILES:
        raise ValueError(f"unknown shard profile: {profile}")
    return PROFILES[profile]


def parse_history(history):
    """Return package costs and per-package top-level test costs."""
    packages = {}
    tests = {}
    for line in history:
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        fields = line.split()
        if len(fields) != 2:
            raise ValueError(f"invalid package timing: {line.rstrip()}")
        name, raw_seconds = fields
        seconds = float(raw_seconds)
        package, separator, test = name.partition("::")
        if separator:
            if not package or not TEST_NAME.fullmatch(test):
                raise ValueError(f"invalid test timing: {name}")
            table = tests.setdefault(package, {})
            key = test
        else:
            table = packages
            key = name
        if key in table or not math.isfinite(seconds) or seconds < 0:
            raise ValueError(f"invalid or duplicate timing for {name}")
        table[key] = seconds
    return packages, tests


def inventory(lines, label):
    items = [line.strip() for line in lines if line.strip()]
    if not items or len(items) != len(set(items)):
        raise ValueError(f"{label} inventory must be nonempty and unique")
    return items


def _layout(packages, history, shard_count, profile):
    config = profile_config(profile)
    names = inventory(packages, "package")
    durations, test_durations = parse_history(history)
    if config["native"] != (NATIVE_PACKAGE in names):
        raise ValueError("native controlled-comparison package placement does not match the profile")
    split = {package: pieces for package, pieces in sorted(config["split"].items()) if package in names}
    slots = shard_count - sum(split.values())
    whole = [name for name in names if name not in split]
    if shard_count < 1 or slots < 1 or len(whole) < slots:
        raise ValueError("package inventory must populate every shard")
    measured = [seconds for seconds in durations.values() if seconds > 0]
    fallback = statistics.median(measured) if measured else 1.0
    loads = [0.0] * slots
    groups = [[] for _ in loads]
    for name in sorted(whole, key=lambda item: (-durations.get(item, fallback), item)):
        target = min(range(slots), key=lambda index: (loads[index], len(groups[index]), index))
        groups[target].append(name)
        loads[target] += durations.get(name, fallback)
    layout = []
    for package, pieces in split.items():
        for piece in range(pieces):
            layout.append({"packages": [package], "split": (package, piece, pieces)})
    layout.extend({"packages": sorted(group), "split": None} for group in groups)
    return layout, durations, test_durations


def assignments(packages, history, shard_count=SHARD_COUNT, profile="linux"):
    layout, _, _ = _layout(packages, history, shard_count, profile)
    return [entry["packages"] for entry in layout]


def select(packages, history, shard, profile="linux"):
    if shard < 0 or shard >= SHARD_COUNT:
        raise ValueError(f"shard must be between 0 and {SHARD_COUNT - 1}")
    return assignments(packages, history, profile=profile)[shard]


def split_pieces(test_names, measured, package_seconds, pieces):
    """Place measured heavy tests into explicit pieces; the rest is the complement."""
    if pieces < 2:
        raise ValueError("a split package needs at least two pieces")
    known = {name: seconds for name, seconds in measured.items() if name in test_names}
    total = package_seconds if package_seconds else sum(known.values())
    target = total / pieces
    explicit = [[] for _ in range(pieces - 1)]
    loads = [0.0] * len(explicit)
    for name, seconds in sorted(known.items(), key=lambda item: (-item[1], item[0])):
        for index in range(len(explicit)):
            if loads[index] + seconds <= target:
                explicit[index].append(name)
                loads[index] += seconds
                break
    if any(not piece for piece in explicit):
        raise ValueError("measured history cannot populate every explicit split piece")
    chosen = {name for piece in explicit for name in piece}
    rest = [name for name in test_names if name not in chosen]
    if not rest:
        raise ValueError("split complement piece selected no discovered tests")
    return [sorted(piece) for piece in explicit] + [sorted(rest)]


def _anchored(names):
    return "^(" + "|".join(names) + ")$"


def shard_selection(test_inventory, package_inventory, history, shard, profile="linux"):
    """Return (qualified selected tests, go test filter arguments) for one shard."""
    if shard < 0 or shard >= SHARD_COUNT:
        raise ValueError(f"shard must be between 0 and {SHARD_COUNT - 1}")
    packages = inventory(package_inventory, "package")
    layout, durations, test_durations = _layout(packages, history, SHARD_COUNT, profile)
    entry = layout[shard]
    selected = select_tests(test_inventory, packages, entry["packages"])
    if entry["split"] is None:
        return selected, []
    package, piece, pieces = entry["split"]
    names = [target.partition("::")[2] for target in selected]
    for name in names:
        if not TEST_NAME.fullmatch(name):
            raise ValueError(f"split package test name is not a literal identifier: {name}")
    groups = split_pieces(set(names), test_durations.get(package, {}), durations.get(package), pieces)
    chosen = groups[piece]
    if piece < pieces - 1:
        arguments = ["-run", _anchored(chosen)]
    else:
        arguments = ["-skip", _anchored(sorted(name for group in groups[:-1] for name in group))]
    return sorted(f"{package}::{name}" for name in chosen), arguments


def select_tests(test_inventory, package_inventory, selected_packages):
    packages = set(inventory(package_inventory, "package"))
    selected = set(selected_packages)
    if not selected or not selected.issubset(packages):
        raise ValueError("selected packages must be a nonempty subset of discovery")
    tests = inventory(test_inventory, "test")
    selected_tests = []
    for target in tests:
        package, separator, name = target.partition("::")
        if not separator or not package or not name or package not in packages:
            raise ValueError(f"invalid or unassigned test target: {target}")
        if package in selected:
            selected_tests.append(target)
    if not selected_tests:
        raise ValueError("package assignment selected no discovered tests")
    return sorted(selected_tests)


USAGE = (
    "usage: go_remaining_shard_plan.py <durations.tsv> <shard 0-3> "
    "[--profile linux|windows] [--tests <test-inventory> | --go-args <test-inventory>]"
)


def main(argv):
    arguments = list(argv[1:])
    if len(arguments) < 2:
        raise SystemExit(USAGE)
    durations_path, raw_shard = arguments[:2]
    options = arguments[2:]
    profile = "linux"
    mode = None
    inventory_path = None
    while options:
        flag = options.pop(0)
        if not options:
            raise SystemExit(USAGE)
        value = options.pop(0)
        if flag == "--profile":
            profile = value
        elif flag in ("--tests", "--go-args") and mode is None:
            mode, inventory_path = flag, value
        else:
            raise SystemExit(USAGE)
    try:
        if not re.fullmatch(r"[0-9]+", raw_shard):
            raise ValueError(f"shard must be between 0 and {SHARD_COUNT - 1}")
        shard = int(raw_shard)
        with open(durations_path, encoding="utf-8") as history_file:
            history = history_file.readlines()
        packages = sys.stdin.buffer.read().decode("utf-8").splitlines()
        if mode is None:
            selected = select(packages, history, shard, profile)
        else:
            with open(inventory_path, encoding="utf-8") as tests_file:
                tests, filters = shard_selection(tests_file, packages, history, shard, profile)
            selected = tests if mode == "--tests" else filters
    except (OSError, ValueError) as error:
        raise SystemExit(str(error)) from error
    if selected:
        sys.stdout.buffer.write(("\n".join(selected) + "\n").encode("utf-8"))


if __name__ == "__main__":
    main(sys.argv)