## Projects

- **A promotion plan starts with a summary.** `taba init --promote
  --dry-run` for a folder of six ad-hoc collections printed about sixty
  lines, most of them the same sentence. The plan now fits on one screen,
  one line or two for each of:
  - `settings`: which collection's settings become the project's, why, and
    the settings merged in from the others;
  - `secrets`: the project's secrets root, the members whose secrets move,
    merge or are copied into it, the members that get secrets they lack now
    or `GH_CONFIG_DIR`, and a `.config` a member no longer uses;
  - `owners`: each owner in the project's `.bare/` once;
  - `members`: how many worktrees are re-pointed, and which have
    uncommitted work.

  What promotion never does, such as re-cloning or resetting, is said once
  at the end. On a terminal, labels, warnings and anything in the way are
  colored unless `NO_COLOR` is set. `--verbose` lists every step, each owner
  copied or merged once instead of once per member, and `--json` keeps the
  steps and adds the summary
  ([#716](https://github.com/lcorneliussen/taba/issues/716)).
