## Output

- **Slow commands say what they are doing at a terminal, and stay quiet for
  agents.** The dev-mode rebuild, `catch-up`, a one-shot `status` pass and
  `upgrade` show a spinner with one line naming the current step on stderr,
  and erase it when the step ends; the final output is unchanged. Under
  Ghostty 1.2+, Windows Terminal and ConEmu they also report progress with
  OSC 9;4 and clear it on every exit, including errors and Ctrl-C. Piped
  output, `--json`, `status --silent`, `CI`, an agent's shell and
  `TABA_OUTPUT=plain` get no spinner, cursor movement or escape sequence
  ([#655](https://github.com/lcorneliussen/taba/issues/655)).
