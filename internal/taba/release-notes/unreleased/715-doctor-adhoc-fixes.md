## Doctor

- **No false `version` drift from an enclosing folder's pin.** When the
  collection selects no release itself, doctor and `taba env version` now
  resolve the nearest mise configuration in it or an enclosing folder, as
  `mise ls --current` does, before the global default. Drift is reported only
  when that selection differs from the running binary, and names the file that
  selects it ([#715](https://github.com/lcorneliussen/taba/issues/715)).
- **`secrets-root` says when a collection has no secrets root.** An ad-hoc
  collection whose default secrets root does not exist is reported as getting
  none of the shared credentials, instead of as using a folder that is not
  there. The row now appears only in the collection it concerns
  ([#715](https://github.com/lcorneliussen/taba/issues/715)).
- **No Bitbucket client advisory without Bitbucket.** The `bitbucket-client`
  row reads `not checked` unless a repository in the collection or project has
  a Bitbucket remote ([#715](https://github.com/lcorneliussen/taba/issues/715)).
- **The `ad-hoc` row names the whole promotion group.** In a member it lists
  every ad-hoc collection in the folder, which `taba init --promote` takes
  together, so it agrees with doctor in the folder
  ([#715](https://github.com/lcorneliussen/taba/issues/715)).
