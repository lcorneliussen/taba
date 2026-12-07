## Upgrade

- **`upgrade --rollout` repairs idle collections that still name an old
  control root.** A collection whose generated `.env.collection` names a
  control root the receiving policy no longer allows, for example after the
  workspace's root moved while that collection sat idle, used to fail the
  rollout until someone ran `env setup --repair-generated-roots` in it. When
  the repair is unambiguous, the rollout now does it: the receiving policy
  resolves one root, every generated root alias names the same old root, the
  user-local `.env.collection.local` agrees with the policy, and the
  collection's agent is idle. `--rollout --dry-run` lists such a collection as
  `would repair control root <old> → <new>` and writes nothing. A real rollout
  rewrites only the generated file and regenerates it without running hooks,
  so provider identity hints such as `GH_CONFIG_DIR` return even when the
  collection's env stage is skipped (for example for a dirty harness). It
  reports a `repaired-root` row and then sweeps the collection as usual.
  Otherwise the refusal stays: a stale root in `.env.collection.local` is
  never rewritten and is reported `needs-owner`, a busy agent is
  `needs-owner`, and inconsistent generated roots stay `failed`. Plain
  `catch-up` never repairs roots
  ([#664](https://github.com/lcorneliussen/taba/issues/664)).
