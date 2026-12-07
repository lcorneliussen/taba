# Projects

A **taba project** is a named set of repositories that collections work in.
The project's root marks it and holds its configuration. A **registry** lists
those repositories: kept under the root, or read from the project's own
repository (a directory in the project or a commit of its bare owner). A
**collection** is one task's worktrees; it either belongs to a project or is
**ad hoc** and keeps its own registry.

Projects do not depend on the terminal host. The same commands work in herdr,
in a plain terminal and under OpenClaw. Only the source of the listing changes:
the gateway's configured projects under OpenClaw or in a sandbox whose
`WTC_GATEWAY_GIT` names the gateway's service (see
[sandbox project discovery](sandbox-projects.md)), and local discovery
everywhere else.

## Where a directory sits

`taba project show` reports one of these location kinds. `--json` uses the
names in the second column.

| Location | `location` | What makes it one |
| --- | --- | --- |
| Project root | `project` | `.taba/project.toml` (any directory below it, outside a collection), or a folder whose generated `.mise/config.toml` records the project's harness (older layout) |
| Member collection | `member-collection` | `.taba/collection.toml` pointing at an enclosing project, or a collection in the older layout whose project repository worktree carries `.harness-repos.yml` |
| Ad-hoc collection | `standalone-ad-hoc` | a collection made by `taba new --standalone`, with its own `.wtc/config/repos.yml` |
| Uninitialized | `uninitialized` | none of the above, such as an ordinary Git checkout or an unrelated folder |

Malformed or contradictory metadata reports `conflict` or `incomplete` and
fails; nothing is guessed past it.

The registry depends on the project's mode: a `local` project reads
`.taba/config/repos.yml`, and a `harness` project reads `.harness-repos.yml`
from its configured project repository. That repository may have any name;
the older layout's `harness` folder is only one example. No registry file is
renamed or aliased by these commands.

## Commands in this version

| Command | Status | What it does |
| --- | --- | --- |
| `taba project list [--json]` | shipped | Lists projects. Locally: the project enclosing the current directory, so at most one, and it says so. Under OpenClaw or with `WTC_GATEWAY_GIT` set: the gateway's configured projects. |
| `taba project show [--json]` | shipped | The current location kind, the enclosing project's root, mode and registry, and the repositories that registry lists. In an ad-hoc collection, its own repositories. |
| `taba projects [--json]` | shipped | Compatibility listing. Under OpenClaw or with `WTC_GATEWAY_GIT` set, the gateway listing with its JSON unchanged; elsewhere it is `taba project list`. It takes no subcommands. |
| `taba project configure tunnel` | shipped | Writes a project tunnel default; see [tunnel project defaults](tunnel-project-defaults.md). |
| `taba init` / `taba project init` | shipped | Guided setup where it runs; see [Setting a project up](#setting-a-project-up). The two spellings are the same command. |
| `taba init --adopt` | plan only, [#569](https://github.com/lcorneliussen/taba/issues/569) | Shows the plan for adopting a Git checkout in place; applying it is not available yet. |
| `taba init --promote` | plan only, [#152](https://github.com/lcorneliussen/taba/issues/152) | Shows the plan for promoting an ad-hoc collection; applying it is not available yet. |
| `taba new --standalone [folder] [repo ...]` | shipped | One ad-hoc collection that belongs to no project. |

`taba harness init` is unchanged: it scaffolds the files of a new project
repository and does nothing else.

## Setting a project up

`taba init` (or `taba project init`; they are the same command) first works
out where it runs, with the location kinds above, then offers what fits:

| Where | Offered |
| --- | --- |
| Empty folder | `--local` (default): an **ad-hoc project**, a local project in this folder with no project repository, remote or publishing. `--remote <url>`: set up from an existing project repository. |
| Git checkout (`uninitialized`, at its top level) | `--adopt`: adopt the checkout in place, keeping local work ([#569](https://github.com/lcorneliussen/taba/issues/569); plan only in this version). |
| Ad-hoc collection | `--promote`: promote it to a project, keeping its checkouts ([#152](https://github.com/lcorneliussen/taba/issues/152); plan only in this version). |
| Project root or member collection | Nothing to initialize: it names the next commands. |
| Anything else: a folder with other files, a subfolder of a checkout, conflicting or incomplete metadata | Explains and refuses, naming what is in the way and the alternative. Nothing is guessed or moved. |

A folder holding only a version-manager file (`mise.toml`, `.mise.toml` or
`.tool-versions`), such as the one `mise use` writes to install taba, counts as
empty, as does macOS Finder's `.DS_Store`. The file is kept; an ad-hoc project reuses the taba release it selects
instead of pinning another, and otherwise pins the running release in
`.taba/config/.taba-version`.

Every choice shows its plan, what gets created, moved or cloned, and asks
before writing. Without a terminal (scripts, agents, `--json`) nothing is
asked: give the choice as a flag with `--yes` to apply it or `--dry-run` to
only show it. With no choice flag it prints what it found and the options and
exits non-zero; with a choice but neither `--yes` nor `--dry-run` it prints the
plan and exits non-zero. `--collection` names the first collection of
`--remote` (default `main`) and `--ref` its starting ref.

An **ad-hoc project** owns its repositories, registry, configuration and any
number of collections:

```text
example/
  .taba/project.toml        mode = "local"
  .taba/config/repos.yml    the project registry
  .bare/api.git             owners every collection shares
  .config/                  the project's secrets root
  fix-login/                a member collection (.taba/collection.toml)
```

```sh
taba init --local --yes
taba new fix-login                  # from the project root
cd fix-login
taba add-repo git@github.com:example-org/api.git
cd .. && taba new paging api        # api is the project's now
```

`add-repo` in a member collection records a new repository in the project
registry and clones its owner into the project's `.bare/`; a path to an
existing checkout seeds that owner and leaves the checkout where it is. The
per-user registry of ad-hoc collections is not used. `new` from the project
root or any of its collections creates the next member collection.

`--remote <url>` bare-clones the project repository into `.bare/<name>.git`
with every branch fetched to `origin/*`, checks that it is one (its
`.harness-repos.yml` lists itself and it pins a CLI release; an ordinary
application repository is refused and its clone removed), writes the root's
CLI selection, and creates the first collection with the project repository
detached at its declared default ref, set up as `taba new` sets one up. A
rerun after an interruption completes the missing steps.

## Read-only and local scope

`list` and `show` only read. They fetch nothing, create no descriptor, adopt no
checkout and never infer a project from a repository's name. Locally there is no
machine-wide record of projects, and nothing scans your directories to build
one. `list` therefore reports `"scope": "enclosing"`: the result is the project
that encloses the current directory, not every project on the machine. From an
uninitialized directory, the result is an honest empty list with setup guidance.
If the folder holds shared owners in `.bare/` but records no project harness,
the guidance names `taba env root --harness <owner>`.

## JSON

The local listing is tagged so agents can tell it from the gateway listing,
which keeps its existing shape (`data.projects` with `harness`, `ref`, `default`
and `repos`):

```json
{"ok": true, "data": {
  "source": "local", "scope": "enclosing",
  "directory": "/work/example/task", "location": "member-collection",
  "collection": "/work/example/task",
  "projects": [{"name": "example", "root": "/work/example", "mode": "local",
                "config_dir": "/work/example/.taba/config",
                "registry": "/work/example/.taba/config/repos.yml"}]}}
```

`taba project show --json` has the same `source`, `scope`, `directory`,
`location` and `collection` fields. It also has `project` (absent for an ad-hoc
collection or an uninitialized directory) and `repos`, each with `name`,
`remote`, `default_ref`, `role` and `aliases`. When the registry cannot be read,
`registry_error` gives the reason and `repos` is empty. A conflicting location
returns `"ok": false` with `location` set, and exits non-zero.
