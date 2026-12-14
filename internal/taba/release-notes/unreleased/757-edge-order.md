## Upgrade

- **Edge builds sort between the release candidates around them.** An edge
  build is named after the latest published release in its commit's history,
  such as `0.2.12-rc.7.edge.<time>.g<commit>`. A range such as
  `>=0.2.12-rc.7` accepts it, and `>=0.2.12-rc.8` does not. Earlier
  `0.2.12-edge.…` builds are still recognized but sort below every candidate
  of their version, so choose a newer build to satisfy a candidate's range. A
  commit that already has an edge build is not published again under the new
  name ([#757](https://github.com/lcorneliussen/taba/issues/757)).
