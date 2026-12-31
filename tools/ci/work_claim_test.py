import contextlib
import io
import itertools
import json
import os
import subprocess
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest.mock import patch

import work_claim as claim


REPO = "example/tools"
BASE = "repos/" + REPO
ITEM = BASE + "/issues/42"
BOT = {"id": 41898282, "login": "github-actions[bot]"}


class WorkClaimTest(unittest.TestCase):
    def setUp(self):
        self.issue = dict(number=42, state="open", labels=[{"name": "other"}], assignees=[],
                          repository_url="https://api.github.com/" + BASE)
        self.comments = []
        self.writes = []
        self.failure = None
        self.lost = False
        self.next_run = 50
        self.stub = patch.object(claim, "api", side_effect=self.github)
        self.stub.start()
        self.addCleanup(self.stub.stop)

    def github(self, path, body=None, method="POST", pages=False):
        if path == self.failure:
            raise RuntimeError("interrupted")
        if body is None:
            if path == "user":
                return {"id": 7}
            if path == ITEM:
                return dict(self.issue, comments=len(self.comments))
            if path == ITEM + "/comments?per_page=100":
                self.assertTrue(pages)
                return self.comments
            if path == BASE + "/labels/" + claim.PROGRESS:
                return {"name": claim.PROGRESS}
            if path == BASE:
                return {"default_branch": "trunk"}
            if path == BASE + f"/actions/runs/{self.next_run - 1}":
                return dict(status="completed", conclusion="success")
        self.writes.append((path, method, body))
        if path == BASE + "/actions/workflows/work-claim.yml/dispatches":
            self.assertEqual(body["ref"], "trunk")
            run = self.next_run
            self.next_run += 1
            self.execute(body["inputs"], str(run))
            return {"workflow_run_id": run}
        if path == ITEM + "/comments" and method == "POST":
            if not self.lost:
                self.comments.append(dict(user=BOT, id=60, **body))
        elif path == BASE + "/issues/comments/60" and method == "PATCH":
            self.comments[-1].update(body)
        elif path == ITEM + "/labels" and method == "POST":
            self.assertEqual(body, {"labels": [claim.PROGRESS]})
            self.issue["labels"].append({"name": claim.PROGRESS})
        else:
            self.fail(f"unexpected call to {path}")

    def command(self, *args):
        return claim.client([REPO, "42", *args])

    def execute(self, inputs, run, actor="7"):
        return claim.update(REPO, inputs, actor, run)

    def start(self):
        return self.execute(self.command("claim")["inputs"], "10")

    def test_bad_lease_arguments_are_not_ownership_conflicts(self):
        requests = [
            ("claim", "10", "without --lease"), ("edit", "10", "without --lease"),
            ("renew", "0", "existing lease ID"), ("release", "0", "existing lease ID"),
            ("take-over", "0", "expired lease ID"),
        ]
        for operation, lease, hint in requests:
            args = [] if lease == "0" else ["--lease", lease]
            with self.subTest(operation=operation):
                with self.assertRaisesRegex(claim.Conflict, hint):
                    self.command(operation, *args, "--apply")
                workflow_hint = "Enter 0 in the workflow lease field" if lease != "0" else "workflow lease field"
                with self.assertRaisesRegex(claim.Conflict, workflow_hint):
                    self.execute(dict(item="42", operation=operation, lease=lease, revision="0"), "20")
        self.assertEqual(self.writes, [])

    def test_lease_can_expire_during_account_lookup(self):
        old = self.execute(self.command("edit")["inputs"], "10")
        expiry = datetime.strptime(old["expires"], claim.STAMP).replace(tzinfo=timezone.utc)
        writes = list(self.writes)
        with patch.object(claim, "now") as clock:
            def slow_lookup(path, *args, **kwargs):
                if path == "user":
                    clock.return_value = expiry
                return self.github(path, *args, **kwargs)
            for operation in ("status", "renew"):
                clock.return_value = expiry - timedelta(seconds=1)
                with patch.object(claim, "api", side_effect=slow_lookup), self.assertRaisesRegex(claim.Conflict, "Expired"):
                    self.command(operation, "--lease", "10")
        self.assertEqual(self.writes, writes)

    def test_clients_see_same_snapshot_only_one_wins(self):
        first = self.command("claim")["inputs"]
        second = self.command("claim")["inputs"]
        self.assertEqual(self.writes, [])
        self.assertEqual(self.execute(second, "11")["lease"], "11")
        with self.assertRaisesRegex(claim.Conflict, "out of date"):
            self.execute(first, "10")
        with self.assertRaisesRegex(claim.Conflict, "Already claimed"):
            self.command("claim", "--checked-owner")
        self.assertEqual(len(self.writes), 2)
        self.assertEqual([x["name"] for x in self.issue["labels"]], ["other", claim.PROGRESS])

    def test_delayed_release_cannot_undo_renewal_or_new_claim(self):
        self.start()
        release = self.command("release", "--lease", "10")["inputs"]
        renew = self.command("renew", "--lease", "10")["inputs"]
        self.assertEqual(self.execute(renew, "12")["lease"], "10")
        with self.assertRaises(claim.Conflict):
            self.execute(release, "13")
        release = self.command("release", "--lease", "10")["inputs"]
        self.assertEqual(self.execute(release, "14")["state"], "released")
        new = self.command("claim", "--checked-owner")["inputs"]
        self.execute(new, "15")
        with self.assertRaises(claim.Conflict):
            self.execute(release, "16")
        with self.assertRaises(claim.Conflict):
            self.command("release", "--lease", "10")
        self.assertEqual(len(self.comments), 1)
        self.assertEqual(self.command("--lease", "15")["state"], "claimed")

    def test_wrong_actor_or_lease_cannot_write(self):
        self.start()
        for op in ("renew", "release"):
            with self.assertRaises(claim.Conflict):
                self.command(op, "--lease", "91")
            inputs = self.command(op, "--lease", "10")["inputs"]
            with self.assertRaises(claim.Conflict):
                self.execute(inputs, "21", actor="9")
        with self.assertRaises(claim.Conflict):
            self.command("take-over", "--lease", "10", "--checked-owner")
        self.assertEqual(len(self.writes), 2)

    def test_expiry_requires_explicit_handoff(self):
        old = self.start()
        expiry = datetime.strptime(old["expires"], claim.STAMP).replace(tzinfo=timezone.utc)
        with patch.object(claim, "now", return_value=expiry):
            self.assertEqual(self.command()["state"], "expired")
            for args in (("claim",), ("--lease", "10"), ("renew", "--lease", "10"),
                         ("take-over", "--lease", "10")):
                with self.assertRaises(claim.Conflict):
                    self.command(*args)
            takeover = self.command("take-over", "--lease", "10", "--checked-owner")["inputs"]
        self.comments[0]["body"] = self.comments[0]["body"].replace(old["expires"], "2001-01-01T00:00:00Z")
        self.assertEqual(self.execute(takeover, "21", actor="9")["lease"], "21")
        self.assertEqual(len(self.comments), 1)
        with self.assertRaises(claim.Conflict):
            self.command("renew", "--lease", "10")

    def test_pull_request_requires_owner_check_and_never_touches_labels(self):
        self.issue["pull_request"] = {}
        with self.assertRaisesRegex(claim.Conflict, "no other writer is active.*--checked-owner"):
            self.command("claim")
        request = self.command("claim", "--checked-owner")["inputs"]
        with self.assertRaisesRegex(claim.Conflict, "confirmation checkbox in the workflow form"):
            self.execute(dict(request, checked_owner="false"), "11")
        self.execute(request, "12")
        self.issue["state"] = "closed"
        with self.assertRaises(claim.Conflict):
            self.command("renew", "--lease", "12")
        self.execute(self.command("release", "--lease", "12")["inputs"], "13")
        self.assertEqual(self.issue["labels"], [{"name": "other"}])
        self.assertEqual(len(self.writes), 2)
        with self.assertRaises(claim.Conflict):
            self.command("claim", "--checked-owner")

    def test_issue_and_pull_request_lifecycle_edits_one_record(self):
        create = (ITEM + "/comments", "POST")
        edit = (BASE + "/issues/comments/60", "PATCH")
        label = (ITEM + "/labels", "POST")
        for kind, expected in (("issue", [create, label, edit, edit]), ("pr", [create, edit, edit])):
            self.comments.clear()
            self.writes.clear()
            self.issue["labels"] = [{"name": "other"}]
            if kind == "pr":
                self.issue["pull_request"] = {}
            with self.subTest(kind=kind):
                for run, operation, args, state in (("10", "claim", ["--checked-owner"], "claimed"),
                                                    ("11", "renew", ["--lease", "10"], "claimed"),
                                                    ("12", "release", ["--lease", "10"], "released")):
                    result = self.execute(self.command(operation, *args)["inputs"], run)
                    self.assertEqual((result["kind"], result["lease"], result["revision"], result["state"], result["comment"]),
                                     (kind, "10", run, state, "60"))
                self.assertEqual([(path, method) for path, method, _ in self.writes], expected)
                self.assertEqual(len(self.comments), 1)

    def test_edit_reservation_excludes_other_writers_without_starting_work(self):
        self.execute(self.command("edit")["inputs"], "10")
        self.assertEqual(self.command("--lease", "10")["purpose"], "edit")
        for operation in ("edit", "claim"):
            with self.assertRaises(claim.Conflict):
                self.command(operation)
        for run, op in (("11", "renew"), ("12", "release")):
            self.execute(self.command(op, "--lease", "10")["inputs"], run)
        self.assertEqual(self.issue["labels"], [{"name": "other"}])
        self.assertEqual(len(self.comments), 1)
        self.assertTrue(self.comments[0]["body"].startswith("Edit:"))
        self.assertTrue(self.execute(self.command("claim")["inputs"], "13")["progress"])
        self.assertEqual(len(self.comments), 1)

    def test_exact_lifetimes_and_renewal(self):
        start = datetime(2026, 12, 31, 23, 55, tzinfo=timezone.utc)
        for op, minutes in (("claim", 240), ("edit", 15)):
            self.comments.clear()
            self.issue["labels"].clear()
            with self.subTest(op=op), patch.object(claim, "now", return_value=start) as clock:
                first = self.execute(self.command(op)["inputs"], "10")
                expiry = start + timedelta(minutes=minutes)
                self.assertEqual(first["expires"], expiry.strftime(claim.STAMP))
                clock.return_value += timedelta(minutes=6)
                renewed = self.execute(self.command("renew", "--lease", "10")["inputs"], "11")
                self.assertEqual(renewed["expires"], (expiry + timedelta(minutes=6)).strftime(claim.STAMP))

    def test_existing_assignment_or_progress_requires_owner_check(self):
        with self.subTest("assigned"):
            self.issue["assignees"] = [{"id": 8}]
            with self.assertRaises(claim.Conflict):
                self.command("claim")
        with self.subTest("in progress"):
            self.issue["assignees"] = []
            self.issue["labels"].append({"name": claim.PROGRESS})
            with self.assertRaises(claim.Conflict):
                self.command("edit")

    def test_manual_claim_and_extra_bot_records_block_writes(self):
        manual = dict(id=45, user={"id": 7}, body="Claim: writer. State: claimed.", author_association="OWNER")
        self.comments.append(manual)
        with self.assertRaisesRegex(claim.Conflict, "Manual.*#issuecomment-45"):
            self.command("claim")
        manual["body"] = "Work claim (advisory): writer. State: in review."
        with self.assertRaisesRegex(claim.Conflict, "State: released"):
            self.command("claim")
        manual["body"] = "Claim: writer. State: released. Expires: 2001-01-01T00:00:00Z"
        self.start()
        self.comments.append(dict(self.comments[-1]))
        with self.assertRaisesRegex(claim.Conflict, "Multiple"):
            self.command("renew", "--lease", "10")
        self.comments[-1]["body"] = claim.MARKER + "v2 -->"
        with self.assertRaisesRegex(claim.Conflict, "Unrecognized"):
            self.command("claim")

    def test_last_manual_state_controls_annotated_releases(self):
        row = dict(id=45, user={"id": 7}, author_association="COLLABORATOR")
        self.comments.append(row)
        for dash in ("—", "–", "-"):
            row["body"] = f"Claim: writer. State: claimed. State: released {dash} first pass complete."
            self.assertEqual(self.command()["state"], "unclaimed")
            row["body"] += " State: claimed."
            with self.assertRaisesRegex(claim.Conflict, "Manual"):
                self.command("claim", "--apply")
        self.assertEqual(self.writes, [])

    def test_untrusted_record_is_never_an_edit_target(self):
        self.comments.append(dict(user={"id": 42}, id=41, body="Claim: session-10. " + claim.MARKER))
        self.start()
        self.assertEqual(self.comments[0]["id"], 41)
        self.assertEqual(len(self.comments), 2)

    def test_failed_write_or_missing_record_never_confirms(self):
        self.failure = ITEM + "/comments"
        with self.assertRaises(RuntimeError):
            self.start()
        self.assertEqual(self.writes, [])
        self.failure = None
        self.lost = True
        with self.assertRaisesRegex(claim.Conflict, "verify"):
            self.start()

    def test_renew_repairs_failed_label_write(self):
        self.failure = ITEM + "/labels"
        with self.assertRaises(RuntimeError):
            self.start()
        with self.assertRaisesRegex(claim.Conflict, "progress label"):
            self.command("--lease", "10")
        self.failure = None
        self.execute(self.command("renew", "--lease", "10")["inputs"], "11")
        self.assertTrue(self.command("--lease", "10")["progress"])
        self.assertEqual(len(self.comments), 1)

    def test_explicit_apply_watches_and_checks_the_dispatched_run(self):
        self.assertEqual(self.command("claim", "--apply")["lease"], "50")
        self.assertEqual(len(self.writes), 3)
        with self.assertRaisesRegex(claim.Conflict, "verify"):
            claim.confirm(REPO, "42", "49", "claimed")
        released = self.command("release", "--lease", "50", "--apply")
        self.assertEqual((released["state"], released["revision"]), ("released", "51"))
        self.assertEqual(len(self.comments), 1)

    def test_changed_comment_count_and_close_during_write(self):
        with patch.object(claim, "api", side_effect=[{"id": 7}, dict(self.issue, comments=1), []]):
            with self.assertRaisesRegex(claim.Conflict, "comment count changed"):
                self.command("claim")
        self.assertEqual(self.writes, [])

        def close_on_write(*args, **kwargs):
            result = self.github(*args, **kwargs)
            if args[0] == ITEM + "/comments":
                self.issue["state"] = "closed"
            return result
        with patch.object(claim, "api", side_effect=close_on_write):
            with self.assertRaisesRegex(claim.Conflict, "Item closed"):
                self.start()

    def test_error_reasons_do_not_repeat_untrusted_text(self):
        for cause, hint in (("HTTP 401", "sign in"), ("HTTP 403", "permissions"),
                            ("HTTP 404", "access"), ("HTTP 429", "rate limit")):
            msg = str(claim.failure(ITEM, f"untrusted response ({cause})"))
            self.assertIn(hint, msg)
            self.assertNotIn("untrusted", msg)
        self.assertIn("label", str(claim.failure(BASE + "/labels/" + claim.PROGRESS, "HTTP 404")))

    def test_cancelled_dispatch_and_lost_response_do_not_grant_a_claim(self):
        for response, error in (({}, RuntimeError), ({"workflow_run_id": 41}, claim.Conflict)):
            with patch.object(claim, "api", side_effect=[
                {"default_branch": "trunk"}, response, {"status": "completed", "conclusion": "cancelled"}
            ]), self.assertRaises(error):
                claim.dispatch(REPO, {"item": "42", "operation": "claim"})

    def test_dispatch_timeout_reports_the_lease_to_check(self):
        for op, lease, expected in (("claim", "0", "41"), ("edit", "0", "41"),
                                    ("take-over", "10", "41"), ("renew", "10", "10"),
                                    ("release", "10", "10")):
            replies = [{"default_branch": "trunk"}, {"workflow_run_id": 41}, {"status": "queued"}]
            with self.subTest(op=op), patch.object(claim, "api", side_effect=replies), \
                    patch.object(claim.time, "monotonic", side_effect=[0, 1, 241]), \
                    patch.object(claim.time, "sleep") as pause, self.assertRaises(RuntimeError) as caught:
                claim.dispatch(REPO, {"item": "42", "operation": op, "lease": lease})
            pause.assert_called_once_with(5)
            self.assertIn(f"https://github.com/{REPO}/actions/runs/41", str(caught.exception))
            self.assertIn(f"lease ID for this request is {expected}.", str(caught.exception))

    def watch(self, reads, revision="41", state="claimed", op="claim", lease="0"):
        calls = []
        replies = iter(reads)
        run = BASE + "/actions/runs/41"

        def github(path, body=None, method="POST", pages=False):
            calls.append(path)
            if path == BASE:
                return {"default_branch": "trunk"}
            if path.endswith("/dispatches"):
                return {"workflow_run_id": 41}
            self.assertEqual(path, run)
            reply = next(replies)
            if isinstance(reply, Exception):
                raise reply
            if isinstance(reply, str):
                raise claim.failure(path, reply)
            return reply
        record = dict(item="42", open=True, purpose="claim", kind="issue", progress=True,
                      revision=revision, state=state, lease="41")
        log = io.StringIO()
        with patch.object(claim, "api", side_effect=github), contextlib.redirect_stderr(log), \
                patch.object(claim, "snapshot", return_value=record), \
                patch.object(claim.time, "monotonic", side_effect=itertools.count(0, 5)), \
                patch.object(claim.time, "sleep") as pause, \
                patch.object(claim.subprocess, "run", side_effect=AssertionError):
            try:
                outcome = claim.dispatch(REPO, {"item": "42", "operation": op, "lease": lease})
            except (RuntimeError, claim.Conflict) as exc:
                outcome = exc
        self.assertEqual(log.getvalue(), f"Watching https://github.com/{REPO}/actions/runs/41\n")
        self.assertEqual(sum(c.endswith("/dispatches") for c in calls), 1)
        self.assertTrue(all(c in (BASE, BASE + "/actions/workflows/work-claim.yml/dispatches", run) for c in calls))
        for args in pause.call_args_list:
            self.assertEqual(args.args, (5,))
        return outcome, calls.count(run), pause.call_count

    def test_run_lookup_retries_only_a_missing_run_within_the_wait(self):
        done = dict(status="completed", conclusion="success")
        link = f"https://github.com/{REPO}/actions/runs/41"
        outcome, reads, sleeps = self.watch([done])
        self.assertEqual((outcome["lease"], reads, sleeps), ("41", 1, 0))
        outcome, reads, sleeps = self.watch(["HTTP 404", "HTTP 404", {"status": "queued"}, done])
        self.assertEqual((outcome["revision"], outcome["state"], reads, sleeps), ("41", "claimed", 4, 3))
        for op, lease, expected in (("claim", "0", "41"), ("renew", "10", "10")):
            with self.subTest(op=op):
                outcome, reads, sleeps = self.watch(itertools.repeat("HTTP 404"), op=op, lease=lease)
                self.assertIsInstance(outcome, RuntimeError)
                self.assertEqual((reads, sleeps), (47, 47))
                self.assertTrue(str(outcome).startswith(f"GitHub still reports {link} as not found. Check status after it finishes."))
                self.assertIn(f"lease ID for this request is {expected}.", str(outcome))
        outcome, reads, sleeps = self.watch(["HTTP 404", {"status": "in_progress"}, *itertools.repeat({"status": "queued"}, 45)])
        self.assertEqual((reads, sleeps), (47, 47))
        self.assertTrue(str(outcome).startswith(f"Still waiting for {link}."))

    def test_run_lookup_keeps_rejections_and_reports_the_run_on_access_errors(self):
        done = dict(status="completed", conclusion="success")
        for reads, revision, state, error, counts in (
                (["HTTP 404", dict(status="completed", conclusion="failure")], "41", "claimed",
                 f"See https://github.com/{REPO}/actions/runs/41", (2, 1)),
                (["HTTP 404", done], "40", "claimed", "Could not verify", (2, 1)),
                ([done], "41", "released", "Could not verify", (1, 0))):
            with self.subTest(error=error, revision=revision, state=state):
                outcome, *seen = self.watch(reads, revision, state)
                self.assertEqual(tuple(seen), counts)
                self.assertIsInstance(outcome, claim.Conflict)
                self.assertIn(error, str(outcome))
        for cause, hint in (("HTTP 403", "permissions"), ("HTTP 401", "sign in"), ("HTTP 429", "rate limit")):
            with self.subTest(cause=cause):
                outcome, reads, sleeps = self.watch(["HTTP 404", cause, done])
                self.assertNotIsInstance(outcome, claim.Conflict)
                self.assertIsInstance(outcome, RuntimeError)
                self.assertEqual((reads, sleeps), (2, 1))
                message = str(outcome)
                self.assertIn(hint, message)
                self.assertIn("Check status before repeating a write.", message)
                self.assertIn(f"Run: https://github.com/{REPO}/actions/runs/41.", message)
                self.assertIn("lease ID for this request is 41.", message)
        slow = subprocess.TimeoutExpired(["gh", "api", BASE + "/actions/runs/41"], 60)
        outcome, reads, sleeps = self.watch(["HTTP 404", slow, done])
        self.assertIsInstance(outcome, RuntimeError)
        self.assertEqual((reads, sleeps), (2, 1))
        self.assertEqual(str(outcome), "GitHub did not answer within 60 seconds while checking the run. "
                                       f"Run: https://github.com/{REPO}/actions/runs/41. Check status after it finishes. "
                                       "If successful, the lease ID for this request is 41.")

    def test_fresh_default_branch_dispatch_only(self):
        event = {"repository": {"default_branch": "trunk", "full_name": REPO},
                 "inputs": self.command("claim")["inputs"]}
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / "event.json"
            path.write_text(json.dumps(event))
            env = dict(GITHUB_ACTIONS="true", GITHUB_SERVER_URL="https://github.com",
                       GITHUB_REPOSITORY=REPO, GITHUB_REF="refs/heads/trunk", GITHUB_RUN_ATTEMPT="1",
                       GITHUB_EVENT_NAME="workflow_dispatch", GITHUB_EVENT_PATH=str(path),
                       GITHUB_ACTOR_ID="7", GITHUB_RUN_ID="11")
            with patch.dict(os.environ, env):
                for key, value in (("GITHUB_REF", "refs/heads/topic"), ("GITHUB_RUN_ATTEMPT", "2"),
                                   ("GITHUB_EVENT_NAME", "pull_request")):
                    with patch.dict(os.environ, {key: value}), self.assertRaises(claim.Conflict):
                        claim.workflow()
                self.assertEqual(self.writes, [])
                self.assertEqual(claim.workflow()["revision"], "11")

    def test_transferred_issue_does_not_redirect_a_write(self):
        self.issue["repository_url"] = "https://api.github.com/repos/example/moved"
        with self.assertRaisesRegex(claim.Conflict, "destination"):
            self.command("claim", "--apply")
        self.assertEqual(self.writes, [])

    def test_pagination_and_canonical_item_keys(self):
        for bad in ("0", "042", "42 ", "42\n", "４２", "../42", "1.0", "4e1"):
            with self.assertRaises(ValueError):
                self.execute({"item": bad, "operation": "claim"}, "11")
        self.stub.stop()
        with patch("subprocess.run", return_value=subprocess.CompletedProcess([], 0, "[[1,2],[3]]")) as run:
            self.assertEqual(claim.api("comments", pages=True), [1, 2, 3])
            self.assertIn("--paginate", run.call_args.args[0])

    def test_bad_workflow_inputs_name_the_field_and_format(self):
        inputs = dict(item="42", operation="claim", lease="0", revision="0")
        for field, hint in (("item", "issue or pull request"), ("lease", "0 for a new claim or edit"),
                            ("revision", "0 if no workflow record exists")):
            for value in ("042", "9" * 20, "bad input"):
                with self.subTest(field=field, value=value), self.assertRaises(ValueError) as caught:
                    self.execute({**inputs, field: value}, "10")
                message = str(caught.exception)
                self.assertIn(field, message)
                self.assertIn(hint, message)
                self.assertIn("1 to 19 digits", message)
                self.assertIn("without leading zeros", message)
                self.assertNotIn(value, message)
        claim.api.assert_not_called()
