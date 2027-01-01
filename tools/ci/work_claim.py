import argparse
import json
import os
import re
import subprocess
import sys
import time
from datetime import datetime, timedelta, timezone
from pathlib import Path


START = ("claim", "edit")
OPERATIONS = START + ("renew", "release", "take-over")
PROGRESS = "status:in-progress"
STAMP = "%Y-%m-%dT%H:%M:%SZ"
MARKER = "<!-- work-claim:"
RECORD = re.compile(
    r"(Claim|Edit): session-([1-9][0-9]*)\. "
    r"<!-- work-claim:v1 actor=([1-9][0-9]*) revision=([1-9][0-9]*) --> "
    r"State: (claimed|released)\. Expires: (\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ)"
)


class Conflict(Exception):
    pass


class Missing(RuntimeError):
    pass


def number(value, field="ID", zero_hint=""):
    if not (re.fullmatch(r"[1-9][0-9]{0,18}", value) or (zero_hint and value == "0")):
        message = f"Invalid {field}. Use 1 to 19 digits (0-9) without leading zeros."
        raise ValueError(f"{message} {zero_hint}" if zero_hint else message)
    return value


def failure(path, stderr):
    kind = RuntimeError
    reason = "Check your network connection and gh auth status."
    message = stderr.lower()
    if "rate limit" in message or "http 429" in message:
        reason = "GitHub rate limit reached. Wait for it to reset."
    elif "http 401" in message or "gh auth login" in message:
        reason = "Run gh auth status and sign in to GitHub."
    elif "http 403" in message:
        reason = "Check write access and token permissions."
    elif "http 404" in message:
        if path.endswith("/labels/" + PROGRESS):
            reason = f"An administrator must make the {PROGRESS} label available first."
        else:
            kind = Missing
            reason = "Check the repository, item or workflow name and your access."
    return kind(f"GitHub request failed for {path}. {reason} Check status before repeating a write.")


def api(path, body=None, method="POST", pages=False):
    args = ["gh", "api", "--hostname", "github.com", path,
            "-H", "X-GitHub-Api-Version: 2026-03-10"]
    if body is not None:
        args.extend(["--method", method, "--input", "-"])
    if pages:
        args.extend(["--paginate", "--slurp"])
    result = subprocess.run(args, text=True, capture_output=True, timeout=60,
                            input=json.dumps(body) if body is not None else None)
    if result.returncode:
        raise failure(path, result.stderr)
    if not result.stdout.strip():
        raise RuntimeError(f"No response body for {path}. Check status before repeating a write.")
    data = json.loads(result.stdout)
    return [c for page in data for c in page] if pages else data


def now():
    return datetime.now(timezone.utc).replace(microsecond=0)


def read_record(comments, at, url):
    records = []
    for c in comments:
        body = (c["body"] or "").strip()
        user = c["user"] or {}
        if user.get("id") == 41898282 and user.get("login") == "github-actions[bot]":
            if MARKER not in body and not body.startswith(("Claim: session-", "Edit: session-")):
                continue
            match = RECORD.fullmatch(body)
            if not match:
                raise Conflict(f"Unrecognized workflow claim. Inspect {url}#issuecomment-{c['id']}.")
            purpose, lease, actor, revision, state, expires = match.groups()
            datetime.strptime(expires, STAMP)
            if state == "claimed" and expires <= at:
                state = "expired"
            records.append(dict(purpose=purpose.lower(), lease=lease, actor=actor, revision=revision, state=state,
                                expires=expires, comment=number(str(c["id"]))))
        elif c.get("author_association") in ("OWNER", "MEMBER", "COLLABORATOR"):
            if not re.match(r"(work )?claim(?: \(advisory\))?:", body, re.I):
                continue
            last_state = re.split(r"\bState:", body, flags=re.I)[-1].strip()
            if not re.fullmatch(r"released(?:\.(?: Expires: \S+)?| [—–-] .+)", last_state, re.I):
                raise Conflict(f"Manual claim at {url}#issuecomment-{c['id']}. "
                               "Ask the writer to end that comment with 'State: released.' when finished.")
    if len(records) > 1:
        raise Conflict("Multiple workflow claims. Reconcile them before writing.")
    return records[0] if records else dict(state="unclaimed", revision="0", lease="0")


def snapshot(repo, item):
    path = f"repos/{repo}/issues/{item}"
    issue = api(path)
    comments = api(path + "/comments?per_page=100", pages=True)
    if issue["repository_url"].lower() != f"https://api.github.com/repos/{repo}".lower():
        raise Conflict("Repository renamed or item transferred. Verify the destination and rerun status there.")
    if str(issue["number"]) != item or len(comments) != issue["comments"]:
        raise Conflict(f"Item or comment count changed. Rerun work_claim.py {repo} {item} status.")
    claim = read_record(comments, now().strftime(STAMP), f"https://github.com/{repo}/issues/{item}")
    pr = "pull_request" in issue
    progress = any(label["name"] == PROGRESS for label in issue["labels"])
    needs_check = claim["state"] == "expired" or (
        claim["state"] in ("unclaimed", "released") and (pr or progress or bool(issue["assignees"])))
    return dict(claim, item=item, open=issue["state"] == "open", needs_owner_check=needs_check,
                kind="pr" if pr else "issue", progress=progress)


def check_lease_argument(operation, lease):
    if operation in START and lease != "0":
        raise Conflict("Start a claim or edit without --lease on the CLI. Enter 0 in the workflow lease field.")
    if operation in ("renew", "release") and lease == "0":
        raise Conflict(f"To {operation}, supply your existing lease ID with --lease or in the workflow lease field.")
    if operation == "take-over" and lease == "0":
        raise Conflict("Run status and supply the expired lease ID with --lease or in the workflow lease field.")


def check(old, operation, actor, lease, revision, checked=False):
    if operation not in OPERATIONS or old["revision"] != revision:
        raise Conflict("Request is invalid or out of date. Run status and use the current revision.")
    if operation != "release" and not old["open"]:
        raise Conflict("Item is closed.")
    if operation in START:
        if old["state"] not in ("unclaimed", "released"):
            raise Conflict("Already claimed. Check status and contact the writer.")
    elif lease != old["lease"] or old["state"] not in ("claimed", "expired"):
        raise Conflict("Lease ID no longer owns this item.")
    elif operation == "take-over":
        if old["state"] != "expired":
            raise Conflict("Claim is still active.")
    elif old["actor"] != actor:
        raise Conflict("Another GitHub account owns this claim.")
    elif operation == "renew" and old["state"] == "expired":
        raise Conflict("Expired. Check the previous writer before taking over.")
    if operation in START + ("take-over",) and old["needs_owner_check"] and not checked:
        raise Conflict("Check linked issues, pull requests and existing writers first. "
                       "If no other writer is active, use --checked-owner on the CLI "
                       "or select the owner confirmation checkbox in the workflow form.")


def update(repo, inputs, actor, run):
    item = number(inputs["item"], "item (issue or pull request number)")
    op = inputs["operation"]
    lease = number(inputs["lease"], "lease", "Enter 0 for a new claim or edit.")
    revision = number(inputs["revision"], "revision", "Enter 0 if no workflow record exists.")
    check_lease_argument(op, lease)
    old = snapshot(repo, item)
    check(old, op, actor, lease, revision, inputs.get("checked_owner") == "true")
    purpose = op if op in START else old["purpose"]
    lease = run if op in START + ("take-over",) else old["lease"]
    state = "released" if op == "release" else "claimed"
    expires = now()
    if state == "claimed":
        expires += timedelta(minutes=15) if purpose == "edit" else timedelta(hours=4)
    text = (f"{purpose.title()}: session-{lease}. <!-- work-claim:v1 actor={actor} revision={run} --> "
            f"State: {state}. Expires: {expires.strftime(STAMP)}")
    base = f"repos/{repo}/issues"
    add_label = state == "claimed" and missing_progress(dict(old, purpose=purpose))
    if add_label:
        api(f"repos/{repo}/labels/{PROGRESS}")
    if "comment" in old:
        api(f"{base}/comments/{old['comment']}", {"body": text}, "PATCH")
    else:
        api(f"{base}/{item}/comments", {"body": text})
    if add_label:
        api(f"{base}/{item}/labels", {"labels": [PROGRESS]})
    return confirm(repo, item, run, state)


def confirm(repo, item, run, state):
    result = snapshot(repo, item)
    if result["revision"] != run or result["state"] != state:
        raise Conflict("Could not verify the write. Recheck status before proceeding.")
    if state == "claimed" and (not result["open"] or missing_progress(result)):
        raise Conflict("Item closed or lost its progress label. Recheck status.")
    return result


def missing_progress(record):
    return record["purpose"] == "claim" and record["kind"] == "issue" and not record["progress"]


def workflow():
    env = os.environ
    event = json.loads(Path(env["GITHUB_EVENT_PATH"]).read_text())
    repo = event["repository"]
    if (env["GITHUB_ACTIONS"] != "true" or env["GITHUB_SERVER_URL"] != "https://github.com"
            or env["GITHUB_EVENT_NAME"] != "workflow_dispatch" or env["GITHUB_RUN_ATTEMPT"] != "1"
            or env["GITHUB_REF"] != "refs/heads/" + repo["default_branch"]
            or env["GITHUB_REPOSITORY"] != repo["full_name"]):
        raise Conflict("Expected a fresh dispatch on the default branch.")
    return update(repo["full_name"], event["inputs"], number(env["GITHUB_ACTOR_ID"]),
                  number(env["GITHUB_RUN_ID"]))


def dispatch(repo, inputs):
    base = f"repos/{repo}"
    branch = api(base)["default_branch"]
    result = api(base + "/actions/workflows/work-claim.yml/dispatches",
                 {"ref": branch, "inputs": inputs})
    if not result.get("workflow_run_id"):
        raise RuntimeError("Dispatch returned no run ID. Recheck status before retrying.")
    run = number(str(result["workflow_run_id"]))
    url = f"https://github.com/{repo}/actions/runs/{run}"
    print(f"Watching {url}", file=sys.stderr, flush=True)
    lease = run if inputs["operation"] in START + ("take-over",) else inputs["lease"]
    advice = f"Check status after it finishes. If successful, the lease ID for this request is {lease}."
    waiting = "Still waiting for {}."
    deadline = time.monotonic() + 240
    while time.monotonic() < deadline:
        try:
            status = api(f"{base}/actions/runs/{run}")
        except Missing:
            waiting = "GitHub still reports {} as not found."
        except subprocess.TimeoutExpired as exc:
            raise RuntimeError(f"GitHub did not answer within {exc.timeout:g} seconds while checking the run. "
                               f"Run: {url}. {advice}") from exc
        except RuntimeError as exc:
            raise RuntimeError(f"{exc} Run: {url}. {advice}") from exc
        else:
            if status["status"] == "completed":
                if status["conclusion"] != "success":
                    raise Conflict(f"Run did not succeed. See {url} and recheck status.")
                state = "released" if inputs["operation"] == "release" else "claimed"
                return confirm(repo, inputs["item"], run, state)
            waiting = "Still waiting for {}."
        time.sleep(5)
    raise RuntimeError(f"{waiting.format(url)} {advice}")


def client(argv):
    parser = argparse.ArgumentParser(
        description="Coordinate one GitHub writer. Preview by default. Keep the returned lease ID.",
        epilog="claim starts work for four hours. edit reserves a 15-minute edit without changing labels. "
               "Check status --lease ID before writing. Renew or release with the same ID. "
               "Only take over an expired ID after confirming the writer has stopped.")
    parser.add_argument("repo", metavar="OWNER/REPO")
    parser.add_argument("item", type=number)
    parser.add_argument("operation", choices=("status",) + OPERATIONS, default="status", nargs="?")
    parser.add_argument("--lease", type=number, help="lease ID returned when acquiring this item")
    parser.add_argument("--checked-owner", action="store_true",
                        help="confirm no competing writer after checking linked work")
    parser.add_argument("--apply", action="store_true", help="dispatch on GitHub and verify the result")
    args = parser.parse_args(argv)
    if not re.fullmatch(r"[A-Za-z0-9-]+/[A-Za-z0-9_.-]+", args.repo) or args.repo.split("/")[1] in (".", ".."):
        parser.error("expected a GitHub owner/repository")
    if args.operation == "status" and args.apply:
        parser.error("status is read-only")
    lease = args.lease or "0"
    check_lease_argument(args.operation, lease)
    actor = str(api("user")["id"]) if args.lease or args.operation != "status" else None
    old = snapshot(args.repo, args.item)
    if args.operation == "status":
        if args.lease:
            check(old, "renew", actor, lease, old["revision"])
            if missing_progress(old):
                raise Conflict("Missing progress label. Renew to repair it before proceeding.")
        return old
    check(old, args.operation, actor, lease, old["revision"], args.checked_owner)
    inputs = dict(item=args.item, operation=args.operation, lease=lease, revision=old["revision"],
                  checked_owner="true" if args.checked_owner else "false")
    if not args.apply:
        return dict(dry_run=True, repo=args.repo, inputs=inputs, current=old)
    return dispatch(args.repo, inputs)


if __name__ == "__main__":
    try:
        print(json.dumps(workflow() if sys.argv[1:] == ["--workflow"] else client(sys.argv[1:])))
    except Conflict as exc:
        print(json.dumps({"conflict": str(exc)}))
        sys.exit(1)
    except (OSError, RuntimeError, subprocess.SubprocessError, KeyError, TypeError, ValueError) as exc:
        print(json.dumps({"error": str(exc)}))
        sys.exit(2)
