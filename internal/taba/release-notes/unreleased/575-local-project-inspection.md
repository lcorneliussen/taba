## Projects

- **Inspect projects outside OpenClaw.** `taba project list` lists the
  enclosing local project. `taba project show` reports whether the current
  directory is a project root, member collection, ad-hoc collection or
  uninitialized, with the registry that governs it and the repositories that
  registry lists. Both are read-only and take `--json`. In herdr or a plain
  terminal, `taba projects` now lists the enclosing local project instead of
  refusing. Under OpenClaw, or with `WTC_GATEWAY_GIT` set, it is still the
  gateway listing, and its JSON is unchanged. See `docs/projects.md`
  ([#575](https://github.com/lcorneliussen/taba/issues/575)).
