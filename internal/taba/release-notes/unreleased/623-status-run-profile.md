## Status

- **See where a status run spends its time.** `taba status --json` now carries
  a `profile`: wall time per phase, forge calls by kind and client (count,
  total and slowest), shared-budget decisions, and admission and lock waits,
  as counts and durations only. `--profile` prints it as a table on stderr,
  and a run that fails, is cancelled, times out or is signalled writes its
  partial profile.
  ([#623](https://github.com/lcorneliussen/taba/issues/623)).
