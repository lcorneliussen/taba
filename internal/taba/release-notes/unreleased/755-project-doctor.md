## Projects

- **Doctor works at a local project's root, and promotion leaves no legacy
  files in the project.** `taba doctor` there checks the project and each
  member instead of failing, with plain `mv` migration steps. Members whose
  CLI the root's `mise.toml` pins no longer report false `version` drift.
  Promotion writes `taba.toml` and leaves backup and editor files such as
  `*.bak` with the collection; joining refuses a collection with such a file
  in its configuration folder rather than remove it
  ([#755](https://github.com/lcorneliussen/taba/issues/755)).
