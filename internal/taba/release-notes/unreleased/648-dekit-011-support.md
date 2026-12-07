## Services

- **Support dekit 0.11 alongside 0.10.** Status shows 0.11's `waiting` and
  `blocked` tasks, with a diagnosis naming the blocking dependency, and
  `taba svc up` stops at once on a blocked task; config changes apply with
  native `reload`. dekit 0.10 stays supported, and nothing switches until a
  harness changes its `github:pvolok/dekit` pin
  ([#648](https://github.com/lcorneliussen/taba/issues/648)).
- **Moving a harness from dekit 0.10 to 0.11.** Before changing the pin,
  rename any task whose path sits under another task's (`web` beside
  `web/dev`): 0.11 refuses to start such a config. After the pin moves, each
  collection whose runner still runs 0.10 must move it once; `taba svc up`
  refuses until then and says how. Run
  `taba svc dekit -- runner upgrade --binary <pinned dekit>` to keep the
  services running, or `taba svc down` then `taba svc up`. A bare
  `dekit runner upgrade` keeps 0.10, because taba's generated config still
  names the old binary. With 0.11, a dependency stops once the job or task
  that needed it is done, and shows as stopped
  ([#648](https://github.com/lcorneliussen/taba/issues/648)).
