# Release workflow

Five GitHub Actions workflows cut release candidates and stable releases and
update their issues and pull requests. The repository owner starts them by
hand. Nobody pushes a release tag.

| Workflow | Starts with | Writes |
| --- | --- | --- |
| **Release prepare** (`release-prepare.yml`) | kind, version, cutoff commit, dry run | the `release/<version>` branch with one notes commit, and its pull request |
| **Release merge** (`release-merge.yml`) | version, reviewed head commit, edit lease, dry run | the merge of that release notes pull request, and nothing else |
| **Release publish** (`release-publish.yml`) | version, merged notes commit, dry run | one `v<version>` tag, then the release built by `release.yml` |
| **Release update** (`release-update.yml`) | version, reviewed plan digest, edit lease, dry run | the issue and milestone updates of a published release, exactly as reviewed |
| **PR sync** (`release-pulls.yml`) | scope, reviewed plan digest, dry run | pull request milestones and labels, exactly as reviewed |

**Dry run** is on by default: it runs every check, prints the plan in the run
summary and writes nothing. The decisions are made by `tools/release-workflow`;
the workflows collect the facts it reads and carry out its plan. Jobs that
read and decide have read permissions only; the jobs that write are small and
run after them. They run no repository code, with one exception: the jobs that
update issues and pull requests run `tools/forge-triage` from the `main` commit
the workflow was started on.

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
- the cutoff is on `main`, it has a CI push run of exactly that commit, and
  every such run has completed successfully. A cutoff without a push run is
  refused. A merge made with the workflow token, such as a release notes merge
  by **Release merge**, starts no push run, so it cannot be a cutoff itself:
  choose a later commit on `main` whose push run passed.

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
- The checks of a pull request opened with the workflow token wait for
  approval. Choose **Approve workflows to run** in its merge box; an account
  with write access can do that.

## 2. Review and merge

The notes pull request is reviewed like any other: edit the notes on the
branch and run the local review (`taba review`, see
[review-agents.md](review-agents.md)). If the workflow token opened the pull
request, its checks start after **Approve workflows to run**. Mark the pull
request ready when the review has passed.

Then the owner reserves an edit on the pull request and starts **Release
merge** with the version, the full SHA of the reviewed head commit and the
lease ID of the reservation ([below](#reserve-the-pull-request)). It merges
only the release notes pull request from `release/<version>`, and only when
all of this holds at that exact commit:

- the pull request is open and not a draft, from this repository into `main`,
  at that head, and GitHub reports it mergeable. A dry run refuses a draft
  too;
- `main` is still the commit the branch starts from, and the branch is a line
  of commits without merges that only adds the notes (for a stable release,
  also removes the consumed fragments);
- the review evidence below is in place;
- a CI pull request run for the head has passed, every check run on the head
  has completed as success, neutral or skipped, and every commit status is
  success;
- the work claim of the pull request is the owner's active edit reservation
  with the given lease ID. A dry run without a lease ID accepts a pull request
  that nobody has claimed (an expired claim counts as held until its writer
  releases it); a dry run with one checks it like a merge;
- no `v<version>` tag exists, and the version is the next one.

Without dry run, the `merge` job reads the pull request, `main` and the record
of the reservation again. It merges only if the pull request is still open,
ready and unchanged since the plan read it (no push, comment, review or edit),
`main` has not moved, and the reservation is the one the plan checked and lasts
at least another minute. It merges through the GitHub API with a merge commit
and the expected head SHA. The merge commit message ends with
`Release-merge-run: <run id>`. The job then checks that the merge commit's
parents are the planned base and the reviewed head. Rerunning after the merge
plans `merged` and does nothing. The workflow never approves a pull request
and does not bypass any review or merge rule.

### Reserve the pull request

The reservation is the repository's normal one-writer record, made with the
**Work claim** workflow. From a clean checkout of `main`, with the number of
the pull request:

```sh
python3 -I tools/ci/work_claim.py OWNER/REPO NUMBER status
python3 -I tools/ci/work_claim.py OWNER/REPO NUMBER edit --checked-owner --apply
python3 -I tools/ci/work_claim.py OWNER/REPO NUMBER status --lease ID
```

Use `--checked-owner` only after checking that nobody else is writing to the
pull request. `edit` prints the lease ID and reserves the pull request for 15
minutes; do every other change first, then start **Release merge** with that
ID. When the run has finished, merged or not, release the reservation:

```sh
python3 -I tools/ci/work_claim.py OWNER/REPO NUMBER release --lease ID --apply
```

Release merge only reads the record. It never reserves, renews, releases or
takes over one. A renewal or any other change to the pull request during the
run stops the merge, and so does a reservation that runs out. Release your
expired reservation, reserve a new edit and start the workflow again with the
new lease; rerunning only the failed job keeps the old one. If someone else
holds the claim, wait for them to release it.

The owner can still merge the pull request by hand with a merge commit under
the same conditions, reservation included. The publish workflow later accepts
the merge only with this evidence:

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
| `issue-plan` | read | plans the issue and milestone update and adds it, with its digest, to the run summary ([below](#4-issues-and-milestones)); changes no issue |

A merge made with the workflow token starts no CI push run, so publish does
not rely on one: it runs CI itself at the release commit. A push run of the
commit, when there is one, must also have passed; a failed or unfinished one
stops the run. The same holds for a release commit merged by hand earlier,
even when `main` has moved on since. Only prepare insists on a push run.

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
it: update the formula by hand. Every rerun for a published release plans the
issue update again. If only `issue-plan` failed, the release is out: rerun
that job, or start **Release update** as a dry run.

Pushing a `v*` tag by hand still starts `release.yml`, and it publishes only
when the owner pushed the tag. Runs for the same tag, from a push or from the
publish workflow, wait for each other.

## 4. Issues and milestones

After a release, closed issues it delivers change their release label (and for
a stable release get a delivery comment), and the milestone and the
planning-views issue are brought up to date. `forge-triage release-update`
decides what changes; its rules are in
[its README](../tools/forge-triage/README.md#release-update). No workflow
writes any of this on its own: a person reviews a plan, and only that plan is
applied.

### Plan

The `issue-plan` job of **Release publish** reads the forge and adds two
things to the run summary: the plan's digest with the next steps, and the full
report of every planned change and every issue left alone, with the reason.

- In a dry run before the release, the tag does not exist. The job sets it in
  a throwaway clone on the runner, at the commit to be released, and plans
  from there. Nothing is pushed. The plan shows early what needs correcting;
  it cannot be applied.
- After publication, and in any run for a release that is already published,
  the plan uses the real tag. The job first checks that the repository has the
  tag at that commit and a published release for it.

Read every change. The plan follows labels, milestones and linked pull
requests, so an issue with a missing label or link can be planned wrongly.
Correct it on the forge and plan again with a dry run of **Release update**.

### Apply the reviewed plan

1. Copy the digest of the plan you reviewed.
2. If the plan changes the planning-views issue (the summary says so), check
   that nobody else is writing to it and reserve it:

   ```sh
   python3 -I tools/ci/work_claim.py OWNER/REPO NUMBER edit --checked-owner --apply
   ```

3. Start **Release update** from `main` with the version, the digest, the lease
   ID that command prints, and dry run off.
4. Release the reservation when the run has finished:

   ```sh
   python3 -I tools/ci/work_claim.py OWNER/REPO NUMBER release --lease ID --apply
   ```

The `plan` job (read only) plans again and refuses unless the release is
published, the plan still has exactly the reviewed digest, and the lease is
the repository owner's active edit reservation on the planning-views issue
with at least nine minutes left. A reservation lasts 15 minutes; if the run
waits for a runner, renew it with `renew --lease ID --apply`. The lease ID
stays the same.

The `apply` job (`issues: write`) repeats those checks, then runs
`release-update -apply -expect <digest>`. That plans once more from a fresh
read and stops before any write if the digest differs. Before each write it
reads the item again and skips one that changed or that another writer has
claimed. Its report, with the result of every change, is added to the summary.

Any change that affects the plan, such as an issue closed in the meantime,
gives a new digest, and so does a partly applied plan. Then start a new dry
run, review what is left and apply its digest. Changes already made are not
repeated.

A `v*` tag pushed by hand runs `release.yml` alone, without this plan. Start
**Release update** as a dry run afterwards; a stable tag also still gets the
older `aftermath` dry run in its summary.

### Pull requests

The release's pull requests get its milestone in a separate step, with its own
digest. Publish and every **Release update** plan add a second report to the
run summary: the pull requests the tag contains whose milestone or labels
differ ([rules](../tools/forge-triage/README.md#pr-sync)). The digest of the
issue plan does not cover it, and applying one leaves the other alone. If the
report fails, the summary says so and the issue plan goes on.

1. Read the report. Correct a wrong change on the forge: the linked issue, its
   milestone, or the `internal-tooling` label.
2. Copy its digest and start **PR sync** from `main` with the release tag as
   the scope, that digest and dry run off. The release must be published.

The `plan` job (read only) plans again and refuses another digest. The `apply`
job can write pull requests but not issues (`pull-requests: write`,
`issues: read`). It checks the owner again, plans once more from a fresh read,
and skips a pull request that changed, whose issues changed, or that another
writer has claimed. A skipped one fails the run: start a new dry run and review
what is left.

Nothing else writes this metadata. On a pull request, `pr-milestones.yml` only
reports a difference; it has read permissions and runs no write for anyone. To
sync open pull requests, or for the one-time backfill, start **PR sync** as a
dry run with scope `open`, `merged` or the numbers, and review it the same way.

## Checking the tool locally

```sh
go test ./tools/release-workflow
```

The tests build throwaway Git repositories and read forge facts from JSON
fixtures: no network and no token. They also read the workflow files and
check their permissions, triggers, dry-run defaults, pinned actions, that
every job waits for the owner check, that no script expands `${{ }}`
expressions, and that only the jobs updating issues and pull requests run
repository code among those that write. The owner check, the merge job's
script and the steps of both updates run against synthetic contexts and stubs.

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
and `-claim` for the tool. To check a reservation as a merge does, add
`-lease <id> -owner-id <account id> -live`.

To see the issue plan for a release that does not exist yet, or for a
published one, name an empty output directory. Both only read the forge:

```sh
GITHUB_REPOSITORY=owner/name bash tools/release-workflow/issues.sh <version> planned issues <sha>
GITHUB_REPOSITORY=owner/name bash tools/release-workflow/issues.sh <version> published issues
go run ./tools/release-workflow issues -version <version> -repo owner/name -plan issues/plan.json
```

Add `-planned` to the last command for a release that is not published.
