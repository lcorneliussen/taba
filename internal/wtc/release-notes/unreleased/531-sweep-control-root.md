## Collections

- **Workspace sweeps skip the control root and folders that are not
  collections.** `upgrade --rollout`, `catch-up --all`, `env setup --all`,
  `status --all` and `mcp render --all` no longer report the default `.config`
  control root, an explicitly configured control root inside the workspace,
  other dot-folders, or a folder whose `harness` directory carries no
  collection marker (such as a tools-only folder) as a failed collection, so a
  rollout whose collections are all current exits 0. A claimed collection that
  cannot be opened is still reported and still fails the sweep
  ([#531](https://github.com/lcorneliussen/taba/issues/531)).
