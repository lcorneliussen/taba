## Status

- **Tell tunnels of one provider apart in narrow terminals.** `SERVICES` names
  a shared provider once, as in `cloudflare/preview-east, preview-west`, and
  shortens a shared name prefix when space is tight, as in
  `cloudflare/…east, …west`. Tunnels that do not fit are counted with their
  problem and exposure warnings, as in `+3: 1 failed [public?]`; details and
  JSON keep the full names
  ([#800](https://github.com/lcorneliussen/taba/issues/800)).
