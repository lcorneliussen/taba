"""Synthetic subprocess fixtures verify CI failure propagation and trace privacy."""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("test-timings.py")
spec = importlib.util.spec_from_file_location("timings", SCRIPT)
timings = importlib.util.module_from_spec(spec)
spec.loader.exec_module(timings)


class TimingsTest(unittest.TestCase):
    def run_fixture(self, status, output):
        with tempfile.TemporaryDirectory() as directory:
            go = Path(directory) / "go"
            go.write_text(f"#!{sys.executable}\nimport sys\nprint({output!r})\nsys.exit({status})\n")
            go.chmod(0o755)
            return subprocess.run([sys.executable, str(SCRIPT), "./..."],
                                  env=dict(os.environ, PATH=directory + os.pathsep + os.environ["PATH"]),
                                  capture_output=True, text=True)

    def test_preserves_failed_suite_and_diagnostic(self):
        result = self.run_fixture(7, json.dumps({"Action": "output", "Output": "failure detail\n"}))
        self.assertEqual(result.returncode, 7)
        self.assertIn("failure detail", result.stdout)
        self.assertIn("Go test wall time", result.stdout)

    def test_preserves_build_failure_diagnostic(self):
        result = self.run_fixture(1, json.dumps({"Action": "build-output", "Output": "compile error\n"}))
        self.assertEqual(result.returncode, 1)
        self.assertIn("compile error", result.stdout)

    def test_valid_success(self):
        result = self.run_fixture(0, json.dumps({"Action": "pass", "Package": "example/test", "Elapsed": 1.25}))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("1.250  example/test", result.stdout)

    def test_malformed_output_fails_closed(self):
        result = self.run_fixture(0, "{truncated")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("{truncated", result.stdout)

    def test_git_children_are_not_double_counted_or_disclosed(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "trace"
            events = [
                {"event": "cmd_name", "sid": "root", "name": "fetch", "argv": ["sensitive-argument"]},
                {"event": "cmd_name", "sid": "root/child", "name": "upload-pack"},
                {"event": "exit", "sid": "root/child", "t_abs": 1},
                {"event": "exit", "sid": "root", "t_abs": 2},
            ]
            path.write_text("\n".join(map(json.dumps, events)) + "\n")
            self.assertEqual(dict(timings.git_timings(path)), {"fetch": [1, 2.0]})

    def test_listed_tests_keep_only_top_level_names(self):
        output = "TestA\nFuzzB\nExampleC\nBenchmarkD\nok  \texample/pkg\t0.1s\nTestE\n"
        self.assertEqual(timings.listed_tests(output), ["TestA", "FuzzB", "ExampleC", "TestE"])

    def test_shards_partition_every_test_once(self):
        names = [f"TestCase{i}" for i in range(200)]
        for count in (1, 2, 3, 5):
            shards = [[n for n in names if timings.shard_of(n, count) == i] for i in range(count)]
            self.assertEqual(sorted(sum(shards, [])), sorted(names))
            self.assertTrue(all(shards), f"empty shard among {count}")

    def test_adding_a_test_moves_no_other(self):
        before = [f"TestCase{i}" for i in range(20)]
        after = ["TestAdded", *before, "TestZAdded"]
        selected = {}
        for label, names in (("before", before), ("after", after)):
            listing = "\n".join(names) + "\nok  \texample/pkg\t0.1s\n"
            for index in (1, 2, 3):
                result, calls = self.run_shard_fixture(listing, 0, f"{index}/3", "./pkg")
                self.assertEqual(result.returncode, 0, result.stderr)
                run = calls[-1]
                mine = run[run.index("-run") + 1].removeprefix("^(").removesuffix(")$").split("|") if "-run" in run else []
                for name in mine:
                    selected.setdefault(label, {})[name] = index
        self.assertEqual({name: selected["after"][name] for name in before}, selected["before"])

    def test_parse_shard_rejects_out_of_range(self):
        self.assertEqual(timings.parse_shard("2/3"), (2, 3))
        for value in ("0/3", "4/3", "1/0", "x/2", "2"):
            with self.assertRaises(ValueError):
                timings.parse_shard(value)

    def run_shard_fixture(self, listing, list_status, shard, *args):
        with tempfile.TemporaryDirectory() as directory:
            calls = Path(directory) / "calls"
            go = Path(directory) / "go"
            go.write_text(f"""#!{sys.executable}
import json, sys
with open({str(calls)!r}, "a") as f: f.write(json.dumps(sys.argv[1:]) + "\\n")
if "-list" in sys.argv:
    print({listing!r}, end="")
    sys.exit({list_status})
print(json.dumps({{"Action": "pass", "Package": "example/pkg", "Elapsed": 0.5}}))
""")
            go.chmod(0o755)
            result = subprocess.run([sys.executable, str(SCRIPT), "--shard", shard, *args],
                                    env=dict(os.environ, PATH=directory + os.pathsep + os.environ["PATH"]),
                                    capture_output=True, text=True)
            recorded = [json.loads(line) for line in calls.read_text().splitlines()] if calls.exists() else []
            return result, recorded

    def test_shard_runs_its_tests_in_one_package(self):
        names = [f"TestCase{i}" for i in range(20)]
        listing = "\n".join(names) + "\nok  \texample/pkg\t0.1s\n"
        selected = set()
        for index in (1, 2):
            result, calls = self.run_shard_fixture(listing, 0, f"{index}/2", "-count=1", "./pkg")
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(calls[0], ["test", "-list", ".", "./pkg"])
            run = calls[1]
            self.assertEqual(run[:3], ["test", "-json", "-count=1"])
            self.assertEqual(run[-1], "./pkg")
            pattern = run[run.index("-run") + 1]
            mine = set(pattern.removeprefix("^(").removesuffix(")$").split("|"))
            self.assertFalse(mine & selected)
            selected |= mine
        self.assertEqual(selected, set(names))

    def test_shard_fails_closed_on_listing_failure(self):
        result, calls = self.run_shard_fixture("compile error\n", 1, "1/2", "./pkg")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("compile error", result.stdout)
        self.assertEqual(len(calls), 1)

    def test_shard_rejects_patterns_and_run(self):
        for args in (["./..."], ["-run", "TestX", "./pkg"], ["-count=1"]):
            result, calls = self.run_shard_fixture("TestA\n", 0, "1/2", *args)
            self.assertEqual(result.returncode, 2, args)
            self.assertEqual(calls, [])

    def run_shards_fixture(self, count, failing=""):
        packages = {"example/a": [f"TestA{i}" for i in range(12)], "example/b": ["TestB"], "example/empty": []}
        with tempfile.TemporaryDirectory() as directory:
            calls = Path(directory) / "calls"
            go = Path(directory) / "go"
            go.write_text(f"""#!{sys.executable}
import json, re, sys
packages = {packages!r}
args = sys.argv[1:]
with open({str(calls)!r}, "a") as f: f.write(json.dumps(args) + "\\n")
if args[0] == "list":
    print("\\n".join(packages))
elif "-list" in args:
    print("\\n".join(packages[args[-1]] + ["ok  \\t" + args[-1] + "\\t0.1s"]))
else:
    pattern = re.compile(args[args.index("-run") + 1])
    failed = False
    for name in packages[args[-1]]:
        if pattern.match(name):
            action = "fail" if name == {failing!r} else "pass"
            failed = failed or action == "fail"
            print(json.dumps({{"Action": action, "Package": args[-1], "Test": name, "Elapsed": 0.1}}))
    print(json.dumps({{"Action": "fail" if failed else "pass", "Package": args[-1], "Elapsed": 0.2}}))
    sys.exit(1 if failed else 0)
""")
            go.chmod(0o755)
            result = subprocess.run([sys.executable, str(SCRIPT), "--shards", str(count), "-short", "./..."],
                                    env=dict(os.environ, PATH=directory + os.pathsep + os.environ["PATH"]),
                                    capture_output=True, text=True)
            return result, [json.loads(line) for line in calls.read_text().splitlines()]

    def test_shards_run_every_test_of_every_package_once(self):
        result, calls = self.run_shards_fixture(3)
        self.assertEqual(result.returncode, 0, result.stderr)
        runs = [call for call in calls if call[:2] == ["test", "-json"]]
        selected = {}
        for run in runs:
            self.assertEqual(run[2], "-short")
            names = run[run.index("-run") + 1].removeprefix("^(").removesuffix(")$").split("|")
            for name in names:
                selected.setdefault(run[-1], []).append(name)
        self.assertEqual(sorted(selected["example/a"]), sorted(f"TestA{i}" for i in range(12)))
        self.assertEqual(selected["example/b"], ["TestB"])
        self.assertNotIn("example/empty", selected)

    def test_a_run_that_cannot_report_fails_the_run(self):
        result = self.run_fixture(0, json.dumps(["not", "an", "event"]))
        self.assertNotEqual(result.returncode, 0)

    def test_a_run_that_cannot_start_fails_the_run(self):
        with tempfile.TemporaryDirectory() as empty:
            result = subprocess.run([sys.executable, str(SCRIPT), "./..."],
                                    env=dict(os.environ, PATH=empty), capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("FileNotFoundError", result.stdout)

    def test_a_failed_shard_fails_the_run(self):
        result, _ = self.run_shards_fixture(3, failing="TestA5")
        self.assertEqual(result.returncode, 1)


if __name__ == "__main__":
    unittest.main()
