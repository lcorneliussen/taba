## Upgrades

- **One version selector, and a report on where it stopped.** The harness pin
  stays the only version you maintain. The new `taba env version` command
  shows the pin, a legacy pin file that takes precedence over it, the compatibility range, the
  collection's generated `mise.toml`, a `mise.local.toml` override, the global
  mise default, installed releases, a dev build and the running CLI. When two
  of them disagree it prints a notice with the next command to run. `taba
  doctor` adds the same check as a `version` row. If an older CLI cannot read
  a newer harness and the harness's `requires` range excludes it, the error
  now starts with "too old for this project" and the fix instead of the parse
  error. [Choosing and upgrading the CLI version](https://github.com/lcorneliussen/taba/blob/main/docs/upgrade.md)
  describes the upgrade path step by step
  ([#258](https://github.com/lcorneliussen/taba/issues/258)).
