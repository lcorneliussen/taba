# Release workflow

Release candidates and stable releases are cut by two GitHub Actions
workflows that a maintainer starts by hand. Nobody pushes a release tag.

| Workflow | Starts with | Writes |
| --- | --- | --- |
| **Release prepare** (`release-prepare.yml`) | kind, version, cutoff commit, dry run | the `release/<version>` branch with one notes commit, and its pull request |
| **Release publish** (`release-publish.yml`) | version, merged notes commit, dry run | one `v<version>` tag, then the release built by `release.yml` |

Starting a workflow is the authorization, so both run only from `main` and
only for someone with write access to the repository. **Dry run** is on by
default: it runs every check, prints the plan in the run summary and writes
nothing. The decisions are made by `tools/release-workflow`; the workflows
collect the facts it reads and carry out its plan.

Edge builds are a separate workflow ([edge-builds.md](edge-builds.md)) and do
not take part in a release.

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
  completed successfully.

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

- GitHub Actions may open pull requests only when the repository allows it.
  If it does not, the job fails with a link to open the pull request by hand,
  and a rerun confirms it.
- A pull request opened with the workflow token starts no `pull_request`
  workflows. Closing and reopening it as a maintainer starts its checks.

## 2. Review and merge

The notes pull request is reviewed like any other: edit the notes on the
branch, run the local review (`taba review`, see
[review-agents.md](review-agents.md)) and merge it with a merge commit while
`main` is still at the commit the branch starts from. The publish workflow later accepts
the merge only with this evidence:

- the newest review record on the pull request (the gate record line that
  `taba review status` reads) was posted by the repository owner or an
  organization member, not a bot;
- it reviewed the pull request's final commit (the full SHA), with verdict
  `pass` or `pass-with-notes` and no open blockers;
- every review thread is resolved, and no reviewer's latest GitHub review
  requests changes;
- the pull request came from `release/<version>` in this repository, was
  merged into `main` by a person, and the merge commit's second parent is the
  reviewed commit;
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
| `facts` | read | checks the version, the commit on `main`, the merged pull request and its review evidence, that the merge changes only the notes, the notes heading and `release-notes check`, the CI push runs of the commit, and the existing tags and releases |
| `lifecycle` | read | the lifecycle check (`lifecycle-check.yml`) builds exactly that commit as exactly that version and runs the local-project flow |
| `gate` | read | collects the facts again and requires the lifecycle result `pass` for the same commit and version; `fail`, `incomplete`, `error`, a skipped check or any other commit or version stops here |
| `tag` | contents: write | creates the lightweight tag `v<version>` at the commit through the API, unless it already points there |
| `publish` | contents: write | calls `release.yml` for the tag: notes validation, issue-state lint, provenance checks, GoReleaser and the Homebrew formula |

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

Pushing a `v*` tag by hand still starts `release.yml` as before. Runs for the
same tag, from a push or from the publish workflow, wait for each other.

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
check their permissions, dry-run defaults, pinned actions, and that no script
expands `${{ }}` expressions and no write job runs repository code.

The tool runs on facts saved from a repository with read access:

```sh
GITHUB_REPOSITORY=owner/name bash tools/release-workflow/facts.sh <version> <sha> facts
go run ./tools/release-workflow publish -stage facts -version <version> -sha <sha> \
  -repo owner/name -main origin/main -tags facts/tags -runs facts/runs.json \
  -pulls facts/pulls.json -releases facts/releases \
  -comments facts/comments.json -threads facts/threads.json
```
