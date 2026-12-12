## Projects

- **Doctor and promotion fit local projects.** `taba doctor` at a local
  project's root checks the project and each member instead of failing, with
  plain `mv` migration steps; members whose CLI the root's `mise.toml` pins
  report no false `version` drift; promotion writes `taba.toml` and leaves
  backup and editor files such as `*.bak` with the collection
  ([#755](https://github.com/lcorneliussen/taba/issues/755)).
