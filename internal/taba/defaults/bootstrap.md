# Bootstrap a workspace

A workspace root is a plain folder. Shared bare Git owners live in `.bare/`;
each task gets a collection of worktrees, including its harness.

The minimal harness path requires **v0.1.39 or newer**. Earlier releases use a
populated harness; see the compatible bootstrap in the CLI repository:
https://github.com/lcorneliussen/taba/blob/main/docs/released-bootstrap.md .

## 1. Create your harness repo

Install taba from a published release. This guide uses the new harness file
names; older releases may scaffold the legacy names instead. Git is required;
mise is useful for pins and environment. Herdr, Neovim, agents, and forge CLIs
are optional interfaces. Your own Git remote must be available before the next
step.

```sh
taba harness init agent-harness \
  --remote git@github.com:example-org/agent-harness.git \
  --cli-version 0.2.0
cd agent-harness
```

This creates six configuration and guidance files. It refuses to overwrite
existing files and does not initialize Git, publish, install tools, or run hooks.
Initialize, commit, and publish this as your own repository using your usual
Git workflow. Configure project tool pins under `[mise.tools]` in `taba.toml` (`wtc.toml`
in an older harness).

## 2. First bare owner and collection

Set the workspace up from the published harness's forge remote, rather than
another local worktree. Run it in an empty folder; a `mise.toml` that only
selects taba may stay. The workspace root itself must not be a Git repo.

```sh
mkdir -p ~/Code/example-workspace && cd ~/Code/example-workspace
taba init --remote git@github.com:example-org/agent-harness.git
```

`taba init` shows the plan and asks before writing; `--dry-run` only shows it
and `--yes` applies it without asking. It bare-clones the harness into
`.bare/agent-harness.git` with every branch fetched to `origin/*`, checks that
the repository is a harness (its `.harness-repos.yml` lists itself and it pins
a CLI release), writes the project root's CLI selection, and creates the first
collection `main` with `harness/` detached at the harness's declared default
ref: environment, secrets links, skills with the scope seed, MCP
configuration, repository init hooks, `mise trust` and `mise install`.
`--collection` names the first collection and `--ref` starts it elsewhere. A
rerun after an interruption completes the missing steps. Releases before
0.2.13 take the manual steps in
https://github.com/lcorneliussen/taba/blob/main/docs/released-bootstrap.md .

The generated tool entry in `main/mise.toml` comes from the
harness version pin (`.taba-version`, or `.wtc-cli-version`); edits to the generated `mise.toml` are replaced at
the next refresh. `AGENTS.md` and `.wtc/instructions/` now provide the pinned
CLI's collection guidance, with project overrides where present.

## 3. Add application repos

The harness's `.harness-repos.yml` is the tracked registry. Keep its self entry
and add each application repo, for example:

```yaml
  - name: api
    remote: git@github.com:example-org/api.git
    default_ref: origin/main
    port_offset: 1
```

Commit the registry, then bring the repo into the collection:

```sh
taba add-repo api
taba status --local --no-watch
taba new fix-login api web --no-open  # after registering web too
```

Missing bare owners are cloned on demand. Worktrees begin detached; create a
branch before the first commit. An agent or editor opens the collection root
so it can see all sibling repos. Use `taba open` if you want herdr panes.

## 4. Customize only what the project owns

Read `taba docs instructions/customize.md`. Add hooks, secret path declarations,
and project policy as needed. Use `taba eject <path>` to take ownership of a
specific default; existing files are never overwritten. Keep credentials out
of Git. Collection-local overrides and logs are disposable; durable work
belongs in repository commits and forge records.

Optional services and resources use `taba docs instructions/runtime.md`. Wrap
ordinary foreground development commands so people outside WTC keep their
existing local workflow. `taba down` stops processes; retirement also runs strict
resource teardown before deleting the collection.
