## Collections

- **A registered repository without its remote base no longer blanks
  status.** When `origin/main` (or the configured `default_ref`) did not
  resolve — a remote not yet pushed or fetched, a mismatched default branch —
  or `HEAD` had no commits yet, `taba status` failed the whole local snapshot:
  the TUI stayed on `loading` with `(no worktrees)` and `(none enlisted)` and
  printed the raw `git rev-list` failure. The row now stays, its ahead/behind
  is unknown (`?` in the TUI, `ahead_unknown`/`behind_unknown` in JSON), and a
  short `diagnostic` says why: the remote has no fetched branches yet, the base
  does not resolve (check `default_ref` or `taba repo base set`), or `HEAD` has
  no commits yet. A worktree that cannot be read at all keeps its siblings and
  enlisted pull requests: its row is marked `unreadable`, the report names it
  as a partial result, and retirement treats it as a blocker. Catch-up still
  measures against the remote base and does not move such a branch
  ([#627](https://github.com/lcorneliussen/taba/issues/627)).
