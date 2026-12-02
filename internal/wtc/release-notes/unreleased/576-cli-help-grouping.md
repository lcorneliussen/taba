## CLI

- **Help groups commands by workflow and fits the terminal.** Root help lists
  commands by task, with `up`, `down`, `restart`, `logs` and `projects` as
  shortcuts naming the command each runs, apart from parser aliases such as
  `services` for `svc`, and descriptions wrap to the terminal's width and stack
  on narrow ones; commands, flags, completions and the names and shape of
  `commands --json` are unchanged, while the `doctor`, `publish` and
  `checkouts` descriptions are shorter and `host`, `openclaw` and `upgrade`
  name the invoked command
  ([#576](https://github.com/lcorneliussen/taba/issues/576)).
