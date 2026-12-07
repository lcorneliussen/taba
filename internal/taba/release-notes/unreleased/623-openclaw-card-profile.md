## OpenClaw

- **See why the Collection card was slow.** A refresh's Action log entry now
  shows how long the first data and the whole refresh took, and the status
  profile in one line (for example
  `58 s: forge 49 s (23 gh calls, max 7 s), git 6 s`). It also says whether
  the status run was started, shared with another view or reused, and how
  many runs overlapped. A refresh or other action that takes 10 s or more, or
  times out, also shows the host's load, CPU and event-loop delay from
  OpenClaw's `system.info`, falling back to the gateway's load average. A
  *Busy* badge warns when status runs pile up or the host stays loaded above
  its cores
  ([#623](https://github.com/lcorneliussen/taba/issues/623)).
