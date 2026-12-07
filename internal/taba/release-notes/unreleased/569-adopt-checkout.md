## Projects

- **`taba init --adopt` adopts an existing Git checkout in place.** Run at
  the top level of an ordinary checkout, it turns the folder into a local
  project: the checkout's `.git` becomes the shared owner in
  `.bare/<repo>.git` and the working files become `main/<repo>`, a worktree
  of it, still on the same branch. Nothing is re-cloned, reset or fetched:
  history, local branches, tags, stashes, hooks and staged, unstaged and
  untracked changes are kept and verified after the move. Ignored files stay
  in the worktree; the plan lists those that look like configuration or
  secrets without reading them, and `--config <path>` moves a selected one to
  `.config/<repo>/` and links it back. Unsupported checkouts (linked
  worktrees, submodules, Git LFS, an operation in progress, a nested
  checkout) are refused before anything moves, and running `taba init` again
  completes an interrupted adoption
  ([#569](https://github.com/lcorneliussen/taba/issues/569)).
- **Attach a project repository to a local project later.** At a local
  project root `taba init --remote <url>` (or `--adopt --remote <url>` in one
  run) attaches an existing project repository whose registry lists the
  project's repositories with the same remotes, reusing their owners and
  checkouts ([#569](https://github.com/lcorneliussen/taba/issues/569)).
