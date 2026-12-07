package taba

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// endedHostFixture leaves a collection-scoped cloudflare quick entry the way
// an interrupted start does (#670): the start step needs reconciliation under
// a start-host intent, and the only receipt is the session host task. The
// runner and its task list are the fake dekit's files. Nothing reaches the
// network: the start case may run a local stub provider that exits at once,
// and one disposal case starts a local sleep as a live "provider child".
type endedHostFixture struct {
	c       *Context
	p       *tunnelProviderRuntime
	key     tunnelKey
	receipt tunnelResourceRef
	opID    string
}

func newEndedHostFixture(t *testing.T) endedHostFixture {
	t.Helper()
	c := runtimeFixture(t)
	fixtureFile(t, filepath.Join(c.Collection, "widget/.harness/dekit.tasks.yaml"), "tasks:\n web/server:\n  cmd: [echo, synthetic]\n  x-wtc: {url: 'http://127.0.0.1:3000'}\n", 0644) // taba:allow-wtc: the only task metadata key; x-taba is planned
	executable := filepath.Join(t.TempDir(), "inert-provider")
	fixtureFile(t, executable, "#!/bin/sh\nexit 93\n", 0755)
	entry := tunnelPolicyEntry{Provider: "cloudflare", Mode: "quick", Access: "public", Inputs: tunnelInputRefs{Executable: executable}}
	if err := c.SetTunnelPolicy("widget", "web", "quick", entry, false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.renderRuntime(); err != nil {
		t.Fatal(err)
	}
	plan, _, err := c.runtimePlanWithTunnels(c.Config.Runtime.Binary, false)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := c.effectiveTunnels(plan)
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.tunnelDefinitionFor(entries[0], plan)
	if err != nil {
		t.Fatal(err)
	}
	consent, err := newTunnelConsent(d, true, tunnelAccessEvidence{})
	if err != nil {
		t.Fatal(err)
	}
	f := endedHostFixture{c: c, p: &tunnelProviderRuntime{c: c}, key: entries[0].Key, opID: "synthetic-start"}
	l := c.managedTunnelLifecycle(f.p)
	l.Effects.Provider = func(ctx context.Context, call tunnelEffectCall) (tunnelEffectResult, error) {
		if call.Stage != "start" {
			return tunnelEffectResult{}, fmt.Errorf("unexpected synthetic stage %s", call.Stage)
		}
		_, task, err := f.p.hostTask(call)
		if err != nil {
			return tunnelEffectResult{}, err
		}
		f.receipt = f.p.hostReceipt(call, task)
		if err = f.p.intent(ctx, call, "start-host", f.receipt.Scope, f.receipt.ID, f.receipt); err != nil {
			return tunnelEffectResult{}, err
		}
		if err = f.p.checkpoint(ctx, call, []tunnelResourceRef{f.receipt}, nil, true); err != nil {
			return tunnelEffectResult{}, err
		}
		return tunnelEffectResult{}, fmt.Errorf("owned host launch unconfirmed; reconcile operation")
	}
	err = l.Execute(context.Background(), tunnelLifecycleRequest{ID: f.opID, Action: "start", Definition: d, Consent: consent})
	if !errors.Is(err, errTunnelReconcile) {
		t.Fatal("synthetic interrupted start did not leave a pending effect", err)
	}
	e := f.entry(t)
	if !lifecycleHostOnlyStart(e) || e.Operation.Steps[len(e.Operation.Steps)-1].Status != "needs-reconcile" {
		t.Fatalf("fixture differs from the reported journal: %+v", e)
	}
	return f
}

func (f endedHostFixture) entry(t *testing.T) tunnelEntryState {
	t.Helper()
	s, err := f.c.readTunnelJournal()
	if err != nil {
		t.Fatal(err)
	}
	e := lifecycleEntry(&s, f.key)
	if e == nil {
		t.Fatal("tunnel entry missing")
	}
	return *e
}

// runner sets the fake runner and the host task's state; "" means no runner.
func (f endedHostFixture) runner(t *testing.T, taskState string) {
	t.Helper()
	running := filepath.Join(f.c.runtimeRoot(), "running")
	if taskState == "" {
		_ = os.Remove(running)
		return
	}
	fixtureFile(t, running, "", 0600)
	fixtureFile(t, filepath.Join(f.c.runtimeRoot(), "fake-tasks.json"), `{"tasks":[{"path":"`+f.receipt.ID+`","state":"`+taskState+`"}]}`, 0600)
}

// observe writes the host's process record for this operation.
func (f endedHostFixture) observe(t *testing.T, r tunnelHostReady) {
	t.Helper()
	data, _ := json.Marshal(r)
	fixtureFile(t, filepath.Join(f.c.tunnelHostDir(f.key), "ready.json"), string(data), 0600)
}

func (f endedHostFixture) observation(t *testing.T, child *tunnelProcessIdentity) tunnelHostReady {
	t.Helper()
	parent, err := currentTunnelProcess()
	if err != nil {
		t.Fatal(err)
	}
	parent.Start = "synthetic-ended-host"
	r := tunnelHostReady{Schema: 1, Owner: f.c.tunnelOwner(), OperationID: f.opID, Definition: f.entry(t).Definition, State: "failed", Parent: parent, ChildPhase: "not-launched"}
	if child != nil {
		r.ChildPhase, r.Children = "owned", []tunnelProcessIdentity{*child}
	}
	return r
}

func (f endedHostFixture) requireSettled(t *testing.T) {
	t.Helper()
	e := f.entry(t)
	if e.Active != nil || len(e.Resources) != 0 || e.needsCleanup() || !lifecycleComplete(e.Operation) || !e.Operation.Lifecycle.Cancelled || e.Operation.Lifecycle.ProviderIntent != nil {
		t.Fatalf("dead session host was not settled: %+v", e)
	}
	if err := tunnelSupervisorBuildBlocker(e); err != nil {
		t.Fatal("settled entry still blocks a supervisor build", err)
	}
}

func (f endedHostFixture) requireRetained(t *testing.T) {
	t.Helper()
	e := f.entry(t)
	if !lifecycleHostOnlyStart(e) || len(e.Resources) != 1 || e.Resources[0] != f.receipt {
		t.Fatalf("possibly live host receipt was discarded: %+v", e)
	}
}

func TestTunnelEndedSessionHostSettlesWithoutReplay(t *testing.T) {
	for _, action := range []string{"reconcile", "stop", "disable", "start"} {
		t.Run(action, func(t *testing.T) {
			f := newEndedHostFixture(t)
			f.runner(t, "idle")
			var err error
			switch action {
			case "disable":
				_, err = f.c.Tunnel(TunnelOptions{Service: "web", Name: "quick", Action: "disable"})
			case "start":
				// A new start settles the dead one first and never adopts it.
				// The inert provider then refuses before any host is admitted.
				_ = f.c.runManagedTunnel(context.Background(), TunnelOptions{Service: "web", Name: "quick", Public: true}, "start", f.p)
				e := f.entry(t)
				for _, r := range e.Resources {
					if r == f.receipt {
						t.Fatal("dead host receipt survived a new start", e)
					}
				}
				return
			default:
				err = f.c.runManagedTunnel(context.Background(), TunnelOptions{Service: "web", Name: "quick"}, action, f.p)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.requireSettled(t)
			if _, err := os.Stat(filepath.Join(f.c.tunnelHostDir(f.key), "ready.json")); err == nil {
				t.Fatal("settle created a host record")
			}
			if action == "disable" {
				entries, err := f.c.effectiveTunnels(&runtimeManifest{})
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries {
					if e.Key == f.key && !e.Disabled {
						t.Fatal("disable did not record policy after settling", e)
					}
				}
			}
		})
	}
}

func TestTunnelEndedSessionHostRequiresProvenDisposal(t *testing.T) {
	childCmd := exec.Command("/bin/sleep", "30")
	if err := childCmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = childCmd.Process.Kill(); _ = childCmd.Wait() })
	liveChild, err := observeTunnelStartedChild(context.Background(), childCmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	goneChild := liveChild
	goneChild.Start = "synthetic-ended-child"

	cases := []struct {
		name, task string
		record     func(f endedHostFixture, t *testing.T)
		settles    bool
	}{
		{name: "exited-task-dead-parent", task: "exited", record: func(f endedHostFixture, t *testing.T) { f.observe(t, f.observation(t, nil)) }, settles: true},
		{name: "failed-task-dead-child", task: "failed", record: func(f endedHostFixture, t *testing.T) { f.observe(t, f.observation(t, &goneChild)) }, settles: true},
		{name: "runner-gone-record-disposed", task: "", record: func(f endedHostFixture, t *testing.T) { f.observe(t, f.observation(t, &goneChild)) }, settles: true},
		{name: "task-still-running", task: "running", record: func(endedHostFixture, *testing.T) {}},
		{name: "external-child-alive", task: "idle", record: func(f endedHostFixture, t *testing.T) { f.observe(t, f.observation(t, &liveChild)) }},
		{name: "child-launch-unknown", task: "idle", record: func(f endedHostFixture, t *testing.T) {
			r := f.observation(t, nil)
			r.ChildPhase = "launching"
			f.observe(t, r)
		}},
		{name: "runner-gone-no-record", task: "", record: func(endedHostFixture, *testing.T) {}},
		{name: "corrupt-record", task: "idle", record: func(f endedHostFixture, t *testing.T) {
			fixtureFile(t, filepath.Join(f.c.tunnelHostDir(f.key), "ready.json"), "{", 0600)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newEndedHostFixture(t)
			f.runner(t, tc.task)
			tc.record(f, t)
			err := f.c.runManagedTunnel(context.Background(), TunnelOptions{Service: "web", Name: "quick"}, "reconcile", f.p)
			if tc.settles {
				if err != nil {
					t.Fatal(err)
				}
				f.requireSettled(t)
				return
			}
			if err == nil {
				t.Fatal("uncertain host accepted as ended")
			}
			f.requireRetained(t)
		})
	}
}

func TestTunnelSupervisorReplacementNamesEntryAndCommand(t *testing.T) {
	f := newEndedHostFixture(t)
	err := tunnelSupervisorBuildBlocker(f.entry(t))
	if err == nil {
		t.Fatal("pending host receipt no longer blocks replacing its supervisor build")
	}
	for _, want := range []string{f.key.String(), "svc tunnel widget/web --name quick --action reconcile"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal %q lacks %q", err, want)
		}
	}
	active := f.entry(t)
	active.Operation = nil
	address, _ := parseTunnelAddress("https://synthetic.trycloudflare.com")
	active.Active = &address
	if err = tunnelSupervisorBuildBlocker(active); err == nil || !strings.Contains(err.Error(), "--name quick --stop") {
		t.Fatal("live host refusal lacks its stop command", err)
	}
}

func TestTunnelSupervisorReplacementAdvisesReconcileForUncertainOperation(t *testing.T) {
	f := newEndedHostFixture(t)
	e := f.entry(t)
	// Still uncertain, but not a host start: stop would refuse it first.
	e.Operation.Lifecycle.ProviderIntent = nil
	err := tunnelSupervisorBuildBlocker(e)
	if err == nil || !strings.Contains(err.Error(), "unfinished operation") || !strings.Contains(err.Error(), "--name quick --action reconcile") {
		t.Fatal("uncertain operation refusal does not advise reconcile", err)
	}
}

func TestTunnelEndedSessionHostGuards(t *testing.T) {
	extra := func(f endedHostFixture, ownership, lifetime string) tunnelResourceRef {
		r := tunnelResourceRef{Provider: "cloudflare", Kind: "synthetic-extra", Scope: f.c.tunnelOwner(), ID: "synthetic-" + lifetime, Ownership: ownership, Owner: f.c.tunnelOwner(), Fingerprint: tunnelDigest([]byte(lifetime)), Lifetime: lifetime}
		if ownership == "unverified" {
			r.Owner, r.Fingerprint = "", ""
		}
		return r
	}
	add := func(t *testing.T, f endedHostFixture, r tunnelResourceRef) {
		t.Helper()
		if err := f.c.tunnelRuntimeStore().Update(context.Background(), func(s *tunnelState) error {
			e := lifecycleEntry(s, f.key)
			e.Resources = append(e.Resources, r)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, ownership, lifetime string }{{"other-session-receipt", "owned", "session"}, {"unverified-receipt", "unverified", "registration"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newEndedHostFixture(t)
			add(t, f, extra(f, tc.ownership, tc.lifetime))
			f.runner(t, "idle")
			if lifecycleHostOnlyStart(f.entry(t)) {
				t.Fatal("start with another uncertain effect treated as host-only")
			}
			if err := f.c.runManagedTunnel(context.Background(), TunnelOptions{Service: "web", Name: "quick"}, "reconcile", f.p); err == nil {
				t.Fatal("start with another uncertain effect was settled")
			}
			if e := f.entry(t); len(e.Resources) != 2 || !lifecycleUncertain(e.Operation) {
				t.Fatalf("receipts or pending step discarded: %+v", e)
			}
		})
	}
	t.Run("runner-gone-foreign-record", func(t *testing.T) {
		f := newEndedHostFixture(t)
		f.runner(t, "")
		r := f.observation(t, nil)
		r.OperationID = "another-start"
		f.observe(t, r)
		if err := f.c.runManagedTunnel(context.Background(), TunnelOptions{Service: "web", Name: "quick"}, "reconcile", f.p); err == nil {
			t.Fatal("another operation's record proved this host gone")
		}
		f.requireRetained(t)
	})
	t.Run("registration-receipt-survives", func(t *testing.T) {
		f := newEndedHostFixture(t)
		registration := extra(f, "owned", "registration")
		add(t, f, registration)
		f.runner(t, "idle")
		if !lifecycleHostOnlyStart(f.entry(t)) {
			t.Fatal("registration receipt hid the ended host start")
		}
		if err := f.c.runManagedTunnel(context.Background(), TunnelOptions{Service: "web", Name: "quick"}, "stop", f.p); err != nil {
			t.Fatal(err)
		}
		e := f.entry(t)
		if len(e.Resources) != 1 || e.Resources[0] != registration || !lifecycleComplete(e.Operation) || e.Active != nil {
			t.Fatalf("settle did not keep exactly the registration receipt: %+v", e)
		}
		if err := tunnelSupervisorBuildBlocker(e); err != nil {
			t.Fatal("registration receipt blocks a supervisor build", err)
		}
	})
}

func TestTunnelHostTaskIdleExcludesRunnerStates(t *testing.T) {
	// Status copies the runner's own state onto every task once the runner is
	// gone; a runner that stops between reads must not count as an idle host.
	for _, state := range []string{"absent", "starting", "unknown", "running", "ready", "waiting", ""} {
		if tunnelHostTaskIdle(state) {
			t.Fatalf("%q accepted as a positive idle host observation", state)
		}
	}
	for _, state := range []string{"idle", "exited", "done", "failed", "missing", "blocked"} {
		if !tunnelHostTaskIdle(state) {
			t.Fatalf("listed task state %q not accepted as idle", state)
		}
	}
}
