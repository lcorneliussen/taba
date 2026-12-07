## Status

- **`r` never waits for the shared forge budget.** An explicit refresh takes a
  token when one is left and goes through without one; only a forge's 429
  pause defers it.
- **The shared budget refills at about 70% of the forge's documented limit.**
  Bitbucket: one read every 5 seconds (720 an hour, was 450), burst 20.
  GitHub: one a second (3,600 an hour, was 1,800), burst 32.
- **New `batch` forge strategy, side by side with the shared one.**
  `TABA_STATUS_FORGE_STRATEGY=batch` reads all of a pane's PRs on one
  Bitbucket repository in one call, and all of its GitHub PRs in one GraphQL
  query, with no budget and no scheduled reader; a 429 pauses the forge.
- **The status pane shows how status reads the forges.** Under the header:
  the strategy, reads per forge in the last hour, reads held back, 429s, and
  GitHub's remaining quota. `taba status --profile` prints the same line
  ([#668](https://github.com/lcorneliussen/taba/issues/668)).
