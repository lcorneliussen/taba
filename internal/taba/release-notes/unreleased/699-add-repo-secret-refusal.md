## Collections

- **A refused secret no longer stops `add-repo`, `new` or catch-up part way.**
  A control-root file the repository does not gitignore is still refused, but
  every other secret is linked and the rest of the command runs: skills and MCP
  render, each repository's init hook, the toolchain refresh and the post
  hooks. The command then lists each `REFUSED (not gitignored): <repo>/<path>`
  and exits non-zero
  ([#699](https://github.com/lcorneliussen/taba/issues/699)).
- **`add-repo --base origin/<branch>` starts on the collection's branch.** The
  base is recorded for the collection before checkout, so the worktree, the
  secret ignore check and the init hook see the branch the collection works
  on; `--repo-base repo=ref` sets one repository's. A base set earlier with
  `repo base set` is used as before
  ([#699](https://github.com/lcorneliussen/taba/issues/699)).
- **`taba doctor` reports setup drift.** A new `setup` row lists, without
  changing anything, secrets still to link or refused, init hooks that have
  not completed since checkout, and skills, MCP and `.env.toolchain` renders
  that are out of date; `taba repo init <repo>` reruns an init hook that did not
  complete
  ([#699](https://github.com/lcorneliussen/taba/issues/699)).
