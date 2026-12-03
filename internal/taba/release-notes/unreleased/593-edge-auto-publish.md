## Upgrade

- **Edge builds follow every green `main` CI run.** Each successful CI
  push run on `main` now builds and, once publication is enabled, publishes an
  edge build of its commit; manual runs remain for retries and backfills. See
  [Edge builds](https://github.com/lcorneliussen/taba/blob/main/docs/edge-builds.md)
  ([#593](https://github.com/lcorneliussen/taba/issues/593)).
