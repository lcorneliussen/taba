# Command reference

For complete status representations, column meanings, provider coverage and
examples of how Git, PR and build facts combine, see [Reading local terminal status](status.md).

Use `wtc <command> --help` for flags, or `wtc commands --json` for the machine-readable surface. `harness init`, `docs`, and `release-notes` require v0.1.39 or newer.

Bare `wtc` and `wtc --help` group commands by workflow: start and finish work,
inspect and navigate, services, pull requests and review, configuration and
integrations, maintenance and development. **Shortcuts and aliases** lists the
separate commands that run another one unchanged (`up`, `down`, `restart` and
`logs` run `svc up`, `svc down`, `svc restart` and `svc logs`; `projects` runs
`project list`) apart from parser aliases, which are other names for one
command (`services` and `runtime` for `svc`). Grouping is presentation only:
every command, flag and completion is unchanged, and `commands --json` lists
the same names in the same shape. Cobra's own `help` command is not listed,
since the closing line points at `wtc <command> --help`; `wtc help <command>`
still works.

Help wraps to the terminal's width with descriptions aligned under each other;
when a description column would be too narrow, each name gets its own line with
the description indented below it. Help that is captured or piped uses
`COLUMNS` when set and 80 columns otherwise, and is never styled. On a terminal
headings are bold unless `NO_COLOR` is set or `TERM=dumb`.

Slow steps say what they are doing. At a terminal, the dev-mode rebuild,
`catch-up`, a one-shot `status` pass, `upgrade`, `new`, `add-repo` and `open`
(including `new --open`) show a spinner with one line naming the current step
(for example `rebuilding taba (dev mode)`, `fetching repositories`,
`checking out api` or `api: waiting for the panes to settle`) on stderr, and
erase it when the step ends, so the command's own output is unchanged. Nothing
is drawn for a step that ends within a quarter of a second. The line steps
aside whenever a hook, a repository's init or a question writes to the
terminal, and comes back with the next step. Under Ghostty 1.2 or newer,
Windows Terminal and ConEmu the same
run also reports progress with OSC 9;4, which the terminal shows as a native
bar or tab indicator, and clears it on every exit, including errors and
Ctrl-C; other terminals, and any terminal inside herdr, Rex, tmux, screen or
Zellij, get no OSC 9;4. When stdout or stderr is not a terminal, with `--json`
(or `status --silent`), with `CI` set, `TERM=dumb`, inside an agent's shell
(the collection's agent environment or a known agent CLI's own variable) or
with `TABA_OUTPUT=plain`, there is no spinner, no cursor movement and no
escape sequence: the plain output and `--json` stay as they were.

Status marks PR merge conflicts against the target branch with `✗ conflict` in
the repository's PR cell and the PR list. The `↓` cell keeps its count with a
conflict marker, such as `✗3`; compact views retain the warning when counts do
not fit. Passing checks or a clean local checkout do not clear a PR conflict.
Local unmerged files are shown separately in the working-tree (`±`) cell.

The terminal table shows **Next actions** from each repository's status; the
live view keeps a compact next-step hint until you press `n`. Choose with
`↑`/`↓`, then press Enter. A step needing no approval can run catch-up for that repository; status is read
again first, and newly dirty or busy checkouts stay with their owner. Steps
needing judgment go to the single author pane labelled `agent` in the owning
collection's herdr workspace, when it reports idle or done. The receipt names
the collection, agent and pane; dispatch is pending completion. Focused review,
status and shell panes are never substitutes. If the workspace or author pane
is missing or ambiguous, or its agent is busy, the view says **Not sent** and
shows the instruction to give it. Plain terminals show the same instruction.
An approved pull request opens in the browser for the person to merge. `Esc` returns to the status table. These are manual actions;
the view does not run them on every refresh.

- `wtc env list` shows variable names, source files, and whether a collection-local entry overrides an earlier one. It opens a scrollable, width-aware view in an interactive terminal; `--no-tui` prints a compact table and `--json` emits structured data. It never prints values. Bare `wtc env` shows help.
- `taba env version` reports which CLI release this collection selects and runs: the harness pin, legacy pin files, the compatibility range, the generated `mise.toml`, `mise.local.toml` overrides, a selection inherited from the nearest mise configuration in an enclosing folder, the global mise default, installed releases, a dev build and the running binary. It prints a notice and the next action for each mismatch. It reads local files only; `--json` emits the report. See [choosing and upgrading the CLI version](upgrade.md).
- `wtc env setup [--collection DIR] [--dry-run]` regenerates `.env.collection`, preserving its port base. It leaves `.env.collection.local` intact, writes the collection's mise environment file, and trusts the generated mise config when mise is installed. Existing flagged `wtc env` invocations remain supported.
- `wtc doctor` checks the collection registry and local tool availability. Under [OpenClaw](openclaw.md), or with `--openclaw`, it checks the gateway instead: Git 2.42+, `gh`, the wtc plugin and its version, custom Control UI plugins, and that each agent's `AGENTS.md` mentions wtc (`wtc docs openclaw-AGENTS.md` is the section to add). It fails when a required check does. It reads the global taba selection through mise (`mise ls --global`) and warns, without changing anything, when it is an exact version older than the latest release, still uses the tool's name from before the rename, sets both names, or is what a collection without its own selection runs; each warning names its fix, such as `mise use -g github:lcorneliussen/taba@latest`. Without mise, or when the latest release cannot be read, the row says the selection was not checked. In a collection it also reports the [wtc conventions](conventions.md) still in use in the collection, its harness and your user directories, each with its migration step; these fail it only when the project or collection has [turned the old names off](conventions.md#turn-the-old-names-off). `--all` checks every collection in the workspace and also works from the workspace root. In an ad-hoc collection an `ad-hoc` row names every ad-hoc collection in its folder, the group `taba init --promote` takes together, and suggests `taba init --promote --dry-run` (or `--join` inside a local project's root). A `secrets-root` row appears only in a collection whose own secrets root differs from the one the others share, and says when that root does not exist, so the collection gets none of the shared credentials. Run in a folder that holds ad-hoc collections, it lists them and suggests the same instead of failing. At a local project's root it checks the project instead: its registry, the owners in `.bare`, the shared secrets root, the CLI pin (`.taba/config/.taba-version`, or the root's own `mise.toml` that its collections inherit), the project configuration's conventions, whose migration steps are plain `mv` commands because that folder is not a Git checkout, and one row per member collection with its version drift and conventions; `--all` there checks every member, and `--example` and `--process-environment` are refused, as they check one collection. Its `setup` row reports, read-only, what `add-repo` or `new` would still change: secrets to link or refused, an init hook that has not completed since checkout (recorded in `.taba-setup.json`; `taba repo init <repo>` reruns it and updates the record), and skills, MCP and `.env.toolchain` renders; it does not fail doctor.
- `wtc conventions` lists every wtc convention with its taba name, what this release supports and how to migrate (`--json` for data).
- `wtc commands --json` lists the command surface for agents.
- `taba eject 'skills/taba-*'` copies selected embedded defaults into the harness so they can be customized. Existing files are never overwritten. Ejecting a prompt (`taba eject 'prompts/launch/*'`) also records the full default text at `harness/prompts/.base/<path>`.
- `taba prompts list` lists every prompt Taba sends to agents (launch note, first-agent prompt, next-step prompts, review check and hosted-review instructions) with its effective source: `project` for a `harness/prompts/<path>` override, otherwise `embedded`. `taba prompts show <id>` prints the effective template. `taba prompts explain <id>` shows the file used, the declared inputs, the embedded version, and the base recorded at eject, including whether the embedded default changed since. All three accept `--json`.
- `taba prompts render <id> --input key=value --json` returns the rendered text and its provenance. Repeat `--input` for additional values, or pass `--requests - --json` with a JSON array of `{"id":"…","inputs":{"key":"value"}}` requests on stdin. For all prompt commands under OpenClaw, `--openclaw-collection <name>` uses the recorded harness checkout when available. `--harness-remote <url> --harness-ref <branch>` selects a gateway harness and its fetched branch.
- Public review resolves prompts from the embedded defaults and never reads or applies project override text. In a private context, a managed harness checkout or a fetched gateway harness commit supplies the project layer. Provenance reports the source used and why an expected project layer was unavailable.
- `wtc pr path|list|enlist|unlist` manages the collection-local `.wtc-prs` file used by status and catch-up. Status and catch-up also enlist an open or draft PR they find for a checked-out branch when no other collection owns it; see [Branch-discovered PRs](status-discovered-prs.md).
- `wtc registry refresh` regenerates the local bare-owner map and reports registry mismatches.
- `wtc mcp render [--dry-run]` renders the harness MCP registry into Claude, Cursor, and Codex config files for this collection.
- `wtc secrets link [--repo <name>] [--dry-run] [--include-prod]` links gitignored control-root files into checked-out worktrees, preserving displaced local files in collection backups.
- `wtc secrets list [--repo <name>]` inventories control-root file paths and their state in this collection (linked, available, locally overridden, not ignored, or excluded as production-capable). In an interactive terminal it opens a scrollable, width-aware view with selected-row details; use `--no-tui` for a compact table or `--json` for complete metadata. It also identifies the collection-local secret-variable file. It never reads control-root file contents; use `wtc env list` to see variable names without values.
- `wtc agent-env` prints shell exports for sibling mise toolchains and configured collection-local bins; `--write` refreshes `.env.toolchain`, `--print-path` prints its bin list, and `--wrap` handles PreToolUse JSON from stdin.
- `wtc skills render [--seed-scope] [--dry-run]` exposes embedded skills and harness overrides to agent clients, wires the collection entry point and hooks, and refreshes agent shell files. `--all` explicitly renders every collection in the workspace.
- `wtc skills diff [--changes] [--json]` reports skill overrides, H2 section patches, and drift from a recorded base digest.
- `wtc customize` prints the versioned customization guide, including harness hooks and application repository init/teardown hooks.
- `wtc init [directory]` and `taba project init [directory]` are one guided setup: they detect where they run and offer what fits. In an empty folder (or one holding only a version-manager file such as `mise.toml`) `--local` makes an ad-hoc project with its own registry, `.bare/` owners and collections, and `--remote <url>` sets one up from an existing project repository with a first collection (`--collection`, `--ref`). In a Git checkout `--adopt` adopts it in place into a local project, keeping its history, branches, stashes and uncommitted work (`--config <path>` moves a selected ignored file to scoped configuration, `--ref` sets the development base, `--remote <url>` also attaches a project repository); at a local project root `--remote <url>` attaches one. In an ad-hoc collection `--promote` promotes it to a local project: its parent becomes the root when it holds only ad-hoc collections, version-manager files, a shared `.config` and their own owners in `.bare/`, and then the ad-hoc collections beside it join the project too; otherwise the plan names each entry in the way and what to do, and the collection moves down into `main/` (`--collection`). Owners are mirrored into `.bare/`, worktrees re-pointed, and registry, settings and secrets carried over. Run in the folder that holds ad-hoc collections, `--promote` promotes them together in place. `--join` makes an ad-hoc collection in a local project's root a member, merging its branches, stashes, registry and secrets into the project's; run at the root it joins every such collection. Settings only one collection has are merged into the project's. Conflicting remotes, secrets, settings that two collections give different values, or branches are refused, named together in one plan, before anything changes. `taba new <slug>` in an ad-hoc collection offers the same before creating `<slug>`, or `--standalone <slug>` for an ad-hoc sibling. Every choice shows its plan and asks; without a terminal give the choice with `--yes` or `--dry-run`, and with no choice it lists the options and exits non-zero. A promotion's plan is a summary first: whose settings become the project's, the secrets root and which members' secrets change, each owner once, and the members' worktrees; `--verbose` lists every step, and `--json` carries both. See [projects](projects.md#setting-a-project-up).
- `wtc new [slug] [repo ...]` creates a collection from a slug, issue, tracker key, or GitHub PR head, then prepares its environment and runs repository init hooks. From a project root, including an ad-hoc project's, it creates a member collection of that project. `taba new --standalone [folder] [repo ...]` makes one ad-hoc collection without a harness repository in the folder (default: the current directory); its local registry is `.wtc/config/repos.yml` and nothing is cloned until a repository is added. From an ad-hoc collection it first offers to promote that collection to a local project and create the new collection there (`--promote`, with `--collection <name>` for a collection that moves one level down; on a terminal the default), or to create a sibling ad-hoc folder as before (`--standalone <slug>`), where named repositories keep their registration and `--issue` / `--pr` are unavailable; without a terminal and neither flag it lists both and exits non-zero. `--pr <repo>#<n> --review` creates a review-only collection for someone else's PR; see `wtc review start`.
- `wtc open [collection ...]` opens or repairs herdr workspaces (Rex sessions with `WTC_MULTIPLEXER=rex`, or in a Rex terminal without herdr; see `instructions/rex.md`) with agent and status panes. `--add browse` or `--add shell` adds a tool pane on demand, and `--full` (or `WTC_PANES=full`) opens both every time. `--trim` closes idle browse and shell panes, never agent or status. Use `--list` or `--dry-run` to inspect workspaces (an agent stuck at a startup dialog shows as `blocked`, not `empty`, and is never restarted), `--wide` or `--narrow` to set the layout, and `--all` only when intentionally opening or trimming every collection. `wtc open` and `wtc doctor` warn when the machine is close to its pseudo-terminal cap. `wtc new --open` uses this native command.
- `taba status` opens the live TUI in an interactive terminal. In an ordinary Git checkout outside every collection it shows that one repository the same way, without fetching or writing anything there; see [status](status.md#outside-a-collection). `--no-watch` prints one pass, with `--silent` suppressing collector progress. `--json`, `--md`, `--ansi`, `--cached`, previews, and piped output remain one-shot. `--profile` prints where a one-shot run spent its time (phases, forge calls by kind and client, budget decisions and waits) as a table on stderr, and `--json` output carries the same `profile`; a run whose collection fails, is cancelled or times out, or that receives SIGINT or SIGTERM, writes its partial profile. See [status](status.md#where-a-run-spends-its-time). The TUI paints a loading frame before discovery and shows validated saved observations with their original ages. Unknown/idle focus uses background cadence; unchanged service declarations reuse local inventory, and manual `r` remains immediate under shared provider limits. The TUI shows the current step while refreshing; press `l` to inspect its refresh log, which also keeps stderr that status or its children write while the view runs on a terminal instead of letting it overwrite the view. Repository names, branches, PR numbers, and build references are colored terminal hyperlinks (modifier-click). By default the TUI leaves the mouse to the terminal, so ordinary drag selects the visible rows and `v` shows the full output for selecting beyond them; `--mouse` captures the mouse for in-app wheel, hover text and ordinary click targets (click “refreshing” for the log) unless `--no-click` is set. See [status](status.md#mouse-selection-and-copying). TEST and PROD columns follow the newest build of each repository's effective development base and registry-owned production ref from GitHub checks or Bitbucket Pipelines, and merged PRs are followed until both tiers pass with the merge in them; `harness/hooks/wtc/status.build.sh` can replace or refine that provider (`taba customize`). Active PR facts come from the repository's shared open-PR list, and a PR that leaves the list is read once to learn how it ended. On first seeing a merge, status records its merge time and final check result in `.wtc-prs` and skips that PR on later forge refreshes; a Bitbucket decline is recorded there too and skipped until the repository's open list shows the PR again; old completed entries appear under the `a` archive toggle after the configured cutoff. Confirmed unmerged closed/declined PRs retain their textual state and use strikethrough as soon as the closure is confirmed, archived or not; a checked-out branch keeps its orphan warning and remains unarchived. The shared open-PR list is reused for 90 seconds on GitHub and 180 seconds on Bitbucket. `WTC_FORGE_CACHE_AGE` overrides the live cache age for every forge.
- `wtc dev install|status|uninstall` builds the collection's wtc-cli checkout into `.wtc/dev/wtc`. Any `wtc` started inside the collection hands over to that build while it is the same version or newer; see [development](development.md). `WTC_DEV_BUILD=off` skips the handover for one command.
- `wtc add-repo <repo> [repo ...]` adds detached worktrees to the current collection, prepares secrets and generated files, and runs each new repository's init hook. `--collection NAME` explicitly selects another collection; ad-hoc collections refuse it. `--base origin/<branch>` (or `--repo-base repo=ref`, with `--base-reason`) records the [repository base](repository-bases.md) before checkout. A secret target that is not gitignored does not stop it: every other step still runs, then each refused path is listed and it exits non-zero; `new` and `catch-up` do the same. In an ad-hoc collection `add-repo` also accepts a clone URL or a path to an existing checkout, registering the repository locally and per user; in a collection of an ad-hoc project it registers it in the project registry with its owner in the project's `.bare/`; `--target <branch>` sets its development branch and PR target (asked interactively otherwise) and `--name` overrides the derived name.
- `wtc openclaw install` installs the OpenClaw plugin embedded in this `wtc` on the gateway: the collection card, the Collection panel and the agents' main `taba` skill and its `wtc` compatibility alias ([install](openclaw.md#install)), and reloads it in the running gateway. Running it again after upgrading `wtc` [upgrades](openclaw.md#upgrade) the plugin. `--dir <path>` only writes it.
- `wtc host` prints what `wtc` is running under: `openclaw`, `herdr`, `rex` (where `wtc open` uses Rex) or `terminal`. Under [OpenClaw](openclaw.md) `wtc add-repo <repo> --worktree <name>` creates nothing and prints `sessions_spawn` intents for the collection's session (`<repo>` is a gateway project, or a GitHub `owner/name` or URL the gateway clones), `wtc status [<name>]` lists the gateway's collections (its managed worktrees grouped by name), `wtc init`, `taba project init` and `wtc new` refuse, and `wtc catch-up [--dest <branch>]` merges the destination branch into the current session's worktree without rebasing or pushing.
- `wtc publish [--title T] [--body B] [--dest BRANCH]` works under OpenClaw only. It checks that the session's managed worktree is safe to publish and prints the intent that does it: the `github_publish` tool on GitHub, a push and pull request through a forge skill elsewhere. It pushes nothing itself, and refuses rewritten published history, unfinished merges, uncommitted files that look like credentials (`--allow-sensitive` overrides), and checkouts the gateway does not manage.
- `wtc checkouts [path ...]` prints branch, commits ahead and behind, pending changes, publication state and pull request of each checkout as `wtc.collection/v1` JSON, for the OpenClaw collection plugin. `--no-pull-requests` skips the forge.
- `wtc svc` (alias `wtc services`) lists, enlists, starts and stops a collection's services, tunnels and resources on an opt-in dekit 0.10 or 0.11 runner independent of agents: `wtc svc add <name> --port-env VAR -- <cmd>`, `up|down|restart [name]`, `logs <name>`, `tunnel <name> <tailscale|cloudflare|ngrok|devtunnel> [--public|--stop]`, `rm <name>`, `dekit -- <args>`, and `render|status|provision|teardown`. `wtc up`, `wtc down`, `wtc restart` and `wtc logs` are shortcuts. A changed task file applies without `wtc down`, and a failed `up` shows the failing task's output. See the [experimental onboarding guide](../internal/taba/defaults/instructions/runtime.md) and the `taba-svc` skill; runtime commands require v0.1.40 or newer and remain experimental.
- `wtc project list` lists projects: locally the one enclosing the current directory (at most one, `"scope": "enclosing"`; there is no machine-wide project list), under OpenClaw or with `WTC_GATEWAY_GIT` set the gateway's configured projects. `wtc project show` reports whether the directory is a project root, member collection, ad-hoc collection or uninitialized, with the enclosing project's root, mode and registry and the repositories that registry lists. Both only read and take `--json`. `wtc projects` keeps its gateway listing there and is `wtc project list` elsewhere. `taba project init` is the same command as `taba init`. See [projects](projects.md).
- `wtc project configure tunnel <service> <name> --definition <file>` writes a named tunnel to `<project-root>/.config/tunnels.toml`, which every collection of the project inherits unless it has its own entry; `--disable` writes `enabled = false` instead. Run it in a collection of the project. Collection overrides and starting, stopping or registering a tunnel stay with `wtc svc tunnel`; its earlier `--project` flag still works but is deprecated. See [tunnel project defaults](tunnel-project-defaults.md).
- `wtc retire <collection>` checks for dirty or unpushed work, runs repository teardown hooks, removes the collection's worktrees and generated files, and leaves remote branches intact. From the target's Herdr workspace, `wtc retire .` delegates cleanup to a visible `--cleanup--` workspace. An ad-hoc collection outside Herdr retires itself in place with `wtc retire .`. Use `--force` only after checking that local work is disposable.
- `wtc review start <repo>#<n> [repo ...]` is `wtc new --pr <repo>#<n> --review`: a collection for reviewing someone else's PR without writing to it. Pushing from the PR worktree is disabled in that worktree's own Git config (a dead push URL per remote, a rewrite for other URLs and a refusing `pre-push` hook; other worktrees of the repository are unaffected), catch-up leaves it alone, `review resolve` and `review ready` refuse, and the launch note, the first agent prompt and `wtc status` say review-only. Each `review bundle` there skips catch-up and moves the worktree to the PR's current head, fast-forwarding or following a rewritten branch, so running it again after the author pushes starts the next round; it stops instead of discarding a commit made in the collection.
- `wtc review activity <repo> [pr-number]` inspects current-head Copilot/Cursor reports, active requests/checks and all unresolved hosted threads on GitHub. It never requests review or treats a submitted report as approval. Its first line reports the independent local review gate for the inspected head as `review ready` sees it: current with its verdict once a locally receipted passing review covers that head, otherwise still required with the reason (none, stale head, PR head moved while reading, changes requested, no local receipt, or status unavailable). `--json` output is unchanged.
- `wtc review status <repo> [pr-number] [--trusted-local]` reads the newest local review status comment and checks whether it covers the current PR head.
- `wtc review bundle <repo> [pr-number]` checks out the PR branch and catches up the current collection when a PR is known (a review-only collection instead skips catch-up and follows the PR head; see `wtc review start`), then builds a review bundle with an automatically selected public/private mode. Branch-only reviews use the current local refs. `--no-catch-up` skips the PR catch-up; `--public` forces target-only inputs; `--private` explicitly includes harness context. The default is public mode when the target's visibility is public or unknown; only a confirmed private target in the harness's forge namespace defaults to private mode. Public mode reads concern Markdown from the target repository's review base commit, under `review/concerns/` and `.review/concerns/`. Public rounds keep prior context from public bundles only. Inspect the exact bundle before giving it to an external reviewer or posting its summary.
- `wtc review run <bundle-dir>` launches separate concern agents, runs a lead agent, and writes a verdict and summary into the bundle. GitHub PR runs defer while Copilot/Cursor are active or have open threads; `--hosted-first=false` explicitly permits overlap. Hosted reports never replace the local pass. Failed or missing local coverage yields `error`; configured agent chains try the next provider on quota limits. A public bundle runs its agents in a fresh temporary directory with a read-only snapshot of the reviewed head and an allowlisted environment, audits their writes, and records `execution-context.json`; public review supports `claude:` specs or a custom launcher and refuses codex, grok and agy. A concern may set `prefer: agy` to use agy when it is installed and allowed for the review's audience; see [review agents](review-agents.md). `--post` posts a progress comment before the run and updates it with the result; inspect public review output before posting. Interrupting the run (Ctrl-C, `SIGTERM` or `SIGHUP`) stops it before the command exits: no further reviewer starts, each running reviewer's process group gets `SIGTERM` and, after a five-second grace, `SIGKILL`, a public run's temporary directory is removed after its reviewers have stopped, and the bundle keeps no summary or verdict for the interrupted run (with `--post`, the progress comment is marked failed). A process that leaves its reviewer's process group is not stopped, and a signal ignored when the command starts, as under `nohup`, stays ignored. A private run's reviewers work in a per-run copy of the bundle, including its prompts, logs and statistics (`.taba-run-*/<bundle name>` inside it), whose changes return to the bundle once they have stopped, so what such a process writes later to the paths it was given never becomes a result of that run or a later one; this is not a sandbox, and the process can still write wherever its permissions allow.
- `wtc review post <bundle-dir>` posts or updates the review comment, records a local receipt, and adds deduplicated inline findings. GitHub summaries show a verdict mark and exact-head source links, with secondary sections folded; open findings stay visible. Bitbucket receives plain Markdown.
- `wtc review resolve <bundle-dir>` replies to and resolves inline review threads; without filters, it resolves every unresolved thread in the bundle. It refuses in a review-only collection.
- `wtc review ready <pr-number> [--repo NAME]` promotes a draft only after a current, locally posted passing review (or an explicit user override). It refuses in a review-only collection, override included.
- `wtc browse [collection]` opens the bundled Neovim collection view in the current terminal. From an agent pane it refuses unless `--here` is given; `wtc open --add browse` opens the view in the workspace's browse pane. A harness can replace the view through `overlays/browse/wtc-browse.lua`.


- `wtc harness init <directory> --remote <git-remote> --cli-version <version>` scaffolds six project-owned files, without Git initialization, network access, installs, or hooks. Existing output files are never overwritten; use `--dry-run` to preview.
- `wtc docs [path]` lists or prints the guidance embedded in the installed binary, even outside a collection. Inside a collection, read `.wtc/instructions/` for the effective guidance including harness overrides.
- `wtc upgrade [--version X] [--dry-run]` moves a harness to a newer wtc release: it bumps `.wtc-cli-version` and the `wtc.toml` compatibility range together, refreshes the collection's mise config, runs `mise install`, and prints the new release's notes since the old pin. It commits nothing. `--dry-run` writes nothing and reads the published GitHub release notes. `wtc upgrade --rollout [--dry-run]`, after the harness change merged, is `wtc catch-up --all --harness-only --clean-only --simulate --idle-only --install-tools`. `--simulate` decides by simulated merge instead of by "dirty": a dirty detached harness fast-forwards when no locally changed path changed upstream, and otherwise only when `git merge-tree --write-tree` against a `git stash create` snapshot predicts no conflict (the snapshot is pinned under a catch-up recovery ref while it is reapplied; the shared stash list is never used). A harness already at the tip, or on a branch that already contains it, is `current` and still gets its env, tools, skills, MCP, doctor and status steps, even when its PR state cannot be read. A clean branch with no remote branch and unreadable PR state merges the tip locally and is not pushed. Every other branch merge is simulated first, so a conflict never leaves merge state behind. What remains is `needs-owner` with the reason for each path: changed locally and modified or deleted upstream, or untracked locally and added upstream. Collections with a working, blocked or uncheckable agent are reported `needs-owner` and left alone; `--clean-only` without `--simulate` still leaves every dirty worktree untouched. A collection whose generated `.env.collection` names a control root the receiving policy rejects is repaired first when that is unambiguous (one allowed root, one old root under every alias, a `.env.collection.local` that agrees, an idle agent): `--dry-run` lists it as `would repair control root <old> → <new>`, a real rollout rewrites only the generated file, then regenerates it from the repaired collection without running hooks so provider identity hints such as `GH_CONFIG_DIR` come back even if the collection's env stage is skipped, reports `repaired-root` and sweeps the collection as usual. A stale root in `.env.collection.local` is never rewritten and stays `needs-owner`; any other case keeps the `env setup --repair-generated-roots --dry-run` hint. Plain `catch-up` never repairs roots. After a real upgrade, and in each collection the rollout updated and installed, the installed target release runs its read-only `doctor` and its findings are reported as advice (`doctor` in the JSON result, a `doctor` row in the rollout report); they never undo or fail the upgrade. The rollout report ends with a `version` row per collection naming the CLI release it selects and from which file, next to the harness pin, as `taba env version` observes it; a global-default fallback or a generated `mise.toml` that does not select the pin is `needs-owner` with its fix. Status-pane rows name the release a restarted pane runs, and a collection left to a busy or blocked agent still gets a status row. A `needs-owner` harness row ends with the `catch-up <collection> --harness-only --simulate --install-tools --reload-status` that finishes the collection once its owner has settled it, and a "PR state unavailable" row names the PR or branch, the forge operation and the cause, and what to do next. A pin changed by hand or merged without `--rollout` is not observed; run `wtc doctor` with the new release in each affected collection. See [release notes and upgrades](release-notes.md#upgrade-a-harness).
- `wtc release-notes [version|unreleased]` reads embedded Markdown offline, defaulting to the latest numbered release. `--since <old-pin>` reads newer numbered releases in upgrade order; `--list` lists available versions. Use the target binary when preparing a harness upgrade. See [release notes and upgrades](release-notes.md).

In `wtc status --tui`, press `n` for next actions, Space to select a repository,
Right to choose an alternative, or `s` to select visible suggestions. Enter
runs selected catch-up and local steps directly. Publication selections show a
preview before dispatch. Each selected action is
revalidated; stale or blocked targets are reported separately. `c` cancels queued
dispatches. Unchanged handoffs cannot be sent twice in the current view; check
the conversation before using `x` to allow an explicit retry. Agent tasks in one collection are combined into one sequential
handoff; check that conversation for completion. Publication authority is not
broadened by a selection, and follow-up steps require a new selection.

## Share a local preview with a selected reviewer

For a one-off browser review, you can use qURL with a development service
that Taba already runs. Approval controls the reviewer's access through this
qURL share; it does not protect other routes to the app. Local publication needs
no qURL account or API key, but creates and stores a device identity. This uses the
qURL CLI alongside Taba; Taba does not manage the share or observe its policy.

1. Start the preview with `wtc up <name>`. Check its assigned port in
   `wtc svc status` or the service log. Use a preview with test data. Share
   only the app port, and keep the Taba control panel and admin APIs local.
2. Install the [qURL CLI](https://github.com/layervai/qurl-integrations/releases),
   checked version 4.4.4. Replace `3000` with the preview port. Choose a new
   local ID for this review. The example uses `taba-review-1`:

   ```sh
   qurl publish http://127.0.0.1:3000 --id taba-review-1 --name "Taba preview" --allow-requests --foreground -o json
   ```

   Keep this terminal and the preview running.
3. Check for `status: serving`, `found_existing: false`, `private: true`, and
   `access_requests: true` in the JSON, and require and retain its full `crid`
   and `resource_url`. Missing fields fail these checks. Setup failure can return
   a resource identity for recovery; that is not a successful share. Stop on
   failure or a reused resource.
   Retain the identity for recovery, close only your owned foreground publisher,
   and do not approve or delete a resource as though it were newly created.
   Do not reuse the port until recovery is reconciled.
   Send the returned `resource_url` to one reviewer. In their own browser,
   they choose **Request access**, save a passkey and give you the six-digit
   code on their screen through a conversation you trust. A typed name is
   not proof of identity. In another terminal, approve only the code from your
   intended reviewer:

   ```sh
   qurl approve '<CRID>' '<CODE>'
   ```

4. Ask the approved reviewer to choose **Open** and confirm that the app and
   one agreed action work. Use a separate browser identity for the unapproved
   check: it must not load the app through this share. Watch the app log before
   approval, distinguishing those attempts from local visits and health checks.
   Record actual requests rather than assuming zero. Keep the app's sign-in,
   Host and Origin checks. For a dev-server rejection, use its documented
   exact-host or exact-origin setting instead of disabling the check.
5. Check that `<CRID>` is the exact resource this review created with
   `found_existing: false`, then run `qurl delete '<CRID>' --yes -o json`.
   `--yes` confirms permanent deletion. Require `deleted: true` and an `id`
   matching that CRID; exit status zero alone or missing fields are not confirmation.
   Before reusing the port, verify fresh access is revoked: in the checked flow,
   `qurl get '<CRID>' --file -` must fail with `Resource Revoked`, not return app
   bytes. A network error alone does not confirm revocation. Then stop the owned
   foreground publisher and, if no longer needed, the Taba development service.
   If deletion fails or remains unconfirmed, close the owned foreground publisher,
   retain the resource identity for recovery, and do not reuse the port until
   cleanup is reconciled. Taba stopping or retiring a collection does not clean
   up this manually managed share.

[Checked 4.4.4 browser-code walkthrough](https://github.com/layervai/qurl-integrations/blob/5c7a7dad83bdcb3a1dfe492bbbfa5f5c178189ed/docs/approval-first-demo/README.md).
This uses `--allow-requests` and browser-code approval, not the separate
`--access review` consumer-policy flow; do not combine `--access` and `--allow-requests`.

## Retirement readiness

`wtc status` includes a retirement assessment for each selected collection: known
blockers, unverified checks and when the evidence was observed. JSON exposes it
in the `retirement` array; terminal and Markdown views show the summary.

`wtc retire [collection] --dry-run [--transcript <file>] [--json]` reads fresh
evidence and explains what needs verification or preservation. With `--dry-run`,
the collection defaults to the current one. Explicit Claude JSONL transcripts
are untrusted evidence; their availability does not establish archive state.

The dry run performs no status refresh, hooks, handoff or cleanup. Real `retire`
still requires an explicit collection name and retains its existing fresh
execution checks; this slice does not add a new approval or automation policy.
Output can contain real paths, branch names and untrusted conversation text. Keep sensitive output local and sanitize it before sharing.

Repository development bases: `taba repo base set|show|clear` and
`new --repo-base` provide explicit receiving-local overrides. See
[collection-local repository bases](repository-bases.md).

In the collection status view, `r` forces active enlisted PR metadata reads past
TTL/open-list reuse, with the existing shared budget and cooldown. Repeated keys
coalesce. Compact `s:age`/`d:age`/`u:age` marks keep freshness out of PR titles;
`?` help and `l` log show original observation times and known deferral reasons.
This does not change startup or promise cancellation of the full collector.
