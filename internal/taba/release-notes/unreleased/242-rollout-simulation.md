## Upgrade

- **`upgrade --rollout` decides by simulation, not by "dirty".** A dirty
  detached harness now fast-forwards when none of its local changes touch a
  path that changed upstream, or when `git merge-tree` against a
  `git stash create` snapshot predicts a clean merge; the shared stash list is
  never used. A harness already at the tip, or on a branch that already
  contains it, is `current` and still gets its env, tools, skills, MCP, doctor
  and status steps, even when its PR state cannot be read. A clean local-only
  branch merges the tip without pushing, and other branch conflicts are
  predicted before any merge state is written. What is left is `needs-owner`
  with every conflicting path and why: changed locally and modified or
  deleted upstream, or untracked locally and added upstream. The same
  behaviour is available as `catch-up --simulate`; `--clean-only` alone is
  unchanged. Any catch-up now refuses to stash beside an existing
  `catch-up` recovery pin and reports it as `needs-owner` instead of
  replacing it
  ([#242](https://github.com/lcorneliussen/taba/issues/242)).
