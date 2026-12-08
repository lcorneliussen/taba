# CLI version in status

The live status header keeps `taba/wtc status` together (`taba status` from
0.3.0), followed by the collection and refresh timing. The running CLI version
appears at the end of that same line as a muted suffix, including before the
first refresh completes and while a refresh fails or runs offline. The suffix
may clip or disappear in narrow terminals so the primary title and timing keep
their space; it adds no rows. It comes from the process's build version,
independently of the harness pin, installed binaries and cached snapshot
metadata. No version probes or network requests run on refresh.

Stable versions link to that version's GitHub release notes using a native
terminal hyperlink (modifier-click in supporting terminals). `--no-click`
disables the ordinary mouse targets of `--mouse`; native terminal hyperlinks remain.
`NO_COLOR` preserves links, while `TERM=dumb` renders plain text. Development,
prerelease and custom builds show their build label without inventing a release
URL. A missing version appears as `unknown`.

Local JSON snapshots add the optional `cli_version` field without changing
schema 1. Markdown and one-shot tables show the same snapshot producer version;
the table also places the version after its collection and timestamp.
Reading `--cached` preserves the producer's version; older snapshots without
the field show an unknown producer. The live TUI always shows its own running
version, even when it initially displays rows from an older snapshot.

## Version notices

A collection's status also reports when the CLI it runs is not the one the
collection would select now. The notices appear under the header in the live
view and the one-shot table, as `Version:` lines in Markdown, and in the
optional `version` object of local JSON snapshots, each with a stable `kind`:

| Kind | Shown when | Text |
|---|---|---|
| `dev_source_ahead` | the selected one-shot dev build's source checkout has commits after the built commit | `dev build source N commit(s) ahead; run taba dev install` |
| `dev_build_replaced` | a restart would select a one-shot dev build other than the running one | `newer build V installed; restart status` |
| `dev_build_ignored` | a one-shot dev build is older than the release a restart selects (the running release, or the collection pin when the running CLI is older), so it is not used | `older dev build V ignored; S selected` |
| `harness_tip_pin` | the fetched harness development tip pins a newer release than the collection's harness, including a release candidate the project pinned | `origin/main pins V, collection P; run taba catch-up --harness-only` |
| `running_behind_pin` | the running CLI is older than the collection's pin and no dev build at or above that pin would take over | `collection selects P; restart status` |

The `version` object also carries the observed `running`, `dev_build`,
`dev_source_ahead`, `collection_pin`, `harness_tip_ref` and `harness_tip_pin`
values. The observation reads local files and refs only: no fetch, install,
rebuild or restart. It counts source commits with one `git rev-list` and reads
the tip pin with one `git show` (two when the tip renamed the pin file), only
in a single collection's status, never on other commands or in workspace
sweeps. Followed dev builds (`taba dev mode`) keep their own rebuild and
handover and get no dev or `running_behind_pin` notices. `TABA_DEV_BUILD=off`
suppresses the dev notices only, since a restart then selects the pinned
release.
Workspace sweeps (`--all`) and standalone checkouts carry no `version` object.
The live view drops the notices of a cached snapshot and shows its own after
the first refresh.

Existing gateway version and plugin mismatch displays are unchanged (#133).
