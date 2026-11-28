## Status

- **Stalled fetches no longer pile up.** A status ref fetch that times out now
  stops git's transport helper with it, git gives up on a stalled transfer by
  itself and never prompts, and a failing remote is tried once per fetch age
  by one status process at a time instead of on every pass of every pane
  ([#ISSUE](https://github.com/lcorneliussen/taba/issues/ISSUE)).
