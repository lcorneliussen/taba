## OpenClaw

- **The CLI recognises a collection whose checkouts OpenClaw evicted.**
  `taba status` lists each missing checkout under `missing` with what the
  gateway's records show: `restorable` with its worktree id,
  `snapshot-expired`, `snapshot-unavailable`, `no-record` or `unknown`, and how
  to recover it. A restorable checkout is restored with **Restore** on the
  Collection card or by a gateway admin with `openclaw worktrees restore <id>`.
  A collection whose worktrees were all evicted is still listed. The records
  come from the read-only `openclaw worktrees list --json`; nothing is restored
  or allocated. `taba svc up`, `restart`, `add`, `provision`, `tunnel` and
  `render` stop with the same explanation instead of a missing-path error.
  `taba add-repo` plans nothing for a repository already live in the collection,
  and for a collection with a missing checkout it stops with that checkout's
  recovery instead of planning a spawn the gateway would refuse. When nothing
  can restore it, the refusal names the pushed branch to continue from, and
  `--replace-missing` plans a fresh worktree from there, or from the recorded
  base when nothing was pushed, once the person agrees.
  The bundled OpenClaw instructions tell agents not to rerun `add-repo` to
  repair a collection
  ([#327](https://github.com/lcorneliussen/taba/issues/327)).
