## Status

- **Service rows stay one line, and their problems are in details.** SERVICES
  no longer appends reasons and errors to the row, where they were cut off and
  repeated for every service affected by one runner problem. Each row keeps a
  short state: `checking` while the runner starts, `unknown` when it cannot be
  read, `config error`, `no answer`, `login` or `failed`. A `[d] Details` line
  counts the problems. `d`, or a click on a service with `--mouse`, opens
  details that list each problem once with the services it affects. Each
  problem has its full evidence, exact target, observation time and log
  command, and the details recommend the narrowest step. Inspect the runner
  instead of restarting, use the provider's own login flow, fix the refused
  configuration in the repository or collection the evidence points to, or,
  for a failure with no known fix, press Enter to ask the
  collection's agent to investigate. That request is rechecked against a fresh
  read before it is sent, and it is not repeated while it is pending. Status
  itself never restarts, logs in or widens access. Plain status lists the same
  problems below the table, and `--json` adds a structured `diagnosis` to each
  item
  ([#477](https://github.com/lcorneliussen/taba/issues/477)).
- **Named tunnels show their declared exposure.** Status reported every named
  tunnel's exposure as unknown, so a tunnel declared `tailnet`, `account` or
  `protected` was labeled `[public?]` and its hint suggested a setting that does
  not apply to named tunnels. Exposure now follows the policy's declared
  `access`
  ([#477](https://github.com/lcorneliussen/taba/issues/477)).
