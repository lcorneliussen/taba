## Projects

- **Promotion and join update a taba pin too old for the project.** A
  `mise.toml`, `.mise.toml` or `.tool-versions` at the project root can pin
  taba itself. A taba release before 0.2.12-rc.8 cannot run a local project.
  The plan now names the file mise uses, the release it selects and the
  minimum. When you confirm, it moves the pin to the running release, or to
  0.2.12-rc.8 from a dev or edge build. Only the version changes. If the
  root has several of these files, the plan follows mise: `mise.toml` takes
  precedence over `.tool-versions`. Before, the plan could
  report the release from `.tool-versions` while the collections ran the one
  from `mise.toml`. A pin the plan cannot compare, such as `latest`, stops
  the plan, which says what to pin instead. Attaching a project repository
  still asks you to remove a root pin and now says whether it is too old
  ([#768](https://github.com/lcorneliussen/taba/issues/768)).
