## Upgrade

- **`doctor` counts only whole old skill names.** The `harness-references`
  check no longer counts a name such as taba's own `wtc-status-<uid>` cache
  directory, `my-wtc-status` or `.wtc-status.json` as an old skill name;
  `/wtc-status`, `` `wtc-pr` `` and `skills/wtc-pr/` still count
  ([#547](https://github.com/lcorneliussen/taba/issues/547)).
