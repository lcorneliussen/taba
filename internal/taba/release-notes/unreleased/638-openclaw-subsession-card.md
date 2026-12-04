## OpenClaw

- **A collapsed collection card no longer hides sub-session work.** When a
  sub-session has commits the collection doesn't have yet, the collapsed header
  shows `⑂` and the count in the attention tone, the same tone as uncommitted
  files and commits to push. Its tooltip names each sub-session and says to
  merge it into the collection, not push it. The header shows `⑂ ?` when
  comparing a sub-session with the collection failed, and nothing when
  everything is merged or the comparison hasn't run yet
  ([#638](https://github.com/lcorneliussen/taba/issues/638)).
- **Adding repositories no longer changes which collection a conversation
  belongs to.** When a conversation owns worktrees from more than one
  collection, the oldest one stays the collection and the others stay
  sub-sessions. Before, the collection with the most repositories won, so a
  collection added later could take over and hide the commits of the first
  one. A session with no creation time counts as older than any that has one,
  and hosts that record no creation times still pick the collection with the
  most repositories
  ([#638](https://github.com/lcorneliussen/taba/issues/638)).
