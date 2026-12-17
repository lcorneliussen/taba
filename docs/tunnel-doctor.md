# Named tunnels in `taba doctor`

`taba doctor` checks each named tunnel configured for the collection, so a
tunnel that cannot resolve shows up before someone tries to share a service.
The `named-tunnels` row is advisory: it never fails doctor. Without any tunnel
policy it reads `none configured`.

For each effective entry, from the project and collection tunnel policies,
doctor reports one of these states:

- `ok`: the definition resolves as far as doctor can check locally.
- `problem`: something would stop the tunnel; each problem comes with a fix.
- `disabled`: the entry is `enabled = false`, which also hides an inherited one.

It checks:

- **The service and its local target.** The service must be declared in the
  repository's task declarations. A literal `x-taba.url` must be a loopback URL,
  with a non-default port for Tailscale Serve, and an IPv4 or `localhost`
  HTTP URL with a port and no path other than `/` for devtunnel. A target
  from `x-taba.port_env` or `x-taba.url_env` is shown by variable name, for
  example `http://127.0.0.1:$WIDGET_PORT`; doctor assumes the variable holds
  a usable value. When a `port_env` variable is unset, the action instead
  uses the next task of the service that has a target. A service with none of these gets "declare `x-taba.port_env` or
  `x-taba.url` on `widget/web`".
- **Provider values a project default fixes for every collection.** A project
  default that sets `options.listener_port` for a Tailscale Serve tunnel whose
  target comes from `port_env` or `url_env`, or
  `options.registration` for a persistent devtunnel, gives every collection
  the same listener or registration. Only the first collection can use it.
  Doctor names the option; the fix is to omit it, so each collection derives
  its own (see [tunnel project defaults](tunnel-project-defaults.md)).
- **The repository identity.** The tunnel's repository must be checked out
  once in the collection under its registered name. A project default for a
  repository the collection has not checked out is left out instead, unless
  the collection still has to clean up a tunnel it registered for it (see
  [tunnel project defaults](tunnel-project-defaults.md#repositories-a-collection-lacks)).
- **The provider inputs that can be checked without provider I/O.** Each mode
  needs these inputs:

  | Mode | Inputs |
  |---|---|
  | `cloudflare/named` | `executable`, `hosting_file`, `management_file`, `cleanup_file` |
  | `cloudflare/quick` | `executable` |
  | `devtunnel/persistent` | `node`, `hosting_file`, `management_file`, `cleanup_file` |
  | `devtunnel/temporary` | `node`, `management_file`, `cleanup_file` |
  | `ngrok/domain` | `hosting_file`; with `reserve`, also `management_file` and `cleanup_file` |
  | `tailscale/serve` | `socket`, `node_id`, `dns_name` |

  An executable or Node path must be an executable file, a socket must exist
  as a socket, and a credential file must be a non-empty file of at most
  16 KiB inside the control root.

Doctor is observational. It does not source the collection env files, which
are receiver-owned shell code; only an explicit tunnel action reads
`port_env` and `url_env` values. Provider inputs are checked with `stat`
alone: doctor reads no credential file, connects to no socket, runs no
provider executable, hook or probe, makes no provider, account or network
request, and writes nothing. Diagnostics name provider input fields, never
their values or paths.

So an `ok` row does not mean the tunnel will start: the env value, the
daemon, the account and the credentials themselves are only checked when the
tunnel runs. In `--json`, the row carries the per-tunnel results under
`tunnels`.

Running doctor after an upgrade is separate work under
[#450](https://github.com/lcorneliussen/taba/issues/450).
