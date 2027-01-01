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
| `taba init --adopt` | shipped | Adopts a Git checkout in place into a local project, keeping its history, branches, stashes and uncommitted work; see [Adopting a checkout](#adopting-a-checkout). |
| `taba init --remote <url>` at a local project root | shipped | Attaches an existing project repository, reusing the project's owners and checkouts. |
| `taba init --promote` | shipped | Promotes an ad-hoc collection, together with the ad-hoc collections beside it, to a local project, keeping their checkouts, branches, stashes and uncommitted work; see [Promoting an ad-hoc collection](#promoting-an-ad-hoc-collection). Also runs from the folder that holds them. |
| `taba init --join` | shipped | Makes an ad-hoc collection in a local project's root a member collection, keeping its checkouts and local work; see [Joining a project](#joining-a-project). |
| `taba new <slug>` in an ad-hoc collection | shipped | Offers the promotion first, then creates `<slug>` in the project; `--standalone <slug>` makes an ad-hoc sibling instead. |
| `taba new --standalone [folder] [repo ...]` | shipped | One ad-hoc collection that belongs to no project. |
| `taba status` / `taba catch-up` at a project root | shipped | A member name selects that member, `--all` every member. Without either they stop and name a working command, such as `taba catch-up --all --dry-run`: a project root is no collection, so nothing is selected for you. See [Selecting members](#selecting-members). |
| `taba open <member>` at a project root | shipped | Opens the named members only; there `open` needs a name and takes no `--all`. |

`taba harness init` is unchanged: it scaffolds the files of a new project
repository and does nothing else.

## Setting a project up

`taba init` (or `taba project init`; they are the same command) first works
out where it runs, with the location kinds above, then offers what fits:

| Where | Offered |
| --- | --- |
| Empty folder | `--local` (default): an **ad-hoc project**, a local project in this folder with no project repository, remote or publishing. `--remote <url>`: set up from an existing project repository. |
| Git checkout (`uninitialized`, at its top level) | `--adopt`: adopt the checkout in place into a local project, keeping local work; with `--remote <url>` also attach an existing project repository. A checkout adoption does not support is refused with the reason. |
| Ad-hoc collection | `--promote`: promote it, with the ad-hoc collections beside it, to a local project, keeping its checkouts and local work; see [Promoting an ad-hoc collection](#promoting-an-ad-hoc-collection). |
| Folder holding ad-hoc collections | `--promote`: promote them together into a local project in this folder, each staying where it is. |
| Ad-hoc collection in a local project's root | `--join`: make it a member collection of the project; see [Joining a project](#joining-a-project). |
| Project root or member collection | Nothing to initialize: it names the next commands. At a local project root, `--remote <url>` attaches an existing project repository, and `--join` joins the ad-hoc collections beside its members. |
| Anything else: a folder with other files, a subfolder of a checkout, conflicting or incomplete metadata | Explains and refuses, naming what is in the way and the alternative. Nothing is guessed or moved. |

A folder holding only a version-manager file (`mise.toml`, `.mise.toml` or
`.tool-versions`), such as the one `mise use` writes to install taba, counts as
empty, as does macOS Finder's `.DS_Store`. The file is kept; an ad-hoc project reuses the taba release it selects
instead of pinning another, and otherwise pins the running release in
`.taba/config/.taba-version`. Its collections inherit the release the root's
file selects: `taba doctor` and `taba env version` in them report that file as
the pin, and drift only when the running release differs from it.

Promotion and join check the CLI pin at the project root that the project's
collections reuse. The plan reads it the way mise does: `mise.local.toml`
before `mise.toml`, and both before `.tool-versions`. If that file selects a
release before 0.2.12-rc.8, the first that can run a local project, the plan
names the file and both versions and updates the pin to the running release,
or to 0.2.12-rc.8 when the running CLI is not a release. Only the version
changes; comments, other tools and settings stay, and a linked file stays
linked. The file is read again before it is written, and a change since the
plan stops the update. A pin the plan cannot compare, such as `latest`, a
version prefix or a file mise cannot read, stops the plan with the step to
take. Attaching a project repository still asks you to remove any CLI pin at
the root, and the refusal says which file mise uses and whether its release
is too old.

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

## Adopting a checkout

`taba init --adopt`, run at the top level of an ordinary Git checkout, turns
that folder into a local project without cloning anything:

```text
Before:              After:
app/                 app/                      project root, not a Git repository
  .git/                .bare/app.git           the checkout's .git, now the shared owner
  src/                 .config/app/.env        only files selected with --config
  .env                 .taba/project.toml      mode = "local"
  build/               .taba/config/repos.yml  lists app, its origin and development base
                       main/app/               the same working files, a worktree of .bare/app.git
                         .git                  points at the owner
                         src/  build/
                         .env                  symlink to app/.config/app/.env
```

The repository is named after its origin remote, which it must have; the
development base is `--ref`, else what `origin/HEAD` names, else `origin/main`
or `origin/master`. `--collection` names the first collection (default
`main`), which is a collection name, not a branch: the checkout stays on its
branch, or detached where it was. Nothing is re-cloned, reset or fetched:
history, refs, local branches, remotes, tags, stashes, hooks, Git
configuration, the index and staged, unstaged and untracked changes move
with it.

Ignored files stay in the worktree: build output, dependencies, caches,
databases, symlinks and anything unrecognized. The plan lists ignored files
whose names suggest configuration or secrets (`.env`, `.env.*`, `*.pem`,
`*.key` and similar) with their permissions, never their contents. Only those
selected with `--config <path>` (repeatable), or answered yes on a terminal,
move to `.config/<repo>/` and are linked back; the file must be ignored,
untracked and regular, and keeps its permissions.

Before moving anything, adoption refuses a checkout it does not support,
naming the reason: a linked worktree or submodule checkout (`.git` is a
file), existing linked worktrees, a merge, rebase, cherry-pick, revert or
bisect in progress, a Git lock file, submodules, Git LFS, sparse checkout,
per-worktree configuration or a split index, a checkout nested in another
one or inside a folder with shared owners (`.bare`), no origin remote, a
tracked symlink pointing into the checkout by absolute path, and other
processes working in a subfolder of it.

The apply records the checkout's HEAD, status, refs and stashes in a journal
in `.taba-adopting/`, moves the `.git` and every top-level entry there, then
places them, links the worktree to the owner and writes the project files.
The journal stays until the moved worktree shows the same HEAD, status, refs
and stashes, and `taba init` (or `taba init --adopt`) run again in the same
folder after an interruption completes that adoption rather than starting
another. Then the collection is set up as `taba new` sets one up, and
`taba new <name> app` from the root makes further collections on the same
owner.

`taba init --remote <url>` at an adopted (or any local) project root, or
`--adopt --remote <url>` in one run, attaches an existing project
repository. Its registry must list every repository of the local project
with the same remote; otherwise nothing is changed and its clone is removed.
The project repository is checked out as `harness` in each collection, the
root gets its CLI selection, and the local registry, pin and descriptors are
removed: the project then reads the project repository's registry, and the
adopted owner, worktree and local work stay as they are. Local configuration
in `.taba/config` other than the registry and pin is refused rather than
dropped. The bare-owner map `.harness-repos` that `taba registry refresh`
writes there is not configuration: attaching removes it, and `taba registry
refresh` in a collection writes it again. A map that is a link, lacks the
generated header or names an owner outside `.bare/` is refused, since its
paths would override owners.

A collection that already has the project repository checked out under its
own name keeps that one checkout: it becomes `harness`, on its branch or
commit, rather than getting a second checkout beside it. Before anything is
written, every such checkout is checked, and attaching stops, naming each one
that has uncommitted changes, commits no remote has (on a branch or
detached), a Git operation or lock in progress, or another owner than the
project repository's. Where `harness` already is a checkout, the second one
is removed instead, if it is clean, has every commit on a remote and holds
no ignored files; its branch stays in the owner.

## Promoting an ad-hoc collection

An ad-hoc collection gathers repositories as a task needs them. Once a
second task needs them too, `taba init --promote` (run anywhere in the
collection) makes them a local project, and `taba new <slug>` there offers
the same before it creates anything.

Where the project root goes depends on the collection's parent folder:

- **The parent fits** when it holds only ad-hoc collections, version-manager
  files such as `mise.toml`, `.DS_Store`, a `.config` folder they share as
  their secrets root, and their own owners in `.bare/`. It becomes the
  project root in place, and every ad-hoc collection there becomes a member
  collection where it is: the one promotion runs in, and each of the others,
  which [join](#joining-a-project) the new project. A `.config` already there
  stays and becomes the project's secrets root. It counts when one of the
  collections names it as its secrets root, or when none of them has
  secrets of its own. An owner in `.bare/<repo>.git` that a collection
  records for `<repo>`, or that one of its checkouts uses, is taken along as
  the project's owner of it rather than mirrored again. Each checkout's
  `.git` file says which owner it uses; when that is not the one its
  registry entry records, or the entry records none, the plan says so and
  promotion follows the checkout. An owner no collection records or uses is
  in the way.
- **Otherwise the collection moves one level down.** Its own folder becomes
  the project root and everything in it moves into `main/` by renaming, not
  copying. `--collection <name>` (or the answer on a terminal) names it.
  Other processes working in a subfolder of the collection are refused, since
  they would lose their place. The plan lists each entry of the parent that
  is in the way of the in-place layout, with what to do about it, such as
  `notes.txt: not a collection, move it out`; move them and plan again to
  keep every collection where it is.

`taba init` run in the folder itself finds the ad-hoc collections in it and
offers `--promote` for all of them. From there every collection must stay
where it is, so anything in the way is refused, named, together with every
conflict between the collections in the same plan. Run inside one of them,
the plan that moves it down names those conflicts too, as what keeps the
group from promoting in place.

The collection with the most configuration files, such as hooks, and then
the most settings provides the project's configuration, and the plan names
it and why; promotion run inside any of them makes the same choice. Each
configuration file another collection has must be in it, the same, but
settings are merged: a setting that no other collection sets to a different value, such
as an extra `[mise.tools]` pin, joins the project's settings, and the plan
lists it as `merge  mise.tools.<tool> = "x.y.z" (from <collection>)` with
`--verbose`. Only a
setting two collections give different values is refused; the refusal names
both collections, both values and both files, so that one of them is changed
or the setting removed from one.

The plan starts with a summary that fits on one screen for a folder of six
collections:

```text
Promote 6 ad-hoc collections into a project at ~/Code/ws
  settings  from alpha (tied for the most settings, first by name); merged in: review.max_rounds from beta
  secrets   .config for all 6, holding 2 secrets; delta's ~/vault is copied in; gamma's own .config merges in
            all 6 get secrets from it that they lack now
            GH_CONFIG_DIR is then set for alpha, beta, delta, epsilon and zeta
            delta/.config is left over and no longer used
  owners    2 repositories into .bare/ (2 copied from ~/.local/share/taba/bare/example.com/org)
  members   alpha, beta, delta, epsilon, gamma and zeta, each staying in place; 12 worktrees re-pointed
            1 with uncommitted work, which stays as it is: epsilon/api (1 path)
Guarantees: nothing is re-cloned or reset; branches only move forward; uncommitted work stays as it is; if interrupted, the same command completes it.
Details: --verbose lists every step.
```

`settings` names the collection whose configuration becomes the project's,
why, and the settings merged in from the others. `secrets` names the
project's secrets root, the members whose secrets move, merge or are copied
into it, the members that get secrets from it they do not have now and those
for which `GH_CONFIG_DIR` is then set because the root holds `gh/`, and a
`.config` inside a member that it no longer uses. `owners` counts each owner
in the project's `.bare/` once, however many members share it. On a terminal
labels, warnings and anything in the way are colored, unless `NO_COLOR` is
set or `TERM` is `dumb`; lines wrap at the terminal's width, or at `COLUMNS`
when it is set. `--verbose` lists every step instead, each owner copied or merged once,
and `--json` carries both the steps and the summary.

```text
Parent fits:                     Moves down:
ws/                              task/                 project root
  .bare/api.git                    .bare/api.git
  .config/                         .config/            the collection's secrets root, kept in place
  .taba/project.toml               .taba/project.toml
  .taba/config/repos.yml           .taba/config/repos.yml
  task/   (member collection)      main/               the collection, moved down
  other/  (member collection)        api/  .env.collection  SCOPE.md ...
```

Each owner the collection uses, from the per-user cache or a checkout of
yours that `add-repo` was given, is mirrored into the project's
`.bare/<repo>.git` with a local clone: every branch, tag, stash and reflog,
the repository's own Git configuration such as branch upstreams (not its
`core`, `extensions` or `remote` settings) and its hooks, without fetching.
The collection's worktrees are then re-pointed at the mirror, still on their
branch or detached HEAD, with their index and uncommitted work. The old
owner is not moved or changed otherwise: other ad-hoc collections that share
it keep working, and your checkout keeps its own working tree. A repository
the registry lists but the collection has not checked out is mirrored too,
or cloned from its remote on first use.

The collection's registry, settings (`taba.toml`) and hooks become the
project's `.taba/config/`, with recorded owners dropped from the registry;
its secrets root becomes the project's `.config/`, and links in its worktrees
follow. Nothing is asked again. Settings under the name from before the rename
become `taba.toml`. Backup and editor files in the configuration folder, such
as `*.bak`, `*~` and swap files, stay where they are in the collection; the
plan lists each as `keep`.

Before anything moves, promotion refuses what it cannot carry over, naming
it: a merge, rebase or other operation in progress, a Git lock file,
submodules, Git LFS, a shallow or partial owner, sparse checkout or
per-worktree configuration, a `[secrets].root` that would resolve elsewhere
from the project, and a secrets root pinned in `.env.collection.local`.

The apply records each worktree's HEAD, status, refs and stashes in a
journal in `.taba-promoting/` at the new root. The journal stays until every
re-pointed worktree shows the same state and the collection is set up as
`taba new` sets one up; `taba init` run again at the root or anywhere below it
completes an interrupted promotion rather than starting another.

## Joining a project

An ad-hoc collection whose folder is in a local project's root joins it with
`taba init --join`, run in the collection, or at the root for every such
collection there. Promoting a group of ad-hoc collections joins the others
the same way. `--dry-run` shows the plan.

Each repository joins the project's registry, unless the project registers
it already under the same remote. The project's owner of each repository
gets every branch, tag and stash of the collection's owner that it lacks,
with the objects behind them, hard-linked where possible and without
fetching; a branch only moves forward. A repository the project has no
owner for yet gets a mirror, as promotion makes one. The owner a worktree
uses is read from its `.git` file, as promotion reads it. The collection's
worktrees are then re-pointed at the project's owners, still on their branch
or detached HEAD with their index and uncommitted work. Its secrets join the
project's secrets root, identical files skipped, and links in its worktrees
follow. Its own registry and settings folder and a secrets root inside it
are removed, and it becomes a member collection where it is.

Before anything changes, joining refuses, naming the conflict:

- two collections registering one name for different remotes;
- a secret that differs from the project's at the same path;
- a setting the project or another joining collection gives a different
  value, or a file of the collection's configuration folder, such as a hook,
  that the project's lacks; a setting only the collection has is merged into
  the project's settings instead;
- a backup or editor file in the collection's configuration folder, which
  joining would remove with that folder;
- a branch or tag that moved apart between the owners, a branch checked out
  in two worktrees, or an owner hook that differs;
- what promotion refuses, such as an operation in progress or a lock file.

A journal in `.taba-joining/` in the collection lets `taba init` run again
complete an interrupted join. A group promotion stopped part way leaves a
project with some members; `taba init --join` at its root joins the rest.

From an ad-hoc collection, `taba new <slug>` shows the plan and offers:

1. `--promote` (default): promote, then create `<slug>` in the project.
2. `--standalone`: create `<slug>` as a standalone ad-hoc sibling, as before.
   `taba new --standalone <slug> [repo ...]` chooses it directly.

Without a terminal it lists both and exits non-zero unless `--promote` or
`--standalone` is given. With `--promote`, `--collection <name>` names the
promoted collection when it moves one level down (default `main`). A name
the parent already uses is refused before anything changes.

## Selecting members

A project root is not a collection, so `status`, `catch-up` and `open` there
act only on the members you name:

```sh
taba status one --no-watch          # one member, from the root
taba status --all --no-watch        # every member
taba catch-up --all --dry-run       # plan a catch-up of every member
taba open one --dry-run             # plan the workspace of one member
```

This needs a root with `.taba/project.toml`. In the older layout, run these
commands inside a collection.

A member is a folder whose `.taba/collection.toml` places it in this project,
whether or not it has a harness checkout. All names are checked first: when one
is not a member, such as a missing folder or an ad-hoc collection beside the
members, or its descriptor cannot be read, the command stops before it fetches,
updates, opens or records anything, also for the valid names.

Inside a member, the three commands still act on that member by default and take
other members' names, checked the same way. `status --all` and `catch-up --all`
select the same members there; an ad-hoc collection beside them is never part
of the sweep. Joining it with `taba init --join` makes it a member.

From the root no member is the caller's own collection: `catch-up --idle-only`
checks every member's agent, catch-up enlists no PR automatically, and a
catch-up that writes keeps its report at the root.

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
