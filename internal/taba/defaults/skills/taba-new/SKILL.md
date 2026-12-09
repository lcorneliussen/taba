---
name: taba-new
description: Create a new worktree collection (wtc) from a slug, an issue, a tracker ticket, or a pull request, with the right repos checked out and a launch note written. Use when the user asks to start a new task, branch off, spin up a workspace or worktrees for a ticket or issue, or set up a collection to review a PR.
---

# Create a wtc

One collection = one task. It holds a `harness/` worktree plus the sibling
repos that task actually touches. Collections are cheap and disposable —
prefer a new one over reusing an unrelated wtc.

Run from any existing collection's harness worktree.

## 1. Pick the source — it decides the name and the branch

| Source | Command | Collection / branch |
|---|---|---|
| Plain slug | `taba new <slug> [repos…]` | `<slug>` |
| Issue | `taba new --issue <issue-id> <slug> [repos…]` | `<issue-id>-<slug>` |
| tracker ticket | `taba new --tracker <KEY> <slug> [repos…]` | `<key-lowercased>-<slug>` |
| PR review | `taba new --pr <repo>#<n> [repos…]` | `<repo>-pr<n>`, on the PR's head branch |
| Someone else's PR, review only | `taba review start <repo>#<n> [repos…]` | `<repo>-pr<n>`, pushing disabled |

Prefer `--issue` whenever an issue exists or should: it gives a
convention-correct `<issue-id>-<slug>` branch for free and pulls in the repo
owning that issue prefix automatically as the primary sibling. Prefixes:
`api-` → api, `console-` → console, `device-` → device,
`ops-` → ops.

With `--tracker`, the linking issue does **not** exist yet — create it while
consuming the launch note, with `tracker: <KEY>` in its frontmatter. Branch names
stay issue-based everywhere else; the issue carries the tracker link.

From an **ad-hoc collection** (no project), `taba new <slug>` first offers to
promote it to a local project and create `<slug>` there; without a terminal it
lists the choice and exits non-zero. Promotion restructures folders, so ask
the user, then rerun with `--promote` or with `--standalone <slug>` for an
ad-hoc sibling as before.

## 2. Pick the repos

Name only what the task touches — extra worktrees are extra catch-up. Names
come from `.harness-repos.yml`. `harness/` is always included; with `--issue`
the owning repo is too. Missing bare owners are cloned from GitHub on demand,
so naming a repo that has never been used here is fine.

Repos can be added later with the `taba-add-repo` skill, so under-scoping is
the cheap mistake. With `--bootstrap` (below) naming none at all is fine: the
collection starts with `harness/` only and its agent adds what it needs.

## 3. No branch is created — that is deliberate

Every sibling is checked out **detached at its receiving development base**
(`repo base show`; explicit `new --repo-base` selects an initial override). Nothing to
decide here, but two consequences worth knowing:

- **Every collection can sit at the tip at once.** A branch can only be
  checked out in one worktree; a detached HEAD has no such limit, so there is
  no queueing for `develop` and no `--tip` flag to get wrong (it is accepted
  and ignored).
- **The branch is created at your first commit**, `git switch -c
  <issue-id>-<slug>` — by which point you know what the work actually is. The
  collection name is the expected name, recorded in `HANDOFF.md`.

A repo brought in only for context never grows a branch at all, and needs no
cleanup later.

`--pr` is the exception: it checks out the PR's head branch for real, because
review work pushes to it. When the PR is someone else's and the task is only
to review it, use `taba review start <repo>#<n>` instead: the collection is
review-only, pushing from the PR worktree is disabled, and the author's steps
(resolving threads, marking ready) refuse.

## 4. Run it

```bash
taba new --issue api-foh7 paging-clamp
taba new --tracker PROJ-123 rate-limits api console
taba new --pr api#41
taba new readonly-repro api
taba new fix-login --bootstrap "Login fails after token refresh; reproduce and fix it"
```

The tool then, in order: creates the worktrees, writes `.env.collection` +
`mise.toml` (allocating a free port block), links machine-local secrets and
the harness skills, runs each repo's init hook, and writes `HANDOFF.md`.

A failing init hook warns and continues by design — the collection is still
usable; fix the repo and re-run that hook's tool rather than recreating.

## 5. Give its agent the task: `--bootstrap`

When you know what the new collection's agent should do, pass it as
`--bootstrap "<text>"` (no short flag; `-b` is `--branch`). Quote it once for
the shell; quotes, newlines and a leading `-` reach the agent unchanged.

- If `taba new` starts the collection's agent, the text is that agent's first
  prompt, after `/taba-start`. It is never typed into a pane already in use.
- If the text is not delivered (`--no-open`, no running session, the start
  failed, the agent pane was already in use, the agent did not confirm the
  prompt, or in Rex the text has line breaks or tabs, which Rex would have to
  type into a shell), it is added to `HANDOFF.md` under "First message (not
  yet delivered)", where `taba-start` picks it up.

`taba new --json` says which in `data.delivered`: `prompt` or `handoff`. Tell
the user about `HANDOFF.md` only when it says `handoff`; with `prompt` the
agent already has the task, and you need not edit the note for it.

## 6. Write the launch note properly

`taba new` seeds `HANDOFF.md` with the mechanical facts. Replace the
goal line with what this wtc is actually for: the problem, the constraint,
the acceptance condition, links to the issue / tracker ticket / PR.

**The note is ignition, not the record.** Anything that must survive belongs
in an issue or a commit *before* an agent is launched — the first agent's first
action is to consume the note and delete it. A dead agent must cost nothing.

## 7. Open it

`taba new` joins a running herdr session automatically. `--open` starts
one; `--no-open` skips. Otherwise open the **collection root** — not just one
sibling — in the editor or agent CLI, so cross-repo context is visible.

The workspace agent needs no prompt from you: while `HANDOFF.md` is still
there, `taba open` hands it `/taba-start` as soon as it is ready and waits to
see it working on it (`--no-first-prompt` to skip); an agent that `taba new`
starts gets any `--bootstrap` text with it. That is why the note has to be
right *before* the collection is opened.

To launch a separate agent on it, point the prompt at the durable record:

```bash
herdr --session <project> agent prompt api-foh7-paging-clamp \
  "Read HANDOFF.md at the wtc root, then start." --wait
```

---
Canon: `.wtc/instructions/worktree-workspace.md`,
`.wtc/instructions/hooks-and-env.md`, `harness/AGENTS.md`.
