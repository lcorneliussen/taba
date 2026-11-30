## Configuration

- **Required files and `.properties` keys without a dotenv workaround.** An
  example may declare only `taba:file` requirements, with no `taba:source`.
  A `local.properties.example` next to `local.properties` makes `taba doctor`
  check each key in the actual file, which is looked up in the control root,
  else the worktree. Every key is required, and `<…>` marks a placeholder.
  Each key is reported `missing`, `empty` or `placeholder` until it has a
  real value
  ([#529](https://github.com/lcorneliussen/taba/issues/529),
  [#596](https://github.com/lcorneliussen/taba/pull/596)).
