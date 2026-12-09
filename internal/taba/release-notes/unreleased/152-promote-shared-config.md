## Projects

- **Promotion keeps a shared `.config` in the parent folder.** A parent
  folder whose `.config` the ad-hoc collections share as their secrets root
  now becomes the project root in place, and that `.config` becomes the
  project's secrets root. Before, the folder made `taba init --promote` move
  the collection down into `main/` and give the project an empty secrets root
  of its own. A parent `.config` the collection does not use still moves it
  down, as before
  ([#152](https://github.com/lcorneliussen/taba/issues/152)).
