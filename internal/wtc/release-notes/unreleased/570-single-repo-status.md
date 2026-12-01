## Status

- **Status works in an ordinary Git checkout.** Outside every collection,
  `taba status` now shows that repository as a collection of one, labelled
  “standalone repository”: the same live view, table, Markdown and JSON, with
  its branch, counts, working tree, its branch's PR with checks and review,
  and any enlisted PRs or declared services the checkout already has. It
  only reads the checkout: no fetch, no snapshot or other files, no recorded
  merges or branch moves, and no collection next steps. Outside Git, and for
  `taba status <collection>`, `--all`, `--cached` and `--procs`, it still
  reports the error, whose hint now says `taba init [directory]` needs an
  empty folder.
  ([#570](https://github.com/lcorneliussen/taba/issues/570)).
- **No stray terminal answers after a fast exit.** A status that quit within
  milliseconds, such as one that failed to find its collection, no longer
  leaves `^[[?2026;2$y^[[?2027;1$y` on the shell's input line: it reads the
  terminal's pending answers before it exits, and a status that fails outside
  a collection no longer starts the live view at all.
  ([#570](https://github.com/lcorneliussen/taba/issues/570)).
