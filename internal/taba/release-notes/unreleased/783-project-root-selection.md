## Projects

- **Status, catch-up and open select members at a project root.** There, a
  member name selects that member, for fresh, promoted and joined projects,
  and `status` and `catch-up` take `--all` for every member. Without a
  selector they stop with a working example rather than sweep the project.
  Inside a member `--all` now finds the project's members. `catch-up` and
  `open` check every name first: a missing name or an ad-hoc collection beside
  the members stops them before anything is fetched, updated or opened
  ([#783](https://github.com/lcorneliussen/taba/issues/783)).
