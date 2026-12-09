## Doctor

- **`taba doctor` checks the global taba selection in mise.** A `global-pin`
  row reads it with `mise ls --global` and warns when the global entry is an
  exact version older than the latest release, uses the old tool name
  `github:lcorneliussen/wtc-cli`, sets both names, or is what a collection
  without its own selection runs. Each warning names its fix, such as
  `mise use -g github:lcorneliussen/taba@latest`; doctor never changes global
  configuration. Without mise, or offline with an exact pin, the row says
  the selection was not checked. Install instructions now use `@latest` for
  the global entry
  ([#697](https://github.com/lcorneliussen/taba/issues/697)).
