## Status

- **An unenlisted PR keeps its title.** A PR found on a checked-out branch but
  not enlisted in the collection shows `unenlisted · <title>` on one line,
  instead of the enlist command filling the title column. `?` help lists the
  reason and the `taba pr enlist` command for each one; plain output adds one
  note line. Markdown and `--json` (`not_enlisted`, `enlist_command`,
  `enlist_hold`) keep the full values, and `display_title` is now the PR title
  ([#534](https://github.com/lcorneliussen/taba/issues/534)).
