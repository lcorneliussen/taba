## Services

- **A collection-scoped Tailscale tunnel starts beside a control folder.**
  `taba svc tunnel` start and `--action reconcile` no longer refuse with
  `cannot verify local tunnel reservation owner in collection ".config"` when
  the project folder holds a `.config/harness/` directory. The reservation
  check skips plain folders without collection state; one that carries
  collection state still refuses
  ([#581](https://github.com/lcorneliussen/taba/issues/581)).
