## Doctor

- **No false `version` drift from an enclosing folder's pin.** When the
  collection selects no release itself, doctor, `taba env version` and the
  rollout's `version` row now resolve the nearest mise configuration in it or
  an enclosing folder, as `mise ls --current` does, before the global default.
  Drift is reported only when that selection differs from the running binary,
  and names the file that selects it. Tool entries are read as mise reads
  them: the version of a table, the first of an array or of several versions
  in `.tool-versions`, and an empty entry selects nothing
  ([#715](https://github.com/lcorneliussen/taba/issues/715)).
- **`secrets-root` says when a collection has no secrets root.** An ad-hoc
  collection whose default secrets root does not exist is reported as getting
  none of the shared credentials, instead of as using a folder that is not
  there. The row now appears only in the collection it concerns
  ([#715](https://github.com/lcorneliussen/taba/issues/715)).
- **No Bitbucket client advisory without Bitbucket.** The `bitbucket-client`
  row reads `not checked` unless a repository in the collection or project has
  a Bitbucket remote ([#715](https://github.com/lcorneliussen/taba/issues/715)).
- **The `ad-hoc` row names every collection promotion takes.** In an ad-hoc
  collection it lists all the ad-hoc collections in the same folder, which
  `taba init --promote` takes together, so it agrees with doctor run in that
  folder ([#715](https://github.com/lcorneliussen/taba/issues/715)).
