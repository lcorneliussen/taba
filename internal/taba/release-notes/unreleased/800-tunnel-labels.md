## Status

- **Tell tunnels of one provider apart in narrow terminals.** `SERVICES` names
  a shared provider once and shortens repeated task-name prefixes, for example
  `tailscale unknown, tailnet unknown`. Tunnels that do not fit are counted
  with their problem and exposure warnings, as in `+2 failed [public?]`;
  details and JSON keep the full names
  ([#800](https://github.com/lcorneliussen/taba/issues/800)).
