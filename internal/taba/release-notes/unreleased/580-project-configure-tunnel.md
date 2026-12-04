## Services and tunnels

- **Project tunnel defaults have their own command.** `taba project configure
  tunnel <service> <name> --definition <file>` writes a named tunnel to
  `<project-root>/.config/tunnels.toml`, which every collection of the project
  inherits unless it has its own entry; `--disable` writes `enabled = false`.
  Collection overrides and starting, stopping or registering a tunnel stay with
  `taba svc tunnel`. Its `--project` flag still works but is deprecated and
  hidden from help. `taba projects`, the OpenClaw gateway listing, is
  unchanged. See `docs/tunnel-project-defaults.md`
  ([#580](https://github.com/lcorneliussen/taba/issues/580)).
