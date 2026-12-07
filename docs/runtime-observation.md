# Runtime status observations

Service status reads give native runner status and task listing one shared
five-second budget per collection. If either call exhausts that budget, tasks
whose state could not be observed show `unknown` with an error. A task-list call
does not receive a fresh five seconds after runner status returns.

Within the startup grace described below, a runner that reports `starting`
shows its tasks as `checking` with
`runner reports starting; task state is unavailable`. This does not establish
that any task is starting or healthy. A task that the runner actually observes
as starting retains that task state.

A runner normally publishes its discovery record as it starts. A live
runner that lost its record keeps its lock, socket and tasks but reports
`starting` for as long as it runs, so status bounds that state with a
one-minute grace. Past the grace, its tasks show `unknown` with the
`runner-discovery-unavailable` diagnosis: `since` is when Taba first saw the
runner starting and `last_observed` when it last recorded the runner running
(empty if it never did). Task state is unknown, not stopped. A reachable address is not
evidence of which runner owns a task or whether it is ready, so no address is
checked while task state is unknown. A live upgrade cannot reach a runner
without its record, and restarting the runner stops its tasks; status proposes
inspection only. When the runner reports `running` again, task state is read
from it as usual.

So that separate commands can tell how long the runner has been starting,
every runner read of the collection's own runtime records what it saw in
`taba-runner-observation.json` beside the runtime manifest: when an unbroken
run of `starting` reports began, and the last `running` report with the
runner's pid and start time. Any other runner state ends a starting run. A
`starting` report carries no pid or start time, so a runner started again with
no runner read in between (outside Taba, or by a targeted `up` whose
configuration is unchanged) continues the recorded run: its tasks can show
`unknown` early with the older `since` until a `running` report ends the run.
After `up` or `restart` with a readiness wait (not `--wait 0`), Taba reads the
runner until its tasks are ready, which ends such a run within that wait. The file is rewritten only when the
observation changes, or at most once a minute for an unchanged running runner,
so `last_observed` can lag the latest running report by up to a minute. If the
file cannot be written, the grace cannot run and tasks stay `checking`. It is
Taba's own observation, never a dekit record, and grants no task ownership. A
workspace sweep, including its view of the requesting collection, reads
observations but never writes them.

## Task states from dekit 0.11

A task's state is the one `dekit ls` reports, with one refinement. dekit 0.11
marks a task that was started, or that a started task needs, as `wanted`, and as
`live` while dekit will run it or keep it running by itself. An idle task that
is wanted shows `waiting` while it is live: its dependencies are on their way.
It shows `blocked` when it is not: a dependency will not get ready by itself.
A blocked task carries the `blocked` diagnosis, whose detail names the
dependencies that are not ready, ready to inspect; `up` and `restart` stop
waiting at once when a task they wait for is blocked. dekit 0.10 reports neither
field, so its idle tasks stay idle. A task that exited by a signal keeps its
`exited` state with the signal, and is diagnosed as failed like a non-zero
exit.

Status never compares the running runner with the pin. Applying a changed
config does: while the runner still runs dekit 0.10 under a 0.11 pin, the
change is refused before anything is written, with the two ways to move the
runner (see the runtime guide).

## Budgets

Workspace status uses the requesting collection's trusted runtime executable
and gives each target collection its own native observation budget. Saved
resource and tunnel facts and newly declared tasks remain visible. Ready
application address checks retain their separate two-second limit; the native
budget is not a five-second bound on the whole status command or workspace sweep.

Action and readiness polling retain their existing 30-second native command
limits and action deadlines. Post-action result snapshots also call
`RuntimeStatus`, so their task observations use the same five-second read budget.
An action can finish successfully while its returned snapshot reports an
unconfirmed task state as `unknown`. Status reads do not repair discovery, reload
task definitions, upgrade the runner, or change service state; the runner
observation file is the only thing they write.
