## PR enlistment

- **Status and catch-up enlist open and draft PRs found for a checked-out
  branch.** A PR opened with plain `gh pr create` or in the forge's web UI no
  longer stays `not enlisted`: the next ordinary status pass or catch-up of the
  collection adds it to the PR file with the URL and title the forge reports,
  and it shows as an ordinary PR row. Before writing, the forge must confirm
  the PR is open or draft with this branch as its head, no other worktree may
  have the branch checked out, and no other collection may have the PR
  enlisted. When ownership is unclear, status keeps the `not enlisted` row
  with the reason and the `pr enlist` command, and catch-up reports it in a
  `skipped` `enlist` row. Standalone checkouts, workspace sweeps, previews and
  `catch-up --dry-run` never write. On Bitbucket, a catch-up can now read the
  state of a branch's PR that was never enlisted
  ([#378](https://github.com/lcorneliussen/taba/issues/378)).
