#!/usr/bin/env python3
"""Explain why a GitHub Actions run is not green, and whether main was delivered.

Read-only: every request is a GET. It never reruns, cancels or comments.
See "Recover a run without a runner" in tools/ci/README.md.
"""
import argparse
import json
import re
import subprocess
import sys
from urllib.parse import quote


CAPACITY = re.compile(r"\bnot acquired by Runner of type hosted\b", re.I)
CANCELLED = re.compile(r"^The run was cancell?ed by @", re.I)
SUPERSEDED = re.compile(r"^Cancell?ing since a higher priority waiting request\b", re.I)
TIMEOUT = re.compile(r"\bexceeded the maximum execution time\b", re.I)
EDGE_TAG = r"[0-9]+\.[0-9]+\.[0-9]+-(?:[0-9A-Za-z-]+\.)*edge\.[0-9]{14}\.g"
EDGE_PLATFORMS = ("darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64")
EDGE_RUN_LIMIT = 20

ACTIONS = {
    "success": "No rerun is needed.",
    "active": "Wait. This run or a retry of it is in progress. Do not request another.",
    "duplicate_active": "Wait. Another run of this workflow is in progress for the same commit.",
    "failure": "Fix the failed or timed-out jobs first. Do not treat this run as a capacity failure.",
    "unknown": "Inspect the job. The evidence does not establish a cause, so do not retry it as a capacity failure.",
    "user_cancelled": "Someone cancelled this run. Ask before any rerun.",
    "superseded": "Do not rerun. Follow the newer run.",
    "capacity": "If you are authorized, run this check once more, then request one rerun of the failed jobs.",
    "capacity_repeated": "Stop retrying. Tell the CI owner and wait until hosted runners are available.",
}
EDGE_ACTIONS = {
    "missing": "This run passed, but no Edge build of this commit was found. Wait for an Edge run in progress. "
               "If there is none, see \"Produce an edge build\" in docs/edge-builds.md.",
    "packaged": "This run passed and Edge packaged this commit, but has not published it. Inspect the listed Edge run.",
    "incomplete": "This run passed, but the Edge release is a draft or its files are not as expected. Inspect the release.",
    "wrong_commit": "This run passed, but the Edge release targets another commit. Inspect the release.",
    "unknown": "This run passed, but there are more Edge runs than this check reads. Look for this commit's build in Actions.",
    "published": "This run passed. Do not rerun it. Inspect what is listed as pending.",
}


class Changed(RuntimeError):
    pass


def fetch(path):
    """Return every page of one GitHub resource. This is the only request."""
    result = subprocess.run(
        ["gh", "api", "--hostname", "github.com", "--method", "GET", "--paginate", "--slurp",
         "-H", "X-GitHub-Api-Version: 2026-03-10", path],
        text=True, capture_output=True, timeout=60)
    if result.returncode:
        raise RuntimeError(f"GitHub request failed for {path}. Check gh auth status, access and rate limits.")
    return json.loads(result.stdout)


def one(path):
    return fetch(path)[0]


def many(path, key=None):
    pages = fetch(path)
    if key is None:
        return [row for page in pages for row in page]
    rows = [row for page in pages for row in page[key]]
    if len(rows) != pages[0]["total_count"]:
        raise Changed(f"Incomplete list for {path}. Run the check again.")
    return rows


def classify(job, annotations):
    """Name the cause of one job that finished without success."""
    steps = job["steps"] or []
    ran = [s for s in steps if s["conclusion"] != "skipped"]
    if any(s["conclusion"] == "failure" for s in steps):
        return "failure"
    messages = [a["message"] or "" for a in annotations]
    if job["conclusion"] == "timed_out" or any(TIMEOUT.search(m) for m in messages):
        return "timeout"
    if job["conclusion"] == "cancelled":
        if any(CANCELLED.search(m) for m in messages):
            return "user_cancelled"
        if any(SUPERSEDED.search(m) for m in messages):
            return "superseded"
    refused = any(a["annotation_level"] == "failure" and CAPACITY.search(a["message"] or "") for a in annotations)
    if refused and not ran and not job["runner_id"]:
        return "capacity"
    return "unknown"


def read_attempt(base, run_id, number):
    path = f"{base}/actions/runs/{run_id}/attempts/{number}"
    attempt = one(path)
    affected, skipped = [], []
    for job in many(path + "/jobs?per_page=100", "jobs"):
        if job["conclusion"] == "skipped":
            skipped.append(job["name"])
        if job["status"] != "completed" or job["conclusion"] in ("success", "skipped", "neutral"):
            continue
        notes = many(f"{base}/check-runs/{job['id']}/annotations?per_page=100")
        steps = job["steps"] or []
        affected.append({
            "id": job["id"], "name": job["name"], "url": job["html_url"], "labels": job["labels"],
            "conclusion": job["conclusion"], "cause": classify(job, notes),
            "steps_run": sum(s["conclusion"] != "skipped" for s in steps),
            "failed_steps": [s["name"] for s in steps if s["conclusion"] == "failure"],
        })
    return {"attempt": number, "status": attempt["status"], "conclusion": attempt["conclusion"],
            "affected_jobs": affected, "skipped_jobs": skipped}


def brief(run):
    return {"id": run["id"], "url": run["html_url"], "event": run["event"], "attempt": run["run_attempt"],
            "status": run["status"], "conclusion": run["conclusion"]}


def related_runs(base, run):
    """Other runs for the same commit, and the newest run of a later PR head."""
    path = f"{base}/actions/workflows/{run['workflow_id']}/runs?per_page=100&event={run['event']}"
    same = [brief(r) for r in many(f"{path}&head_sha={run['head_sha']}", "workflow_runs") if r["id"] != run["id"]]
    if run["event"] != "pull_request":
        return same, None
    source = (run["head_repository"] or {}).get("id")
    newer = [r for r in many(f"{path}&branch={quote(run['head_branch'], safe='')}", "workflow_runs")
             if r["run_number"] > run["run_number"] and r["head_sha"] != run["head_sha"]
             and (r["head_repository"] or {}).get("id") == source]
    return same, brief(max(newer, key=lambda r: r["run_number"])) if newer else None


def verdict(attempts, same, newer):
    latest = attempts[-1]
    causes = {job["cause"] for job in latest["affected_jobs"]}
    if latest["status"] != "completed":
        return "active"
    if newer:
        return "superseded"
    if latest["conclusion"] == "success" and not causes:
        return "success"
    if any(r["status"] != "completed" for r in same):
        return "duplicate_active"
    if causes & {"failure", "timeout"}:
        return "failure"
    for cause in ("unknown", "user_cancelled", "superseded"):
        if cause in causes:
            return cause
    if causes != {"capacity"}:
        return "unknown"
    refused = [a for a in attempts if any(j["cause"] == "capacity" for j in a["affected_jobs"])]
    return "capacity_repeated" if len(refused) > 1 else "capacity"


def edge_state(base, run):
    """Find the Edge build of the run's commit.

    An automatic Edge run reports main's tip as its head_sha, not the commit it
    builds. Only the release tag and the artifact name identify the commit.
    """
    sha = run["head_sha"]
    tag = re.compile(EDGE_TAG + sha[:12])
    releases = [r for r in many(f"{base}/releases?per_page=100") if tag.fullmatch(r["tag_name"])]
    if len(releases) > 1:
        raise RuntimeError(f"More than one Edge release for {sha}. Inspect them.")
    if releases:
        release = releases[0]
        version = release["tag_name"]
        expected = {f"taba_{version}_{p}.tar.gz" for p in EDGE_PLATFORMS} | {"checksums.txt", "edge.json"}
        uploaded = {a["name"] for a in release["assets"] if a["state"] == "uploaded"}
        artifacts = many(f"{base}/actions/artifacts?per_page=100&name=taba-edge-{version}", "artifacts")
        ids = sorted({a["workflow_run"]["id"] for a in artifacts})
        state = "published"
        if release["target_commitish"] != sha:
            state = "wrong_commit"
        elif release["draft"] or uploaded != expected:
            state = "incomplete"
        return {"state": state, "release": version, "url": release["html_url"],
                "target": release["target_commitish"], "assets": len(uploaded),
                "missing_assets": sorted(expected - uploaded),
                "runs": [brief(one(f"{base}/actions/runs/{i}")) for i in ids]}
    created = quote(">=" + run["created_at"], safe="")
    runs = [r for r in many(f"{base}/actions/workflows/edge.yml/runs?per_page=100&created={created}", "workflow_runs")
            if r["event"] in ("workflow_run", "workflow_dispatch")]
    runs.sort(key=lambda r: r["id"])
    artifact = re.compile("taba-edge-" + EDGE_TAG + sha[:12])
    skipped = [r for r in runs if r["conclusion"] == "skipped"]
    started = [r for r in runs if r["conclusion"] != "skipped"]
    built, other = [], []
    for candidate in started[:EDGE_RUN_LIMIT]:
        names = [a["name"] for a in many(
            f"{base}/actions/runs/{candidate['id']}/artifacts?per_page=100", "artifacts")]
        if any(artifact.fullmatch(name) for name in names):
            built.append(brief(candidate))
        elif not names:
            other.append(brief(candidate))
    unchecked = max(0, len(started) - EDGE_RUN_LIMIT)
    return {"state": "packaged" if built else "unknown" if unchecked else "missing", "runs": built,
            "unattributed_runs": other, "skipped_runs": [brief(r) for r in skipped[:EDGE_RUN_LIMIT]],
            "unchecked_runs": unchecked}


def delivery(result, on_main):
    """List what is still missing before the run's commit counts as proven."""
    latest = result["attempts"][-1]
    pending = []
    if result["verdict"] != "success":
        pending.append(f"hosted CI: {result['verdict']}")
    if on_main:
        if latest["skipped_jobs"]:
            pending.append("skipped jobs: " + ", ".join(latest["skipped_jobs"]))
        pending += [f"CI run {r['id']} for the same commit: {r['conclusion'] or r['status']}"
                    for r in result["other_runs"] if r["conclusion"] != "success"]
        edge = result["edge"]
        if edge["state"] != "published":
            pending.append(f"Edge: {edge['state']}")
        elif edge["runs"] and not any(r["conclusion"] == "success" for r in edge["runs"]):
            pending.append("Edge: no successful run for the published build")
    return pending


def inspect(repo, run_id):
    base = f"repos/{repo}"
    run = one(f"{base}/actions/runs/{run_id}")
    attempts = [read_attempt(base, run_id, n) for n in range(1, run["run_attempt"] + 1)]
    same, newer = related_runs(base, run)
    on_main = (run["event"] == "push" and run["head_branch"] == "main"
               and run["path"].split("@")[0] == ".github/workflows/ci.yml")
    result = {"repo": repo, "run": run["id"], "url": run["html_url"], "workflow": run["name"],
              "event": run["event"], "sha": run["head_sha"], "attempt": run["run_attempt"],
              "status": run["status"], "conclusion": run["conclusion"]}
    result["verdict"] = verdict(attempts, same, newer)
    result["action"] = ACTIONS[result["verdict"]]
    result.update(attempts=attempts, other_runs=same, newer_run=newer,
                  edge=edge_state(base, run) if on_main else {"state": "not_applicable"})
    result["pending"] = delivery(result, on_main)
    if result["verdict"] == "success" and result["pending"]:
        result["action"] = EDGE_ACTIONS[result["edge"]["state"]]
    again = one(f"{base}/actions/runs/{run_id}")
    if any(again[k] != run[k] for k in ("run_attempt", "status", "conclusion")):
        raise Changed("The run changed during the check. Run the check again.")
    return result


def main(argv):
    parser = argparse.ArgumentParser(
        description="Explain a GitHub Actions run and what its commit still needs. Read-only.",
        epilog="Exit status: 0 nothing is pending, 1 evidence is pending, 2 the check could not finish.")
    parser.add_argument("repo", metavar="OWNER/REPO")
    parser.add_argument("run", metavar="RUN_ID")
    args = parser.parse_args(argv)
    if not re.fullmatch(r"[A-Za-z0-9-]+/[A-Za-z0-9_.-]+", args.repo) or args.repo.split("/")[1] in (".", ".."):
        parser.error("expected a GitHub owner/repository")
    if not re.fullmatch(r"[1-9][0-9]{0,18}", args.run):
        parser.error("expected a run ID, the number after /actions/runs/")
    try:
        result = inspect(args.repo, args.run)
    except (OSError, RuntimeError, subprocess.SubprocessError, LookupError, TypeError, ValueError) as exc:
        print(json.dumps({"error": str(exc) or type(exc).__name__}))
        return 2
    print(json.dumps(result, indent=2))
    return 1 if result["pending"] else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
