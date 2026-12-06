## Development

- **The CLI's main package moved to `internal/taba`, and CI keeps the old name
  from growing back.** Contributor docs and links now point at
  `internal/taba/`, so links into `internal/wtc/` on `main` need updating;
  links pinned to a release tag still work. A lint ratchet fails a change that
  adds the old name, and lets a line that must keep it for compatibility say
  so with a reason ([#375](https://github.com/lcorneliussen/taba/issues/375),
  [#624](https://github.com/lcorneliussen/taba/pull/624)).
