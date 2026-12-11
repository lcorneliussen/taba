## Projects

- **A promotion plan starts with a summary.** `taba init --promote
  --dry-run` for a folder of six ad-hoc collections printed about seventy
  lines, most of them the same sentence. The plan now fits on one screen:
  which collection's settings become the project's and why, with the
  settings merged in from the others; the project's secrets root, the
  members whose secrets move, merge or are copied into it, the members that
  gain credentials they lack now or get `GH_CONFIG_DIR`, and a `.config` a
  member no longer uses;
  each owner in the project's `.bare/` once; the members, how many
  worktrees are re-pointed and which have uncommitted work; and the
  guarantees once. On a terminal, labels, warnings and anything in the way
  are colored unless `NO_COLOR` is set. `--verbose` lists every step, each
  owner copied or merged once instead of once per member, and `--json` keeps
  the steps and adds the summary
  ([#716](https://github.com/lcorneliussen/taba/issues/716)).
