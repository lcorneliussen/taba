# Development and validation

Build with Go 1.27 or newer:

```sh
go build -o wtc ./cmd/taba
go test ./...
go vet ./...
golangci-lint run   # v2.15.0, as CI runs it; linters in .golangci.yml
```

Tests see the environment CI gives them, also from a collection shell. Every
test package's `TestMain` calls `testenv.Main` from `internal/testenv`. It
removes your shell's `WTC_*`, `TABA_*` and `GIT_*` variables, except test
settings and `GIT_TRACE*`, and the `HERDR_*`, `REX_*` and
`HARNESS_HERDR_SESSION` variables that would reach a real multiplexer. Git
then reads no system configuration, and a global configuration that holds
only a fixture identity. Name a new test setting `WTC_TEST_*` or
`TABA_TEST_*` so that it reaches the tests.

## Fast tests before a push

```sh
go test -short ./...
python3 tools/ci/test-timings.py --shards 4 -short ./...   # the same tests, split
```

`-short` skips the heavy tests and runs every other one. A heavy test runs
real processes end to end (a built CLI, a PTY, collector processes, runtime
tools), waits out a real production timeout or budget, or replays a whole
multi-repository Git flow case by case. Each skip names its reason. CI runs
the full suite, so a skipped test still gates the merge.

Go runs the tests of one package one after another. Most tests change the
process environment or working directory (`t.Setenv`, `t.Chdir`), which
`t.Parallel()` does not allow; a test whose cases share nothing they change can
run them in parallel. `--shards N` splits
each package's top-level tests into N groups by a hash of their names and runs
each group as its own `go test` process, so the groups run at once and stay
isolated from each other. Every test is in exactly one group. CI runs the large
packages the same way, one group per job (`--shard I/N`); see `.github/workflows/ci.yml`.

A new test that is heavy in this sense starts with:

```go
if testing.Short() {
	t.Skip("waits out the real reload budget")
}
```

Prefer a fake clock or a short test interval where the code has a seam for
one: such a test stays in the fast tier. Tests that run the CLI binary build it
once per package with `buildTestBinary` (`cmd/taba/testbinary_test.go`).

## Dense status tables

The repository, PR and service tables in `taba status` are dense fact tables.
Rows compete for the same screen space, so new features must follow these rules:

- One item takes one physical line at every width, styled or plain. A row
  renderer returns a single string (see `statusTUIRepoRow`), never lines.
- Reasons, errors, policy sources, evidence and recovery guidance do not go
  under or inside a row. A row shows at most a short state or marker. The full
  text goes on an explicit detail surface reachable by keyboard (`?` help,
  `l` log, next actions); Markdown and JSON keep it complete.
- Names and titles are names and titles, not diagnostic text. An unenlisted
  PR, for example, shows `unenlisted · <title>`; its enlist command is in help.
- A marker must not turn unknown or failure into success, and must have a
  legend and a plain-text form.
- A global notice outside a table gets a fixed budget (for example one line in
  plain output), not one paragraph per item.
- Metadata must not change row geometry, row-to-item mapping or link targets.
  `assertStatusDenseSection` in `cmd/taba/repo_base_status_test.go` checks
  item and line counts and width bounds. Test with many items, long repeated
  text, narrow, normal and wide widths, and styled and plain output, and check
  how many items fit the actual viewport.

## No new legacy naming

CI's lint job runs `tools/lint/legacy-names/check.py`, a ratchet on the
product's old name in tracked files and their paths (#375). `baseline.tsv`
records what each file had when the check started. A file may not go above
its number, and a file that is not listed may have none.

- New code and docs use taba names.
- A line that has to keep an old name for compatibility carries the marker
  the check prints, with a reason, and is not counted.
- When a change removes mentions, the check fails until
  `tools/lint/legacy-names/check.py --update` lowers the baseline. `--update`
  never raises it; raising a number is a hand edit the reviewer sees.
- `allow.txt` lists the few paths that keep the old name for good, each with
  a reason.

The baseline is debt and should reach zero. What is left by then is
allow-listed or marked line by line.

## Running a development build in a collection

When a collection has the wtc-cli repository checked out beside the harness,
build it into the collection with:

```sh
wtc dev install    # builds the wtc-cli sibling into .wtc/dev/wtc
wtc dev status     # which wtc is in effect here
wtc dev uninstall  # back to the pinned release
```

From then on, any `wtc` started inside that collection (a pane, an agent, a
hook; harness-based or ad-hoc) hands over to the dev build, as long as the dev
build is the same version as that `wtc` or newer. The dev build's version comes
from `git describe`: a build three commits past `v0.1.40` is `0.1.41-dev.3`,
above 0.1.40 and below 0.1.41. When the pinned release moves past the build, the
pinned binary runs itself again and notes this on a terminal. Run
`wtc dev install` again after each change. `TABA_DEV_BUILD=off` skips the
handover for one command, and `wtc --version` names the version a dev build
stands in for.

`TABA_DEV_BUILD` is the public bypass spelling for both `taba` and `wtc`.
Its nonempty value takes precedence; unset or empty falls back to
`WTC_DEV_BUILD`. The safety exception is that
exact `off` in either variable always disables delegation, including when
an older parent sets only the legacy spelling. Different nonempty values
produce one redacted warning on stderr; a handover carries the resolved switch
to avoid repeating it in the replacement process. Neither `on` nor any other value opts into
following. Persistent mode OFF still wins over either variable. Internal
handover/generation markers retain their existing names. Use both
`TABA_DEV_BUILD=off WTC_DEV_BUILD=off` when invoking a verifier or child that
might be an older binary; older releases understand only the WTC spelling.

`wtc retire` removes the dev build with the collection.

The dev build is run only if it is an executable owned by you and not writable
by others. Plain `go build` binaries report version `dev` and never hand over.
The handover itself needs a pinned release that includes it (0.1.41 or later).

### Following a local checkout

To rebuild local changes automatically for this collection:

```sh
wtc dev mode on                 # select the unique CLI sibling, including ext.wtc-cli
wtc dev mode on --source /path/to/checkout
wtc dev status                 # selected mode, source and stored/running generation
wtc dev mode off               # persistent exit; use the ordinary selected CLI
```

`on` intentionally follows the selected source even if its version sorts below
an installed release. It does not fetch, switch branches or merge changes: an
older checkout stays that checkout. New invocations wait for a fresh successful
build, or fail clearly instead of running known-stale local code. Go determines
the source and embedded inputs; dirty edits, ignored embedded files and mutable
local module/workspace dependencies participate in freshness checks.

An explicit `--source` can select a compatible CLI fork with a different module
identity; it must be an owned Git checkout and pass the lifecycle capability
probe. AUTO remains limited to recognized CLI modules and registry identity.
The historical one-shot install keeps its existing module validation.

`auto` follows a unique verified CLI checkout only when the project's existing
`wtc.toml` (or `taba.toml`) explicitly names its registered repository:

```toml
[dev]
auto_source = "wtc-cli"
```

Use `wtc dev mode auto` to inherit this convention. A checkout present only as
reference material does nothing without that explicit convention. Ambiguous or
unsafe candidates are refused. Review-only collections and `review` commands
never automatically delegate to candidate code. Immutable review verification
must additionally use its explicit trusted executable with
`TABA_DEV_BUILD=off WTC_DEV_BUILD=off`.
An unversioned `go build` binary retains its existing no-delegation behavior.

`off` overrides the project convention before source discovery or compilation.
It persists separately from generated artifacts, including after `dev uninstall`.
Uninstall removes the active selection and legacy bootstrap slot, but retains immutable
one-shot artifacts and follow generations until
collection retirement so running actions can finish from their original binary.
Final retirement removes this generated state. Ad-hoc directories retain their
existing reuse rules; retirement does not permanently prevent reinitialization.
Normal harness retirement guards against late dev publishers before final
generated cleanup. Failure to secure the guard or dev locks stops cleanup;
late failures retain a retryable guard when possible and report guard failures.
Use `mode on` or `mode auto` explicitly to enable following again. The existing
`TABA_DEV_BUILD=off` escape works even with broken source; mode/status/uninstall
commands do not require a successful rebuild. Legacy one-shot `dev install`
does not undo persistent off.

One-shot installs also publish an immutable executable through the atomic selection.
A failed publication keeps the previous executable and metadata together. The
classic bootstrap pair is updated after that commit for older shims; if this
compatibility update fails, installation reports a warning and the new selection
remains valid. Older shims and installers do not understand this atomic selection
or its locks, so their concurrent two-file updates have no atomicity guarantee.

An updated status TUI checks in the background, shows rebuilding or failure,
and keeps its last working display while a build fails. It blocks new actions
on known-stale code. Successful replacements restart in the same terminal only
after active actions and reads finish. Navigation is restored; confirmations
and queued actions are never replayed. Disabling follows the same idle handover
back to the original selected executable. A TUI started from a local artifact
without a recorded ambient executable needs an explicit restart to exit it.
Older bootstrap shims cannot supply that path or understand the new mode policy:
use `dev uninstall` to remove their one-shot slot, then restart status explicitly
with `TABA_DEV_BUILD=off WTC_DEV_BUILD=off`.
Existing older TUIs need one initial restart before they can use this lifecycle.
Following belongs to the invocation's collection. Displaying another collection
with `status <name>` does not opt into or execute that collection's local source.
Follow mode probes the built CLI's structured lifecycle capability before
publishing it. An older checkout without this support is refused for following;
use the existing one-shot `dev install` workflow for it instead. A restart alone
cannot add automatic reload support to older source. A failed capability check
leaves the ordinary CLI's mode/status/off controls available and activates no
replacement generation.

This uses normal CLI invocations and the TUI timer, not a permanent daemon; no
process means no continuous background build. Poltergeist is not required.

Tagged releases build macOS and Linux binaries through GoReleaser. Generic
instructions and skills live under `internal/taba/defaults/` and are embedded
in the CLI. Project-owned overrides belong in harness repositories.

## Runtime integration

The Go suite covers opt-in configuration, read-only status, resource ownership,
lifecycle failures, and retirement. To enable the real runner tests:

```sh
WTC_TEST_DEKIT=/absolute/path/to/dekit go test ./internal/taba -run TestDekitRuntimeIntegration -v
WTC_TEST_DEKIT=/absolute/path/to/dekit WTC_TEST_DOCKER_IMAGE=postgres:17-alpine go test ./internal/taba -run TestDekitSharedDockerPostgres -v
```

Use dekit 0.10.0 or 0.11.0 and pull the supplied Docker image first; CI runs
the runtime tests once with each. Under a 0.11.0 pin, the check that a 0.10
runner gets a clear next action also needs a dekit 0.10 binary:

```sh
WTC_TEST_DEKIT=/abs/dekit-0.11.0 TABA_TEST_DEKIT_PREVIOUS=/abs/dekit-0.10.0 go test ./internal/taba -run '^TestDekit' -v  # taba:allow-wtc: the runtime tests' variable
```

The Docker test
creates one disposable container, without host ports, and two synthetic
collection-owned databases. It removes the container and its volumes afterward.
It does not use an existing shared database.

CI verifies the dekit archive checksum and uses a pinned Postgres image digest.
Actual Azure provisioning and connectivity across machines remain onboarding
checks for the project using them.

## Formal models

`tools/formal/forge-cache-order/check.sh` model-checks the order in which status
writers publish a forge cache entry. It needs Java 11 or later and runs in the
`formal` CI job. Before you change a writer of a pr or build cache entry, read
[the verify skill](formal/verify-forge-cache-order/SKILL.md): it says when the
check applies, how to read a counterexample, and how to update the model.

[Release notes](release-notes.md) are committed and embedded separately from
generated harness guidance. A change that affects behaviour adds its own
fragment, `internal/taba/release-notes/unreleased/<issue>-<slug>.md`; it never
edits a shared file, so concurrent branches do not conflict over notes. Before
tagging, `go run ./tools/release-notes cut <version>` turns the fragments into
the numbered note; the release workflow publishes that exact file as the
GitHub release body. Candidate cuts retain fragments. Stable publication
requires that the stable cut has consumed them. See [release notes](release-notes.md).

[`tools/forge-triage`](../tools/forge-triage/README.md) gives issue triage the
same facts each time: a forge snapshot, which release first contains each
issue's work, what changed since the last triage, and a per-milestone report.
It reads the forge only when taking a snapshot; only `aftermath -apply`,
run with release authorization after a stable tag, writes to it.
Its `lint` checks the issue-state contract daily, at release and, offline, in
a pre-commit hook for release notes; install the hook once per clone with
`git config core.hooksPath .githooks`.

[Public demos](demos/README.md) record actual collection and bootstrap commands
against synthetic local repositories. They need no forge account or agent.

## Lifecycle release check

`tools/lifecycle-check` runs a real binary through the local-project
lifecycle in a throwaway home with synthetic remotes, and reaches no forge:

```sh
go run ./tools/lifecycle-check -source .           # builds this checkout first
go run ./tools/lifecycle-check -binary /path/taba  # -h: flags and exit codes
```

The `Lifecycle check` workflow runs it nightly on main and on demand, with
`ref` (a commit to build), `version` (the version to build it as) or
`release` (a published tag), and other workflows can call it. Until the
release workflow does (#747), run it on the cutoff commit before tagging a
release candidate or a release, and tag only when it passes:
`gh workflow run lifecycle-check.yml -f ref=<sha> -f version=<version>`.

## OpenClaw integration tests

`internal/openclaw` holds what `wtc` does under OpenClaw ([guide](openclaw.md)).
Its integration tests drive a throwaway gateway in Docker and are not part of
`go test ./...`:

```sh
go test -tags openclaw_integration ./internal/openclaw/ -v
```

They build a test image from `internal/openclaw/testdata/gateway.Dockerfile`
(the OpenClaw image named by `WTC_OPENCLAW_IMAGE`, a Git and GitHub CLI recent
enough to publish, and `wtc` from this checkout) and run:

- the intent contract against synthetic repositories, with no account at all;
- whole conversations, in which a scripted model
  (`testdata/stub-model.mjs`) makes real agent turns run `wtc` and carry out
  its plans;
- the collection plugin from `openclaw-plugin/`;
- a conversation whose commands run in OpenClaw's Docker sandbox, from an
  image built out of `testdata/sandbox.Dockerfile`. Its gateway gets the
  Docker socket at `/var/run/docker.sock` and keeps its state on the Docker
  host under `/var/lib/wtc-openclaw-e2e/`, because the daemon resolves the
  sandbox's bind mounts there.

Tests that publish need a throwaway repository and a login, and skip without:

| Variables | Test |
|---|---|
| `WTC_OPENCLAW_GITHUB_REPO=<owner>/<repo>`, `GH_TOKEN` | `GitHub`: the gateway commits, pushes and opens a draft pull request |
| `WTC_OPENCLAW_BITBUCKET_REPO=<workspace>/<repo>`, `TWG_BBC_USER`, `TWG_BBC_TOKEN`, `WTC_OPENCLAW_BITBUCKET_SKILL=<checkout of the Bitbucket skill>` | `Bitbucket`: the skill pushes and opens the pull request |
| the GitHub variables | `SandboxedConversation`: a sandboxed agent turn runs `wtc publish` and `github_publish` opens the draft pull request |
| `OPENAI_API_KEY` with the GitHub variables | `RealModel`: an unscripted model, told only where wtc's guidance is, adds a repository and publishes; the test checks the outcome on GitHub |

Logins exist only inside the test container. The tests leave default branches
alone and remove the branches and pull requests they create.
`WTC_OPENCLAW_KEEP=1` leaves the gateway container running for a look inside
(with its sandbox containers and state directory), and `TestNotYetCovered` lists what no test reaches yet.

The Control UI's layout checkers (`openclaw-plugin/tools/check-*.mjs`) run in
Chromium through an existing Playwright installation, for example:

```sh
node openclaw-plugin/tools/check-fact-cells.mjs <playwright-module> <output-dir>
```
