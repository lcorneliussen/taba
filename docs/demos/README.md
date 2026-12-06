# Recorded WTC demos

These terminal recordings run real commands against fresh synthetic Git repos.
The current minimal harness recording uses v0.2.4; its new filenames require a 0.2.0 or later pin. Other recordings below retain their historical source behavior and WTC branding. No
service runner, forge account, desktop session, or agent is needed.

## One task, two repositories

Run `wtc new add-search api web`, then open the live view with `wtc status`.
Quit with `q`, make a frontend edit, and refresh with `r`.
No flags are needed to choose the interactive view in a terminal.

![Create and inspect a collection](collections.gif)

[Transcript](collections.txt) · [Asciicast](collections.cast)

## Environment and secret inventories

Browse `wtc env list` and `wtc secrets list` with their default TUIs. Move the
selection to inspect names, scopes, and link states. Environment values and
credential contents are never shown; the fixture files contain synthetic data.

![Browse environment and secret link inventories](inventories.gif)

[Transcript](inventories.txt) · [Asciicast](inventories.cast)

## Small harness scaffold

Recorded with the published v0.2.4 native CLI. The cast header records its version, binary SHA256 and public source revision. New harnesses write `.taba-version` and `taba.toml`.

Create six project-owned files without initializing Git, contacting a remote,
installing tools, or running hooks. The harness owns its registry and pins;
standard collection instructions come from the CLI. The two flags shown here
are required: the remote to record and the exact CLI version to pin.

![Scaffold a minimal harness](harness.gif)

[Transcript](harness.txt) · [Asciicast](harness.cast)

## Experimental runtime

The next two recordings demonstrate the opt-in dekit runtime available from
v0.1.40. They were captured with a prerelease candidate using
`record_runtime.py` (see below). Runtime support remains experimental.

### Services, grouped endpoints, and logs

Start an existing build-and-run command and its loopback relay as one group.
Read their status and logs, restart with the cached build, then stop processes.
The synthetic owned data folder and append-only logs remain after `down`.

![Service lifecycle](runtime.gif)

[Transcript](runtime.txt) · [Asciicast](runtime.cast)

The relay runs on the same machine. It demonstrates grouping and dependencies;
it does not demonstrate cross-machine access or a cloud provider. Replace it
with the project's existing foreground tunnel command for real onboarding.

### Cleanup failure

A deliberate resource teardown failure blocks retirement and preserves the
worktrees. Correct the override and retry: owned resources and the collection
are removed, while a synthetic shared resource marker remains.

![Retirement failure and retry](cleanup.gif)

[Transcript](cleanup.txt) · [Asciicast](cleanup.cast)

## Reproduce

Supply a published CLI binary, Python 3, Git, and `pyte` 0.8.2 for capturing
readable TUI screen transcripts. The optional
[agg](https://github.com/asciinema/agg) 1.9.0 executable converts casts to GIFs:

```sh
python3 -m venv /tmp/wtc-demo-venv
/tmp/wtc-demo-venv/bin/pip install pyte==0.8.2
/tmp/wtc-demo-venv/bin/python docs/demos/record.py --wtc /path/to/taba --only harness --cli-version 0.2.4 \
  --source-revision 2191843cc2b3c28ac16fe7a09f731c992fabbc22 --agg /path/to/agg
```

Future core recordings invoke the canonical `taba` command and keep its actual terminal output; no rename notice is suppressed. Existing collections and inventory media remain historical.

The exact pin defaults to the supplied stable binary’s version; `--cli-version` verifies an explicit pin. `--only harness` leaves other clips unchanged; omit it to record all three core scenarios. `--source-revision` accepts the full public source commit verified for that binary. Omitting `--agg` records only casts and transcripts. The script uses fresh local
fixture repos and an explicit environment, and removes its temporary workspace.
Normal bootstrap clones your harness from its forge remote.

GIFs use the Nord palette, 20px monospace text, and an 88 × 16 terminal.
Commands are typed at a readable pace; output and TUI updates are captured
live from a real pseudoterminal. The last TUI stays visible at the end of the
recording; the script sends `q` and waits for the process to exit afterward.
TUI transcripts contain the actual screen just before quitting, with repeated
blank rows collapsed, rather than raw cursor-control sequences.

The pin equals the supplied stable binary’s version and is fixture metadata only. Every core scenario uses that binary with development handover disabled; the version check and provenance header apply to all core scenarios. No pin is installed or changed in your projects. Captures
replace only their own temporary sandbox path with `~/wtc-demo`; transcripts
also normalize terminal whitespace. Inspect all captures before publishing.

### Runtime recordings

The runtime and cleanup recordings need dekit 0.10.0 or 0.11.0 and use their own script:

```sh
python3 docs/demos/record_runtime.py \
  --wtc /path/to/taba --dekit /path/to/dekit --agg /path/to/agg
```

It creates its own temporary repos and owners, launches only loopback services,
and removes its fixture. The relay runs on the same machine; it shows grouping
and dependencies, not cross-machine access or a cloud provider.
