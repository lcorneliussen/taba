## Upgrade

- **The rollout report says which CLI each collection selects.** `upgrade
  --rollout` ends with a `version` row per collection: the release it selects
  and from which file, next to the harness pin, using the same observation as
  `env version`. A collection that falls back to the global mise default, or
  whose generated `mise.toml` does not select the pin, is `needs-owner` with
  the command that fixes it, so the rollout no longer reads as done while a
  collection still runs an old global release. A local override or a dev
  build that takes over is shown as `overridden`
  ([#242](https://github.com/lcorneliussen/taba/issues/242)).
- **Status-pane rows name the release and cover busy collections.** A
  restarted (or, on a dry run, planned) status pane names the release it now
  runs. A collection left alone because its agent is working or blocked gets
  a status row saying its pane still runs its current binary. A `needs-owner`
  harness row ends with the single `catch-up` command that refreshes the
  environment and restarts the status pane once the owner has settled it
  ([#242](https://github.com/lcorneliussen/taba/issues/242)).
- **"PR state unavailable" says what to do next.** Its row names the PR or
  branch, the forge operation and the cause as before, and now also tells the
  owner to fix that cause or enlist the PR, then which `catch-up` to rerun
  ([#242](https://github.com/lcorneliussen/taba/issues/242)).

## Open

- **`open --list` shows an agent stuck at startup as blocked.** An agent pane
  whose foreground is a shell is checked against herdr's agent registry, by
  pane and by the collection's agent name, before it is called empty. A
  blocked agent is listed as `blocked (claude)` and a working one as `claude
  working` (with `in pane <id>` when its name is held elsewhere); `open`
  leaves either for its owner instead of failing with `agent_name_taken`
  ([#242](https://github.com/lcorneliussen/taba/issues/242)).
