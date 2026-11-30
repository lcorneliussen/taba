## Status

- **Status works in an ordinary Git checkout.** Outside every collection,
  `taba status` now prints that repository's branch and upstream, ahead/behind,
  working-tree changes and the open PR for the branch with its checks and
  review state, plus a line suggesting `taba init`, and exits 0. Outside Git,
  and for `taba status <collection>`, `--all`, `--cached` and `--procs`, it
  still reports the error.
  ([#570](https://github.com/lcorneliussen/taba/issues/570)).
- **No stray terminal answers after a fast exit.** A status that quit within
  milliseconds, such as one that failed to find its collection, no longer
  leaves `^[[?2026;2$y^[[?2027;1$y` on the shell's input line: it reads the
  terminal's pending answers before it exits, and outside a collection it no
  longer starts the live view at all.
  ([#570](https://github.com/lcorneliussen/taba/issues/570)).
