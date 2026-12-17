## Rename

- **taba names for hooks, task metadata and the browse overlay.** A harness can keep its hooks in `hooks/taba/` and its browse view in `overlays/browse/taba-browse.lua`, and a repository can declare service metadata as `x-taba` in `.harness/dekit.tasks.yaml`. When both names exist, the taba one is used, and `taba doctor` lists the old one with its migration step. With the old names off, only the taba names are read. `taba svc add` writes `x-taba` once the old names are off ([#737](https://github.com/lcorneliussen/taba/issues/737)).
