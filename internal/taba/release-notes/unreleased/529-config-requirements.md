## Configuration

- **Required files and `.properties` keys without a dotenv workaround.** An
  example may declare only `taba:file` requirements, with no `taba:source`.
  A tracked `local.properties.example` next to `local.properties` makes
  `taba doctor` check each key in the actual file, which is looked up in the
  control root, else the worktree. The example stays an ordinary file with no
  taba-specific text: a `<…>` or empty value must be filled in, any other
  value is an optional default, and a `# optional` comment marks a key
  optional. Each key is reported `missing`, `empty` or `placeholder` until it
  has a real value
  ([#529](https://github.com/lcorneliussen/taba/issues/529),
  [#596](https://github.com/lcorneliussen/taba/pull/596),
  [#601](https://github.com/lcorneliussen/taba/pull/601)).
- **Skip an example in the harness.** `[requirements] ignore =
  ["<repo>:<path pattern>"]` in the harness config keeps default discovery
  from reading an example that is not a local configuration template
  ([#601](https://github.com/lcorneliussen/taba/pull/601)).
