## Status

- **Merged PRs settle under a busy forge budget.** Routine background reads
  leave a small reserve of the shared request budget, so the one read that
  records a merged or declined PR, and `r`, are no longer starved by other
  panes. `r` reads such PRs before any open list. Resolved commit prefixes and
  finished builds of an unchanged branch head are kept, and repositories idle
  on their base branch, or detached, with no PR read builds every 15 minutes
  ([#634](https://github.com/lcorneliussen/taba/issues/634)).
