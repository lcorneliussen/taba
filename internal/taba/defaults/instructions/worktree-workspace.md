# Worktree-collection workspace

This workspace organizes multi-repo work as **worktree
collections** (**wtc**) — named folders of git worktrees that all share bare
clones. One layout, no modes. Standing this up in an empty folder:
`bootstrap.md` at the harness repo root.

## Geometry

```text
<workspace-root>/              # plain folder, NOT a git repo
  .bare/
    agent-harness.git          # bare owners, cloned from the forge
    api.git
    …                          # product repos added when needed
  main/                        # a collection: day-to-day tip work
    harness/                   # agent-harness worktree
    api/                       # sibling worktrees, one per repo in scope
    console/
  <task>/                      # another collection, scoped to one task
    harness/
    ext.<repo>/                # unmanaged sibling, owner lives elsewhere
    …
```

| Concept | Meaning |
|---|---|
| **Bare owner** | `.bare/<repo>.git` — the single local clone; all worktrees hang off it |
| **Workspace root** | The folder holding every collection plus `.bare/`. Not a git repo |
| **Collection** (collection root, wtc) | Named folder with `harness/` + its repo siblings, for **one** task or purpose. This is what you open |
| **Repo siblings** | The repo worktrees inside one collection — the working set |
| **Collection siblings** | The other collections under the workspace root — other tasks, off-limits unless the user names one ([collection-context.md](collection-context.md)) |
| **Development tip** | Per-repo `default_ref` in `.harness-repos.yml` (`origin/main` / `origin/develop`) |
| **Branch-off** | Create a new collection with selected repos (`taba new`) |
| **Catch-up** | Fetch/prune bares, fast-forward clean tip worktrees (rules in `AGENTS.md`) |

## Rules

1. **Always clone bares from GitHub** (`git@github.com:<org>/…`). Never seed
   a bare from another local tree, and never `git clone` a bare into a
   collection (that would point `origin` at the local bare instead of GitHub).
2. Worktrees are created **from the bare**:
   `git --git-dir=<workspace>/.bare/<repo>.git worktree add …`
3. The workspace root is not a git repo; collections are disposable, bares
   are not.
4. Add product-repo bares lazily — only when a collection actually needs them.

## Adding a bare owner

```bash
cd <workspace-root>
git clone --bare git@github.com:<org>/<repo>.git .bare/<repo>.git
git --git-dir=.bare/<repo>.git config remote.origin.fetch \
  '+refs/heads/*:refs/remotes/origin/*'
git --git-dir=.bare/<repo>.git fetch --all --prune
```

Then add the repo to `.harness-repos.yml` (tracked) and rerun
`taba registry refresh` to update the local `.harness-repos`.

## Renaming a repository

Rename the entry and keep the old name as an alias; update `remote` if the
forge repository moved:

```yaml
  - name: taba
    aliases: [wtc-cli]
    remote: git@github.com:<org>/taba.git
```

Existing collections keep their `wtc-cli/` folder, and every command accepts
either name. The owner cloned as `.bare/wtc-cli.git` keeps serving all
collections; it is never cloned again or moved. After a rename on the same
forge host and owner, the next catch-up or checkout points its `origin` at the
new remote and reports it once; a transfer to another owner needs a manual
`git remote set-url`. Port variables are
emitted under both names (`TABA_PORT` and `WTC_CLI_PORT`). New collections
check the repository out as `taba/`, and `taba status` marks old folders
"renamed to taba". Remove an alias only when no collection uses the old folder
any more.

## Unmanaged siblings (`ext.`)

Sometimes a collection needs a repo the workspace should **not** adopt: a
third-party checkout, a spike, or a project deliberately kept unconnected to
this one. Registering it would imply a relationship that does not exist —
`.harness-repos.yml` is the statement "this is one of ours".

Such a repo gets no registry entry and no bare in `.bare/`. Its owner is an
ordinary clone anywhere on disk, and the collection holds a worktree of it
named with an **`ext.` prefix**:

```bash
git -C <path-to-owner-clone> worktree add --detach <collection>/ext.<repo>
```

The prefix is the whole convention. It marks the sibling as outside the
registry at a glance, and it cannot collide with a real repo name (those are
plain kebab-case). Prefer `ext.` over anything starting with a digit —
`port_var_for` upcases directory names into env vars, and `3RDPARTY_…` is not
a valid identifier.

This works because the tools are worktree-driven, not registry-driven:

- `taba` resolves any worktree to its real owner via
  `git rev-parse --git-common-dir`, so fetching and teardown reach `ext.`
  siblings on the same path as registry repos — status refreshes them and
  retire prunes them, with no `.bare/` entry to look up.
- `taba status --no-watch` walks the collection's directories and only requires a
  `.git` entry, so the sibling appears in the table like any other.
- `write_collection_env` iterates the registry, so an unmanaged repo simply
  gets no port — which is correct; it has no `port_offset` to claim.

An unregistered worktree has no registry `default_ref`. Status and catch-up
measure it against the remote default branch `origin/HEAD` names, else
`origin/main`. An `ext.` sibling that develops elsewhere — `develop`, or a
`master` default without `origin/HEAD` — takes a collection-local base:
`taba repo base set ext.<name> <branch> --reason '…'`. When no ref
resolves, status keeps the row and shows its ahead/behind as unknown.

## Creating a collection

A wtc can start from a plain slug, an issue, a tracker ticket, or a PR:

```bash
taba new fix-login-flow api                   # slug
taba new --issue api-foh7 paging-clamp       # issue (owning repo auto-included)
taba new --tracker PROJ-123 rate-limits api
taba new --pr api#41                          # review wtc on the PR's head branch
taba new fix-login --bootstrap "…"            # no repos yet; the text is its agent's first message
taba review start api#41                      # review-only: someone else's PR, no writes
taba add-repo api console                     # bring repos into this collection later
```

`taba add-repo --collection <name> <repo>` explicitly
targets another collection in the same workspace.

Naming follows the source: `<slug>`, `<issue-id>-<slug>`, `<tracker-key>-<slug>`,
or `<repo>-pr<n>`. That name is the branch the work is *expected* to get — it
goes into the launch note, and a tracker wtc's linking issue is created while
consuming that note.

**Siblings are created detached at their receiving effective base**
(`repo base show`; see `docs/repository-bases.md`), with no branch. A
branch can only be checked out in one worktree, so branch-per-collection made
the development tip a resource collections queued for; detached HEADs let
every collection sit on it at once, and the branch is created at the first
commit, when its name is actually known
(`development-workflows.md` → "The resting state is the tip"). `--pr` is the
exception: review work pushes to the PR's head, so that one branch is checked
out for real. Reviewing a PR you do not own is different: `taba review start
<repo>#<n>` (or `taba new --pr … --review`) makes the collection review-only,
with pushing disabled from the PR worktree and the author's review steps
refused. `--tip` is accepted and ignored — it is the default now.

Both tools clone missing bare owners on demand, write the collection env
(ports), link the harness `taba-*` skills into the collection root so the agent
CLIs discover them (`skills.md`), and run each repo's init hook — see
`hooks-and-env.md`.

## Opening a collection

- **Several collections at once**: `taba open [<collection> …]` opens
  each as a workspace in the workspace root's herdr session — agent + shell at
  the collection root, collection env preloaded. This is the way to keep
  multiple wtcs in flight without a pile of terminal windows; see
  `instructions/herdr.md`. Optional, like mise.
- **Whole collection**: `taba browse` opens one LazyVim with a vim
  tab per sibling in this window; `taba open --add browse` puts it in the
  herdr `browse` pane. Or open the
  collection root in VS Code (or Cursor —
  currently not part of this tooling, but works the same) as a multi-root
  folder, or run an agent CLI (e.g. `claude`) from the collection root so it
  sees all siblings.
- **Per-repo IDEs**: for focused work inside one sibling, open whichever IDE
  suits that repo's language on that repo alone — a heavyweight IDE is
  happier with one project than with a multi-root workspace. Launch it from
  the collection (e.g. `open -na <IDE> <collection>/<repo>`) so the checkout
  you open is the collection worktree, not some other clone of the same repo.
- Mixing is normal: an agent at the collection root orchestrating cross-repo
  work, plus JetBrains IDEs per repo for human editing.

Repos opened individually can detect the surrounding collection — see
`collection-context.md` (and copy its snippet into product repo `AGENTS.md`
files).

## Retiring a collection

```bash
taba retire <collection>             # from a different collection
taba retire .                        # from this collection's Herdr workspace
```

Runs teardown hooks, refuses if any sibling has uncommitted or unpushed work
(`--force` overrides), removes the worktrees, closes the collection's herdr
workspace if one is open, and deletes the folder. A self-retire hands the final
work to a `--cleanup--` workspace in the same Herdr session; its pane keeps the
result visible after the target workspace closes. The worker closes the source
workspace before teardown, so no new agent work starts while files are removed.
Remote branches are never deleted (per-issue record); local refs go with the
worktrees, which is why the pre-flight refuses on anything unpushed. Merged
work lives on GitHub
and in the bares; the collection folder itself carries **no durable state by
design** — see `AGENTS.md` → "State lives in git". A `HANDOFF.md` still
present at retire time is a smell: it should have been consumed and deleted
by the first agent launched on the wtc.
