## Collections

- **Unmanaged `ext.` siblings follow their remote default branch.** Status and
  catch-up measured every unregistered worktree against `origin/main`, so a
  sibling whose default branch is `master` failed `taba status` and vanished
  from the TUI. They now use the branch `origin/HEAD` names, else
  `origin/main`. `taba repo base set/show/clear` accepts an existing unmanaged
  Git worktree in the collection and stores collection-local intent for it;
  other unregistered names are still refused. When no comparison ref
  resolves, status keeps the row and shows its ahead/behind as unknown (`?`
  in the TUI, `ahead_unknown`/`behind_unknown` in JSON) instead of failing
  ([#538](https://github.com/lcorneliussen/taba/issues/538)).
