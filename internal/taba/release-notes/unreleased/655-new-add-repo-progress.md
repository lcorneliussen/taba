## Output

- **`new` and `add-repo` say what they are doing at a terminal.** Creating a
  collection or adding a repository shows the same spinner line as
  `catch-up` and `upgrade`, naming the current step: fetching, checking out
  each repository, writing the environment, linking secrets, rendering skills
  and running each repository's init. The line steps aside while a hook, an
  init or the development-branch question writes to the terminal. Piped
  output, `--json`, `CI`, an agent's shell and `TABA_OUTPUT=plain` stay as
  they were. `taba open` is unchanged
  ([#655](https://github.com/lcorneliussen/taba/issues/655)).
