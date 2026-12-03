## Review

- **New `wording` review concern.** Reviews that use taba's built-in concerns
  now also check whether readers can understand the PR title and description,
  release notes, and user-facing help, errors and messages without reading the
  code. It flags opaque titles, unexplained internal jargon and filler, and
  each finding suggests a plain-English rewrite. Its most serious finding is
  `major`; it never reports a blocker. A repository or harness with review
  concerns of its own keeps using those; copy `wording.md` next to them to add
  the check
  ([#629](https://github.com/lcorneliussen/taba/issues/629)).
- **Private reviews can use the `agy` client.** Use `agy:<model>`, or `agy:`
  for agy's default model, in any review tier. A concern can set `prefer: agy`
  to use agy whenever it is installed, falling back to its tier's agents
  otherwise; the built-in `wording` concern does. `run.log` and stderr say
  which agent ran and why. Public reviews refuse agy, because no agy option
  stops it from loading the user's skills and the instruction files of the
  folders it reads; a preferred agy there gives way to the tier's agents. See
  [review agents](https://github.com/lcorneliussen/taba/blob/main/docs/review-agents.md)
  ([#629](https://github.com/lcorneliussen/taba/issues/629)).
