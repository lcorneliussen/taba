# forge-triage

Scripts that give triage the same view of the forge every time
([#710](https://github.com/lcorneliussen/taba/issues/710), part of the
issue-state contract in [#709](https://github.com/lcorneliussen/taba/issues/709)).
Run them from the repository root with a checkout whose tags are fetched:

```sh
git fetch --tags origin
now=/tmp/triage-$(date +%F).json
last=/tmp/triage-2026-12-04.json   # the previous triage's snapshot
go run ./tools/forge-triage snapshot -o "$now"
go run ./tools/forge-triage release-map -snapshot "$now"
go run ./tools/forge-triage delta -snapshot "$now" -since "$last"
go run ./tools/forge-triage report -snapshot "$now" -milestone 0.2.12
```

`snapshot` reads the forge through `gh api graphql`. Every other command
works from a snapshot file, the release notes and the checkout's Git history,
so it gives the same answer for the same inputs. The exceptions are
`release-update`, `pr-sync` and `aftermath` without `-snapshot`: they take
their own snapshot. Only their `-apply` writes to the forge.

## Commands

**`snapshot`** writes the complete, paginated inventory to one JSON file:
issues with every comment and their close and reopen events; PRs with their
closing references, the issues their body names, their milestone and labels,
head branch and merge commit; the repository's milestones and labels; and the
checkout's tags. `observed_at` is the time the read started; use it, or the
file itself, as the next triage's cutoff. `-repo owner/name` picks the
repository (default `lcorneliussen/taba`).

**`release-map`** maps each issue to the first version that contains its work,
from two sources:

- *notes*: the release-note files `internal/taba/release-notes/<version>.md`
  that link the issue from a list entry (prose paragraphs also mention issues
  that remain open, so they do not count), and unreleased fragments
  `unreleased/<issue>-<slug>.md`;
- *forge*: merged PRs, linked to an issue by a closing reference or by an
  issue-named head branch (`<n>-slug`, `issue-<n>-slug`, optionally under a
  `prefix/`), resolved to the first release tag whose history contains the
  merge commit (what `git tag --contains` answers). A closing reference to an
  issue of another repository does not count, here and in `delta`.

Release tags are `vX.Y.Z` and `vX.Y.Z-rc.N`; an rc maps to its version
(`v0.2.12-rc.3` → `0.2.12`). Edge tags and other tags are ignored. When both
sources answer and differ, the entry carries a `disagreement`; Git containment
is taken as the version. Issues named by notes or PRs that the snapshot lacks
are listed as unknown.

Each entry also has a `delivery`:

| Delivery | Meaning |
|---|---|
| `none` | open, no merged work |
| `partial` | open with merged work: a slice, with acceptance remaining |
| `awaiting-release` | `status:awaiting-release`, merged work, no stable tag contains it |
| `prereleased` | `status:prereleased`, merged work, no stable tag contains it |
| `shipped` | closed as completed, its version has a stable tag |
| `closed-unreleased` | closed as completed, no stable tag contains it and no release label |
| `closed-unlinked` | closed as completed with no linked PR or note |
| `not-planned` | closed as not planned or duplicate |

and `flags` for the cases manual triage kept tripping over: `branch-only` (a
PR linked only by its branch name), `closed-without-pr`, `reopened`,
`reopened-after-release` (reopened after the stable release that contained
its work) and `missing-commit` (a merge commit the checkout does not have).
An open issue is never `shipped`. A closed issue is `awaiting-release` or
`prereleased` by its label until a stable tag contains its work (#709 rule 4);
an open issue with one of those labels breaks that rule, and lint reports it. `-json` writes the full map.

**`delta -since <time|snapshot>`** lists issues and PRs that are new or
changed since the cutoff, with who filed them. Given the previous snapshot it
also names what changed (state, milestone, labels). It lists new comments on
issues whose work had already merged, excluding planning, claim and delivery
comments, so triage can split new requests into their own issues.

**`report`** writes one Markdown table per milestone: each issue's state,
labels, first containing version, delivery, merged slices and its last
delivery note (a delivery checkpoint, a released claim or a comment with a
`Remaining:` list). Open issues without a milestone come last.
`-milestone X.Y.Z` limits it to one milestone.

## release-update

`release-update <tag>` brings issue labels, milestones and the release facts in
their text up to date after a published prerelease (`vX.Y.Z-rc.N`) or stable
release (`vX.Y.Z`)
([#712](https://github.com/lcorneliussen/taba/issues/712)). It is a dry run
unless `-apply` is given, and `-apply` belongs in the release workflow or to
someone with release authorization:

```sh
go run ./tools/forge-triage release-update -snapshot "$now" v0.2.12-rc.3        # dry run, offline
go run ./tools/forge-triage release-update -json v0.2.12-rc.3 > plan.json        # dry run from a fresh snapshot
go run ./tools/forge-triage release-update -apply -expect "$digest" v0.2.12-rc.3 # writes
```

An issue counts as contained in the tag when the commit of every merged PR
linked to it (closing reference, issue-named branch, or `-evidence`) is in the
tag's history. It is complete in the latest of those PRs' first releases, not
the first one. A closed issue with work after the tag is left alone. An issue
whose merge commit the checkout lacks, or that has no linked PR, is listed and
never written.

**Prerelease.** For each closed, completed issue complete in an rc of this
version: set milestone `X.Y.Z` if it has none, and replace
`status:awaiting-release` with `status:prereleased`. Open issues with slices in
the tag are listed with their `status:in-progress` label and whether a
`Remaining:` list is stated. They stay open.

**Stable release.** For each closed, completed issue complete in this version:
set a missing milestone, post one delivery comment naming the version (unless
one exists) and remove `status:awaiting-release` and `status:prereleased`. A
release label left on an issue completed in an earlier version is removed,
without a comment. Open issues still in the milestone are listed with a
proposal (the next open version milestone, or none). The milestone closes,
with the release date as due date, once it holds no open issue. Docs pinning an
older install version are listed for filing as issues.

**Generated text, both kinds.** The milestone description (version, latest
prerelease, counts of closed, prereleased, awaiting and open issues, when it
closes) and the body of the planning-views issue (`-views`, default
[#722](https://github.com/lcorneliussen/taba/issues/722); `0` skips it) are
filled from templates in `templates.go`. The default `-views` applies only to
this repository; elsewhere pass the number. The issue must be open and titled
"Planning views". A stable release points the views at the next open version
milestone. Anyone editing either text by hand loses the edit at the next
release.

What it never does: create or delete milestones, move an issue that already
has a milestone, set a milestone on a `planning:human` issue, close or reopen
an issue, change an open issue other than the planning views, or touch
other `internal-tooling` issues, planning labels or claim records. It lists each issue
it would otherwise update but leaves alone, with the reason. Issues whose work
the tag does not contain are not part of the update. Reasons cite the numbered expectations of
[#709](https://github.com/lcorneliussen/taba/issues/709), which the lint table
below also lists.

**Applying.** `-apply` refuses `-snapshot`. It takes a fresh snapshot, checks
every release tag in the checkout against the forge's tags (a local-only tag
is ignored; a tag that points elsewhere stops the run) and plans again. The
plan has a `digest`: with `-expect DIGEST` the run stops before any write
unless the new plan matches the one reviewed in the dry run. Just before
writing, it rereads each issue and milestone. An issue whose state, milestone
or delivery and planning labels changed since the plan is left as it is. So is
text changed by someone else, or an item under another writer's work claim:
an active or expired lease of `tools/ci/work_claim.py`, or a manual `Claim:`
comment that does not end with `State: released.`. Pass each lease the caller
holds with `-lease ID`. Every write checks its target first, so applying
twice, or replaying an old plan, writes nothing new. The milestone and the
planning views are written only after every issue write succeeded. If
anything failed or was skipped, the run exits non-zero and reports each
action's result. A rerun finishes the job.

**Evidence.** Some links cannot be derived from the forge: a PR that
implemented an issue it does not reference, or a merge commit that was never
fetched while an equivalent commit (same change, a verified ancestor of the
release) is. `-evidence FILE` adds them after review, each with a reason that
the report repeats:

```json
{
  "links": [{"issue": 48, "pulls": [149], "reason": "named by the delivery comment"}],
  "equivalents": [{"pull": 148, "commit": "<40-character SHA>", "reason": "second parent of the absent merge, identical tree"}]
}
```

An entry that does not hold stops the run: a PR that is not merged, an
equivalent for a merge commit the checkout has, or a commit it lacks.

## pr-sync

`pr-sync` compares the milestone and labels of pull requests with the issues
and releases they belong to
([#752](https://github.com/lcorneliussen/taba/issues/752)). It is a dry run
unless `-apply` is given:

```sh
go run ./tools/forge-triage pr-sync -snapshot "$now" -scope v0.2.12-rc.9   # dry run, offline
go run ./tools/forge-triage pr-sync -scope 12,34 -json                     # dry run from a fresh snapshot
```

| Pull request | Expected |
|---|---|
| labelled `internal-tooling`, or every issue it closes or references is | the label, no milestone |
| merged, its merge commit in a release tag | the version of the first tag that contains it; an rc counts as its version |
| merged on main, in no tag | the version main is building: that of the latest tag while it is an rc, otherwise the next open version milestone |
| merged into another branch, not on main yet | nothing until main or a tag contains it |
| open or draft | the milestone of the issues it closes or references; none if they have none |
| closed without merging | nothing |

No pull request carries a `status:*` or `planning:*` label.

The issues of a pull request are its closing references, the issue its branch
is named after, and those its body names after a word such as `Closes`, `Refs`,
`Part of` or `Implements` at the start of a line or sentence. The body is read
as Markdown: mentions in prose, quotes, code and HTML comments do not count,
nor do other repositories.

When the milestone cannot be derived, the PR is listed for a decision and its
milestone stays as it is: its issues target different releases (or one is
internal tooling and another is in a milestone), it names no issue, its issues'
milestone is closed, the merge commit is absent from the checkout, the
version has no milestone, or the tooling path check would reject its label.
`pr-sync` never creates a milestone. A PR of an old version without one is
listed under "No milestone expected".

**The `internal-tooling` label** is only proposed when the tooling path check
(rule 14, [#753](https://github.com/lcorneliussen/taba/issues/753)) would
accept it. Every path the PR changes, from the merge base with its base branch
(for a merged PR, with the merge commit's first parent) to its head commit,
must be in `tools/ci/internal-tooling-paths.txt` as `-main` holds it, and every
issue its title or body mentions anywhere must be `internal-tooling`. If a path
or issue fails, or the head commit, the allowlist or the full history is missing
from the checkout, the PR is listed for a decision instead: split it, or give it
a milestone through its issues. The plan records the head, the merge base and
the allowlist it checked, so the digest changes with any of them.

`-scope` picks the pull requests: `all` (open and merged, the default),
`open`, `merged`, numbers, or a release tag. A tag means the PRs it contains
whose first release is of that version; earlier ones belong to earlier
versions. `-main` names the ref that counts as main (default `origin/main`).

**Applying.** `-apply` belongs in the **PR sync** workflow, which only the
repository owner can start ([release workflow](../../docs/release-workflow.md#pull-requests)).
It refuses `-snapshot` and needs `-expect` with the digest of the reviewed dry
run. The digest covers the scope, every change and the state it was derived
from. It plans again from a fresh snapshot with verified tags and stops before
any write if the digest differs. Before writing to a pull request it reads it
again, with its links, the issues the change was derived from and, for a
tooling label, its head commit, base branch and mentioned issues. It leaves the
pull request as it is if any of them changed or another writer holds its work
claim. The apply run then exits non-zero; review a new dry run to finish.
Applying a plan twice writes nothing the second time. The dry run does not read
the claims of pull requests.

**Backfill** is a run with scope `merged`, in the same two steps.

## aftermath

`release-update` supersedes `aftermath`. It stays until the release workflow
runs `release-update`.

`aftermath <X.Y.Z>` lists what follows a published stable tag
([#712](https://github.com/lcorneliussen/taba/issues/712)). It is a dry run
unless `-apply` is given, and `-apply` is only for someone with release
authorization:

```sh
go run ./tools/forge-triage aftermath -snapshot "$now" 0.2.12   # dry run
go run ./tools/forge-triage aftermath -apply 0.2.12              # writes; takes a fresh snapshot
```

- **Close**: issues labelled `status:awaiting-release` or
  `status:prereleased` whose work the stable release contains (every slice is
  first in this version or earlier). Under #709 these are closed already;
  `-apply` posts one delivery comment naming the version and removes the
  label. An open issue with such a label (it breaks rule 4) is also closed as
  completed, between the comment and the label removal, so a rerun after a
  failed write finishes the job. An open issue that carries
  `status:in-progress`, or whose last delivery note has a `Remaining:` list, is
  never closed, whatever other label it has. `-apply` rereads each issue and
  the milestone before writing: one that changed since the plan is left as it
  is and reported, and the milestone stays open.
- **Still open in the milestone**: each with a proposal, the next open version
  milestone or none. Nothing is moved; an issue labelled `planning:human`
  needs a human decision.
- **Partial**: open issues outside the milestone with slices in this release;
  they stay open and state what remains.
- **Milestone**: closed with its due date set to the release date once it
  holds no open issue; otherwise it stays open and the report says why.
- **Planning views**: which milestone and rc the pinned planning views
  ([#722](https://github.com/lcorneliussen/taba/issues/722)) should point at.
  This is a reminder until those views exist.
- **Docs drift**: `README.md` and `docs/` lines that pin an older install
  version (`taba@X.Y.Z`, `--cli-version X.Y.Z`, `"github:lcorneliussen/taba" =
  "X.Y.Z"`). File them as issues; the aftermath edits no docs.

`-apply` always plans from a fresh snapshot and rereads each issue and the
milestone before it writes. The delivery comment carries a marker, so running
it twice is safe: the second run finds nothing to do. If a write fails, the
milestone stays open. The release workflow runs the dry run after a stable
tag is published and adds it to the run summary; it never applies.

## lint

`lint` checks the issue, milestone and label states that
[#709](https://github.com/lcorneliussen/taba/issues/709) expects, and reports
each violation with its rule, the issue or milestone, and a suggested fix
([#711](https://github.com/lcorneliussen/taba/issues/711)). Errors fail the
run; warnings do not. Lint never writes to the forge: fixes go through triage
or the release aftermath.

```sh
go run ./tools/forge-triage lint -snapshot "$now"                       # the whole contract
go run ./tools/forge-triage lint -snapshot "$now" -release v0.2.12      # the release gate
go run ./tools/forge-triage lint -offline                               # release-note files only, no network
```

It runs in these places:

- **Daily CI** (`.github/workflows/forge-lint.yml`, also on demand): takes a
  snapshot and checks the whole contract. Errors fail the job; the report is
  the job summary.
- **Pull requests** (`.github/workflows/pr-milestones.yml`): `pr-sync` for that
  one pull request, as the job summary and a warning. It has read permissions
  only and never fails on a finding.
- **Release workflow**: before a tag is published, `-release <tag>` checks that
  every issue that version's release notes deliver has the version's milestone,
  and that every delivered issue in the milestone (closed as completed, or
  labelled `status:awaiting-release` or `status:prereleased`) is named by them.
  A stable tag fails on errors; for an rc every finding is a warning.
  An earlier rc's note may describe a part of an issue that is still open; the
  report lists it as partial work (`partial_references` in `-json`), not as a
  finding. The stable note is cumulative: it must itself name every delivered
  issue, and naming an open issue with work remaining is an error.
- **Pre-commit, offline**: `-offline -staged` checks only the release-note
  files staged for the commit, with no network, so another change's notes or
  someone else's forge state never block a commit. Install the hook once per
  clone with `git config core.hooksPath .githooks`; it returns at once when no
  release notes are staged. It reads the working-tree content of the staged
  files, so stage the whole file.

| Check | Rule | Severity | Expectation |
|---|---|---|---|
| `milestone-title` | 1 | error | A milestone names a release version X.Y.Z; no rc milestones. |
| `milestone-version` | 2 | error | An issue whose completed work is in a published tag has that version's milestone. |
| `closed-unlinked` | 3 | warning | An issue closed as completed has a merged PR or a release note. |
| `remaining-stated` | 3 | warning | An open issue with merged slices states what remains in a Remaining: list. |
| `delivery-note-remaining` | 3 | warning | A delivery note that keeps an issue open contains a Remaining: list. |
| `looks-finished` | 3 | warning | An open issue whose merged slices are all on main, with no claim and nothing remaining, looks finished. |
| `in-progress-label` | 3 | warning | An open issue with a claim or merged slices carries status:in-progress. |
| `release-label` | 4 | error | A closed, completed issue with a milestone carries status:awaiting-release or status:prereleased until a stable release contains its work, and neither after. |
| `one-delivery-label` | 4 | error | An issue carries at most one delivery label. |
| `delivery-label-state` | 5 | error | status:in-progress only on open issues; status:awaiting-release and status:prereleased only on closed, completed issues with a milestone. |
| `awaiting-release-tagged` | 5 | error | status:awaiting-release means the work is in no published tag. |
| `prereleased-rc` | 5 | error | status:prereleased needs a published rc of the milestone's version that contains the work. |
| `released-milestone` | 6 | error | A released milestone is closed and holds no open issues. |
| `planning-milestone` | 7 | warning | planning:* labels need a milestone, except on internal-tooling issues. |
| `planning-comment` | 7 | warning | An issue has at most one planning comment. |
| `claim-expired` | 8 | warning | A work claim is not expired. |
| `milestone-state` | 9 | error | A version's milestone is open until its stable tag is published. |
| `milestone-description` | 10 | warning | A prereleased milestone's description names its latest prerelease. |
| `internal-tooling-milestone` | 12 | warning | An internal-tooling issue carries no version milestone. |
| `pull-milestone` | 13 | error | A merged PR has the milestone of the first release that contains it, or of the version main is building while it is in none, an open PR that of its issues, an internal-tooling PR none (an open PR warns). |
| `pull-labels` | 13 | error | A PR carries internal-tooling when all its issues do and the tooling path check (rule 14) accepts it, and no status:* or planning:* label (an open PR warns). |
| `pull-undecided` | 13 | warning | A PR's milestone can be derived: its issues agree, and its merge commit and milestone exist. |
| `release-milestone` | 2 | error | Every issue the tag's release notes deliver has the tag's version as milestone; a stable note names no unfinished issue (an rc warns). |
| `release-unaccounted` | 5 | error | Every delivered issue in the tag's milestone is named by its release notes; for a stable tag, by the stable note itself (an rc warns). |
| `fragment-issue` | offline | error | An unreleased fragment is named <issue>-<slug>.md and links that issue. |
| `fragment-unknown` | offline | error | An unreleased fragment names an existing issue (only with -snapshot). |
| `notes-one-version` | offline | error | Release notes and fragments do not name the same issue for two versions. |

Rules are the numbered expectations in #709 as revised on 2026-12-11: an
issue closes when its whole acceptance is on main, and `status:awaiting-release`
or `status:prereleased` then tracks the closed issue until the stable release.
Rules 1, 2 and 4–6 and 9 are errors, and 3, 7, 8, 10 and 12 warnings, as #711
proposed. Rule 3's checks are warnings because whether the acceptance is
complete needs a person: `closed-unlinked` cannot prove an issue closed without
code (documentation, process) delivered or not, and `looks-finished` only
suggests closing. The offline checks are errors, because they only look at the
files being committed. A closed issue whose merge commit the checkout lacks is
not judged by `release-label`: the evidence is incomplete. Rules 11 and 14
belong to the release workflows (#747, #712) and the tooling path allowlist
(#753). Rule 13 is computed by [`pr-sync`](#pr-sync); its findings name the
pull request with the expected and actual value.

Rule 2 compares the milestone with the release that *completed* the issue: the
latest of its slices' first releases. An issue whose first slice shipped in an
earlier release and whose last slice completes it in this one belongs to this
release's milestone.

A fragment belongs to the version being prepared: the newest version with rc
notes and no stable notes, so a fragment kept after an rc cut and that rc's
notes name the same version.

### Exclusions

`tools/forge-triage/lint.json` holds the only exclusions, each explicit and
dated, and every run reports how many findings each one skipped. An
illustrative file (the committed one may differ):

```json
{
  "history_cutoff": {"date": "2026-12-01", "version": "0.2.12", "reason": "states before the #709 contract"},
  "exclusions": [{"issue": 92, "checks": ["looks-finished"], "date": "2026-12-11", "reason": "verified at release"}]
}
```

`history_cutoff` skips findings about issues and milestones closed, and pull
requests merged, before its date, and offline, release notes of versions before
its version. An exclusion names one issue, one pull request (`"pull": 34`) or
one milestone, optionally the checks it skips (all when empty), a date and a
reason.

## Tests

`go test ./tools/forge-triage` runs against synthetic fixtures only: fake
forge snapshots in `testdata/forge.json` and `testdata/release-update.json`,
release notes in `testdata/notes`, and a temporary Git repository with fixed
dates and tags built by the test.
No test reaches the network. `-update` rewrites the golden files in
`testdata/golden`.
