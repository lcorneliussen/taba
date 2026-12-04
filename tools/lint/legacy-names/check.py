#!/usr/bin/env python3
"""Keep wtc naming from growing back while taba replaces it.

Every tracked file is scanned for the token ``wtc`` (any case, standing on its
own or joined by ``-``, ``_``, ``.`` or ``/``, so ``WTC_X``, ``wtc-cli``,
``internal/wtc`` and ``.wtc/`` all count). A file's count includes its path.

Three lists decide what may stay:

* ``baseline.tsv`` is debt: the count each file had when the check started.
  A file may never go above its baseline, and a file that is not listed may
  have none. The baseline only shrinks; when a file drops below it, the check
  fails until ``--update`` records the lower number, so an improvement can't
  be undone later without anyone noticing.
* ``allow.txt`` lists paths (fnmatch globs) whose mentions are wanted for good,
  each with a reason: release history, the conventions table, this tool.
* A line carrying ``taba:allow-wtc`` is a deliberate backwards-compatibility
  mention and is not counted. Give the reason on the same line.

The goal is an empty baseline: what remains is allow-listed or marked.

Usage: check.py [--root DIR] [--update]
"""

from __future__ import annotations

import argparse
import fnmatch
import re
import subprocess
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
TOKEN = re.compile(r"(?<![A-Za-z0-9])wtc(?![A-Za-z0-9])", re.IGNORECASE)
MARKER = "taba:allow-wtc"


def tracked_files(root: Path) -> list[str]:
    out = subprocess.run(
        ["git", "-C", str(root), "ls-files", "-z"],
        check=True, capture_output=True,
    ).stdout
    return sorted(p for p in out.decode().split("\0") if p)


def load_allow(path: Path) -> list[str]:
    globs = []
    if not path.exists():
        return globs
    for raw in path.read_text().splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        glob, _, reason = line.partition(" ")
        if not reason.strip():
            raise SystemExit(f"{path.name}: {glob} needs a reason after the path")
        globs.append(glob)
    return globs


def load_baseline(path: Path) -> dict[str, int]:
    base: dict[str, int] = {}
    if not path.exists():
        return base
    for raw in path.read_text().splitlines():
        if not raw.strip() or raw.startswith("#"):
            continue
        count, _, name = raw.partition("\t")
        base[name] = int(count)
    return base


def count(root: Path, rel: str) -> int:
    n = len(TOKEN.findall(rel))
    p = root / rel
    if p.is_symlink() or not p.is_file():
        return n
    data = p.read_bytes()
    if b"\0" in data[:8192]:
        return n
    for line in data.decode("utf-8", "replace").splitlines():
        if MARKER in line:
            continue
        n += len(TOKEN.findall(line))
    return n


def scan(root: Path, allow: list[str]) -> dict[str, int]:
    counts = {}
    for rel in tracked_files(root):
        if any(fnmatch.fnmatchcase(rel, g) for g in allow):
            continue
        n = count(root, rel)
        if n:
            counts[rel] = n
    return counts


def write_baseline(path: Path, counts: dict[str, int]) -> None:
    lines = [
        "# wtc naming debt: <count><TAB><path>. Only ever shrinks; see check.py.",
        *(f"{n}\t{rel}" for rel, n in sorted(counts.items())),
    ]
    path.write_text("\n".join(lines) + "\n")


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--root", type=Path, default=None, help="repository root (default: git toplevel)")
    ap.add_argument("--dir", type=Path, default=HERE, help="directory holding baseline.tsv and allow.txt")
    ap.add_argument("--update", action="store_true", help="lower the baseline to the current counts")
    ap.add_argument("--init", action="store_true", help="write the baseline from scratch (first adoption only)")
    args = ap.parse_args(argv)

    root = args.root or Path(subprocess.run(
        ["git", "rev-parse", "--show-toplevel"], check=True, capture_output=True, text=True,
    ).stdout.strip())
    baseline_path = args.dir / "baseline.tsv"
    counts = scan(root, load_allow(args.dir / "allow.txt"))
    base = load_baseline(baseline_path)

    if args.init:
        write_baseline(baseline_path, counts)
        print(f"legacy-names: baseline written: {sum(counts.values())} in {len(counts)} files")
        return 0

    grown = {r: (base.get(r, 0), n) for r, n in counts.items() if n > base.get(r, 0)}
    shrunk = {r: (b, counts.get(r, 0)) for r, b in base.items() if counts.get(r, 0) < b}

    if args.update:
        if grown:
            for r, (b, n) in sorted(grown.items()):
                print(f"{r}: {b} -> {n}", file=sys.stderr)
            print("legacy-names: --update only lowers the baseline; remove the new mentions, "
                  f"mark a deliberate compat line with `{MARKER}`, or raise baseline.tsv by hand "
                  "so the reviewer sees it", file=sys.stderr)
            return 1
        write_baseline(baseline_path, counts)
        print(f"legacy-names: baseline lowered: {sum(base.values())} -> {sum(counts.values())}")
        return 0

    rc = 0
    if grown:
        rc = 1
        print("legacy-names: new wtc naming. Use the taba name; for a deliberate backwards-compatibility "
              f"mention add `{MARKER}: <reason>` on that line. A renamed or moved file keeps its "
              "debt: rename its line in baseline.tsv.", file=sys.stderr)
        for r, (b, n) in sorted(grown.items()):
            print(f"  {r}: {n} (allowed {b})", file=sys.stderr)
    if shrunk:
        rc = 1
        print("legacy-names: fewer wtc mentions than the baseline. Lock it in with "
              "`tools/lint/legacy-names/check.py --update`:", file=sys.stderr)
        for r, (b, n) in sorted(shrunk.items()):
            print(f"  {r}: {n} (baseline {b})", file=sys.stderr)
    if rc == 0:
        print(f"legacy-names: ok, {sum(counts.values())} left in {len(counts)} files")
    return rc


if __name__ == "__main__":
    sys.exit(main())
