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
so it gives the same answer for the same inputs. The one exception is
`aftermath -apply`: it takes its own snapshot, and it is the only command
that writes to the forge.

## Commands

**`snapshot`** writes the complete, paginated inventory to one JSON file:
issues with every comment and their close and reopen events, PRs with closing
references, head branch and merge commit, milestones, labels, and the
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
  merge commit (what `git tag --contains` answers).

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
| `awaiting-release` | open, `status:awaiting-release`, merged work |
| `prereleased` | open, `status:prereleased`, merged work |
| `shipped` | closed as completed, its version has a stable tag |
| `closed-unreleased` | closed as completed, no stable tag contains it yet |
| `closed-unlinked` | closed as completed with no linked PR or note |
| `not-planned` | closed as not planned or duplicate |

and `flags` for the cases manual triage kept tripping over: `branch-only` (a
PR linked only by its branch name), `closed-without-pr`, `reopened`,
`reopened-after-release` (reopened after the stable release that contained
its work) and `missing-commit` (a merge commit the checkout does not have).
An open issue is never `shipped`: work on it is a slice until a delivery label
says the acceptance is complete. `-json` writes the full map.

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

## aftermath

`aftermath <X.Y.Z>` lists what follows a published stable tag
([#712](https://github.com/lcorneliussen/taba/issues/712)). It is a dry run
unless `-apply` is given, and `-apply` is only for someone with release
authorization:

```sh
go run ./tools/forge-triage aftermath -snapshot "$now" 0.2.12   # dry run
go run ./tools/forge-triage aftermath -apply 0.2.12              # writes; takes a fresh snapshot
```

- **Close**: open issues labelled `status:awaiting-release` or
  `status:prereleased` whose work the stable release contains (every slice is
  first in this version or earlier). `-apply` posts a delivery comment naming
  the version, closes the issue as completed, then removes the label. A closed
  issue that still carries the label is unlabelled on the next run.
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

It runs in three places:

- **Daily CI** (`.github/workflows/forge-lint.yml`, also on demand): takes a
  snapshot and checks the whole contract. Errors fail the job; the report is
  the job summary.
- **Release workflow**: before a tag is published, `-release <tag>` checks that
  every issue that version's release notes name has the version's milestone,
  and that every delivered issue in the milestone (closed as completed, or
  labelled `status:awaiting-release` or `status:prereleased`) is named by them.
  A stable tag fails on errors; for an rc every finding is a warning.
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
| `closed-before-stable` | 3 | error | An issue closes as completed only when a stable release contains its work. |
| `closed-unlinked` | 3 | warning | An issue closed as completed has a merged PR or a release note. |
| `one-delivery-label` | 3 | error | An open issue carries at most one delivery label. |
| `awaiting-release-tagged` | 3 | error | status:awaiting-release means the work is in no published tag. |
| `delivery-label-open` | 4 | error | status:awaiting-release and status:prereleased only on open issues with a milestone. |
| `prereleased-rc` | 4 | error | status:prereleased needs a published rc of the milestone's version that contains the work. |
| `released-milestone` | 5 | error | A released milestone is closed and holds no open issues. |
| `remaining-stated` | 6 | warning | An open issue with merged slices states what remains, or carries a delivery label. |
| `delivery-note-remaining` | 6 | warning | A delivery note that keeps an issue open contains a Remaining: list. |
| `looks-finished` | 6 | warning | An open issue whose merged slices are all released, with no claim and nothing remaining, looks finished. |
| `planning-milestone` | 7 | warning | planning:* labels need a milestone. |
| `planning-comment` | 7 | warning | An issue has at most one planning comment. |
| `in-progress-label` | 8 | warning | An issue with a claim or merged slices carries status:in-progress until its acceptance is merged. |
| `claim-expired` | 8 | warning | A work claim is not expired. |
| `milestone-state` | 9 | error | A version's milestone is open until its stable tag is published. |
| `milestone-description` | 9 | error | A prereleased milestone's description names its latest prerelease. |
| `release-milestone` | 2 | error | Every issue the tag's release notes name has the tag's version as milestone (an rc warns). |
| `release-unaccounted` | 5 | error | Every delivered issue in the tag's milestone is named by its release notes (an rc warns). |
| `fragment-issue` | offline | error | An unreleased fragment is named <issue>-<slug>.md and links that issue. |
| `fragment-unknown` | offline | error | An unreleased fragment names an existing issue (only with -snapshot). |
| `notes-one-version` | offline | error | Release notes and fragments do not name the same issue for two versions. |

Rules are the numbered expectations in #709. Rules 1–5 and 9 are errors and
6–8 warnings, as #711 proposed, with two exceptions: `closed-unlinked` (rule 3)
is a warning, because an issue closed without code (documentation, process)
cannot be proven delivered or not; and the offline checks are errors, because
they only look at the files being committed.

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

`history_cutoff` skips findings about issues and milestones closed before its
date, and offline, release notes of versions before its version. An
exclusion names one issue or one milestone, optionally the checks it skips
(all when empty), a date and a reason.

## Tests

`go test ./tools/forge-triage` runs against synthetic fixtures only: a fake
forge snapshot in `testdata/forge.json`, release notes in `testdata/notes`,
and a temporary Git repository with fixed dates and tags built by the test.
No test reaches the network. `-update` rewrites the golden files in
`testdata/golden`.
