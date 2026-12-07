package taba

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDekitVersion replaces the fixture's runtime binary with one reporting
// version for --version and refusing every other command.
func fakeDekitVersion(t *testing.T, c *Context, version string) {
	t.Helper()
	fixtureFile(t, c.Config.Runtime.Binary, "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'dekit "+version+"'; exit; fi\nexit 99\n", 0755)
}

// The adapter accepts the verified dekit minors, 0.10.x and 0.11.x, and
// refuses the others before anything else runs.
func TestRuntimeBinaryAcceptsDekit010And011(t *testing.T) {
	for version, accepted := range map[string]bool{
		"0.10.0": true, "0.10.3": true, "0.11.0": true, "0.11.7": true,
		"0.9.4": false, "0.12.0": false, "1.0.0": false, "0.11.0-rc.1": true,
	} {
		c := runtimeFixture(t)
		fakeDekitVersion(t, c, version)
		path, err := c.runtimeBinary()
		if accepted && (err != nil || path != c.Config.Runtime.Binary) {
			t.Errorf("%s: refused: %q %v", version, path, err)
		}
		if !accepted {
			if err == nil {
				t.Errorf("%s: accepted", version)
			} else if !strings.Contains(err.Error(), "0.10.x or 0.11.x") || !strings.Contains(err.Error(), version) {
				t.Errorf("%s: refusal does not name the supported range and the version: %v", version, err)
			}
		}
	}
	// A missing binary names the supported range too.
	c := runtimeFixture(t)
	c.Config.Runtime.Binary = filepath.Join(t.TempDir(), "absent", "dekit")
	if _, err := c.runtimeBinary(); err == nil || !strings.Contains(err.Error(), "0.10.x or 0.11.x") {
		t.Errorf("missing binary: %v", err)
	}
}

// runtime011Fixture is a configured collection whose dekit reports version
// for the client and answers runner status and ls from files in the runtime
// root: runner-version (absent: no version field) and fake-tasks.json. A
// client 0.11 refuses reload against a 0.10.0 runner the way the real one
// does; any other reload succeeds. Every call is appended to calls.
func runtime011Fixture(t *testing.T, version string) (*Context, string) {
	t.Helper()
	c := runtimeFixture(t)
	binary := runtime011Binary(t, version)
	c.Config.Runtime.Binary = binary
	return c, binary
}

func runtime011Binary(t *testing.T, version string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "dekit")
	fixtureFile(t, binary, `#!/bin/sh
if [ "$1" = --version ]; then echo 'dekit `+version+`'; exit; fi
root=$2
shift 3
printf '%s\n' "$*" >> "$root/calls"
runner=$(cat "$root/runner-version" 2>/dev/null)
case "$1 $2" in
 'runner status')
  if [ ! -f "$root/running" ]; then echo '{"status":"absent"}'; exit; fi
  if [ -n "$runner" ]; then echo "{\"status\":\"running\",\"version\":\"$runner\",\"restart_required\":true,\"selected_binary\":\"$0\"}"; else echo '{"status":"running"}'; fi ;;
 'ls ') cat "$root/fake-tasks.json" ;;
 'down ') rm -f "$root/running"; echo '{"stopped":true}' ;;
 reload*)
  case "`+version+`:$runner" in 0.11.*:0.10.0) echo "Error: unknown method 'reload'" >&2; exit 1 ;; esac
  echo '{"applied":true,"errors":[]}' ;;
 *) touch "$root/running"; echo '{"matched":1}' ;;
esac
`, 0755)
	return binary
}

func runtime011Tasks(t *testing.T, c *Context, tasks string) {
	t.Helper()
	fixtureFile(t, filepath.Join(c.runtimeRoot(), "fake-tasks.json"), `{"tasks":[`+tasks+`]}`, 0600)
}

func runtime011Item(t *testing.T, items []RuntimeItem, path string) RuntimeItem {
	t.Helper()
	for _, item := range items {
		if item.Path == path {
			return item
		}
	}
	t.Fatalf("%s missing from %+v", path, items)
	return RuntimeItem{}
}

// dekit 0.11 reports an idle task that something needs with wanted, and
// live while dekit will start it by itself. Status calls the first waiting
// and the second blocked, naming the dependency that holds it; dekit 0.10
// reports neither field and its idle tasks stay idle. Exits by code and by
// signal stay failures.
func TestRuntimeStatusMapsDekit011States(t *testing.T) {
	c, _ := runtime011Fixture(t, "0.11.0")
	fixtureFile(t, filepath.Join(c.Collection, "widget/.harness/dekit.tasks.yaml"), `tasks:
 web/db:
  cmd: [sh, -c, 'sleep 60']
 web/migrate:
  type: job
  cmd: [sh, -c, ':']
  deps: [web/db]
 web/api:
  cmd: [sh, -c, 'sleep 60']
  deps: [web/migrate]
  autostart: true
 web/crash:
  cmd: [sh, -c, 'exit 3']
 web/worker:
  cmd: [sh, -c, 'sleep 60']
  deps: [web/crash]
 web/sig:
  cmd: [sh, -c, 'kill -9 $$']
 web/old:
  cmd: [sh, -c, 'sleep 60']
`, 0644)
	if _, err := c.RuntimeAction("up", "widget/web/db", 0); err != nil {
		t.Fatal(err)
	}
	runtime011Tasks(t, c, `{"path":"widget/web/db","state":"running","wanted":true,"live":true},
{"path":"widget/web/migrate","kind":"job","state":"idle","wanted":true,"live":true},
{"path":"widget/web/api","state":"idle","wanted":true,"live":true},
{"path":"widget/web/crash","state":"exited","exit_code":3,"wanted":true},
{"path":"widget/web/worker","state":"idle","wanted":true},
{"path":"widget/web/sig","state":"exited","signal":9,"wanted":true},
{"path":"widget/web/old","state":"idle"}`)
	items := c.RuntimeStatus()
	for path, want := range map[string]string{
		"widget/web/db": "running", "widget/web/migrate": "waiting", "widget/web/api": "waiting",
		"widget/web/crash": "exited", "widget/web/worker": "blocked", "widget/web/sig": "exited", "widget/web/old": "idle",
	} {
		item := runtime011Item(t, items, path)
		if item.State != want {
			t.Errorf("%s: state %q, want %q", path, item.State, want)
		}
		switch {
		case want == "blocked":
			if d := item.Diagnosis; d == nil || d.Cause != DiagnosisBlocked || d.Next != DiagnosisNextInspect || d.Target != path || !strings.Contains(d.Detail, "widget/web/crash") {
				t.Errorf("%s: blocked diagnosis %+v", path, d)
			}
			if !strings.Contains(item.Reason, "blocked by deps: widget/web/crash") {
				t.Errorf("%s: reason %q does not name the dependency", path, item.Reason)
			}
		case want == "exited":
			if d := item.Diagnosis; d == nil || d.Cause != DiagnosisFailed {
				t.Errorf("%s: failure not diagnosed: %+v", path, d)
			}
		case item.Diagnosis != nil:
			t.Errorf("%s: unexpected diagnosis %+v", path, item.Diagnosis)
		}
	}
	text := RuntimeText(items)
	for _, want := range []string{"migrate      job        waiting", "worker       service    blocked · blocked by deps: widget/web/crash", "sig          service    exited · signal 9", "crash        service    exited · exit 3"} {
		if !strings.Contains(text, want) {
			t.Errorf("status text lacks %q:\n%s", want, text)
		}
	}
}

// up waits for a waiting task but stops at once on a blocked one, naming it
// and its dependency, instead of running into the readiness timeout.
func TestRuntimeUpFailsFastOnBlockedTask(t *testing.T) {
	c, _ := runtime011Fixture(t, "0.11.0")
	if _, err := c.RuntimeAction("up", "widget/web/server", 0); err != nil {
		t.Fatal(err)
	}
	runtime011Tasks(t, c, `{"path":"widget/web/server","state":"idle","wanted":true},{"path":"widget/web/tunnel","state":"idle"}`)
	start := time.Now()
	_, err := c.RuntimeAction("up", "widget/web/server", 20*time.Second)
	if err == nil || !strings.Contains(err.Error(), "widget/web/server: blocked") {
		t.Fatalf("blocked task not reported: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("up waited %s for a blocked task", elapsed)
	}
	// A waiting task is still on its way: up keeps waiting for it.
	runtime011Tasks(t, c, `{"path":"widget/web/server","state":"idle","wanted":true,"live":true},{"path":"widget/web/tunnel","state":"idle"}`)
	_, err = c.RuntimeAction("up", "widget/web/server", 500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("waiting task did not keep up waiting: %v", err)
	}
}

// #284 holds with dekit 0.11's runner status, which adds fields: a starting
// runner is a runner-level cause, never a task starting forever.
func TestRuntimeStartingRunnerGraceWithDekit011Status(t *testing.T) {
	c, _ := runtime011Fixture(t, "0.11.0")
	if _, err := c.RuntimeAction("up", "widget/web/server", 0); err != nil {
		t.Fatal(err)
	}
	m, err := c.runtimeManifest()
	if err != nil || m == nil {
		t.Fatal(m, err)
	}
	fixtureFile(t, m.Binary, `#!/bin/sh
if [ "$1" = --version ]; then echo 'dekit 0.11.0'; exit; fi
echo '{"status":"starting","version":"0.11.0","protocol":1,"restart_required":false,"selected_binary":"/x/dekit","selection_error":null,"warnings":[]}'
`, 0755)
	for _, item := range c.RuntimeStatus() {
		if item.Kind == "service" && (item.Diagnosis == nil || item.Diagnosis.Cause != DiagnosisRunnerStarting) {
			t.Fatalf("starting runner not reported as such: %+v", item)
		}
	}
}

// A runner started by dekit 0.10 keeps running after the harness pins 0.11.
// Applying a changed config then refuses before writing anything and names
// both ways forward; it never waits into a timeout and never takes the
// 0.10.0-only runner restart fallback. Once the runner runs 0.11, the change
// applies with native reload.
func TestRuntimeDekit010RunnerUnder011Pin(t *testing.T) {
	for _, runner := range []string{"0.10.0", "0.10.3"} {
		t.Run(runner, func(t *testing.T) {
			c, _ := runtime011Fixture(t, runner)
			root := c.runtimeRoot()
			if _, err := c.RuntimeAction("up", "widget/web/server", 0); err != nil {
				t.Fatal(err)
			}
			runtime011Tasks(t, c, `{"path":"widget/web/server","state":"ready"},{"path":"widget/web/tunnel","state":"idle"}`)
			fixtureFile(t, filepath.Join(root, "runner-version"), runner+"\n", 0600)
			generated := func() string {
				data, err := os.ReadFile(filepath.Join(root, "dekit.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			before := generated()

			pinned := runtime011Binary(t, "0.11.0")
			c.Config.Runtime.Binary = pinned
			os.Remove(filepath.Join(root, "calls"))
			start := time.Now()
			_, err := c.RuntimeAction("up", "widget/web/server", 20*time.Second)
			if err == nil {
				t.Fatal("a 0.10 runner took a 0.11 pin silently")
			}
			for _, want := range []string{"runner is " + runner, "pins dekit 0.11.0", "svc dekit -- runner upgrade --binary " + pinned, "svc down", "not applied and not written"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("next action lacks %q: %v", want, err)
				}
			}
			if time.Since(start) > 10*time.Second {
				t.Fatal("refusal waited into a timeout")
			}
			if generated() != before {
				t.Fatal("refused render wrote the generated config")
			}
			if calls := runtimeReloadCalls(t, root); strings.Contains(calls, "reload") || strings.Contains(calls, "runner restart") || strings.Contains(calls, "rm ") {
				t.Fatalf("refused render acted on the runner:\n%s", calls)
			}

			// After dekit runner upgrade the runner reports 0.11.
			fixtureFile(t, filepath.Join(root, "runner-version"), "0.11.0\n", 0600)
			if _, err := c.RuntimeAction("up", "widget/web/server", time.Second); err != nil {
				t.Fatal(err)
			}
			calls := runtimeReloadCalls(t, root)
			if !strings.Contains(calls, "reload --yes") || strings.Contains(calls, "runner restart") {
				t.Fatalf("0.11 runner did not take the change by native reload:\n%s", calls)
			}
			if generated() == before {
				t.Fatal("change not written after the runner moved")
			}
		})
	}
}

// The 0.10.0-only fallback restarts the runner when the pinned client has no
// reload command. A 0.11 client has one; its refusal from an old runner is
// not that case and must never restart the runner.
func TestRuntimeReloadNeverRestartsRunnerOnDekit011(t *testing.T) {
	c := fixture(t)
	root := c.runtimeRoot()
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(root, "dekit"), `#!/bin/sh
root=$2
shift 3
printf '%s\n' "$*" >> "$root/calls"
case "$*" in
 reload*) echo "Error: unknown method 'reload'" >&2; exit 1 ;;
 'runner status') echo '{"status":"running","version":"0.10.0","binary":"'"$0"'"}' ;;
esac
`, 0755)
	m := &runtimeManifest{Root: root, Binary: filepath.Join(root, "dekit")}
	if err := runtimeReloadConfig(m); err == nil {
		t.Fatal("a refused reload reported success")
	}
	if err := runtimeReloadPreflight(m); err != nil {
		t.Fatalf("preflight treated a 0.11 client as reload-less: %v", err)
	}
	if calls := runtimeReloadCalls(t, root); strings.Contains(calls, "runner restart") {
		t.Fatalf("runner restart fallback used outside dekit 0.10.0:\n%s", calls)
	}
}

// runtime011Binaries returns the pinned dekit for the runtime tests and, when
// previous is set, the dekit 0.10 that the lag scenario starts its runner
// with. Tests that need 0.11 skip under a 0.10 pin: CI runs both.
func runtime011Binaries(t *testing.T, previous bool) (string, string) {
	t.Helper()
	pinned := os.Getenv("WTC_TEST_DEKIT") // taba:allow-wtc: every runtime test reads the pinned dekit from this variable
	if pinned == "" {
		runtimeToolsSkip(t, "set the pinned dekit for the runtime tests")
	}
	pinned, err := filepath.Abs(pinned)
	if err != nil {
		t.Fatal(err)
	}
	c := runtimeFixture(t)
	c.Config.Runtime.Binary = pinned
	if _, version, err := c.runtimeBinaryVersion(); err != nil {
		t.Fatal(err)
	} else if !strings.HasPrefix(version, "0.11.") {
		t.Skipf("dekit %s is pinned; this checks dekit 0.11", version)
	}
	if !previous {
		return pinned, ""
	}
	old := os.Getenv("TABA_TEST_DEKIT_PREVIOUS")
	if old == "" {
		runtimeToolsSkip(t, "set TABA_TEST_DEKIT_PREVIOUS to a dekit 0.10 binary for the runner lag check")
	}
	if old, err = filepath.Abs(old); err != nil {
		t.Fatal(err)
	}
	c.Config.Runtime.Binary = old
	if _, version, err := c.runtimeBinaryVersion(); err != nil || !strings.HasPrefix(version, "0.10.") {
		t.Fatalf("TABA_TEST_DEKIT_PREVIOUS is not dekit 0.10: %s %v", version, err)
	}
	return pinned, old
}

func runtime011Poll(t *testing.T, within time.Duration, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("%s not observed within %s", what, within)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func runtime011State(c *Context, path string) RuntimeItem {
	for _, item := range c.RuntimeStatus() {
		if item.Path == path {
			return item
		}
	}
	return RuntimeItem{}
}

func runtime011RunnerPID(t *testing.T, c *Context) int {
	t.Helper()
	m, err := c.runtimeManifest()
	if err != nil || m == nil {
		t.Fatal(m, err)
	}
	data, err := runtimeCommand(m, false, "runner", "status")
	if err != nil {
		t.Fatal(err)
	}
	var runner struct {
		PID     int    `json:"pid"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &runner); err != nil {
		t.Fatal(err)
	}
	return runner.PID
}

// A synthetic collection on a real dekit 0.11: a service behind a job
// dependency, a tunnel, a failing task with a dependent and a slow one with
// a dependent. up, a changed config applied by reload, restart, down and
// retire all work; status shows ready, waiting, blocked and failed services,
// and the job's dependency stops once the job is done. docs/development.md
// says how to run it.
func TestDekit011SyntheticCollection(t *testing.T) {
	binary, _ := runtime011Binaries(t, false)
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	c := runtimeFixture(t)
	c.Config.Runtime.Binary = binary
	retired := false
	t.Cleanup(func() {
		if !retired {
			_ = c.RetireRuntime()
		}
	})
	app := filepath.Join(c.Collection, "widget")
	for _, file := range []string{"server.py", "relay.py"} {
		data, err := os.ReadFile(filepath.Join("testdata/runtime", file))
		if err != nil {
			t.Fatal(err)
		}
		fixtureFile(t, filepath.Join(app, file), string(data), 0644)
	}
	port, relay := runtimeFreePort(t), runtimeFreePort(t)
	fixtureFile(t, filepath.Join(c.Collection, ".env.collection.local"), fmt.Sprintf("PORT=%d\nRELAY_PORT=%d\nWEB_URL='http://127.0.0.1:%d'\nRELAY_URL='http://127.0.0.1:%d'\n", port, relay, port, relay), 0600)
	define := func(marker string) {
		fixtureFile(t, filepath.Join(app, ".harness/dekit.tasks.yaml"), fmt.Sprintf(`tasks:
 web/db:
  cmd: [sh, -c, 'echo DB_READY; exec sleep 600']
  ready: {log: DB_READY, timeout: 5s}
 web/migrate:
  type: job
  cmd: [sh, -c, 'echo MIGRATED']
  deps: [web/db]
 web/server:
  cmd: [sh, -c, 'echo %s; exec "$0" server.py', %q]
  deps: [web/migrate]
  autostart: true
  ready: {log: WEB_READY, timeout: 5s}
  x-wtc: {url_env: WEB_URL} # taba:allow-wtc: the only task metadata key; x-taba is planned
 web/tunnel:
  cmd: [%q, relay.py]
  deps: [web/server]
  autostart: true
  tags: [endpoint]
  ready: {log: ENDPOINT_READY, timeout: 5s}
  x-wtc: {url_env: RELAY_URL} # taba:allow-wtc: the only task metadata key; x-taba is planned
 web/crash:
  cmd: [sh, -c, 'echo CRASHED; exit 3']
  ready: {log: CRASH_READY} # never printed, so the worker is never spawned (#660)
 web/worker:
  cmd: [sh, -c, 'exec sleep 600']
  deps: [web/crash]
 web/gate:
  cmd: [sh, -c, 'sleep 2; echo GATE_READY; exec sleep 600']
  ready: {log: GATE_READY, timeout: 10s}
 web/late:
  cmd: [sh, -c, 'exec sleep 600']
  deps: [web/gate]
`, marker, python, python), 0644)
	}
	define("VERSION_ONE")

	// up: the service waits for its job, which waits for the database.
	if _, err := c.RuntimeAction("up", "", 15*time.Second); err != nil {
		t.Fatalf("%v\n%s", err, runtimeTaskLogs(c, "widget/web/db", "widget/web/migrate", "widget/web/server", "widget/web/tunnel"))
	}
	if runtimeGet(t, port) == "" || runtimeGet(t, relay) == "" {
		t.Fatal("service or tunnel does not answer")
	}
	for path, want := range map[string]string{"widget/web/server": "ready", "widget/web/tunnel": "ready", "widget/web/migrate": "done"} {
		if item := runtime011State(c, path); item.State != want || item.Diagnosis != nil {
			t.Fatalf("%s: %+v, want %s", path, item, want)
		}
	}
	// 0.11 dependency lifetime: the job is done, so nothing needs the
	// database any more. Stopped is not a failure.
	runtime011Poll(t, 10*time.Second, "the job's dependency stopping", func() bool {
		item := runtime011State(c, "widget/web/db")
		return item.State == "idle" && item.Diagnosis == nil
	})

	// blocked and failed: the worker needs a task that exits; up says so at
	// once instead of waiting out its timeout. The crash's ready check never
	// passes, so the worker is never spawned. Without one, the crash counts
	// as ready the moment it starts: dekit spawns the worker and stops it
	// again when the crash exits, and a stop that races the spawn waits out
	// dekit's 10s stop timeout (#660).
	start := time.Now()
	_, err = c.RuntimeAction("up", "widget/web/worker", 20*time.Second)
	// up names the root cause: the exited dependency, or the blocked
	// worker whose reason names it.
	if err == nil || !strings.Contains(err.Error(), "widget/web/crash") {
		t.Fatalf("blocked worker not reported: %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("up waited out its timeout for a blocked task")
	}
	if item := runtime011State(c, "widget/web/worker"); item.State != "blocked" || item.Diagnosis == nil || item.Diagnosis.Cause != DiagnosisBlocked {
		t.Fatalf("worker: %+v", item)
	}
	if item := runtime011State(c, "widget/web/crash"); item.State != "exited" || item.ExitCode == nil || *item.ExitCode != 3 || item.Diagnosis == nil || item.Diagnosis.Cause != DiagnosisFailed {
		t.Fatalf("crash: %+v", item)
	}

	// waiting: the late task waits for a slow dependency, then gets ready.
	if _, err := c.RuntimeAction("up", "widget/web/late", 0); err != nil {
		t.Fatal(err)
	}
	if item := runtime011State(c, "widget/web/late"); item.State != "waiting" || item.Diagnosis != nil {
		t.Fatalf("late: %+v", item)
	}
	runtime011Poll(t, 10*time.Second, "the waiting task getting ready", func() bool {
		return runtime011State(c, "widget/web/late").State == "ready"
	})

	// A changed definition applies by native reload, without a new runner.
	pid := runtime011RunnerPID(t, c)
	define("VERSION_TWO")
	if _, err := c.RuntimeAction("up", "", 15*time.Second); err != nil {
		t.Fatalf("%v\n%s", err, runtimeTaskLogs(c, "widget/web/server"))
	}
	if after := runtime011RunnerPID(t, c); after != pid {
		t.Fatalf("runner replaced (%d -> %d) instead of reloading", pid, after)
	}
	runtime011Poll(t, 10*time.Second, "the changed service definition", func() bool {
		log, err := c.RuntimeLogPath("widget/web/server")
		data, _ := os.ReadFile(log)
		return err == nil && strings.Contains(string(data), "VERSION_TWO")
	})

	// The service, not its group: the group holds the deliberately failing
	// task. dekit restarts the tunnel with the service it depends on.
	if _, err := c.RuntimeAction("restart", "widget/web/server", 15*time.Second); err != nil {
		t.Fatalf("%v\n%s", err, runtimeTaskLogs(c, "widget/web/server", "widget/web/tunnel"))
	}
	if runtimeGet(t, port) == "" || runtimeGet(t, relay) == "" {
		t.Fatal("service or tunnel does not answer after restart")
	}

	if _, err := c.RuntimeAction("down", "", 0); err != nil {
		t.Fatal(err)
	}
	runtimePortClosed(t, port)
	runtimePortClosed(t, relay)

	// Retire stops a live 0.11 runner and everything it runs.
	if _, err := c.RuntimeAction("up", "", 15*time.Second); err != nil {
		t.Fatalf("%v\n%s", err, runtimeTaskLogs(c, "widget/web/server", "widget/web/tunnel"))
	}
	m, err := c.runtimeManifest()
	if err != nil || m == nil {
		t.Fatal(m, err)
	}
	if err := c.RetireRuntime(); err != nil {
		t.Fatal(err)
	}
	retired = true
	runtimePortClosed(t, port)
	runtimePortClosed(t, relay)
	if state, err := runtimeRunnerState(m); err != nil || state != "absent" {
		t.Fatalf("runner after retire: %q %v", state, err)
	}
}

// A real dekit 0.10 runner keeps running after the pin moves to 0.11. Taba
// refuses the change at once, naming both ways to move the runner, and each
// way works: dekit runner upgrade with the pinned binary keeps the task
// running; down then up starts a 0.11 runner. docs/development.md says how
// to run it.
func TestDekit010RunnerUnder011PinReal(t *testing.T) {
	pinned, previous := runtime011Binaries(t, true)
	for _, move := range []string{"runner upgrade", "down and up"} {
		t.Run(move, func(t *testing.T) {
			c := runtimeFixture(t)
			t.Cleanup(func() { _ = c.RetireRuntime() })
			fragment := filepath.Join(c.Collection, "widget/.harness/dekit.tasks.yaml")
			fixtureFile(t, fragment, `tasks:
 web/server:
  cmd: [sh, -c, 'echo SERVER_READY; exec sleep 600']
  autostart: true
  ready: {log: SERVER_READY, timeout: 5s}
`, 0644)
			c.Config.Runtime.Binary = previous
			if _, err := c.RuntimeAction("up", "", 10*time.Second); err != nil {
				t.Fatal(err)
			}
			pid := runtime011RunnerPID(t, c)

			c.Config.Runtime.Binary = pinned
			start := time.Now()
			_, err := c.RuntimeAction("up", "", 20*time.Second)
			if err == nil || !strings.Contains(err.Error(), "svc dekit -- runner upgrade --binary "+runtimeShellWord(pinned)) || !strings.Contains(err.Error(), "svc down") {
				t.Fatalf("no clear next action: %v", err)
			}
			if time.Since(start) > 10*time.Second {
				t.Fatal("refusal waited into a timeout")
			}

			if move == "runner upgrade" {
				run, err := c.DekitCommand([]string{"runner", "upgrade", "--binary", pinned})
				if err != nil {
					t.Fatal(err)
				}
				if out, err := run.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			} else {
				c.Config.Runtime.Binary = previous
				if _, err := c.RuntimeAction("down", "", 0); err != nil {
					t.Fatal(err)
				}
				c.Config.Runtime.Binary = pinned
			}
			if _, err := c.RuntimeAction("up", "", 10*time.Second); err != nil {
				t.Fatalf("after %s: %v", move, err)
			}
			m, _ := c.runtimeManifest()
			data, err := runtimeCommand(m, false, "runner", "status")
			if err != nil || !strings.Contains(string(data), `"version":"0.11.`) {
				t.Fatalf("runner after %s: %s %v", move, data, err)
			}
			if after := runtime011RunnerPID(t, c); (after == pid) != (move == "runner upgrade") {
				t.Fatalf("%s: runner pid %d -> %d", move, pid, after)
			}
			if item := runtime011State(c, "widget/web/server"); item.State != "ready" {
				t.Fatalf("server after %s: %+v", move, item)
			}
		})
	}
}
