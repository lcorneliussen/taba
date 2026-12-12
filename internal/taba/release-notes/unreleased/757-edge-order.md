## Upgrade

- **Edge builds sit between the release candidates around them.** An edge
  build is now named after the latest published release in its commit's
  history, such as `0.2.12-rc.7.edge.<time>.g<commit>`, so it satisfies a
  compatibility range from that candidate and not one from the next. Earlier
  `0.2.12-edge.…` builds stay recognized; each commit keeps one edge build
  ([#757](https://github.com/lcorneliussen/taba/issues/757)).
