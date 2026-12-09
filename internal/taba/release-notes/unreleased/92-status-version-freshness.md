## Status

- **Status says when the CLI it runs is out of date.** A collection's
  `taba status` now notes a one-shot dev build whose source has moved on
  (`run taba dev install`), a newer build installed under a running status
  (`restart status`), an older dev build the selected release ignores, a
  fetched harness tip that pins a newer release or release candidate
  (`run taba catch-up --harness-only`), and a running CLI older than the
  collection's pin. The notices appear in the live view, the one-shot table,
  Markdown and the new `version` object of `--json`. Status still installs,
  fetches and restarts nothing for them
  ([#92](https://github.com/lcorneliussen/taba/issues/92)).
