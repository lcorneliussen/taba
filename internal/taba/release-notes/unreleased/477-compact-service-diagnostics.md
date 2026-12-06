## Status

- **Service rows stay one line; `d` opens their problems.** Each SERVICES row
  shows one short state (`checking`, `unknown`, `config error`, `no answer`,
  `login`, `failed`). `d` lists each problem once, with what it affects, its
  full evidence and the narrowest next step; Enter asks the collection's agent
  to investigate only failures with no known fix, after a fresh recheck.
  `--json` carries a structured `diagnosis`
  ([#477](https://github.com/lcorneliussen/taba/issues/477)).
- **Named tunnels show their declared exposure.** A named tunnel declared
  `tailnet`, `account` or `protected` is no longer labeled `[public?]`; a
  running tunnel still shows the wider access it serves until it is replaced
  ([#477](https://github.com/lcorneliussen/taba/issues/477)).
