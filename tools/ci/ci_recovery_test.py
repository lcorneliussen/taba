"""Offline synthetic Actions records check each cause and the delivery evidence."""
import contextlib
import copy
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock
from urllib.parse import parse_qs, urlsplit

sys.path.insert(0, str(Path(__file__).parent))
import ci_recovery as ci

REPO = "example/project"
BASE = f"repos/{REPO}"
SHA, LATER = "a" * 40, "b" * 40
VERSION = "1.2.3-rc.1.edge.20300102030405.g" + SHA[:12]
REFUSED = ("failure", "The job was not acquired by Runner of type hosted even after multiple attempts")
QUEUES = ("notice", "Due to capacity constraints, jobs targeting macOS arm64 runners may experience longer queue times.")
BY_USER = ("failure", "The run was canceled by @example-user.")
REPLACED = ("failure", "Canceling since a higher priority waiting request for 'example' exists")
TIMED_OUT = ("failure", "The job has exceeded the maximum execution time of 20m0s")
EXIT_ONE = ("failure", "Process completed with exit code 1.")


def job(name="test-macos", conclusion="cancelled", notes=(), steps=(), runner=0, status="completed"):
    return {"name": name, "status": status, "conclusion": conclusion, "labels": ["macos-latest"],
            "runner_id": runner, "notes": notes,
            "steps": [{"name": f"step {i}", "conclusion": c} for i, c in enumerate(steps, 1)]}


def refused(**changes):
    return job(**{"notes": (REFUSED, QUEUES), **changes})


def passed(name="test-macos"):
    return job(name, "success", steps=("success",), runner=7)


def attempt(*jobs, conclusion=None, status="completed"):
    good = all(j["conclusion"] in ("success", "skipped") for j in jobs)
    return {"jobs": [passed("lint"), *jobs], "status": status,
            "conclusion": None if status != "completed" else conclusion or ("success" if good else "failure")}


class Forge:
    """Answer the tool's GET paths from synthetic runs; an unknown path fails."""

    def __init__(self, *attempts, event="push", branch="main", path=".github/workflows/ci.yml"):
        self.attempts = attempts
        self.edge_runs, self.releases, self.artifacts, self.paths = [], [], {}, []
        self.runs = [self.run(100, len(attempts), attempts[-1]["status"], attempts[-1]["conclusion"],
                              event=event, branch=branch, path=path)]

    @staticmethod
    def run(ident, number=1, status="completed", conclusion="success", sha=SHA, event="push",
            branch="main", path=".github/workflows/ci.yml", source=1):
        return {"id": ident, "run_number": ident, "run_attempt": number, "status": status, "conclusion": conclusion,
                "head_sha": sha, "event": event, "head_branch": branch, "path": path, "name": "CI", "workflow_id": 5,
                "html_url": f"https://example.invalid/runs/{ident}", "created_at": "2030-01-02T03:04:05Z",
                "head_repository": {"id": source}}

    def publish(self, **changes):
        names = [f"taba_{VERSION}_{p}.tar.gz" for p in ci.EDGE_PLATFORMS] + ["checksums.txt", "edge.json"]
        self.releases.append({"tag_name": VERSION, "target_commitish": SHA, "draft": False,
                              "html_url": "https://example.invalid/release",
                              "assets": [{"name": n, "state": "uploaded"} for n in names], **changes})
        self.edge(201, "taba-edge-" + VERSION)
        return self

    def edge(self, ident, *artifacts, conclusion="success", status="completed", sha=LATER, event="workflow_run"):
        self.edge_runs.append(self.run(ident, 1, status, conclusion, sha, event, path=".github/workflows/edge.yml"))
        self.artifacts[ident] = artifacts

    def fetch(self, path):
        self.paths.append(path)
        url = urlsplit(path)
        query = {k: v[0] for k, v in parse_qs(url.query).items()}
        parts = url.path[len(BASE) + 1:].split("/")

        def pages(key, rows):
            return [{"total_count": len(rows), key: rows[:1]}, {"total_count": len(rows), key: rows[1:]}]

        def matching(rows):
            return [r for r in rows if query.get("head_sha", r["head_sha"]) == r["head_sha"]
                    and query.get("event", r["event"]) == r["event"]
                    and query.get("branch", r["head_branch"]) == r["head_branch"]]
        match parts:
            case ["actions", "runs", ident]:
                return [copy.deepcopy(next(r for r in self.runs + self.edge_runs if r["id"] == int(ident)))]
            case ["actions", "runs", "100", "attempts", number]:
                return [self.attempts[int(number) - 1]]
            case ["actions", "runs", "100", "attempts", number, "jobs"]:
                return pages("jobs", [dict(j, id=int(number) * 1000 + i, html_url="https://example.invalid/job")
                                      for i, j in enumerate(self.attempts[int(number) - 1]["jobs"])])
            case ["check-runs", ident, "annotations"]:
                notes = self.attempts[int(ident) // 1000 - 1]["jobs"][int(ident) % 1000]["notes"]
                return [[{"annotation_level": level, "message": text}] for level, text in notes] or [[]]
            case ["actions", "workflows", "5", "runs"]:
                return pages("workflow_runs", matching(self.runs))
            case ["actions", "workflows", "edge.yml", "runs"]:
                return pages("workflow_runs", self.edge_runs)
            case ["actions", "runs", ident, "artifacts"]:
                return pages("artifacts", [{"name": n} for n in self.artifacts[int(ident)]])
            case ["actions", "artifacts"]:
                return pages("artifacts", [{"name": n, "workflow_run": {"id": i}}
                                           for i, names in self.artifacts.items() for n in names if n == query["name"]])
            case ["releases"]:
                return [self.releases[:1], self.releases[1:]]
        raise AssertionError(f"unexpected request {path}")

    def inspect(self):
        with mock.patch.object(ci, "fetch", self.fetch):
            return ci.inspect(REPO, "100")


class CauseTest(unittest.TestCase):
    def cause(self, record):
        result = Forge(attempt(record)).inspect()
        self.assertEqual(result["attempts"][0]["affected_jobs"][0]["name"], record["name"])
        return result["attempts"][0]["affected_jobs"][0]["cause"], result["verdict"]

    def test_no_runner_and_no_steps_is_capacity(self):
        self.assertEqual(self.cause(refused()), ("capacity", "capacity"))
        self.assertEqual(self.cause(refused(conclusion="failure")), ("capacity", "capacity"))
        self.assertEqual(self.cause(refused(steps=("skipped",))), ("capacity", "capacity"))

    def test_either_signal_alone_is_not_capacity(self):
        for record in (job(), job(notes=(QUEUES,)), refused(steps=("success", "cancelled")), refused(runner=7),
                       job(notes=(("warning", REFUSED[1]),)),
                       job(notes=(("failure", REFUSED[1].replace("hosted", "self-hosted")),))):
            with self.subTest(record=record):
                self.assertEqual(self.cause(record), ("unknown", "unknown"))

    def test_failed_step_is_a_failure_whatever_the_annotations_say(self):
        for notes in ((EXIT_ONE,), (REFUSED,), (BY_USER,), (REPLACED,)):
            for conclusion in ("failure", "cancelled"):
                with self.subTest(notes=notes, conclusion=conclusion):
                    record = job(conclusion=conclusion, notes=notes, steps=("success", "failure", "skipped"), runner=7)
                    self.assertEqual(self.cause(record), ("failure", "failure"))

    def test_timeout_is_not_capacity(self):
        self.assertEqual(self.cause(job(notes=(TIMED_OUT,), steps=("success", "cancelled"), runner=7)),
                         ("timeout", "failure"))
        self.assertEqual(self.cause(job(conclusion="timed_out")), ("timeout", "failure"))

    def test_user_cancellation_while_waiting_with_capacity_notice_or_running(self):
        self.assertEqual(self.cause(job(notes=(BY_USER, QUEUES))), ("user_cancelled", "user_cancelled"))
        self.assertEqual(self.cause(job(notes=(BY_USER,), steps=("success", "cancelled"), runner=7)),
                         ("user_cancelled", "user_cancelled"))
        self.assertEqual(self.cause(refused(notes=(REFUSED, BY_USER))), ("user_cancelled", "user_cancelled"))

    def test_concurrency_cancellation_is_superseded(self):
        self.assertEqual(self.cause(job(notes=(REPLACED,))), ("superseded", "superseded"))

    def test_mixed_causes_never_become_capacity(self):
        failed = job("test", "failure", (EXIT_ONE,), ("failure",), 7)
        for other, expected in ((failed, "failure"), (job("test"), "unknown"),
                                (job("test", notes=(BY_USER,)), "user_cancelled"),
                                (job("test", notes=(REPLACED,)), "superseded")):
            with self.subTest(expected=expected):
                self.assertEqual(Forge(attempt(refused(), other)).inspect()["verdict"], expected)

    def test_failed_run_without_an_affected_job_is_unknown(self):
        self.assertEqual(Forge(attempt(conclusion="failure")).inspect()["verdict"], "unknown")


class RetryTest(unittest.TestCase):
    def test_reports_commit_run_attempt_and_job(self):
        result = Forge(attempt(refused()), attempt(refused())).inspect()
        self.assertEqual((result["sha"], result["run"], result["attempt"]), (SHA, 100, 2))
        self.assertEqual([(a["attempt"], a["affected_jobs"][0]["id"], a["affected_jobs"][0]["labels"])
                          for a in result["attempts"]], [(1, 1001, ["macos-latest"]), (2, 2001, ["macos-latest"])])

    def test_second_capacity_failure_stops_retries(self):
        self.assertEqual(Forge(attempt(refused()), attempt(refused())).inspect()["verdict"], "capacity_repeated")
        cancelled = attempt(job(notes=(BY_USER,)))
        self.assertEqual(Forge(attempt(refused()), cancelled, attempt(refused())).inspect()["verdict"],
                         "capacity_repeated")

    def test_active_retry_hides_the_earlier_capacity_failure(self):
        for status in ("queued", "in_progress", "waiting", "requested", "pending"):
            with self.subTest(status=status):
                retry = attempt(job(conclusion=None, status="queued"), status=status)
                result = Forge(attempt(refused()), retry).inspect()
                self.assertEqual(result["verdict"], "active")
                self.assertIn("hosted CI: active", result["pending"])

    def test_active_duplicate_run_for_the_commit(self):
        forge = Forge(attempt(refused()))
        forge.runs.append(forge.run(101, status="queued", conclusion=None))
        result = forge.inspect()
        self.assertEqual((result["verdict"], result["other_runs"][0]["id"]), ("duplicate_active", 101))

    def test_later_pull_request_head_supersedes(self):
        for state in (attempt(refused()), attempt(passed())):
            forge = Forge(state, event="pull_request", branch="topic/a&b")
            forge.runs += [forge.run(n, sha=LATER, event="pull_request", branch="topic/a&b") for n in (101, 102)]
            result = forge.inspect()
            self.assertEqual((result["verdict"], result["newer_run"]["id"]), ("superseded", 102))

    def test_unrelated_runs_do_not_supersede(self):
        forge = Forge(attempt(refused()), event="pull_request", branch="topic")
        forge.runs += [forge.run(99, sha=LATER, event="pull_request", branch="topic"),
                       forge.run(101, sha=LATER, event="pull_request", branch="topic", source=2),
                       forge.run(102, sha=LATER, event="pull_request", branch="other")]
        self.assertEqual(forge.inspect()["verdict"], "capacity")

    def test_later_main_commit_does_not_supersede(self):
        forge = Forge(attempt(refused()))
        forge.runs.append(forge.run(101, sha=LATER))
        self.assertEqual(forge.inspect()["verdict"], "capacity")

    def test_retry_started_during_the_check_is_an_error(self):
        forge = Forge(attempt(refused()))
        fetch, seen = forge.fetch, []

        def moving(path):
            pages = fetch(path)
            if path == f"{BASE}/actions/runs/100":
                seen.append(path)
                if len(seen) > 1:
                    pages[0].update(run_attempt=2, status="queued", conclusion=None)
            return pages
        with mock.patch.object(ci, "fetch", moving), self.assertRaises(ci.Changed):
            ci.inspect(REPO, "100")

    def test_incomplete_job_list_is_an_error(self):
        forge = Forge(attempt(refused()))
        fetch = forge.fetch
        with mock.patch.object(ci, "fetch", lambda path: fetch(path)[:1]), self.assertRaises(ci.Changed):
            ci.inspect(REPO, "100")


class DeliveryTest(unittest.TestCase):
    def test_recovered_commit_with_published_edge(self):
        result = Forge(attempt(refused()), attempt(refused()), attempt(passed())).publish().inspect()
        self.assertEqual((result["verdict"], result["pending"]), ("success", []))
        self.assertEqual((result["edge"]["state"], result["edge"]["assets"], result["edge"]["runs"][0]["id"]),
                         ("published", 6, 201))

    def test_green_ci_without_edge_stays_pending(self):
        result = Forge(attempt(passed())).inspect()
        self.assertEqual((result["pending"], result["action"]), (["Edge: missing"], ci.EDGE_ACTIONS["missing"]))

    def test_edge_runs_of_other_commits_do_not_count(self):
        forge = Forge(attempt(passed()))
        forge.edge(201, conclusion="skipped", sha=SHA)
        forge.edge(202, "taba-edge-" + VERSION.replace(SHA[:12], LATER[:12]), sha=SHA)
        forge.edge(203, conclusion=None, status="in_progress")
        edge = forge.inspect()["edge"]
        self.assertEqual((edge["state"], [r["id"] for r in edge["unattributed_runs"]],
                          [r["id"] for r in edge["skipped_runs"]]), ("missing", [203], [201]))

    def test_packaged_build_is_not_published(self):
        forge = Forge(attempt(passed()))
        forge.edge(201, "taba-edge-" + VERSION, conclusion=None, status="waiting")
        result = forge.inspect()
        self.assertEqual((result["pending"], result["edge"]["runs"][0]["id"]), (["Edge: packaged"], 201))

    def test_skipped_edge_runs_do_not_hide_a_later_build(self):
        forge = Forge(attempt(passed()))
        for ident in range(201, 201 + ci.EDGE_RUN_LIMIT + 2):
            forge.edge(ident, conclusion="skipped")
        self.assertEqual(forge.inspect()["edge"]["state"], "missing")
        forge.edge(300, "taba-edge-" + VERSION)
        self.assertEqual(forge.inspect()["edge"]["state"], "packaged")

    def test_build_beyond_the_run_limit_is_unknown_not_missing(self):
        forge = Forge(attempt(passed()))
        for ident in range(201, 201 + ci.EDGE_RUN_LIMIT):
            forge.edge(ident, "taba-edge-" + VERSION.replace(SHA[:12], LATER[:12]))
        forge.edge(300, "taba-edge-" + VERSION)
        result = forge.inspect()
        self.assertEqual((result["edge"]["state"], result["edge"]["unchecked_runs"]), ("unknown", 1))
        self.assertEqual((result["pending"], result["action"]), (["Edge: unknown"], ci.EDGE_ACTIONS["unknown"]))

    def test_defective_release_stays_pending(self):
        assets = [{"name": "checksums.txt", "state": "uploaded"}, {"name": "edge.json", "state": "starter"}]
        for changes, state in (({"draft": True}, "incomplete"), ({"assets": assets}, "incomplete"),
                               ({"target_commitish": LATER}, "wrong_commit")):
            with self.subTest(changes=changes):
                result = Forge(attempt(passed())).publish(**changes).inspect()
                self.assertEqual((result["pending"], result["action"]), ([f"Edge: {state}"], ci.EDGE_ACTIONS[state]))
        self.assertIn("edge.json", Forge(attempt(passed())).publish(assets=assets).inspect()["edge"]["missing_assets"])

    def test_failed_edge_run_stays_pending(self):
        forge = Forge(attempt(passed())).publish()
        forge.edge_runs[0]["conclusion"] = "failure"
        result = forge.inspect()
        self.assertEqual((result["pending"], result["action"]),
                         (["Edge: no successful run for the published build"], ci.EDGE_ACTIONS["published"]))

    def test_published_edge_does_not_hide_missing_ci(self):
        self.assertEqual(Forge(attempt(refused())).publish().inspect()["pending"], ["hosted CI: capacity"])
        skipped = Forge(attempt(job(conclusion="skipped"))).publish().inspect()
        self.assertEqual(skipped["pending"], ["skipped jobs: test-macos"])
        forge = Forge(attempt(passed())).publish()
        forge.runs.append(forge.run(101, conclusion="failure"))
        self.assertEqual(forge.inspect()["pending"], ["CI run 101 for the same commit: failure"])

    def test_edge_applies_only_to_ci_pushes_on_main(self):
        for changes in ({"event": "pull_request", "branch": "topic"}, {"branch": "topic"},
                        {"path": ".github/workflows/macos-full.yml"}):
            with self.subTest(changes=changes):
                forge = Forge(attempt(passed()), **changes)
                result = forge.inspect()
                self.assertEqual((result["edge"], result["pending"]), ({"state": "not_applicable"}, []))
                self.assertFalse([p for p in forge.paths if "edge" in p or "releases" in p])


class CommandTest(unittest.TestCase):
    def call(self, forge):
        output = io.StringIO()
        with mock.patch.object(ci, "fetch", forge.fetch), contextlib.redirect_stdout(output):
            return ci.main([REPO, "100"]), json.loads(output.getvalue())

    def test_exit_status(self):
        self.assertEqual(self.call(Forge(attempt(passed())).publish())[0], 0)
        self.assertEqual(self.call(Forge(attempt(refused())))[0], 1)
        broken = Forge(attempt(refused()))
        broken.attempts[0]["jobs"][1].pop("runner_id")
        status, result = self.call(broken)
        self.assertEqual((status, list(result)), (2, ["error"]))

    def test_output_omits_annotation_text_and_logins(self):
        output = json.dumps(self.call(Forge(attempt(job(notes=(BY_USER,)))))[1])
        self.assertNotIn("example-user", output)

    def test_every_verdict_has_an_action(self):
        for name in ("active", "superseded", "success", "duplicate_active", "failure", "unknown",
                     "user_cancelled", "capacity", "capacity_repeated"):
            self.assertTrue(ci.ACTIONS[name])

    def test_requests_are_get_only_and_failures_are_errors(self):
        with tempfile.TemporaryDirectory() as directory:
            gh, log = Path(directory) / "gh", Path(directory) / "log"
            gh.write_text(f"#!{sys.executable}\nimport json, sys\n"
                          f"open({str(log)!r}, 'a').write(json.dumps(sys.argv[1:]) + '\\n')\n"
                          "print('private detail', file=sys.stderr)\nsys.exit(1)\n")
            gh.chmod(0o755)
            result = subprocess.run([sys.executable, "-I", ci.__file__, REPO, "100"], capture_output=True, text=True,
                                    env=dict(os.environ, PATH=directory + os.pathsep + os.environ["PATH"]))
            calls = [json.loads(line) for line in log.read_text().splitlines()]
        self.assertEqual(result.returncode, 2)
        self.assertNotIn("private detail", result.stdout + result.stderr)
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][calls[0].index("--method") + 1], "GET")
        self.assertFalse({"--input", "-f", "-F", "--field", "--raw-field"} & set(calls[0]))

    def test_rejects_malformed_arguments(self):
        for argv in (["example", "1"], ["example/..", "1"], [REPO, "0"], [REPO, "1/rerun"], [REPO, "--apply"]):
            with self.subTest(argv=argv), contextlib.redirect_stderr(io.StringIO()), \
                    self.assertRaises(SystemExit) as stopped:
                ci.main(argv)
            self.assertEqual(stopped.exception.code, 2)


if __name__ == "__main__":
    unittest.main()
