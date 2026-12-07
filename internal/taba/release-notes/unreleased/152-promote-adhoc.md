## Projects

- **Promote an ad-hoc collection to a project.** `taba init --promote` (or
  `taba project init --promote`) turns an ad-hoc collection into a member of a
  local project. Its parent folder becomes the project root when it holds only
  this collection, other ad-hoc collections and version-manager files;
  otherwise the collection's folder becomes the root and the collection moves
  down into `main/` (`--collection` names it). Owners are mirrored into the
  project's `.bare/` and the worktrees re-pointed at them, so branches,
  stashes and uncommitted work stay, and the per-user cache or your own
  checkout keeps serving other ad-hoc collections. The registry, settings,
  hooks and secrets root carry over. Each worktree's state is verified, and
  running `taba init` again completes an interrupted promotion
  ([#152](https://github.com/lcorneliussen/taba/issues/152)).
- **`taba new <slug>` in an ad-hoc collection offers the promotion.** It
  shows the plan and, by default, promotes the collection and creates `<slug>`
  in the new project; choice 2, or `taba new --standalone <slug>`, makes a
  standalone ad-hoc sibling as before. Without a terminal it lists both and
  exits non-zero unless `--promote` or `--standalone` is given
  ([#152](https://github.com/lcorneliussen/taba/issues/152)).
