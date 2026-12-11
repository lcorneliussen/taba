## Projects

- **Group promotion takes along an owner a checkout uses.** An ad-hoc
  collection created by an older release may have no `owner:` line for a
  repository whose checkout hangs off `.bare/<repo>.git` beside it. `taba
  init --promote` refused that owner as `not the owner of a repository of
  these collections; move it out`, although moving it would have broken the
  checkout. Promotion and `taba init --join` now read the owner each
  checkout uses from its `.git` file, take it along, and say in the plan
  when the registry records another owner or none. An owner no collection
  records or uses is still refused
  ([#713](https://github.com/lcorneliussen/taba/issues/713)).
- **Group promotion merges settings only one collection has.** A setting
  that no other collection sets to a different value, such as an extra
  `[mise.tools]` pin, joins the project's settings, listed in the plan as
  `merge  mise.tools.<tool> = "x.y.z" (from <collection>)`. Only two
  collections giving one setting different values are refused, and the
  refusal names both collections, both values and both files. The plan
  names which collection's configuration becomes the project's and why
  ([#714](https://github.com/lcorneliussen/taba/issues/714)).
- **One dry run names everything in the way.** Promoting a folder of ad-hoc
  collections lists entries in the way, owner problems, conflicting
  settings and secrets together, one per line, instead of one kind per run.
  Run inside one of the collections, the plan that moves it down also names
  what keeps the group from promoting in place
  ([#714](https://github.com/lcorneliussen/taba/issues/714)).
