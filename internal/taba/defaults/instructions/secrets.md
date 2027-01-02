# Secrets and local config — control root

Machine-local secrets and per-repo local config live in a single **control
root** inside the workspace, outside every repo and collection:

```text
<workspace-root>/.config/                 # $WTC_CONFIG_ROOT (this is the default)
  wtc.env                            # workspace-wide tool defaults (not secrets)
  <repo-name>/<repo-relative-path>   # e.g. api/.env,
                                     #      console/.env.local
  certificates/                      # signing material not owned by any repo
```

`wtc.env` holds machine-local command defaults so bare `wtc` calls use
this workspace's preferred behavior. CLI flags still win.

Product settings accept both `TABA_` and legacy `WTC_` names. Ordinary
settings retain their documented precedence. Control-root aliases are checked
independently against receiving policy: a conflicting nonempty value is refused,
not selected by prefix precedence. Generated environments emit both root names
with the same validated value.

| Variable | Default | Effect |
|---|---|---|
| `WTC_AGENT_KIND` | `claude` | agent kind `taba open` starts |
| `WTC_AGENT_ARGS` | — | args passed to the agent, replacing the built-in defaults |
| `WTC_LAYOUT` | `auto` | `wide` / `narrow` / `auto` — herdr workspace layout at create time |
| `TABA_MULTIPLEXER` | automatic | `herdr` or `rex` for collections with no recorded runtime. If unset, taba uses herdr unless it runs in a Rex terminal without herdr installed. |
| `WTC_LAYOUT_NARROW_AT` | `140` | session width (cols) below which `auto` picks narrow |
| `WTC_PANES` | `minimal` | `full` → `taba open` also opens browse and shell panes |
| `WTC_STATUS_REPOS` | `no` | `yes` → status shows only the collection table |
| `WTC_STATUS_WATCH` | `30` | redraw interval while the pane is focused; `0` prints once |
| `WTC_STATUS_WATCH_BG` | `300` | redraw interval while it is not; `0` uses the focused one always |
| `WTC_FORGE_CACHE_AGE` | `90` | seconds a PR's forge answer is reused across every status pane |
| `WTC_STATUS_FOCUS_EVERY` | `10` | ticks (≈seconds) between focus checks while waiting; the check spawns herdr |
| `WTC_STATUS_NO_CLICK` | `no` | `yes` → no click targets in `status --mouse` |
| `WTC_TWG_SITE` | — | Atlassian site emitted as `TWG_SITE` into `.env.collection` (→ Tool identity) |

It holds defaults, not credentials — but it lives in the control root because
that is the workspace-scoped, never-committed place that already exists.

A **workspace-shared control root**, not per-collection copies. Collections multiply
checkouts, and copies-per-collection means a rotated credential is stale in
every collection you did not think to update. One canonical copy per file,
**symlinked** into worktrees, is immediately current everywhere.

That holds for anything that rotates, and it leaves nowhere to put a
credential scoped to **one collection's work** — a throwaway sandbox key made
for a single investigation, say. Putting that in the control root hands it to
every collection in the workspace. So there is a second, narrower tier
alongside it (see "Collection-scoped secrets"). The rule of thumb: **rotates
for the workspace → control root; belongs to this piece of work →
collection-scoped.**

`WTC_CONFIG_ROOT` is exported in every collection's `.env.collection`
(default `<workspace-root>/.config`). Files are stored at their repo-relative
path, so linking is mechanical.

## Workspace boundary

The default is `<project-root>/.config` for project members and
`<standalone-collection>/.config` for standalone ad-hoc collections. Ad-hoc
collections do not implicitly consume a user-wide secret directory. Non-secret
user preferences and owner caches are separate from permission to share secrets.

A selected root is validated before secret inventory, linking, environment
generation, and collection process launch. Root and source-file symlinks cannot
escape the approved source. Environment variables, generated files and a foreign
project marker do not grant receiving permission.

A different root must be declared in the receiving configuration (`wtc.toml`, or
`taba.toml` when the legacy file is absent). Relative roots are relative to that
configuration directory. A source outside the receiving project or standalone
collection additionally requires explicit opt-in:

```toml
[secrets]
root = "/path/to/intentionally-shared/control"
allow_external = true
```

This grant belongs to the receiver; a user-wide preference or another project's
configuration cannot grant it. A new standalone collection does not copy the
creating collection's root or external grant. Both root aliases in generated,
local and inherited environment must agree with the approved receiving root.

For an existing global/external-root setup, first decide whether the receiver
should keep using that exact source. If so, record the declaration above in its
own configuration. Otherwise remove stale root assignments from generated/local
environment and the invoking shell, then run `taba env setup` in the receiver.
If the generated file still contains the previous root after an intentional
policy change, preview `taba env setup --repair-generated-roots --dry-run`, then
repeat without `--dry-run`. This explicit single-collection repair takes authority
only from receiving policy. It ignores stale caller/generated root aliases,
refuses conflicting user-local roots, and preserves `.env.collection.local`.
It updates generated roots and removes generated provider identity hints without
reading secret directories, running hooks, trusting mise or linking credentials.
It refuses nonliteral generated shell code and cannot be combined with `--all`.
Refresh or reopen the invoking shell, then run ordinary `taba env setup` to
regenerate provider hints. Repair does not update live panes or user configuration.
No credentials are copied, moved, deleted or relinked by this migration decision.
Existing panes must reload their environment after regeneration.

A nonempty collection-local `.config` is private data, not disposable generated
state. Retirement refuses it, including with `--force`; preserve it explicitly
before retiring. Retiring a project member does not remove project-level
configuration, control data or owners.

These checks prevent ambient root redirection. They are not an OS access-control
boundary between processes running as the same user. Provider configuration
paths alone also do not prove credential isolation: keychains, netrc, SSO caches,
brokers and explicit tokens can have independent resolution rules. No global
credential-store locking or provider login is performed by this policy.

## Wiring a worktree

Inspect names and scope without displaying values:

```sh
taba secrets list                 # control-root files and their state here
taba secrets list --repo api      # one repository
taba env list                     # variable names and override sources
```

`taba secrets list` labels control-root files as available to every collection
containing that repository, then shows whether each target is linked, locally
overridden, not ignored, or excluded as production-capable in this collection.
Workspace control files are control-only. `.env.collection.local` is this
collection's local secret-variable file; `taba env list` shows its key names
and which ones override generated keys. `wtc.env` holds workspace defaults for
collections using that control root, while `.env.collection` is generated for
this collection.
These commands report file paths and variable names only.
In an interactive terminal they open a scrollable view sized to the pane.
Use arrow keys or `j`/`k` to inspect rows and `q` to exit. Pass `--no-tui`
for a compact one-shot table or `--json` for complete metadata.

`taba secrets link` does it, for every checked-out repo in a collection:

```sh
taba secrets link                 # this harness worktree's collection
taba secrets link --collection ../billing --dry-run
taba secrets link --repo api     # what init hooks pass
```

Because files are stored at their repo-relative path, the tool needs no
manifest — it walks `<control-root>/<repo>/` and mirrors each file into the
matching worktree. It is idempotent, and re-running is the point: it is what
init hooks call at creation time (`hooks-and-env.md`) and what catch-up calls
to pick up files added since (`AGENTS.md` → Catch-up rules).

What it will not do:

- **Link a target that is not gitignored.** It refuses and exits nonzero. Add
  the ignore rule in the repo first — never after the fact, when the secret
  has already been one `git add -A` away from a commit. `add-repo`, `new` and
  catch-up still link every other target and finish their other steps, then
  list each `REFUSED (not gitignored): <repo>/<path>` and exit nonzero.
- **Link prod-capable paths** (rule 3 below) without `--include-prod`.
- **Destroy a hand-made copy.** An existing regular file is moved to the
  collection's `.harness-backups/` first — outside every worktree, since a
  backup beside the original would not match the ignore rule covering it.

Doing it by hand is `ln -sfn <control-root>/<repo>/<path> <worktree>/<path>`
(`-sfn`, not `-sf`: if the target is ever a directory, `-sf` drops the link
*inside* it). Verify with `git status` afterwards either way — a linked
secret that shows up as untracked means the ignore rule is missing.

## Collection-scoped secrets

```text
<collection>/.env.collection.local     # 600, seeded empty once, then hand-authored
```

Created empty by `write_collection_env` and **never rewritten**, unlike its
neighbour `.env.collection`, which is regenerated wholesale on every
`branch-off` — anything hand-added *there* is lost (and that file is not
chmod'd; its mode follows the caller's umask). The collection root is not a
git repo, so `.env.collection.local` cannot be committed by accident.
`taba retire` deletes it with the collection — secrets scoped to this wtc die
with it.

`mise.toml` lists it second, so it composes with (and wins over) the generated
env:

```toml
[env]
_.file = [".env.collection", ".env.collection.local"]
```

Without mise (including `taba open`, which injects both into herdr):
`set -a; . ./.env.collection; . ./.env.collection.local; set +a`.

Two limits worth knowing before reaching for it:

- **It is collection-scoped, not repo-scoped.** Every repo in the collection
  inherits the variables, unlike the control root, which is stored per repo.
- **It holds variables, not files.** A per-collection secret *file* — a
  certificate, or a config the app reads directly — has no tier yet; the shape
  would be a `collections/<name>/<repo>/<path>` overlay that
  `taba secrets link` walks after the shared tier. Deliberately unbuilt until
  something needs it, because a whole-file override forces the collection copy
  to duplicate everything else in that file — the rotation problem the shared
  tier exists to avoid.

Rotating a collection-scoped secret is by hand, in that one file. That is the
trade: no shared copy to keep current, and no shared blast radius either.
## Tool identity — scoping a globally-resolved CLI (optional)

Rule 4 below says a credential the tool resolves globally belongs in that
tool's global config. That is right about *not per worktree*, and it stops one
step short of the whole story.

Without explicit configuration, CLI config lookup can select machine defaults.
That makes existing credentials eligible; it does not prove that every project
shares a login or can access another account's resources. Config-file routing
and credential isolation are separate properties.

These variables select filesystem configuration for this workspace; `TWG_SITE`
selects a site:

```sh
GH_CONFIG_DIR=$WTC_CONFIG_ROOT/gh
JIRA_CONFIG_FILE=$WTC_CONFIG_ROOT/jira/.config.yml
TWG_SITE=<your-site-prefix>
```

| Tool | Lever | Limits |
|---|---|---|
| `gh` | `GH_CONFIG_DIR` — config directory | Token environment variables take precedence; the OS keychain namespace is not scoped by this path. |
| `twg` | `TWG_SITE` pins the site; `TWG_TOKEN` for a different *account* | OAuth tokens in `~/.config/twg/auth.conf`, 600 |
| `jira-cli` | `JIRA_CONFIG_FILE` — config file | Does not relocate `JIRA_API_TOKEN`, netrc or keyring credentials. |

For [GitHub CLI v2.83.1](https://github.com/cli/cli/blob/v2.83.1/internal/config/config.go),
`GH_TOKEN` / `GITHUB_TOKEN` (or the enterprise equivalents for enterprise hosts)
can supply the token before config or keychain lookup. If no token is found in
env or config, keychain lookup can still use a host entry, even with an empty
config directory. A nonempty `GH_CONFIG_DIR` selects that directory without
falling back to the default filesystem config when its files are absent; an
empty value permits default lookup ([go-gh v2.13.0](https://github.com/cli/go-gh/blob/v2.13.0/pkg/config/config.go)).
An empty directory therefore does **not** guarantee logout or isolation.

[Jira CLI v1.7.0](https://github.com/ankitpokhrel/jira-cli/blob/v1.7.0/internal/cmd/root/root.go)
selects config by command flag, then nonempty `JIRA_CONFIG_FILE`, then the default
location. An explicit file does not trigger default-file search if missing;
missing-file command behavior is not a logout guarantee. Credentials can still
come from environment, netrc or keyring. These are version-bounded contracts,
not validation of every provider or the installed tool version.

`twg`'s config dir does move with `XDG_CONFIG_HOME` (relocating it makes `twg
auth refresh` answer "No TWG credentials are configured"). Do not use that as
the lever — it relocates config for every XDG-respecting tool in the
collection, `git` and `nvim` among them. `TWG_SITE` is narrow and is what twg
documents for the purpose.

### Opt-in by presence

`RenderEnv` emits the filesystem hints **only when the tool directory exists**.
If a hint is omitted, inherited variables or tool defaults remain eligible:

| Variable | Emitted when |
|---|---|
| `GH_CONFIG_DIR` | `$WTC_CONFIG_ROOT/gh/` is a directory |
| `JIRA_CONFIG_FILE` | `$WTC_CONFIG_ROOT/jira/` is a directory |
| `TWG_SITE` | `WTC_TWG_SITE` is set — in `wtc.env`, or in the generating environment |

Directory presence is the current opt-in; it says nothing about valid config
files, credentials or the selected account. To enable the filesystem hint:

```sh
cd <collection>                        # collection root, where .env.collection lives
mkdir -p "$WTC_CONFIG_ROOT"/gh         # creating the store IS the opt-in
taba env setup           # regenerate — GH_CONFIG_DIR now appears
```

Then reload the collection environment (or reopen the herdr workspace).
Inspect the intended filesystem path without printing token values:

```sh
printf '%s\n' "${GH_CONFIG_DIR:-<unset or empty>}"
```

The path alone does not identify the credential source. Consult the provider's
storage policy before authenticating: `gh auth login` normally uses secure
storage, so it must not be treated as populating a path-isolated token store
([provider guidance](https://cli.github.com/manual/gh_auth_login)).

Preserve existing stores and credentials when changing configuration; do not
delete a store to opt out or migrate. Deliberately choose the intended tool
configuration, regenerate if needed, and reload the environment. Removing a
generated assignment does not unset an export in an already-running shell.

Receiving commands load `.env.collection`, then `.env.collection.local`, so
local tool-path overrides win. Trusted `env.post` hooks can customize the
generated file. Inherited tool variables remain eligible when neither layer
replaces them, including token variables that can override a generated config
path. `ReceivingEnvironment` itself replaces receiving root/collection aliases;
it does not load generated provider hints or isolate credentials.

`twg` has no store to create — its lever is a site name rather than a config
location, so setting it once in the control root is the opt-in:

```sh
echo 'WTC_TWG_SITE=<your-site-prefix>' >> "$WTC_CONFIG_ROOT"/wtc.env
taba env setup --all     # TWG_SITE now appears in every collection
```

### Where the variables actually reach

Not "everywhere", and the difference bites:

| Context | Gets it? | How |
|---|---|---|
| herdr panes | yes | `taba open` injects every line as `--env` **at workspace creation** |
| `mise run` / `mise exec` | yes | `mise.toml` lists `.env.collection` in `[env] _.file` |
| A plain shell in a collection | **only with `mise activate`** in your shell rc | otherwise `cd` alone exports nothing |
| A collection created before the variable existed | **no, until refreshed** | `taba env setup` |

- **An already-open herdr pane keeps the environment it started with.**
  `taba open` skips the env block when it reuses an existing workspace, so
  re-running it refreshes nothing. Close and reopen the workspace.
- **Existing collections stay stale until refreshed.** `taba new` generates
  the file for new collections; `taba env setup` applies generator changes to
  an existing collection. Catch-up runs the same native environment action.

Check the effective config path after reloading. An unset or empty
`GH_CONFIG_DIR` permits default filesystem lookup; it does not identify an
active account or rule out token environment variables and keychain lookup.

### Two properties worth being explicit about

- **No token is added by this mechanism.** These variables name a config
  *directory, file or site* — never a credential. Each tool keeps its own store
  and is only told which one, which is why this is not a secrets tier and does
  not live in `.env.collection.local`.

  That is a statement about the *variables*, not about the stores they point
  at, and the two are easy to conflate. `gh` keeps its token in the keychain
  and `twg` holds OAuth tokens under 600; **`JIRA_CONFIG_FILE` selects configuration, not every credential source.**
  Jira CLI can resolve credentials separately from environment, netrc or keychain.
  A scoped config file does not establish token isolation. So create that one restricted and keep it that way —
  `mkdir -m 700 -p "$WTC_CONFIG_ROOT"/jira`. Nothing in the tools enforces
  the mode; the directory is the opt-in, and how you create it is the only
  moment you get to set it.
- **Directory presence controls generated filesystem hints.** A shell outside
  a collection can still inherit explicit tool configuration. With no nonempty
  override, default filesystem lookup remains eligible.

Other projects with other accounts point their own env elsewhere, or set
nothing and keep the machine default.

MCP servers want the same treatment through a different mechanism — a server
registry naming variables that the collection env supplies, so a server's
identity is per collection too.

## Rules

1. **Nothing from the control root is ever committed** — to any repo,
   including this one. The control root itself is not a git repo.
2. Secrets originate in a password manager (or the issuing service); the control
   root is the workspace-local materialization. When rotating: update
   the password manager, then the control-root file.
3. Prod-capable material (e.g. deploy env files, signing certificates)
   stays out of worktrees entirely unless the task explicitly needs it —
   link it manually for that task and remove the link afterwards.
4. Per-user credentials that tools resolve globally belong in the tool's
   own global config, not per worktree — a package-registry token in the
   build tool's user-level config, a tracker token in that CLI's own config.
   Linking those per worktree multiplies the copies without making any of
   them easier to rotate. Where the tool can be pointed at a different config
   location and the machine carries unrelated projects, scope that global
   config to this workspace rather than sharing the machine's — see "Tool
   identity" above.

## Inventory

Keep a table here of what actually exists in your control root, so the set is
reviewable without listing a directory full of credentials. The shape:

| Path under control root | Used by |
|---|---|
| `api/.env` | Local-dev auth + database connection |
| `console/.env.local` | Identity provider client + API URL selection |
| `web/.env` | App auth token + API base |
| `worker/.env.prod` | Deploy env — **prod-capable, rule 3 applies** |
| `certificates/<year>/` | Signing certs + provisioning profiles |

Two things earn their place in that table beyond the path: who consumes the
file, and whether it is prod-capable. The second is what rule 3 keys off, and
what `taba secrets link` refuses to link without an explicit flag.
