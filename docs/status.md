# Reading local terminal status

Status combines independent observations: the Git checkout, its pull request,
reviews and checks, and builds of shared branches. Read them together. A green
result in one field does not answer the questions represented by the others.
Installed versions can differ; use `taba status --help` and `?` in the live view.

## Read from checkout to delivery

1. **Which checkout?** REPO identifies the worktree directory. BRANCH shows
   its branch, or `⌂ main` for a detached checkout at the development ref.
2. **What differs locally?** `±` describes working-tree changes or an operation.
   `↑` and `↓` count commits against comparison refs, which can differ.
3. **What does the PR report?** Read its identifier and draft/conflict state,
   then checks, mergeability and reviews in that fixed order.
4. **What has built?** TEST and PROD observe configured shared branches,
   independently of the PR's check run. After merge, STATE names the build
   tier the PR is still waiting on.
5. **How current is this?** The header, refresh log and JSON distinguish
   recent observations, cached facts and unavailable evidence.

The repository table answers “what is checked out here?” The separate PR table
also tracks enlisted work no longer checked out. Services, next actions and
retirement observations have their own sections when available.

In an ad-hoc collection the header adds `ad-hoc`, the Markdown says so under
the title, and the JSON carries `"ad_hoc": true`.

## Outside a collection

In an ordinary Git checkout that belongs to no collection, `taba status` shows
that one repository as a collection of one, headed “standalone repository”:
the same live view, table, Markdown and JSON (`"standalone": true`), with the
repository row, its branch's PR, and the build columns. Its development tip
is origin's default branch, else `origin/main` or `origin/master` (without a
remote, the local `main` or `master`): `↓` counts against that tip, and `↑`
against the branch's upstream when it tracks one, else the tip. A tip that
does not resolve shows the counts as unknown.
A PR registry (`.wtc-prs`) or service declarations the checkout already has
show up as they would in a collection.

The checkout is only read. Status fetches nothing into it, uses its refs as
they are, and writes no snapshot, watcher lease or PR registry there; it does
not record merges or move a merged branch. Collection steps are left out: no
next actions, catch-up hint, retirement, enlist command, build hook or tunnel
policy. The forge cache it shares with collection status still refreshes.

Outside any Git repository status keeps its error. So do
`taba status <collection>`, `--all`, `--cached` and `--procs` outside a
collection, since each needs one; none of them starts the live view.

## Git columns and counts

| Representation | Meaning |
| --- | --- |
| `±3` | Three entries from Git's porcelain status, not three commits or a line count. |
| `·` in the working-tree column | Clean working tree. |
| `⚠` in the working-tree column | An operation is in progress without the unmerged-path conflict flag. |
| `✗` in the working-tree column | Git has unmerged paths in this checkout. |
| `↑2` | Two commits ahead of the upstream, or the development-ref fallback. |
| `↓1` | One commit behind the development tip or an open PR's base. |
| `↓1*` / `·*` | The behind count uses a collection-local base override. `?` in the live view lists each override's ref and reason. |
| `?` in the ahead or behind cell | Unknown: the comparison ref does not resolve (a remote not yet pushed or fetched, a mismatched `default_ref`), `HEAD` has no commits yet, or the worktree could not be read. The row stays; Markdown and JSON `diagnostic` say why. |
| `✗3` / `✗` in the behind cell | A local or PR conflict, retaining a nonzero behind count when available. A PR conflict does not imply a dirty checkout. |
| `[gone]` after the branch | Git reports the configured upstream missing. It does not establish remote preservation of local work. |

JSON names `ahead_ref`, `ahead_basis` (`upstream` or `development-tip`) and
`upstream_state`; `ahead_unknown` and `behind_unknown` mark a count left at 0
because its ref does not resolve or `HEAD` has no commits yet, and
`diagnostic` gives the reason in one fixed sentence, never raw Git output. A
worktree that cannot be read keeps a row marked `unreadable`; its siblings and
enlisted PRs still show, `unreadable` in the report names it, and the exit
status says the result is partial. Ahead and behind
need not use the same ref. Neither count is a changed-file count or a general
proof that work needs pushing. Raw counts can remain after squash landing.

## Read PR signals as a sentence

Wide PR tables label CHECKS / MERGE / REVIEWS; compact headings are C / M / R.
Each slot keeps its meaning even when another slot is unknown. Numbers use
the longest displayed identifier width; optional link space preserves alignment
when it fits, including rows without URLs.

| Slot | Representations |
| --- | --- |
| C — checks | `✓` success; `✗` failure/error; `●` pending/expected; `·` absent, unknown or unmapped. |
| M — mergeability | `✓` clean/mergeable; `✗` conflicting/dirty; `↓` behind; `⊘` blocked; `·` absent, unknown or another merge state. |
| R — reviews | `✓` approved; `✗` changes requested; `●` waiting; `✎` commented; `∅` no reviewers; `·` absent/unknown/none. |

`✓ ↓ ●` means “checks passed, behind base, review waiting.” `✗ ✓ ✓` means
“checks failed, clean mergeability, review approved.” Neither is a complete
merge decision. Checks can pass while review requests changes; an approval
can coexist with failing checks. A comment is not approval.

`◇` adds draft state. Wide repository cells put the conflict label and draft
marker after the three signal slots. A conflict warning remains visible even
with passing checks. Compact repository cells prioritize the draft/conflict markers and
identifier over optional signals where width permits. When signals fit,
draft state can use spare cells beside the PR number, keeping identifiers
and C/M/R aligned; the merge-slot `✗` carries conflict state without its long
label. If the complete representation cannot fit, prefix markers retain
state and identity before optional signals. In the PR table,
conflict takes priority over draft in STATE. A clean working tree can have a
conflicting proposed PR merge.

R is the **forge's review summary**, not the separate `taba review` gate.
Inspect current-head local review trust with `taba review status <repo> <pr>
--trusted-local`, and hosted reports/threads with `taba review activity <repo>
<pr>`. A completed bot check is not itself approval.

## PR checks versus TEST and PROD

PR C describes checks for the observed PR head. Shared-branch builds use a
separate tier mapping. The production branch comes from `production_ref`,
then `release_ref`. When neither is set, a development branch named `dev`
uses `master` for production; other development branches use themselves.
An empty `default_ref` falls back to `main` for this mapping.

When development and production resolve to different branches, TEST builds
the development branch and PROD builds the production branch. When they
resolve to the same branch, there is only a PROD tier and no TEST tier.
`origin/` prefixes are removed when matching these branch names.

| Configuration | Build tiers |
| --- | --- |
| `default_ref: origin/main`, no production/release ref | PROD: main only |
| `default_ref: origin/dev`, no production/release ref | TEST: dev; PROD: master |
| `default_ref: origin/main`, `release_ref: origin/release` | TEST: main; PROD: release |
| `default_ref: origin/main`, `production_ref: origin/main` | PROD: main only |

A project build hook can replace or refine the built-in provider. Columns
exist for reported observations and yield at narrower widths; a configured
tier with no reported build need not have a visible column.

| Build cell | Meaning |
| --- | --- |
| `T✓#105` | Successful development-tier build/run 105. |
| `P●#53` | Pending production-tier build/run 53. |
| `T✗#105` / `P✗#53` | Failed/error build observation. |
| `T·` / `P·` | No recognized result in an existing build observation. |
| `T○#104` / `P○#52` | The build commit is known not to contain this repository row's HEAD. The hollow circle replaces the ordinary result glyph. |

T/P identify tiers. The number identifies a provider build/run, not a PR.
A provider can have a link without a number. GitHub's aggregate may cover
multiple checks while its link names one available workflow run; inspect
the run or commit checks for detail. Unfetched commits make ancestry unknown,
rather than proving absence. JSON retains the result, SHA and optional
`head_in_build`. Passing builds do not independently verify deployment or health.
When containment is unavailable, the normal result glyph can still appear;
it does not establish that HEAD was included. Only `○` establishes known
exclusion. Inspect `head_in_build` in JSON for the distinction.

### After merge

In the PR table, merged entries no longer associated with their retained
branch use dots in C/M/R. STATE instead describes the first followed tier
that has not passed with the merge contained in its commit:

| STATE | Reading |
| --- | --- |
| `→ test` / `→ prod` | The observed build does not contain the merge yet. |
| `● test` / `● prod` | A containing build is pending. |
| `✗ test` / `✗ prod` | The tier failed or returned an error. |
| `? test` / `? prod` | Available facts cannot attribute the build to the merge. |
| `✓ built` | Followed, available tiers passed with the merge contained. |
| `merged` | Merged without a more specific established follow-up observation. |

Follow-up starts at the tier corresponding to the PR's base. An absent
recorded base falls back to the first tier; a recorded base no tier builds
is not followed through this mechanism. A missing recorded merge commit
leaves the entry plainly `merged`. Missing providers/tiers do not turn
`✓ built` into a universal release certificate.

A merged PR still associated with its retained branch instead shows
`⚠ catch-up`, `⚠ extra` for follow-up commits, or `unknown` landing evidence.
Such an on-branch PR row retains its recorded C/M/R observations; they are
not cleared merely because it merged, and are not a new post-merge gate.
Its title and JSON give the fuller explanation. Older merged entries move
behind the `a` archive toggle after the configured age; hiding does not delete.
Closed and declined PRs use the same archive age and `a` toggle as merged
entries; a GitHub closure archives only from a current observation, a
Bitbucket decline from any. Unmerged closures retain a `closed`/`declined` label and
show struck-through links and titles in supporting terminals, both before and
after they are archived. NO_COLOR keeps the textual state and links. The label
is the last known lifecycle, kept apart from refresh freshness: a closure the
provider reported at a valid past time, or a recorded Bitbucket decline, stays
`closed`/`declined` through a stale, deferred or failed recheck, with the
freshness mark (such as `d:7m`) before the title and the reason in help, until
a newer read observes the PR open again. A PR never observed, or a provider
observation without a valid time, is never shown as closed. Closed rows show no
check, merge or review signals; that history is not an active PR's state, and
they sort with completed work after review-ready PRs and drafts.
GitHub uses its closure date; Bitbucket uses
its last update conservatively, so later updates can delay archival. Missing,
malformed or future dates stay unarchived. A still-checked-out branch also stays
unarchived with the existing orphan warning; closure does not establish landing
or authorize discarding local work. Superseded entries retain their omission rule.
The archive lists the most recent terminal event first, across repositories:
the merge time of a merged PR, the provider's closure time of a closed one
(JSON `closed_at`). A Bitbucket decline is dated by the update that entered
its current declined state in the PR's activity log, from the same bounded
read that dates a Bitbucket merge; `updated_on` never stands in. Unlike a
merge, a decline can be reopened, so it is dated only when
`twg` reads with a known credential (a `TWG_BBC_TOKEN` environment token, an
identified `twg` profile login or a host read credential). That
read is cached under the PR's `updated_on` and serves later runs until a
reopen or re-decline changes `updated_on` (assumed from Bitbucket's
last-update field; not verified against a live provider) or the credential
changes. An incomplete or malformed reply is not cached: the next status run
retries it once, within the same request budget and cooldowns. Status
refuses a `twg` profile login it cannot identify (see
[forges.md](forges.md)), and `bb` does not report whether its activity list
was cut short, so under `bb` a decline stays unknown and costs no activity
read. The time is also unknown when the log shows a later reopen,
has an undated state update, fills its 200-entry page or cannot be read.
Rows with unknown or malformed times follow the dated ones, and equal or
unknown times keep a stable repository and number order.
Observation and refresh times never reorder the archive, and sorting makes no
forge calls.

## What is detected and supported

| Observation | Source and limits |
| --- | --- |
| Local Git | Branch/detachment, upstream, raw counts, porcelain changes, operations and unmerged paths. No forge needed. |
| PR discovery | Built-in `github.com` and `bitbucket.org` adapters, verified repository/branch matching and local enlistment. Unsupported origins do not invent an association. |
| GitHub PR checks | Status-check rollup. Observed failure wins; unfinished/unrecognized conclusions remain pending. Neutral/skipped conclusions count as settled positive observations. This is not an audit of required branch-protection rules. |
| Bitbucket PR checks | Commit statuses and applicable pipelines for the reported head. Incomplete collection cannot claim clean absence or success. |
| GitHub reviews | Review decision, latest reviews, requests and draft state distinguish approval, requested changes, comments, waiting and no reviewers. |
| Bitbucket reviews | Participant approval/changes-requested summary. An observed approval can summarize as approved even with other review work remaining. |
| Mergeability | GitHub's merge state, with explicit conflict taking precedence. Bitbucket can use a local prediction for exact reported source/base objects already available. This prediction fetches nothing and starts no merge. |
| Branch builds | GitHub branch-tip checks, Bitbucket Pipelines or a project build hook. Available local objects control containment attribution. |
| Runtime | Opt-in task declarations and runner observations: service state, readiness, address/login problems, resource hooks and exposure. |

Authentication, registered refs and available objects affect coverage. This
guide describes local terminal status; the [OpenClaw panel](openclaw.md)
has a separate renderer and gateway-managed workflow.

## Runtime and other sections

LOCAL groups task marks by service: `w/T b` can mean web with a tunnel, then
a background task. Default marks come from task names; uppercase default
tunnel marks indicate public/unknown exposure. Marks can be configured.
Color supplies state; SERVICES names the task, its most urgent member state,
addresses and providers, one line per service. States stay short: `checking`
while the runner starts and task state is not observable yet, `unknown` when
the runner could not be read, `config error` for a refused declaration, and
`no answer`, `login` or `failed` for observed trouble. An idle task that is
wanted (it was started, or a started task needs it) shows `waiting` while its dependencies are on their way, and `blocked`
when a dependency will not get ready by itself. `unconfigured` is a task that
is declared but not imported into this collection's runtime configuration; it
is neither a failure nor evidence that the task runs. Readiness begins with a
startup probe; an address with `[public]` says who can reach it, not that it
is healthy. Provisioned resources are distinct from running services.

Reasons and errors are not printed in the rows. When there are problems, a
`[d] Details` line counts them. `d` (or, with `--mouse`, a click on a
service's repo, name or state) opens the service details. They list each problem
once with the services it affects, its full evidence, exact target and the
observation time. They also list every service and tunnel with its address,
exposure and log command, and recommend the narrowest step. For a runner
problem, that means inspecting the runner's evidence, which does not mean a
restart is needed. Expired logins point to the provider's own login flow,
refused declarations to the repository (or, for the collection's own settings,
the collection) whose configuration to fix where the evidence points, and
no-answer to the task's log. For
a failure with no safe known fix, Enter asks the owning collection's agent to
investigate the captured target and evidence with the overridable
`svc.investigate` prompt. The view rereads the services first and sends nothing
when the problem changed or cleared, and it does not repeat a pending request.
A refresh keeps the selection on its problem and says when that problem cleared;
quitting status cancels an investigation that has not been sent.
Status never restarts, logs in, changes accounts or widens access. Plain
`taba status` output lists the same problems below the table, and
`taba status --json` carries each item's structured `diagnosis`: its `cause`,
`scope`, `detail`, `next` and `target`.

`n` opens explicit next-action choices; the view rechecks status before acting.
Displaying status does not dispatch an agent prompt. Retirement observations
separate preservation blockers from unknown coverage. `--procs` is a separate view of the processes in the collections' panes.

## Freshness, missing facts and controls

The live header shows refresh timing and the running CLI version. The open-PR
list of a repository is the only routine forge read for its pull requests. It
is read once and shared by every pane for 90 seconds on GitHub and 180 seconds
on Bitbucket, whose hourly allowance is much smaller. `WTC_FORGE_CACHE_AGE`
sets one age for both. A PR on the list takes its state, draft flag, head and
title from it; on GitHub also its checks, reviews and mergeability.

A PR missing from a current, complete list is no longer open. Status reads it
by number once per list to learn how it ended, and shows a read made by another
pane since that list instead of repeating it. That read, and the Bitbucket
activity read that dates a merge or decline, end the PR's future cost: they may
take the tokens routine reads leave in the shared budget, and wait up to one
refill for a token, so a merged PR settles on the next pass even while other
panes poll. A PR whose last observation is
closed, declined, or merged with settled checks is not read again by background
refresh. A reopened PR shows open again when it is back on the list. A merge
whose checks are still running is read once per list until they settle.
Recorded merges and declines are reused without any read. A Bitbucket decline
is recorded in `.wtc-prs` (`# declined-pr repo number updated-on
[declined-at]`) the first time a pass observes it. A current open list that
carries the PR again, even a capped one, shows it open and removes the record.
A failed list, one served stale after a refused read, or a provider cooldown
keeps the recorded decline. GitHub closures are not recorded; their last
observation is kept in the forge cache.

A PR that was never observed and is missing from a complete list cached before
the pass may be newer than the list. Status then reads the list again and shows
the PR from it without a read of its own. A list that still lacks the PR is not
read again for it, so the PR's own read gets the next token.

A list cut short by its page limit confirms nothing about the PRs beyond it.
Those keep their last observation, `deferred` with reason `list-truncated`, and
are not read on their own in the background; `r` reads each of them once. When
a list read is refused, every PR of that repository keeps its last observation,
`deferred` with the refusal as the reason. When a list read fails, the PRs keep it as `unavailable`. A Bitbucket
host without a REST credential reads PRs through its CLI only and has no open
list. Status reads its PRs by number instead, at most once per 90-second cache
age in a known credential context, and in every pass in an unknown one.

In the collection view, `r` explicitly reads every open-PR list of the pane
again, even when the lists are still current. It reads a PR on its own only
when the PR is missing from its list and its last observation is not a merge:
a closed or declined PR can have been reopened and merged between two lists.
A PR that the last complete list already lacked, and that has no final
observation, is read first, before any list: one that has ended needs no other
read, and one found open again is shown from that read, so `r` spends its
deadline on what settles something. `r` also reads the
checks of every open Bitbucket head again. It never waits for the shared
request budget: each read takes a token when one is left and goes through
without one otherwise, so `r` is counted against the budget but never held
back by it. A provider cooldown after a 429 defers it; a budget lock that
cannot be taken safely, or its own cancellation, still stops it. Repeated keys coalesce, and a
request made during collection runs immediately after that collection. Manual
Refresh is not delayed by the background interval. A 30-second phase budget
returns completed live observations alongside deferred outcomes for unfinished
records. It does not date their old facts as new reads. A PR without a turn
keeps its last observed state, marked deferred.

Bitbucket checks are read for the head commit the list reports, charging each
page, head-resolution request and redirect separately. Passed or failed checks
of an unchanged head are kept and not read again by background refresh. Pending,
incomplete or empty checks are read again after the 90-second cache age, since
a run may not have started yet. A rerun on the same head shows after `r` or the
next push. A short head that a read resolved to a full commit hash is kept for
good. Incomplete checks cannot claim success or absence; a known failure
for that exact head keeps its original observation time when fresh checks are
unavailable. Periodic collection still includes branch discovery, local refs,
runtime and build facts. A Bitbucket branch build comes from the shared recent
pipelines page, or from one read for that branch when the page does not cover
it. A finished (passed, failed or errored) build of the commit the fetched
`origin/<branch>` ref points at is kept, and background refresh reads that
branch again only once a fetch moves the ref; `r` reads it again after the
90-second cache age, so a rerun shows. Build reads stay routine reads under
`r` and leave the reserve. A repository on its base branch, or detached, with
no working branch and no PR row that is not archived, has its builds read at
most every 15 minutes in the background (`TABA_FORGE_CACHE_AGE`, when set,
applies instead).

Active PR state observations expire on screen using their original observation
time and the open-list age of their forge, even between background refreshes.
Expiry does not make a provider request or change saved evidence. Missing or
future observation times cannot establish currentness. Confirmed merges retain
their terminal authority; checks and reviews remain separate observations.

The PR STATE cell uses compact `s:age` (stale), `d:age` (deferred), and `u:age`
(unavailable) marks so titles remain visible. `never` means no known observation;
`?` means unknown age. The header shows a refresh in progress. `?` help and `l`
log provide the full last-known state, original observation time, actual admission
reason and retry time when known. Missing admission or budget reasons remain
unknown. Age can establish observation expiration, but never a provider rate limit. Existing landing warnings
remain visible. JSON adds `observation_reason` and `retry_at` without changing
the meaning of `observed_at`. Reading or rendering does not renew observations.
A read refused by the shared budget, a provider cooldown, a cache lock,
cancellation or a deadline names that reason; its older facts are `deferred`.
`observed_at` is the newest observation of the PR's state: a later open-list
confirmation of the same open state can supply it, without renewing freshness,
checks or reviews. When an enlisted PR's branch is checked out and its upstream
is gone, JSON reports `local_merge_evidence` (for example `upstream-gone; head
in origin/main`). That evidence is never a merge. It records nothing, schedules
no read and returns no worktree. A Bitbucket decline keeps archive treatment by
its closure time from any observation, even when the next read is deferred; a
GitHub close needs a current observation.

Interactive startup paints a loading frame before expensive collection or service
discovery; outside a collection, opening the standalone checkout runs Git behind
that frame too. Saved rows appear only after receiving scope validates. Their ages
come from the saved observation timestamps, including when cache files were
copied; missing or future timestamps remain unknown. Help, resize and quit work
while discovery or watcher admission is pending, and cached actions stay blocked
until watcher admission succeeds. Explicit one-shot and cached output flags keep
their existing contracts.

Focus and input are bounded positive hints, not proof of an attached viewer.
Without a current hint, the default full refresh interval is five minutes and
service observations have a one-minute safety interval. A recent hint enables
the normal 30-second full refresh and three-second service cadence for up to one
minute. Local declaration/identity changes and service-change signals can wake
observations sooner. Unchanged service declarations reuse validated local
inventory instead of running Git discovery on every service read. Working-tree
changes without a local change signal are caught by the bounded full refresh.
`WTC_STATUS_WATCH` and `WTC_STATUS_WATCH_BG` tune full refresh intervals; manual
`r` never waits for the budget, and keeps its coalescing and shared cooldown behavior.
Read-only identity requests share a process-local cache of at most 128 entries.
Each reuse rechecks current canonical paths, ownership, worktree and Git
configuration inputs; it does not reuse branch, working-tree, provider,
retirement or action facts. Registry and receiving scope validate at each
observation. When supported, trusted Git reports only its system/global config
paths for validation. Unknown provenance, includes, symlinks, unsupported Git or
environment overrides fall back to direct reads. No configuration values are
recorded by discovery. Resource coverage still requires measurement under the
actual configuration; isolated fixture settings do not establish that coverage.

No per-view host visibility command or unsupported attached-client API is used.
Painting, including key feedback and new observations, is capped at 30 frames
per second, so scrolling shows within a frame. An idle frame with an unchanged
view writes nothing. Input and collector work run independently, so the paint
cadence does not throttle manual refresh or provider admission.

If a shared cache or budget lock is unavailable, provider reads fail closed:
status reports deferred or unavailable observations instead of dispatching
without shared accounting. The same rule applies to background and one-shot
status reads; it does not increase provider limits.

Each forge has one request budget, shared by every status pane of the user. It
refills at about 70% of the forge's documented hourly limit, leaving the rest
for the same user's other tools: Bitbucket Cloud allows 1,000 requests an hour
per user on repository endpoints, so status refills one token every 5 seconds
(720 an hour) with a burst of 20; GitHub allows 5,000, so status refills one a
second (3,600 an hour) with a burst of 32. Every provider read (list pages,
checks, builds, PR details, redirects) takes one token or is deferred. Routine
background reads leave a quarter of the burst (5 Bitbucket tokens, 8 GitHub
tokens) for reads that settle a PR, and no token above that reserve stays
unspent while a routine read is deferred. A rate-limit response pauses that
forge for every pane for its `Retry-After`, or 15 minutes when it gives none.

### Forge strategies

`TABA_STATUS_FORGE_STRATEGY` chooses how a status process reads PR facts:

- `shared` (default): the open lists, shared cache, budget and scheduled
  reader described here.
- `batch`: each pane asks only for the PRs it shows. A Bitbucket
  repository's enlisted PRs are one
  `GET /repositories/{workspace}/{repo}/pullrequests?q=id=… OR id=…` with every
  state, and its GitHub PRs one GraphQL query, each for up to 40 PRs. Checks are read
  only for an open Bitbucket head. There is no budget and no scheduled reader:
  reads go through until a forge answers 429, which pauses that forge for every
  pane as above. A PR the answer lacks, or a failed batch, falls back to the
  shared path. Each answer is published to the shared cache, so a later
  fallback has the last observation. A Bitbucket PR that has ended is dated
  from its activity, once, as on the shared path; `updated_on` never stands in.

The two can run side by side: the strategy is per process, the cooldown is
shared.

### Forge usage

Every status process that takes a forge read through admission counts it in a
usage record per forge: reads that went through, reads the budget
or a cooldown held back, and 429 answers, per minute over the last hour. All
your status processes that share a temporary directory share these counts,
whichever forge account or configuration (`GH_CONFIG_DIR`, for example) they
use, so held-back reads and 429s stay visible in every pane for the hour, also
after the pause ends. The record holds only the counts. Separately, for each
forge login, status keeps the quota a forge last reported: GitHub's remaining and hourly limit
from the batch query, and Bitbucket's `X-RateLimit-Limit` where it is sent
(only for access tokens). Bitbucket's undocumented `X-Request-Count` is
recorded but not shown, since it jumps between responses. The status pane
shows this under its header after each refresh, for example
`forge batch · Bitbucket 66 calls/h · GitHub 2 calls/h, 4623/5000 left`, and
turns it to a warning while a forge is paused, or when reads were held back
or answered 429 in the last hour.
`taba status --profile` prints the same line. Only releases with this record
count, so on a machine that also runs older panes, or ran them within the last
hour, the numbers are low.

Background reads go through one scheduled reader per forge account instead of
racing each other for the budget. A pane registers each read that the shared
cache cannot answer (an open list, the final state of a PR, a Bitbucket head's
checks, a build, a branch lookup) in the account's queue; the same read asked by any
number of panes is one request. Whichever pane holds the queue's lock serves
it, for every pane, in this order: reads that settle a PR, then open lists,
then builds and checks that have not settled, then builds of repositories
idle on their base branch. Within one of these, a read the serving pane is
waiting for goes first. It publishes each answer to the shared cache. On
Bitbucket, the settling reads of several PRs of one repository are one
`q=id=… OR id=…` query; a query the forge finds too long is split, and a PR
the reply lacks, or a failed query, is read on its own. The reader serves until
the queue is empty, the next read finds no token it may take, or ten seconds
have passed, and the lock then passes to whichever pane asks next. No daemon
runs. A pane waits for its answer for up to one refill and a half, then shows
its older observation, deferred with the reason, and reads the answer from the
cache on its next pass. A request lives for one open-list age, and a queue holds
at most 512. A request carries its credential context, and a reader in another
context never reads it. Reads in an unknown credential context, `r`'s own
reads, and older releases still take tokens directly.
`WTC_FORGE_MIN_INTERVAL` replaces the budget with one read per that many seconds;
`0` turns it off. Older releases share the same budget file and lock; the
confirmation and waiter files they still write are ignored. A deferred PR that
was never observed shows its checks as
`UNKNOWN` (`·` in the interactive view), not pending, and names the actual
refusal reason and the earliest retry time instead of only `never-observed`.

Quit cancels discovery and watcher waits, selected PR/build provider reads,
the read-only build hook, guarded retirement Git reads, and queued
cache/admission waits. Snapshot publication
checks cancellation before committing each file. Already committed observations
remain authoritative. Filesystem I/O already in progress and arbitrary hook
descendants are not universally cancellable; this is not a promise of complete
collector process-tree cancellation.

```sh
taba status                 # interactive live view in a terminal
taba status --no-watch      # one pass
taba status --json          # raw observations and provenance
taba status --cached --json # completed snapshot; no Git or forge calls
taba status --local --json  # local preview; no forge calls
taba status --profile       # one pass, then where its time went (stderr)
```

`taba status --all` sweeps every collection in the workspace. A collection whose
context cannot be opened, for example because its generated environment names a
control root the receiving policy rejects, is listed under unreadable collections
with a fixed reason; the other collections are still read and their shared owners
refreshed. A local sweep also lists a collection whose checked-out repository has
no resolvable Git owner, naming that repository. Nothing in a rejected collection
is run, fetched or written. Such a partial sweep still prints its report, adds an
`unreadable` list to `--json`, and exits nonzero. A forge credential selection
that changes during the sweep ends it instead. Dirty worktrees are observed as
usual. `taba catch-up` keeps its own refusals and exit status.

`--forge` previews Git and forge facts without writing a completed snapshot. It
does not record merges, repair PR references or move any worktree; with
`--no-fetch` it changes no Git state at all. The status view's check before it
runs a selected next step uses the same preview.
`--cached` preserves the snapshot producer version and age; the live TUI shows
its own process version.

### Where a run spends its time

`taba status --json` adds a `profile` object to the output of a live one-shot
run, and `--profile` prints the same profile as a table on stderr after the
output. Stdout keeps its format, so `--profile` combines with `--json`, `--md`,
`--ansi`, `--local`, `--forge`, `--no-fetch` and `--all`. A bare
`taba status --profile` in a terminal prints one pass instead of opening the
live view. `--profile` refuses `--tui`, `--watch`, `--cached` and `--procs`,
which have no one-shot run to profile. The saved snapshot, and so `--cached`
output, carries no profile.
Under OpenClaw, `taba status <name> --json` carries the same shape per
collection; see [OpenClaw](openclaw.md#the-collection-in-the-control-ui).

The profile holds counts and durations only. It never contains command
arguments, repository or branch names, PR numbers, URLs, paths or credentials.

- `wall_ms` and `phases`: wall time from the start of the command, split into
  `fetch` (refreshing remote refs), `git` (reading worktrees and next steps),
  `forge` (pull request reads), `builds` (TEST and PROD providers), `services`,
  `publish` (writing the snapshot) and `other`. A phase nested in another
  pauses it, so the phases add up to the wall time.
- `forge_calls`: one entry per kind of read (`pr`, `open-prs`, `branch`,
  `activity`, `checks`, `build`, `auth`, `other`) and client (`gh`, `twg`,
  `bb`, `rest`, `other`), with `count`, `failed`, `total_ms` and `max_ms` (the
  slowest single call), the most expensive first.
- `budget`: the shared forge budget's decisions. `admitted` calls took a token,
  `deferred` ones found the budget spent, `skipped` ones found the forge
  cooling down after a rate limit, `rate_limited` calls were answered with one,
  and `cached` reads used a current shared observation without a call.
- `waits`: time a read that settles a PR waited for the budget to refill
  (`admissions`, `admission_ms`; an explicit refresh never waits), and time
  spent waiting for a cache lock held by another pane or process (`locks`,
  `lock_ms`).
- `reader`, present when the run asked a scheduled reader for anything:
  `scheduled` reads another pane's reader answered, `queued` reads left in the
  queue when the run stopped waiting, `led` reads this run made as the reader
  for other panes, and time spent waiting for another pane's reader (`waits`,
  `wait_ms`). The table adds a `reader:` line.

`outcome` is `complete` for a run that finished. A run whose collection fails,
is cancelled or times out still explains itself: with `--json` it writes its
partial profile to stderr as one line, `{"profile":{...}}`, with `outcome` set
to `failed`, `canceled` or `timed_out`; with `--profile` it prints the table.
When a run is cancelled or signalled, `active_phase` names the phase that was
running when it was stopped. On SIGINT or SIGTERM, a run with `--json` or
`--profile` cancels its reads, writes its partial profile once it has unwound
(or after two seconds at the latest) and exits with 128 plus the signal
number. Calls still running then count with their time so far, and
`in_flight` says how many there were.

```text
status profile: complete in 2.5s

PHASE     TIME
fetch     0.1s
git       0.3s
forge     1.2s
builds    0.7s
services  0.1s
publish   0.1s
other     0.0s

FORGE CALLS  CLIENT  COUNT  FAILED  TOTAL     MAX
open-prs     gh      1      0       1.0s      1.0s
build        gh      2      0       0.9s      0.5s

budget: 3 admitted, 0 deferred, 0 skipped (cooling), 0 rate limited, 0 cached
waits: admission 0.0s (0), lock 0.0s (1)
```

Normal status refreshes can fetch eligible remote refs, record final merged-PR
facts, and return eligible clean merged worktrees to the development tip under
the existing return policy. Set `WTC_STATUS_RETURN_MERGED=off` (or
`[status] return_merged = false`) to retain branches for inspection. Use the
local/forge preview modes or cached reads when you want their stated write
boundaries. None of this submits a new PR, merges one on the forge, or dispatches
an agent prompt merely because its row is displayed.

Dots collapse multiple raw states. A hidden column, clipped `…`, missing
observation and known failure are distinct. Widen the terminal or inspect
logs/JSON for detail. Color supports the text and position; it does not replace them.

`?` explains the view; arrows, Page Up/Down and Home/End scroll; `a` toggles
archived PRs; `q` quits. Repository, branch, PR and build cells are terminal
hyperlinks that open with the terminal's modifier-click. `NO_COLOR` keeps
links; `TERM=dumb` uses plain text.

While the live view runs with stderr on a terminal, anything written to stderr
by status or its child processes, including diagnostics the operating system
prints in a child before it starts its command, is kept out of the view: a
`stderr: N line(s)` line points to the end of the refresh log (`l`), which
shows the last 200 lines. Failed commands are still reported as errors in the
view. Stderr is restored when the view closes; a clean exit then says how many
lines were kept, and a failed one, or a status that closes before its live
view opens (`WTC_STATUS_WATCH=0`), prints them. A redirected stderr
(`2>file`) is left alone.

### Mouse, selection and copying

By default the live view does not capture the mouse. Dragging and
double-clicking select text with the terminal or multiplexer as in any other
program, and its normal copy shortcut copies. That selection covers the rows on
screen: the live view uses the alternate screen, which has no scrollback, and
a terminal may drop a selection when the cells under it are redrawn.

For the wheel, status asks the terminal whether it translates the wheel into
arrow keys on the alternate screen (DEC mode 1007, alternate scroll). If the
terminal reports the mode off, status turns it on, so each wheel step arrives as
↑/↓ and moves one row; status turns it off again when it exits or hands the
terminal to the selection view. A terminal that already has the mode on, or
that does not answer, is left unchanged; there the wheel follows the
terminal's own setting, and the keys always scroll.

`--mouse` captures the mouse instead, as before: the wheel scrolls in the
view (three rows per step), repository, branch, PR and build cells and the
refresh marker act on a left-button release on the cell where the button was
pressed (a drag never opens a link), and LOCAL marks show runtime text on
hover. Native selection then needs the terminal's selection modifier (for
example Shift- or Option-drag). `--no-click` disables those click targets,
not native links or wheel scrolling.

To copy rows outside the view, press `v`. The selection view leaves the live
screen and writes the complete current output, including rows outside the
viewport, to the terminal's normal screen with the time it shows. Select,
scroll and copy with the terminal or multiplexer; in a multiplexer pane its
own copy mode works too. That output stays as it is while you select. Enter,
`q` or `v` returns to the live view; Ctrl+C quits.

Refreshes already running continue meanwhile. Returning shows their results
with their original observation times; neither opening the selection view nor
copying reads the forge or starts another refresh. The written output remains
in the terminal's scrollback after you return, within the terminal's own
scrollback and clipboard limits.

Repository JSON facts expose `comparison_ref` and, for registered repositories
and unmanaged worktrees, `development_base`. These fields reflect a collection
override when one is set.
Repository rows stay one line each. A `*` after the `↓` count marks a count
taken against the override; an open PR's base replaces the comparison ref and
then the count is unmarked. The ref and reason are details: `?` in the live view
lists them once per distinct ref and reason, with any PR comparison ref. Plain
terminal output adds a blank line and one note line: the number of
overridden repositories, the `repo base show` command and as many of their
names as fit the width. Markdown,
JSON and `repo base show` retain the full reason.
TEST follows the effective base; PROD keeps the registry mapping above. See
[repository bases](repository-bases.md).
