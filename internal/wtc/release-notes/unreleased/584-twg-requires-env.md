## Status

- **Status needs a TWG token in the environment for Bitbucket.** With the
  `twg` client, status reads Bitbucket only when `TWG_BBC_USER` and
  `TWG_BBC_TOKEN` are set, and otherwise says so on each Bitbucket row. A TWG
  profile login cannot be identified, so its reads were repeated on every pass
  of every pane and used up the Bitbucket allowance. Other commands still use
  the profile ([#584](https://github.com/lcorneliussen/taba/issues/584)).
