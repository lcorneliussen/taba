## Collections

- **`new` and `add-repo` run the `skills.render` hooks, and Cursor can have
  its own hook file.** `new` and `add-repo` now run `skills.render.pre.sh`
  and `skills.render.post.sh` around rendering, as `skills render` and
  `catch-up` already did, each in the collection that was rendered. A harness
  with `hooks/cursor-hooks.json` gets `.cursor/hooks.json` linked to it by all
  four commands, falling back to `hooks/agent-env.json` without one; a real
  file at `.cursor/hooks.json` stays a local override
  ([#530](https://github.com/lcorneliussen/taba/issues/530)).
