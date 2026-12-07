## Output

- **`open` says what it is doing at a terminal.** `taba open`, `open
  --narrow`/`--wide`, `--list`, `--trim` and `new --open` show the same
  spinner line as `new` and `catch-up`, naming the current step: starting the
  herdr session, creating the workspace, arranging the layout, adding each
  missing tool pane, waiting for the panes to settle, waiting for the agent
  pane and starting the agent and status panes. The line steps aside for the
  pty-budget warning and is erased before the result is printed. Piped output,
  `--json`, `CI`, an agent's shell and `TABA_OUTPUT=plain` stay as they were
  ([#655](https://github.com/lcorneliussen/taba/issues/655)).
