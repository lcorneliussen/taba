## OpenClaw

- **See where gateway status spends its time.** Under OpenClaw,
  `taba status <name> --json` now carries a `profile` per collection in the
  same shape as `taba status --json`: wall time for fetching bases, reading
  checkouts, pull request reads and services, and pull request reads by
  client (count, failures, total and slowest), as counts and durations only.
  ([#623](https://github.com/lcorneliussen/taba/issues/623)).
