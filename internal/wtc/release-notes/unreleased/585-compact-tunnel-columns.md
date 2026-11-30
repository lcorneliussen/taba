## Status

- **Services keep their tunnels on one line.** The `SERVICES` table gives all
  tunnels of a service one `TUNNELS` column, named by provider (`devtunnel`,
  `tailscale`), instead of a column per provider, and its text columns take
  the width of their content. A failing tunnel is named once in `STATE`;
  unknown exposure, treated as public, is labeled `[public?]` beside
  `[public]`. Hover, click and `--json` keep the full address and diagnostics
  ([#585](https://github.com/lcorneliussen/taba/issues/585)).
