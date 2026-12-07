## Services

- **A tunnel whose host died mid-start no longer blocks the collection.** When
  a named tunnel's start was interrupted and its session host task is no
  longer running (idle, failed or gone after a runner restart), `taba svc
  tunnel --action reconcile`, `--stop`, `--action disable`, a new start and
  service restarts record it as stopped and drop the host receipt instead of
  refusing. Nothing is replayed, and a host whose processes might still run
  is kept. `svc up` now names the entry and the command that clears it
  ([#670](https://github.com/lcorneliussen/taba/issues/670)).
