## Status

- **Stray stderr no longer overwrites the live view.** While `taba status`
  runs its live view with stderr on a terminal, lines that the status
  process or its child processes write to stderr (such as macOS allocator
  diagnostics printed by a forked child before it starts its command) go to
  the end of the refresh log (`l`) instead of between frames; the view shows
  how many there were. Failed commands are still reported in the view, and
  stderr is restored on exit, which prints the kept lines after a failure. A
  redirected stderr is left alone
  ([#543](https://github.com/lcorneliussen/taba/issues/543)).
