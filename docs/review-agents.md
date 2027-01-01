# Review agents

`taba review run` starts one reviewer process per concern and one lead. Which
client runs each of them comes from the model tiers: `HARNESS_REVIEW_STRONG`,
`HARNESS_REVIEW_STANDARD`, `HARNESS_REVIEW_FAST` and `HARNESS_REVIEW_LEAD`, or
`--strong`, `--standard`, `--fast` and `--lead` for one run. Each is a chain of
`agent:model` entries; the next entry runs when the one before gives no usable
result: it fails, times out, reports a usage limit, or leaves missing, empty or
invalid output. A valid report with `status: error` is a result: it is not
replaced, and it keeps the ready gate closed. An empty model, as in `agy:`, uses
the client's own default.

| Agent | Private review | Public review |
| --- | --- | --- |
| `claude` | yes | yes, in the isolated execution context |
| `codex` | yes | refused |
| `grok` | yes | refused |
| `agy` | yes | refused |

A public review runs only with a client that taba can start without the user's
and the project's instructions, skills, hooks and MCP servers (see
[review audiences](review-audiences.md)). A custom launcher set in
`TABA_REVIEW_AGENT_CMD` replaces every built-in client and is responsible for
its own isolation.

## agy

`agy` is the Antigravity command-line client. taba starts it headless for a
private review, with the prompt on stdin and:

- `--output-format json`, and `--model` when the spec names one
- `--effort` from `HARNESS_REVIEW_AGY_EFFORT`, when set
- `--mode accept-edits` and `--sandbox`: edits in the review's working copy of
  the bundle are approved. Commands and writes anywhere else need a permission
  that headless mode cannot ask for, so agy denies them, unless the user's own
  agy settings allow them; `--sandbox` restricts any command that does run
- `--disable-slash-commands`
- `--add-dir <worktree>` to read the reviewed code, and a session-only
  `--settings` deny rule for writes to that worktree

Before the first launch taba checks that `agy --help` offers each of these
options and stops the concern with the missing ones named otherwise. agy does
not run when the bundle is inside the reviewed worktree, because the deny rule
for the worktree would also stop it from writing its findings; `taba review
bundle` puts bundles in the collection's review directory, outside every
worktree. A result that agy marks as failed fails the concern even when agy
exits with status 0. The next entry in the chain then runs. `run.log` gives the
reason without agy's own error text, which stays in the bundle's `.logs`
directory.
Token counts come from agy's JSON result; agy reports no cost. agy keeps each
conversation in the user's home directory, as it does outside taba.

Public review refuses `agy`. Tested with agy 1.5.22, even with
`--disable-slash-commands`, `--sandbox` and `--settings` it still loaded
`AGENTS.md` and `GEMINI.md` from its working directory and from every
`--add-dir` directory, the workspace's skills, the skills installed in the
user's configuration, and its full tool set, including commands and web
search. It also saved the conversation in the user's home directory. With a
fresh home directory it has no login, and no option excludes that context.
taba therefore cannot give it the isolated execution context that public review
requires.

## Preferring an agent in a concern

A concern can name one agent to use when it can run there:

```yaml
---
id: wording
tier: standard
prefer: agy            # or agy:<model>
---
```

When the preferred agent is installed, supports the launch and is allowed for
the bundle's audience, the concern runs with it first and its tier chain after
it, as the fallback. Otherwise the concern runs with its tier chain unchanged.
`--strong`, `--standard` or `--fast` on the command line wins over the
preference of concerns in that tier. Either way, the choice and the reason are
printed on stderr and recorded in `run.log`, for example:

```text
note wording: prefers agy, which public review cannot run in an isolated context; using claude:sonnet
```

A preference is not used in public review for a client that public review
refuses, when the agent is not on `PATH`, when it lacks required options, or
under a custom launcher, which receives the configured tier chains as they are.

## The wording concern

The built-in `wording` concern checks whether readers can understand the words
of a change without reading its code: the PR title and description, release
notes, and user-facing strings such as help, errors, warnings, diagnostics and
labels. It flags opaque titles, unexplained internal jargon, filler and
boilerplate, and messages that do not say what went wrong or what to do. Every
finding carries a plain-English rewrite. It does not flag accurate technical
detail or names a reader must type, and it never reports a blocker. It prefers
`agy` when available.

Like the other built-in concerns, it runs when the review has no concerns of
its own: for a public review, none in the reviewed repository at the base
commit; for a private review, none in the harness's `review/concerns`. Where
your own concerns replace the built-in set, copy
[`wording.md`](../internal/taba/defaults/review/concerns/wording.md) next to
them to keep the check.
