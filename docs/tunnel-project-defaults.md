# Tunnel project defaults

A project can declare a named tunnel once, in
`<project-root>/.config/tunnels.toml`, and every collection inherits it. A
collection's own `.config/tunnels.toml` entry with the same
`<repo>.<service>.<name>` replaces the inherited one completely.

## Repositories a collection lacks

Most collections check out only some of the project's repositories. A
project default for a repository a collection has not checked out does not
apply there: `taba svc`, `taba status` and `taba doctor` leave it out, as
the control root's other per-repository configuration is not applied to an
absent repository either. It applies again once the repository is checked
out. A folder named for the repository that taba cannot read as a checkout at
all still counts as present, so doctor can report it; a readable checkout of
another repository does not. Two cases stay visible:

- A definition in the collection's own `.config/tunnels.toml` for a
  repository the collection lacks. Doctor reports it as a problem to fix. A
  `[starts]` selection there is a session choice, not a definition, and does
  not keep an inherited default listed.
- A tunnel the collection registered or started before its repository was
  removed. Its row stays until its retained cleanup has been run with
  `taba svc tunnel <repo>/<service> --name <name> --action unregister`.

## Configure

Write a project default from any collection of the project. The definition
file is a tunnel policy document: `schema = 1` and exactly the one
`[tunnels.<repo>.<service>.<name>]` entry being written. Running the command
without `--definition` or `--disable` prints a template for that entry.

```sh
taba project configure tunnel widget/web tailnet --definition tailnet.toml
taba project configure tunnel widget/web external --definition external.toml
taba project configure tunnel widget/web external --disable   # enabled = false
```

Collection overrides and the tunnel's lifecycle stay with `taba svc tunnel`:

```sh
taba svc tunnel widget/web --name external --action configure --definition /absolute/mine.toml  # this collection only
taba svc tunnel widget/web --name tailnet                                                       # start
taba svc tunnel widget/web --name tailnet --stop
```

A tunnel command names the service, `widget/web`, not one of its tasks such as
`widget/web/server`. Starting a tunnel starts only the task it targets, never
the service's other tasks, such as one declared with `autostart: false`.

`--stop` also records, in the collection's `.config/tunnels.toml`, that the
tunnel stays off in this collection, even when the project default starts it
with the service. `taba svc` shows such a tunnel as `start-off (stopped here)`;
starting it again records that it starts here.

`taba svc tunnel … --action configure --project`, the earlier way to write a
project default, still works and prints a deprecation notice. `--json` returns
the written policy file, the entry and the collection's named tunnels.

A project default can leave out the provider value that has to differ between
collections. Each collection then derives its own value, which stays the same
across restarts, runner restarts and taba upgrades:

| Mode | Omitted option | Derived value |
|---|---|---|
| `tailscale/serve` | `options.listener_port` | the service's collection port, so `https://<host>.<tailnet>.ts.net:<port>` mirrors the local URL |
| `devtunnel/persistent` | `options.registration` | `<user>-<collection>-<service>-<hash>`, so the `*.devtunnels.ms` URL stays per collection |

Together, a tailnet entry that starts with the service and a devtunnel entry
that stays off until someone outside the tailnet needs it:

```toml
# <project-root>/.config/tunnels.toml
schema = 1
[tunnels.widget.web.tailnet]
provider = "tailscale"
mode = "serve"
access = "tailnet"
start_with_service = true
[tunnels.widget.web.tailnet.inputs]
socket = "/var/run/tailscaled.socket"
node_id = "<host node id>"
dns_name = "<host>.<tailnet>.ts.net"

[tunnels.widget.web.external]
provider = "devtunnel"
mode = "persistent"
access = "public"
start_with_service = false
```

An explicit option always wins, whether it is written in the project default
or in a collection override.

## Derived listener port

The port is the one the service's local target uses: the value of its
`x-taba.port_env` variable in the collection env, or the port in its `x-taba.url`
or `x-taba.url_env`. Collections get their own port ranges and keep them, so with
`port_env` two collections never share a listener. A literal `x-taba.url` port
is the same in every collection; give such a service a collection override with
its own `listener_port`. When two collections ask for the same Tailscale
listener and path, the second is refused with the entry that holds it, for
example `held by alpha/widget/web/tailnet`. A target without an explicit port cannot derive one.
Set `options.listener_port` instead.

## Derived registration name

The name has lowercase letters, digits and single hyphens and is at most 60
characters. Its readable part is the local user name, the collection folder
name and the service, shortened when it is too long. The hash suffix covers the
local user name, the collection's tunnel owner and the full
`<repo>/<service>/<name>` entry, so two collections with the same folder name,
two repositories with the same service and two entries for one service never
share a registration.

The name is part of the `*.devtunnels.ms` URL, so anyone who gets the link sees
the local user name and the collection folder name. For a public tunnel whose
URL should not carry them, set `options.registration` explicitly.

The name is recorded with the registration. While that registration is
retained, taba reuses the recorded name, even if the user name or the
derivation changes. A devtunnel registered without a name by an
earlier taba keeps its recorded definition while it is retained and its policy
is unchanged, so upgrading does not ask for approval again. After
`--action unregister` nothing is retained, and the next registration derives
the name.

## Status and approval

`taba svc` and `taba status --json` show the resolved value of a named tunnel,
for example `port 42001 (derived)` or `registration widget-fixed (explicit)`. In
JSON, the row carries `tunnel_listener_port` or `tunnel_registration`, and
`tunnel_derived` lists the options the collection derived.

A derived value is part of the tunnel's definition. A changed collection
port or registration name is a definition change, so it is treated like any
other changed definition:
an `--expected-definition` taken before the change is refused, approval is
needed again, and the old registration is cleaned up before the new one
is used. The tunnel never moves to the new value silently.
