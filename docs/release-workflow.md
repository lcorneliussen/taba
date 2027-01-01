# Release workflow

Release candidates and stable releases are cut by three GitHub Actions
workflows that the repository owner starts by hand. Nobody pushes a release
tag.

| Workflow | Starts with | Writes |
| --- | --- | --- |
| **Release prepare** (`release-prepare.yml`) | kind, version, cutoff commit, dry run | the `release/<version>` branch with one notes commit, and its pull request |
| **Release merge** (`release-merge.yml`) | version, reviewed head commit, dry run | the merge of that release notes pull request, and nothing else |
| **Release publish** (`release-publish.yml`) | version, merged notes commit, dry run | one `v<version>` tag, then the release built by `release.yml` |

**Dry run** is on by default: it runs every check, prints the plan in the run
summary and writes nothing. The decisions are made by `tools/release-workflow`;
the workflows collect the facts it reads and carry out its plan. Jobs that
read and decide have read permissions only; the jobs that write are small,
run after them, and run no repository code.

Edge builds are a separate workflow ([edge-builds.md](edge-builds.md)) and do
not take part in a release.

## Who can run a release

Starting a workflow is the authorization. The first job of each release
workflow, and of `release.yml`, calls `release-authorize.yml`. That job has no
permissions, no secrets and no checkout, and every other job waits for it. It
refuses the run unless:

- the repository is the canonical one, by name and by repository ID, and its
  owner has the expected account ID;
- the account that started the run is the repository owner, by login and ID,
  and the account that started this attempt (`github.triggering_actor`) is
  the owner too. A rerun uses the permissions of the account that started the
  run, so a rerun by anyone else is refused even for the owner's run;
- a release workflow was started by hand (`workflow_dispatch`) on `main`, and
  the workflow file that runs is that workflow's file on `main`;
- `release.yml` was either called by `release-publish.yml` started that way,
  or started by a pushed `v*` release tag of its own file.

No release workflow runs for pull requests, forks, comments or other
workflows' events. GitHub itself only lets accounts with write access start a
workflow by hand; the owner check narrows that to one account.

### What the check inside the files does not cover

The check lives in the workflow files on `main` and only decides what those
files do. It is not a branch or tag ruleset, and it cannot stop an account
with write access from:

- pushing to `main`, and so changing the workflows and the check itself;
- pushing a `v*` tag by hand; `release.yml` refuses to publish it unless the
  owner pushed it, but the tag exists;
- running a modified copy of a workflow from another branch. That copy gets
  the workflow token with whatever permissions it asks for, and repository
  secrets such as the Homebrew tap key.

Closing these needs repository settings, which the workflows do not change:
a branch ruleset for `main` and a tag ruleset for `v*` that only the owner
and GitHub Actions may bypass, and the tap key moved into an environment that
only `main` and `v*` tags may use. While the owner is the only account with
write access, the check in the files is what stands between a mistaken run
and a release.

## 1. Prepare the release notes

Inputs: `kind` (`rc` or `stable`), `version` without the `v`
(`0.2.12-rc.9`, `0.2.12`) and the full SHA of the cutoff commit.

The plan job has read access only. It refuses to go on unless:

- the version has the form of its kind, and is the next one: newer than every
  release tag, and for a release candidate exactly one above the highest
  candidate of that version (`rc.1` when there is none). A candidate after its
  stable release is refused.
- no `v<version>` tag exists.
- the cutoff is on `main`, and every CI push run of exactly that commit has
  completed successfully. A cutoff without a push run, such as a release
  notes merge made by the workflow token, is noted in the plan; publish runs
  CI at the release commit in any case.

It then assembles the notes with `release-notes cut <version>` in a worktree
of the cutoff and commits them on top of it. The commit may only add
`internal/taba/release-notes/<version>.md`; for a stable release it also
removes the consumed fragments under `unreleased/`. The summary shows the
plan and the assembled notes.

Without dry run, a second job pushes exactly that commit, checked against the
plan by its SHA, tree and parent, to `release/<version>` and opens the
pull request into `main`. It never force-pushes and runs no repository code.

| Rerun finds | Plan action | What happens |
| --- | --- | --- |
| no branch, no pull request | `create` | push the branch, open the pull request |
| the branch with the same notes on the same cutoff | `open-pr` | open the pull request only |
| an open pull request from the branch | `exists` | nothing |
| a merged pull request from the branch | `merged` | nothing; publish next |
| the branch with other content or another parent | refused | a maintainer decides: reuse it by opening its pull request, or delete it |

Two repository facts shape this job:

- GitHub Actions may open pull requests only when the repository allows it
  ("Allow GitHub Actions to create and approve pull requests"). If it does
  not, the job fails with a link to open the pull request by hand, and a
  rerun confirms it.
- A pull request opened with the workflow token starts no `pull_request`
  workflows. Closing and reopening it as a maintainer starts its checks.

## 2. Review and merge

The notes pull request is reviewed like any other: edit the notes on the
branch and run the local review (`taba review`, see
[review-agents.md](review-agents.md)). A pull request opened with the
workflow token has no checks until the owner closes and reopens it.

Then the owner starts **Release merge** with the version and the full SHA of
the reviewed head commit. It merges only the release notes pull request from
`release/<version>`, and only when all of this holds at that exact commit:

- the pull request is open, from this repository into `main`, at that head,
  and GitHub reports it mergeable;
- `main` is still the commit the branch starts from, and the branch is a line
  of commits without merges that only adds the notes (for a stable release,
  also removes the consumed fragments);
- the review evidence below is in place;
- a CI pull request run for the head has passed, every check run on the head
  has completed as success, neutral or skipped, and every commit status is
  success;
- nobody holds a work claim on the pull request (an expired claim counts as
  held until its writer releases it);
- no `v<version>` tag exists, and the version is the next one.

Without dry run, the `merge` job reads the pull request and `main` again and
merges only if neither moved, through the GitHub API with a merge commit and
the expected head SHA. The merge commit message ends with
`Release-merge-run: <run id>`. The job then checks that the merge commit's
parents are the planned base and the reviewed head. Rerunning after the merge
plans `merged` and does nothing. The workflow never approves a pull request
and does not bypass any review or merge rule.

The owner can still merge the pull request by hand with a merge commit under
the same conditions. The publish workflow later accepts the merge only with
this evidence:

- the newest review record on the pull request (the gate record line that
  `taba review status` reads) was posted by the repository owner or an
  organization member, not a bot;
- it reviewed the pull request's final commit (the full SHA), with verdict
  `pass` or `pass-with-notes` and no open blockers;
- every review thread is resolved, and no reviewer has a change request
  outstanding: a GitHub review that requests changes holds until that
  reviewer approves or it is dismissed, not merely until a later comment;
- the pull request came from `release/<version>` in this repository, and the
  merge commit's second parent is the reviewed commit;
- it was merged either by the repository owner, or by GitHub Actions in a
  **Release merge** run that the merge commit names. That run must be
  `release-merge.yml` started by hand on `main` of this repository, by the
  owner for both the run and the merging attempt, titled with this version
  and head, and its `merge` job must have succeeded exactly once. Any other
  account, bot or run is refused;
- the branch is a line of commits without merges that starts at the merge
  commit's first parent. The release then holds exactly the reviewed commit,
  and nothing merged into `main` during the review slips into it.

A review record posted later by anyone else, a newer round that is still
running, or a record of an older commit closes the gate.

## 3. Publish

Inputs: `version` and the full SHA of the merge commit of the notes pull
request. That commit stays the release commit even when `main` has moved on.

| Job | Permissions | Does |
| --- | --- | --- |
| `facts` | read | checks the version, the commit on `main`, the merged pull request, who merged it and its review evidence, that the merge changes only the notes, the notes heading and `release-notes check`, the CI push runs of the commit, and the existing tags and releases |
| `ci` | contents: read | the full CI workflow (`ci.yml`), called for exactly that commit with the same optional test key as a push run |
| `lifecycle` | read | the lifecycle check (`lifecycle-check.yml`) builds exactly that commit as exactly that version and runs the local-project flow |
| `gate` | read | collects the facts again and requires CI `success` and the lifecycle result `pass` for the same commit and version; a failed, cancelled or skipped CI, `fail`, `incomplete`, `error`, a skipped check or any other commit or version stops here |
| `tag` | contents: write | creates the lightweight tag `v<version>` at the commit through the API, unless it already points there |
| `publish` | contents: write | calls `release.yml` for the tag: notes validation, issue-state lint, provenance checks, GoReleaser and the Homebrew formula |

A merge made with the workflow token starts no CI push run, so publish does
not rely on one: it runs CI itself at the release commit. A push run of the
commit, when there is one, must also have passed; a failed or unfinished one
stops the run. The same holds for a release commit merged by hand earlier,
even when `main` has moved on since.

Without dry run only `tag` and `publish` write. A tag created with the
workflow token starts no workflow, so `publish` calls `release.yml` directly
instead of waiting for a tag push. `release.yml` checks out the tag, verifies
that it is the tagged commit, and refuses a release that already exists.

If `main` moved while the notes were in review, publish refuses the merge.
Revert the notes on `main` and run prepare again with a new cutoff: once the
notes file is gone from `main`, prepare ignores the earlier merged pull
request and opens a new one from a fresh `release/<version>`.

A tag is never moved. If `v<version>` points at another commit the run
stops. Rerunning after a partial failure finishes the release without
duplicates:

| Rerun finds | Tag | Release |
| --- | --- | --- |
| no tag | created | published |
| the tag at the commit, no release | kept | published |
| the tag at the commit and its release | kept | skipped |
| the tag at another commit | refused | refused |
| a draft release, or a release without its tag | refused | refused |

An existing release counts as published. If GoReleaser published the release
but a later step such as the Homebrew formula failed, a rerun does not repeat
it: update the formula by hand.

Pushing a `v*` tag by hand still starts `release.yml`, and it publishes only
when the owner pushed the tag. Runs for the same tag, from a push or from the
publish workflow, wait for each other.

## 4. Issues and milestones

The issue and milestone update for the release (`forge-triage
release-update`) is not part of the publish workflow yet. Once it is on
`main`, publish gains two jobs after the release: a dry run that records the
plan and its digest in the summary, and an apply job with `issues: write`
that passes that digest back (`-apply -expect <digest>`) so that a plan that
changed since the dry run is never applied. Until then the stable release
keeps the existing aftermath dry run in `release.yml`.

## Checking the tool locally

```sh
go test ./tools/release-workflow
```

The tests build throwaway Git repositories and read forge facts from JSON
fixtures: no network and no token. They also read the workflow files and
check their permissions, triggers, dry-run defaults, pinned actions, that
every job waits for the owner check, and that no script expands `${{ }}`
expressions and no write job runs repository code. The owner check and the
merge job's script run against synthetic contexts and a stub `gh`.

The tool runs on facts saved from a repository with read access:

```sh
GITHUB_REPOSITORY=owner/name bash tools/release-workflow/facts.sh <version> <sha> facts
go run ./tools/release-workflow publish -stage facts -version <version> -sha <sha> \
  -repo owner/name -main origin/main -tags facts/tags -runs facts/runs.json \
  -pulls facts/pulls.json -releases facts/releases \
  -comments facts/comments.json -threads facts/threads.json \
  -merge-runs facts/merge-runs.json -merge-jobs facts/merge-jobs.json
```

The merge plan reads its facts the same way, with `merge` as the fourth
argument of `facts.sh` and `merge -head <sha>` with `-checks`, `-statuses`
and `-claim` for the tool.
