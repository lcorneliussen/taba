## Services

- **A runner stuck in `starting` is reported, not shown as starting forever.**
  A live dekit runner that lost its discovery record reports `starting` for as
  long as it runs. After a one-minute grace, status shows its tasks as
  `unknown` with a `runner-discovery-unavailable` diagnosis that carries when
  the runner was first seen starting and last recorded running. Status restarts
  nothing and does not treat a reachable port as task readiness
  ([#284](https://github.com/lcorneliussen/taba/issues/284)).
