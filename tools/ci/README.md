# Native macOS coverage

`ci.yml` keeps the full Linux gate and the `test-macos` check context.
`macos-native.py` builds and smoke-tests the native CLI, then runs the exact
top-level tests in `macos-native.json`, without Go's result cache. Each group
records its platform risk. Missing names, empty selections, skipped top-level
tests, malformed output and test failures fail the lane.

The small PR lane focuses on native process inspection and ownership-safe
signals, filesystem locks/no-follow/inode races and FIFO reads, executable
handover, and PTY diagnostics. It excludes generic forge/Git scenarios already
covered on Linux. PTY diagnostics use fixtures; executable handover and process
inspection exercise real native subprocesses. No live provider is required.

When adding platform-sensitive behavior, review this manifest and add a named
test with its risk rationale. A new `*_darwin.go` file fails the source inventory
guard until its coverage is considered and the inventory is updated. Shared
Unix implementation changes also need a coverage decision during review; the
inventory does not automatically classify all platform-sensitive behavior.

Run locally from the repository root:

```sh
python3 -B -m unittest discover -s tools/ci -p '*_test.py'
python3 tools/ci/macos-native.py
```

The Linux job also rejects Python bytecode in the head tree and every commit of
the PR or push range; run the same check before pushing:

```sh
python3 tools/ci/check-generated-artifacts.py --base origin/main
```

`test-timings.py` runs the Go suite with timing summaries. In `ci.yml` the
`test` matrix runs the two large packages in shards (`--shard I/N`): each job
lists its package's top-level tests, keeps those whose name hashes to its
shard, and runs them in one process. The shards of a package together run each
of its tests exactly once, and a listing or build failure fails the job.
Locally, `--shards N` runs every package that way at once; see
`docs/development.md`.

`macos-full.yml` retains the previous full Mac job: locked helper validation,
Python timing and upgrade-rehearsal tests, the full Go suite with timing output
and Node available, then a native build. It runs daily at 03:23 UTC and through
`workflow_dispatch`. A failed run remains a failed Actions run with normal logs;
there is no failure suppression. After merge, dispatch it from the default
branch and verify completion before claiming scheduled coverage is exercised.

Measure queue wait separately from execution using Actions job `created_at`,
`started_at` and `completed_at`; use step timestamps and the script wall time
for execution comparisons. A shorter lane does not guarantee runner availability.

## Recover a run without a runner

GitHub can cancel a job because no hosted runner accepted it. The job then shows
as cancelled, the run as failed, and Edge skips the commit. `ci_recovery.py`
reads one run and names the cause of every job that did not pass:

```sh
python3 tools/ci/ci_recovery.py OWNER/REPO RUN_ID
```

It only sends GET requests. It never reruns, cancels or comments. The JSON names
the commit, run, attempts and affected jobs, then `verdict`, `action` and
`pending`. Exit status 0 means nothing is pending, 1 means evidence is pending
and 2 means the check could not finish.

| Verdict | Evidence | Next step |
| --- | --- | --- |
| `capacity` | The annotation says no hosted runner acquired the job, and it ran no step | Request one rerun of the failed jobs, if you are authorized |
| `capacity_repeated` | Two or more attempts ended that way | Stop retrying. Tell the CI owner and wait for capacity |
| `active`, `duplicate_active` | This run, or another one for the same commit, is in progress | Wait. Do not request another |
| `failure` | A step failed or the job timed out | Fix those jobs first, even if others got no runner |
| `user_cancelled` | The annotation says a person cancelled the run | Ask before any rerun |
| `superseded` | A newer PR head or a concurrency group replaced the run | Follow the newer run |
| `unknown` | Anything else, including only one of the two capacity signals | Inspect the job |

GitHub's "capacity constraints" notice appears on macOS jobs that pass, fail or
are cancelled. It is not evidence of a capacity failure.

To recover a commit on `main`:

1. Run the check and note the commit, run, attempt and job.
2. Look for a claim or comment from someone who is already recovering the run.
   Run the check again right before you request a rerun.
3. For `capacity`, rerun only the failed jobs, once:
   `gh run rerun RUN_ID --failed --repo OWNER/REPO`.
4. When the attempt finishes, run the check again. The commit is delivered only
   when `pending` is empty: hosted CI passed and the Edge release for that exact
   commit has all its files. A local pass never replaces either one.

When CI passed but Edge is still pending, `edge.state` says why:

| Edge state | Meaning |
| --- | --- |
| `missing` | No build of this commit was found. Wait for an Edge run in progress, or see "Produce an edge build" in `docs/edge-builds.md` |
| `packaged` | A run built the commit but has not published it. It may be waiting, failed or have publication turned off |
| `incomplete`, `wrong_commit` | The release is a draft, has unexpected files or targets another commit |
| `unknown` | Too many Edge runs have started since this CI run for the check to read them all, so it may have missed a build. Look for it in Actions |

Edge starts on its own after CI passes. An automatic Edge run shows the tip of
`main` as its commit, which can differ from the commit it builds. The check
therefore matches the release tag and artifact name. `unattributed_runs` and
`skipped_runs` list Edge runs that name no commit. The check does not download
the release; see "Verify it" in `docs/edge-builds.md` for checksums and
attestations.
