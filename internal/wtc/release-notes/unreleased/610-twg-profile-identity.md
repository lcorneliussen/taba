## Status

- **Status reads Bitbucket through a TWG profile login again.** With the
  `twg` client and no `TWG_BBC_USER`/`TWG_BBC_TOKEN` in the environment,
  status keys its Bitbucket reads by the identity `twg auth profile list`
  reports for the selected profile (configuration directory, profile, account
  and site), so they are cached and shared across refreshes and panes. Status
  still refuses a profile it cannot identify, or one without a Bitbucket
  login, and names the reason on each Bitbucket row; `taba doctor` now flags
  that case in its `bitbucket-client` row instead of reporting `ok`
  ([#610](https://github.com/lcorneliussen/taba/issues/610)).
