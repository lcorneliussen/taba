# Driving collections with Rex

Rex is a terminal multiplexer with a native app; its server keeps sessions,
tabs and panes alive while no app is attached. `taba open` drives it the way
it drives herdr (`instructions/herdr.md`): the same panes, layouts, repair,
trim and retirement. This guide lists only what differs. Like herdr, it is
**ergonomics only**: closing a collection's tabs must cost nothing.

## When taba uses Rex

`taba open --runtime rex` opens the current collection in Rex and remembers
that choice. Use `--runtime herdr` to switch back.

Before switching, close the collection's workspace in the previous runtime.
A running agent cannot move, so even a dry run reports the open workspace
and refuses the switch. Once it is closed, preview the switch with
`taba open <collection> --runtime rex --dry-run`. Run the same command
without `--dry-run` to open the collection in Rex.

To make Rex the default for one project, set `TABA_MULTIPLEXER=rex` in
that project's machine settings file under `$TABA_CONFIG_ROOT`. Use
`wtc.env` if it exists, otherwise `taba.env`. This default applies only to
collections with no recorded runtime.

Set `TABA_MULTIPLEXER` to `herdr` or `rex`. Other nonempty values are
errors. A nonempty environment value overrides the settings file. With
compatibility enabled, `WTC_MULTIPLEXER` still works. Without a setting,
taba chooses herdr unless it runs in a Rex terminal (`REX_BLOCK` set)
without herdr on `PATH`.

`taba host` reports the host for the caller and ignores the collection's
recorded runtime. `taba new --open` uses the source collection's runtime
and records it for the new collection. Catch-up and `taba upgrade --rollout`
reach each collection in its own runtime. A Rex terminal taba did not open
counts as a plain terminal, so an ad-hoc collection retires in place there.
`taba retire <other>` closes the collection's workspace in its runtime and
removes the record with the folder.

taba never starts or stops the Rex server. A missing server is an error:
start Rex (the app, `rex server start`, or `rex server run` on a machine
without a desktop session) first.

## Shape

```text
Rex server                          one per user, shared by everything
└─ session "<project>"              one per project, like the herdr session
   ├─ tab "<collection>"            agent | status, and in wide browse, review, shell
   ├─ tab "<collection>/tools"      browse / review / shell (narrow only, once one is added)
   └─ tab "<other collection>"      …
```

A collection's first tab is what herdr calls a workspace, so a Rex sidebar
lists the collections as one flat list, as herdr does. The session is named
like the herdr session (`<project>`, `--session`, `$HARNESS_HERDR_SESSION`,
the `[herdr] session` setting). Other Rex sessions are never touched.

Earlier versions opened each collection in its own session
`<project>/<collection>`. `taba open` refuses a collection that still has
such a session, because its agent still runs there: close it
(`rex close <id>`), then open again.

Wide, narrow, `auto`, `--add`, `--full`, `--trim`, `--list` and `--dry-run`
behave as in herdr. `auto` measures the Rex window taba runs in and picks
narrow below `TABA_LAYOUT_NARROW_AT`. From anywhere else, it picks wide.

Every pane taba creates starts in the collection root with the collection's
environment, the same values a herdr workspace gets. A Rex terminal takes no
environment, so taba starts each pane as `env <settings> $SHELL -l`. A pane
you split yourself does not get it.

Moving panes between tabs keeps the tab an app shows.

## Agents and their state

`taba open` types the agent's command at the agent pane's prompt, so the
shell comes back when the agent exits and the next open restarts it. The
program per kind is `claude`, `codex`, `gemini`, `opencode`, `cursor-agent`
(kind `cursor`), `pi` or `agy`; other herdr kinds are refused. Claude starts
with `--dangerously-skip-permissions` and
`--remote-control "<session>--<collection>"`, as under herdr.

Rex cannot tell when an agent is ready for input. The first prompt of a
fresh collection is therefore passed as the start argument to `claude` and
`codex`, which open their session with it. Other agents start without it,
and the open reports that the first prompt was not sent.

An agent's state is what it reports itself with OSC 7501 (Claude Code
does), from the process in the pane's foreground. `taba open --list` shows
it as under herdr; an agent that reports nothing is `unknown`, never `idle`.

`taba status`'s next actions send a prompt only to an agent that reports
`idle` or `done`. `taba catch-up --idle-only` (and so `taba upgrade
--rollout`) leaves a collection to its agent while it is `working`,
`blocked` or `unknown`, since an agent that reports nothing may be mid-turn.

`taba catch-up`'s status pane reload and `taba status --procs` work as under
herdr; `--procs` lists the processes in the panes of the project's Rex
session.

## Retirement

`taba retire .` from a collection's own pane hands off to a `--cleanup--`
tab in the project session, which waits for the agent to finish its turn,
closes the collection's tabs and removes the folder. An agent that
reports `blocked` is waiting for you and has not finished. One that reports
nothing counts as finished once its visible screen has not changed for a
minute; taba cannot tell it apart from one that waits for an answer without
saying so.

## Limits under Rex

- `taba open --focus` needs Remote Control on in the Rex app (Settings,
  General); without it the open reports the refusal.
- A "focused" pane, which `--trim` keeps, is the focused pane of the active
  tab of any session a Rex app has open, whether or not the app shows that
  session right now.

## Inspecting by hand

```bash
rex ls                                   # sessions; one per project
rex window ls -s <project>               # tabs; one per collection, plus <name>/tools
rex session inspect <project> --json     # tabs, panes and their labels
rex block call -b <pane> program_status  # what the agent reports
rex capture -b <pane> --trim             # a pane's screen
```

Never kill running state to apply a change (see herdr.md, "Never kill
running state"); `rex kill`, `rex block close` and `rex window close` end
the programs in them.
