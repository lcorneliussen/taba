# Branch-discovered PRs in status

When `taba status` finds an open or draft pull request for a checked-out branch,
that PR appears both beside the repository and in the PR inventory.

## Automatic enlistment

A PR opened outside the skills, with plain `gh pr create` or in the forge's web
UI, does not need a manual step. The next ordinary status pass of the
collection, or the next `taba catch-up` of it, adds the PR to the collection's
PR file (`.wtc-prs`) with the URL and title the forge reports. From then on it
is an ordinary PR row, and catch-up, merge recording and follow-through treat
it like any other enlisted PR.

Before writing, status reads the PR from the forge once more and enlists it only
when all of these hold:

- the forge confirms the PR is open or draft and its head is the checked-out
  branch (a closed, merged or declined PR is never enlisted this way);
- no other worktree of the repository has that branch checked out;
- no other collection in the workspace has the PR enlisted, and every other
  collection's PR file can be read.

Enlisting is idempotent: a PR already in the file is left as it is, and later
passes do not rewrite the file. Nothing is ever removed or moved from another
collection's PR file.

Only an ordinary pass of this collection writes. These stay read-only and show
the PR as discovered:

- a standalone checkout outside every collection;
- a workspace sweep (`taba status --all`, `taba catch-up --all`, a rollout);
- the `--forge` preview and the next-step recheck;
- `taba catch-up --dry-run`, and a catch-up of another collection.

## When status cannot settle ownership

A PR that fails one of the checks above is marked **not enlisted**. The
table row keeps the PR title behind a short marker, `unenlisted · <title>`.
`?` help gives the reason and an explicit command, for example:

```text
#7 widget not enlisted (branch topic is also checked out in collection other): taba pr enlist 'widget' 7 --branch 'topic'
```

Plain output adds one note under the PR table: the command, then the reason,
or the command form and the PRs when there are several. A workspace sweep draws no PR
table and no note. Markdown and `--json`
(`enlist_hold`, `enlist_command`) carry the full values.

Run that command in the collection the PR belongs to. Typical reasons:

- `it is enlisted in collection <name>`: another collection already follows
  it, so it stays there.
- `branch <b> is also checked out in collection <name>`: ownership is
  ambiguous.
- `collection <name> cannot be checked for this PR`: another collection's PR
  file cannot be read, so status does not risk enlisting it twice.
- `its state could not be confirmed with <forge>`: the forge read failed; the
  next pass tries again.
- `forge reads are paused; a later pass tries again`: the read that confirms
  the PR shares status's forge request allowance and cooldown. Either the
  allowance was spent, or the forge was cooling down or rate-limited the read.

The ownership checks are local and run before that read, so a lasting
ambiguity needs no live PR read on later passes. The open-PR list that finds
the PR in the first place is still read as usual.

Catch-up reports the same outcome in an `enlist` row: `updated` when it enlisted
the PR, or `skipped` with the reason and the command. Neither changes the
catch-up exit status.

## Inventory identity

Enlisted and discovered entries for the same forge, repository and PR number
share one inventory row. An identical number in another repository or forge is
still a separate PR. Discovery retains the existing branch identity checks,
state freshness and uncertainty; it does not make cached facts current or infer
an open PR from a failed lookup. A discovered row that was not enlisted is
transient: after switching away from its branch, it may disappear.
