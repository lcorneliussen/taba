## Status

- **Forge usage counts cover every configuration.** The last hour's reads,
  held-back reads and 429s are now the same in every status pane, so a pane
  with another `GH_CONFIG_DIR` or login no longer shows a clean hour after a
  cooldown ends. Quotas stay with the login they were reported for. Counts
  restart once with this release
  ([#786](https://github.com/lcorneliussen/taba/issues/786)).
