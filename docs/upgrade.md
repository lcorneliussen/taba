# Choosing and upgrading the CLI version

A project selects its taba release in one place. Everything else that names a
version is derived from it, records what was applied, or is a visible,
deliberate override. `taba env version` shows every layer and says what to do
when they disagree.

## The one selector

The harness pin, `.taba-version` in the harness, is the only version you
maintain. It holds one exact release, such as `0.2.12` or a release candidate
`0.2.13-rc.1`. Changing it is a harness commit reviewed like any other.

During the rename window a harness may still carry the legacy pin file. When
both files exist, the legacy file wins, and `taba env version` reports
`.taba-version` as `ignored`, with a `legacy_pin_conflict` notice if their versions
differ. Keep one file. See [rename configuration inputs](rename-config-inputs.md).

The `[compatibility] requires` range in `taba.toml` is not a second pin. It
says which releases may run this harness. `taba upgrade` writes it together
with the pin, and a pin outside its own range is reported as
`range_excludes_pin`.

## What is derived, applied or overriding

| File or value | Kind | Written by | Commit? |
|---|---|---|---|
| harness `.taba-version` | selector | you, or `taba upgrade` | yes, in the harness |
| harness `taba.toml` `[compatibility] requires` | range | you, or `taba upgrade` | yes, in the harness |
| collection `mise.toml` | derived from the pin | `taba env setup`, `taba new`, catch-up, `taba upgrade` | no (generated) |
| project root `.mise/config.toml` | derived from the pin at the harness default ref | `taba env root`, catch-up, `taba upgrade` ([details](project-root-version.md)) | no (generated) |
| installed releases | applied state | `mise install` | no |
| collection `mise.local.toml` | intentional override for this collection | you | no |
| one-shot or followed dev build | intentional override | `taba dev install`, `taba dev mode` ([details](development.md)) | no |
| `mise.toml` or other mise configuration in an enclosing folder | inherited when the collection selects nothing itself, as mise resolves it | you | no |
| global mise configuration | fallback outside any collection | you | no |
| running CLI | observed | starting a shell or pane | no |

`mise.tools` in `taba.toml` must not name the CLI; the pin is the only place a
harness selects it. An edge build is never pinned ([edge builds](edge-builds.md)).

## The upgrade path

1. **Choose a release.** `taba upgrade --dry-run` shows the latest release and
   its notes; `--version <release>` names a specific one, including a release
   candidate the project tests on purpose.
2. **Change the selector.** `taba upgrade [--version <release>]` writes the pin
   and the range, regenerates this collection's `mise.toml`, runs
   `mise install` and prints the release notes. It commits nothing.
3. **Review and merge.** Commit the two harness files on a branch, open the
   PR, and adapt anything the notes ask for. The release-notes and adoption
   steps are in [upgrade a harness](release-notes.md#upgrade-a-harness).
4. **Roll out.** After the merge, `taba upgrade --rollout` catches every
   collection's harness up, regenerates its `mise.toml` and installs the
   release. Collections with local work are left to their owners and listed.
5. **Activate.** A shell or pane keeps running the binary it started with.
   Restart it in the collection (mise must be activated in the shell) so it
   runs the selected release.
6. **Verify.** `taba env version` in a collection should show no notices.
   `taba doctor` reports the same in its `version` row.

A pin change alone does not finish an upgrade: until steps 4 to 6 ran, a
collection keeps selecting or running the old release, and `taba env version`
says which step is missing.

## Diagnostics

`taba env version` reads local files only. It fetches, installs and writes
nothing. `--json` emits the same report. Each mismatch is a notice with a
stable `kind` and a next action:

| Kind | Meaning | Next action |
|---|---|---|
| `config_unreadable` | mise cannot read the named configuration file, so it selects no release; the report shows none either | `mise ls --current` shows why; repair or remove that file |
| `pin_missing` | the harness pins no release; whatever is on `PATH` runs | `taba upgrade --version <release>` |
| `pin_invalid` | the pin file does not hold a release version | write one release version |
| `legacy_pin_conflict` | the legacy pin file and `.taba-version` disagree | keep one pin file |
| `range_excludes_pin` | the pin is outside `requires`, typically a half-finished or hand-edited upgrade | restore the harness files and rerun `taba upgrade`, or fix the range |
| `generated_missing` | the collection has no `mise.toml`, so nothing selects the pin here | `taba env setup` |
| `generated_stale` | `mise.toml` selects another release than the pin, or none | `taba env setup` |
| `local_override` | `mise.local.toml` selects a release for this collection only | remove the entry to return to the pin |
| `not_installed` | the selected release is not installed | `mise install` |
| `installed_inactive` | a newer release is installed but not selected | `taba upgrade --version <release>` to pin it for the project |
| `dev_build` | a dev build runs in place of the selected release | `TABA_DEV_BUILD=off` runs the release |
| `global_fallback` | the running CLI is the global mise default, not the collection's selection | activate mise in the shell, then restart |
| `running_differs` | the running CLI is not the selected release | restart the shell or pane |
| `running_outside_range` | the running CLI is outside the harness's `requires` range | `mise install`, then restart |

The report also lists the pin, the range, the collection `mise.toml`, local
overrides, a selection inherited from an enclosing folder, the global default,
installed releases, a dev build and the running binary's path. Where the
collection selects nothing itself, as in an ad-hoc collection, the nearest
mise configuration in it or an enclosing folder selects the release, as `mise
ls --current` reports it, and notices name that file; the global default
applies only when none does. For example, a collection whose harness moved to
0.1.61 while its environment and pane still use 0.1.54 shows `pin 0.1.61`,
`collection mise.toml 0.1.54 (stale)` and `running 0.1.54`, with `taba env
setup` and then a restart as the next actions.

## When the running CLI is too old

A newer harness may use configuration an older CLI cannot read. If loading the
harness fails and the running CLI is outside the harness's `requires` range,
the error says so first, for example `taba 0.1.54 is too old for this project
(requires >=0.2.12,<0.3, pin 0.2.12)`, names `mise install` and a restart, and
keeps the original error at the end. A CLI inside the range gets the original
error unchanged, and a harness that loads is not refused: `taba doctor` and
`taba env version` report the mismatch.

## Recovering

- **Stale environment.** `taba env setup` regenerates `mise.toml` from the pin.
- **Interrupted upgrade.** `taba upgrade` writes the pin first and the range
  second; a crash in between leaves `range_excludes_pin`. Upgrade refuses to
  run over changed pin or config files, so restore them with
  `git -C harness checkout -- .taba-version taba.toml` and run it again.
- **Older collections.** A collection created before `mise.toml` was generated
  shows `generated_missing`; `taba env setup` brings it in line.
- **Status panes.** `taba status` reports the same running-versus-pin drift in
  its [version notices](status-version.md#version-notices).
