# Lifecycle check

Runs a real taba binary through the local-project lifecycle, the way a
person sets a project up, and reports every step that fails
([#766](https://github.com/lcorneliussen/taba/issues/766)). Release candidates
have passed CI while every member collection of a local project failed
`taba status`. Each of those breakages shows up within minutes of running this
flow.

```sh
go build -o /tmp/taba ./cmd/taba
go run ./tools/lifecycle-check -binary /tmp/taba                    # JSON report on stdout
go run ./tools/lifecycle-check -binary /tmp/taba -json report.json -summary summary.md
tools/lifecycle-check/fetch-release.sh v0.2.12-rc.8 /tmp/rc8        # a published release, checksum verified
```

| Flag | Default | |
|---|---|---|
| `-binary` | (required) | the build to check |
| `-json` | stdout | where the JSON report goes |
| `-summary` | none | append a Markdown summary, e.g. `$GITHUB_STEP_SUMMARY` |
| `-timeout` | 5m | time budget for the whole run |
| `-step-timeout` | 90s | time limit for one command; its process group is killed after it |
| `-work` | new temporary directory | run here instead; must be empty or missing, and is kept |
| `-keep` | off | keep the temporary directory, with one log per step under `logs/` |

A run takes about ten seconds.

## Exit codes

| Code | Result | Meaning |
|---|---|---|
| 0 | `pass` | every step ran and no check failed; warnings may be listed |
| 1 | `fail` | at least one check failed, or a step was skipped because a step it needs failed |
| 2 | | usage error, or the binary or git cannot run; no report |
| 3 | `incomplete` | the time budget ran out; the steps not run are listed as skipped |

## What runs

Four projects, each independent of the others, so one failure cannot hide
the next. Every command runs in a collection or at a project root of the
throwaway workspace:

| Scenario | Steps |
|---|---|
| `fresh` | `init --local`, `new`, `add-repo`; then `status`, `catch-up --dry-run` and `doctor` in the member |
| `promote` | two ad-hoc collections (`new --standalone`), `init --promote` from one, a third ad-hoc collection, `init --join`; then status, catch-up and doctor in the promoted member, in the joined member and at the project root |
| `attach-map` | a local project whose bare-owner map exists (`registry refresh`), `init --remote` with a project repository, then `status` and `svc` in the member |
| `attach-checkout` | a local project with a member that has the project repository checked out under its own name, `init --remote`; then one checkout of it per member, and `status` and `svc` in every member |

A step that needs an earlier one that did not pass is skipped, never passed.

## Checks

Each command's exit code and whole output are checked, whatever the exit
code:

| Check | Severity | Finds |
|---|---|---|
| `known-failure` | error | output of a known failure, with the issue that describes it |
| `exit-code` | error | a nonzero exit that no known failure explains |
| `catch-up-row` | error | a failed row in a catch-up report |
| `doctor-row` | error | a doctor check in state `problem`, `drift`, `error` or `failed` |
| `structure` | error | a probe of the result on disk failed, e.g. two checkouts of the project repository in one member |
| `timeout` | error | a command did not finish in time |
| `warning` | warning | a `warning:` line; it does not fail the run |
| `precondition` | warning | the scenario did not reach the case it exists for |

The generic checks are skipped for a step whose output a known failure
explains, so each failure is reported once. Known failures are the
`knownFailures` table in `check.go`. When an issue is fixed its signature
stays; a regression is then reported with the issue it reopens.

## Report

```json
{
  "schema": "taba-lifecycle-check/v1",
  "result": "fail",
  "exit_code": 1,
  "binary": {"version": "0.2.12-rc.8", "sha256": "…"},
  "counts": {"steps": 39, "passed": 30, "failed": 7, "skipped": 2, "errors": 7, "warnings": 0},
  "steps": [{"id": "attach-map/attach", "scenario": "attach-map", "command": "taba init --remote file://<work>/remotes/hub.git --yes",
             "dir": "<work>/ws/attach-map", "status": "fail", "exit_code": 1, "duration_ms": 120, "output": "…"}],
  "findings": [{"check": "known-failure", "severity": "error", "scenario": "attach-map", "step": "attach-map/attach",
                "issues": [762], "message": "…", "evidence": "…"}]
}
```

Paths inside the run directory read `<work>`; the report names no path of the
machine it ran on. Its outputs are the last 30 lines of each command.

## Isolation

Every command gets a fixed environment, nothing inherited: `HOME`, the XDG
directories, `TMPDIR` and git's global configuration are in the run directory,
and `GIT_ALLOW_PROTOCOL=file` keeps git to local remotes. The `PATH` holds the
binary under test as `taba` and links to git and basic shell tools, and no
forge CLI, version manager or multiplexer. No credentials are set; the
development-build handover is off. The remotes are bare repositories in the
run directory: `alpha` and `beta`, and `hub`, a project repository whose
registry lists all three and pins the version under test.

## Where it runs

`.github/workflows/lifecycle-check.yml`:

- **Nightly** on main, and **on demand**: builds the selected commit with an
  edge version, or `ref`, or fetches the published `release`. The job summary
  is the Markdown report; the JSON report is kept as an artifact.
- **Called** by another workflow (`workflow_call`) with `ref` or `release`. The
  job fails when the check does, and the `result` output says `pass`, `fail` or
  `incomplete`.
- **Pull requests** that change the check run the canary: the published
  v0.2.12-rc.7 must fail at #754 (member status and catch-up) and #762
  (attach). The canary fails when the check no longer finds them.

Not yet integrated: the release workflow does not call it before creating a
tag. That is part of
[#747](https://github.com/lcorneliussen/taba/issues/747), which cuts releases
from a workflow: call `lifecycle-check.yml` with `ref` set to the cutoff
commit, and create no tag unless `result` is `pass`. Until then, whoever cuts
a release runs the workflow on the cutoff commit (`gh workflow run
lifecycle-check.yml -f ref=<sha>`) and tags only after it passes.

## Tests

```sh
go test ./tools/lifecycle-check          # -short skips the runs through the stand-in
```

The tests are synthetic and offline. `TestEvaluate` reads outputs in
`testdata/outputs`, shaped like those of real builds. The `TestFake*` tests run
every scenario against a stand-in for taba (the test binary itself) that
creates real owners and worktrees with git, but whose messages and exit codes
imitate a healthy build, one with the rc.7 bugs and one with the rc.8 bugs.
They test the check, not taba: only a run with `-binary` set to a real build
says anything about taba.
