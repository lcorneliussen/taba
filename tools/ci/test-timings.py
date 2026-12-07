#!/usr/bin/env python3
"""Run the Go suite with live output and bounded test/Git timing summaries.

Arguments are forwarded to `go test`. An optional first `--git-trace` argument
collects temporary Git traces and prints only aggregate command names, counts
and elapsed seconds, never argv or paths.

`--shard I/N` (before the go test arguments) runs shard I of N of one
package's top-level tests: `go test -list` names them, each name hashes to
one shard, and the shard runs its names with `-run`. Every listed test is in
exactly one shard, a test keeps its shard when others are added, and each
shard runs in its own process, so tests that change the environment or the
working directory stay isolated. The last argument must be the one package.
"""
import collections
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import time
import zlib


def git_timings(path):
    commands = {}
    totals = collections.defaultdict(lambda: [0, 0.0])
    if not path.exists():
        return totals
    with path.open() as stream:
        for line in stream:
            event = json.loads(line)
            sid = event.get("sid", "")
            # Child commands are included in their parent's elapsed time.
            if "/" in sid:
                continue
            if event.get("event") == "cmd_name":
                commands[sid] = event["name"]
            elif event.get("event") == "exit":
                command = commands.pop(sid, "unknown")
                totals[command][0] += 1
                totals[command][1] += event.get("t_abs", 0)
    return totals


def report(timings, git, wall):
    print(f"\nGo test wall time: {wall:.3f}s")
    for label, rows in timings.items():
        print(f"\nSlowest {label} (elapsed seconds; overlapping rows are not additive):")
        for elapsed, name in sorted(rows, reverse=True)[:20]:
            print(f"{elapsed:9.3f}  {name}")
    if git is not None:
        print("\nGit root commands (count, aggregate elapsed seconds; nested commands excluded):")
        for command, (count, elapsed) in sorted(git.items(), key=lambda row: row[1][1], reverse=True):
            print(f"{count:6d} {elapsed:9.3f}  {command}")


def shard_of(name, count):
    """Return the zero-based shard of a top-level test name."""
    return zlib.crc32(name.encode()) % count


def parse_shard(value):
    index, _, count = value.partition("/")
    index, count = int(index), int(count)
    if count < 1 or not 1 <= index <= count:
        raise ValueError(f"invalid shard {value!r}: want I/N with 1 <= I <= N")
    return index, count


def listed_tests(output):
    """Top-level test names from `go test -list` output for one package."""
    return [line for line in output.splitlines()
            if line.startswith(("Test", "Fuzz", "Example")) and line.isidentifier()]


def package_tests(package):
    """List one package's top-level tests; a failed listing raises."""
    listing = subprocess.run(["go", "test", "-list", ".", package],
                             stdout=subprocess.PIPE, text=True)
    if listing.returncode != 0:
        print(listing.stdout, end="", flush=True)
        raise RuntimeError(f"go test -list failed with status {listing.returncode}")
    return listed_tests(listing.stdout)


def run_only(flags, package, names):
    return [*flags, "-run", "^(" + "|".join(sorted(names)) + ")$", package]


def shard_args(args, index, count):
    """Narrow go test args to one shard; None when the shard has no tests."""
    if not args or args[-1].startswith("-") or args[-1].endswith("..."):
        raise ValueError("--shard needs exactly one package as the last argument")
    if any(arg == "-run" or arg.startswith("-run=") for arg in args):
        raise ValueError("--shard chooses -run itself")
    names = package_tests(args[-1])
    if not names:
        raise RuntimeError(f"go test -list found no tests in {args[-1]}")
    mine = [name for name in names if shard_of(name, count) == index - 1]
    print(f"Shard {index}/{count}: {len(mine)} of {len(names)} top-level tests in {args[-1]}", flush=True)
    return run_only(args[:-1], args[-1], mine) if mine else None


# go test flags that take their value as the next argument.
VALUE_FLAGS = {"-timeout", "-count", "-p", "-parallel", "-tags", "-cpu", "-shuffle",
               "-coverprofile", "-covermode", "-coverpkg", "-exec", "-o", "-vet"}


def split_patterns(args):
    """Separate go test flags from package patterns."""
    flags, patterns, value = [], [], False
    for arg in args:
        if value:
            flags.append(arg)
            value = False
        elif arg.startswith("-"):
            flags.append(arg)
            value = arg in VALUE_FLAGS
        else:
            patterns.append(arg)
    return flags, patterns


def all_shard_args(args, count):
    """Split every package's tests into count shards, one go test run each."""
    flags, patterns = split_patterns(args)
    if any(flag in ("-run", "-skip") or flag.startswith(("-run=", "-skip=")) for flag in flags):
        raise ValueError("--shards chooses -run itself")
    listing = subprocess.run(["go", "list", *(patterns or ["."])], stdout=subprocess.PIPE, text=True)
    if listing.returncode != 0:
        raise RuntimeError(f"go list failed with status {listing.returncode}")
    runs = []
    for package in listing.stdout.split():
        names = package_tests(package)
        for index in range(count):
            mine = [name for name in names if shard_of(name, count) == index]
            if mine:
                runs.append(run_only(flags, package, mine))
    return runs


def run_all(runs, env, buffered):
    """Run go test -json for each argument list, at most one per CPU at once.

    Unbuffered output streams as it comes; buffered output prints each run's
    output whole when it ends, so concurrent runs do not interleave."""
    timings = {"packages": [], "tests": [], "subtests": []}
    lock = threading.Lock()
    results = []
    slots = threading.BoundedSemaphore(max(1, os.cpu_count() or 1))

    def one(args):
        # A run that raises counts as failed: the gate never fails open.
        try:
            run(args)
        except Exception as error:
            with lock:
                print(f"go test {' '.join(args)}: {error!r}", flush=True)
                results.append((1, True))

    def run(args):
        with slots:
            malformed, lines = False, []
            emit = lines.append if buffered else (lambda text: print(text, end="", flush=True))
            with subprocess.Popen(["go", "test", "-json", *args], env=env,
                                  stdout=subprocess.PIPE, text=True) as process:
                for line in process.stdout:
                    try:
                        event = json.loads(line)
                        if not isinstance(event, dict):
                            raise ValueError("not a test event")
                    except ValueError:
                        # Never turn malformed/truncated test output into success.
                        malformed = True
                        emit(line)
                        continue
                    if "Output" in event:
                        emit(event.get("Output", ""))
                    if event.get("Action") in ("pass", "fail", "skip") and "Elapsed" in event:
                        package = event.get("Package", "")
                        test = event.get("Test")
                        category = "packages" if test is None else "subtests" if "/" in test else "tests"
                        name = package if test is None else f"{package}.{test}"
                        with lock:
                            timings[category].append((event["Elapsed"], name))
                status = process.wait()
            with lock:
                if buffered:
                    print("".join(lines), end="", flush=True)
                results.append((status, malformed))

    threads = [threading.Thread(target=one, args=(args,)) for args in runs]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    status = next((status for status, _ in results if status != 0), 0)
    # Every run must report; a missing result is a failure, not a pass.
    malformed = len(results) != len(runs) or any(bad for _, bad in results)
    return timings, status, malformed


def main(args):
    trace_git = bool(args and args[0] == "--git-trace")
    if trace_git:
        args = args[1:]
    runs, buffered = [args], False
    try:
        if args and args[0] in ("--shard", "--shards"):
            if len(args) < 2:
                print(f"{args[0]} needs a value", file=sys.stderr)
                return 2
            if args[0] == "--shard":
                selected = shard_args(args[2:], *parse_shard(args[1]))
                runs = [selected] if selected is not None else []
            else:
                count = int(args[1])
                if count < 1:
                    raise ValueError("--shards needs a positive count")
                runs, buffered = all_shard_args(args[2:], count), True
    except (ValueError, RuntimeError) as error:
        print(error, file=sys.stderr)
        return 2
    started = time.monotonic()
    with tempfile.TemporaryDirectory(prefix="go-test-timings-") as directory:
        trace = Path(directory) / "git.jsonl"
        env = dict(os.environ)
        if trace_git:
            env["GIT_TRACE2_EVENT"] = str(trace)
        timings, status, malformed = run_all(runs, env, buffered)
        report(timings, git_timings(trace) if trace_git else None, time.monotonic() - started)
    return status if status > 0 else 128 - status if status < 0 else int(malformed)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
