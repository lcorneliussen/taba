## Projects

- **Attaching a project repository reuses its local owner.** When a local
  project already lists the project repository with the same remote and owner,
  `taba init --remote` can attach it in place. The plan reports any root mise pin
  that would override the project's CLI selection
  ([#758](https://github.com/lcorneliussen/taba/issues/758)).
