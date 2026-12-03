## Status

- **Stalled fetches no longer pile up.** A status ref fetch that times out now
  stops git's transport helper with it; over http(s) git also gives up on a
  stalled transfer by itself and never prompts. A failing remote is tried once
  per fetch age by one status process at a time, instead of on every pass of
  every pane ([#583](https://github.com/lcorneliussen/taba/issues/583)).
