## Projects

- **Attaching a project repository reuses its existing local clone.** When a
  local project already lists the project repository, `taba init --remote`
  accepts a matching remote and checks the owner path if the registry records
  one. If a root mise file overrides the project's CLI selection, remove the
  CLI pin from that file before attaching
  ([#758](https://github.com/lcorneliussen/taba/issues/758)).
