## CLI

- **Help groups commands by workflow and fits the terminal.** Root help lists
  commands under start and finish work, inspect and navigate, services, pull
  requests and review, configuration and integrations, and maintenance;
  `up`, `down`, `restart`, `logs` and `projects` appear as shortcuts with the
  command each runs, apart from parser aliases such as `services` for `svc`.
  Descriptions wrap to the terminal's width, and stack under their names on
  narrow terminals; captured help uses `COLUMNS` or 80 columns, unstyled.
  Commands, flags and completions are unchanged; `commands --json` lists the
  same names in the same shape, with shorter descriptions for `doctor`,
  `publish` and `checkouts`
  ([#576](https://github.com/lcorneliussen/taba/issues/576)).
