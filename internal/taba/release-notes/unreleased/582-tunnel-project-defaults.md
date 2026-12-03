## Services

- **One project tunnel default serves every collection.** A Tailscale Serve
  entry without `listener_port` now uses the service's collection port, and a
  persistent devtunnel without `registration` gets a stable per-collection
  name. Explicit values still win. `taba svc` shows the resolved value and
  whether it was derived. A changed derived value needs approval again and
  cleans up the old registration. See `docs/tunnel-project-defaults.md`
  ([#582](https://github.com/lcorneliussen/taba/issues/582)).
