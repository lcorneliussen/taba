# forge-triage

Read-only scripts that give triage the same view of the forge every time
([#710](https://github.com/lcorneliussen/taba/issues/710), part of the
issue-state contract in [#709](https://github.com/lcorneliussen/taba/issues/709)).
Run them from the repository root with a checkout whose tags are fetched:

```sh
git fetch --tags origin
go run ./tools/forge-triage snapshot -o /tmp/triage-$(date +%F).json
go run ./tools/forge-triage release-map -snapshot /tmp/triage-2026-12-11.json
go run ./tools/forge-triage delta -snapshot /tmp/triage-2026-12-11.json -since /tmp/triage-2026-12-04.json
go run ./tools/forge-triage report -snapshot /tmp/triage-2026-12-11.json -milestone 0.2.12
```

Only `snapshot` reads the forge, through `gh api graphql`. Every other
command works from a snapshot file, the release notes and the checkout's Git
history, so it gives the same answer for the same inputs. None of them write
to the forge.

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

## Tests

`go test ./tools/forge-triage` runs against synthetic fixtures only: a fake
forge snapshot in `testdata/forge.json`, release notes in `testdata/notes`,
and a temporary Git repository with fixed dates and tags built by the test.
No test reaches the network. `-update` rewrites the golden files in
`testdata/golden`.
