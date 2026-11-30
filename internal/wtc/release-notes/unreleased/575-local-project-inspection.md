## Projects

- **Inspect projects outside OpenClaw.** `taba project list` and `taba project
  show` report whether the current directory is a project root, member
  collection, ad-hoc collection or uninitialized, with the enclosing project's
  registry and repositories. They are read-only and take `--json`. In herdr
  or a plain terminal, `taba projects` now lists the enclosing local project
  instead of refusing; under OpenClaw it is still the gateway listing, and its
  JSON is unchanged. Local listing covers only the enclosing project. See
  `docs/projects.md`
  ([#575](https://github.com/lcorneliussen/taba/issues/575)).
