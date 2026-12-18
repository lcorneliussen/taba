## Projects

- **Doctor and `env version` name the CLI pin mise uses.** With several mise
  files in a project root or a collection, they could compare the running
  release with a pin that mise ignores. They now follow mise's order, as the
  join and promotion plans do, including `mise/config.local.toml` and
  `.config/mise/conf.d/`. Those plans now also find a pin in
  `.config/mise/mise.toml` and `.config/mise/mise.local.toml`
  ([#789](https://github.com/lcorneliussen/taba/issues/789)).
