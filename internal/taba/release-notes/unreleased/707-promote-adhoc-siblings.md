## Projects

- **Ad-hoc collections are promoted together.** `taba init --promote` in an
  ad-hoc collection whose parent folder fits now makes every ad-hoc
  collection there a member of the new project, each staying where it is.
  Before, only that collection became a member and the others stayed
  standalone for good. Their repositories join one registry, their owners
  are mirrored once per repository into `.bare/`, keeping every branch, tag
  and stash, their worktrees are re-pointed, and their secrets join the
  project's `.config`. An owner a collection already keeps in `.bare/` is
  taken along. Two collections registering one name for different remotes, a
  secret that differs at the same path, a setting the project does not share
  and branches that moved apart are refused, named, before anything changes
  ([#707](https://github.com/lcorneliussen/taba/issues/707)).
- **`taba init` in a folder of ad-hoc collections offers `--promote`.** It
  promotes them together in place. Before, the folder was refused as not
  empty ([#707](https://github.com/lcorneliussen/taba/issues/707)).
- **`taba init --join`** makes an ad-hoc collection in a local project's root
  a member collection: it copies the branches and stashes the project's
  owners lack, re-points the worktrees, merges the registry and secrets, and
  removes the collection's own. Run at the root, it joins every such
  collection. `--dry-run` shows the plan, and running it again completes an
  interrupted join ([#707](https://github.com/lcorneliussen/taba/issues/707)).
- **The promotion plan names what is in the way.** When the parent folder
  cannot become the project root, the plan lists each entry that prevents it
  and what to do, such as `notes.txt: not a collection, move it out`
  ([#707](https://github.com/lcorneliussen/taba/issues/707)).

## Doctor and status

- **Doctor points ad-hoc collections at promotion.** In an ad-hoc collection
  an `ad-hoc` row names the ad-hoc siblings sharing its repositories or
  secrets root and suggests `taba init --promote --dry-run`, and a
  `secrets-root` row names a collection whose secrets root differs from the
  one the others share, which is why it lacks their credentials. In the
  folder that holds ad-hoc collections, doctor lists them instead of failing
  ([#707](https://github.com/lcorneliussen/taba/issues/707)).
- **The status header says `ad-hoc`** in an ad-hoc collection, and the JSON
  snapshot carries `"ad_hoc": true`
  ([#707](https://github.com/lcorneliussen/taba/issues/707)).
