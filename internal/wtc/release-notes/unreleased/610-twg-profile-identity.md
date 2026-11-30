## Status

- **Status reads Bitbucket through a TWG profile login again.** Without
  `TWG_BBC_TOKEN`, status shares Bitbucket reads under the profile TWG reports
  and names the reason on each row when it cannot identify one; `taba doctor`
  flags that case instead of reporting `ok`. This replaces the TWG token
  requirement from [#584](https://github.com/lcorneliussen/taba/issues/584)
  ([#610](https://github.com/lcorneliussen/taba/issues/610)).
