package taba

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// Each observed problem carries a structured cause, the scope it lives in,
// its full evidence and the narrowest recommended step. Transient states
// carry none: they must not produce repair actions.
func TestRuntimeDiagnosisCauses477(t *testing.T) {
	one, zero := 1, 0
	long := strings.Repeat("synthetic upstream refused the connection after a long explanation ", 4)
	for _, tc := range []struct {
		name               string
		item               RuntimeItem
		cause, scope, next string
		target             string
	}{
		{"runner starting", RuntimeItem{Collection: "sample", Path: "widget/web/server", State: "checking", runnerStarting: true}, DiagnosisRunnerStarting, DiagnosisScopeRunner, DiagnosisNextInspect, "sample"},
		{"runner unavailable", RuntimeItem{Collection: "sample", Path: "widget/web/server", State: "unknown", Error: long}, DiagnosisRunnerUnavailable, DiagnosisScopeRunner, DiagnosisNextInspect, "sample"},
		{"refused configuration", RuntimeItem{Collection: "sample", Dir: "widget", Path: "widget/@declarations", Kind: "configuration", State: "unknown", Error: "unsupported desired tunnel access"}, DiagnosisDeclaration, DiagnosisScopeConfiguration, DiagnosisNextEdit, "widget"},
		{"expired login", RuntimeItem{Path: "widget/web/tunnel", Kind: "endpoint", Provider: "tailscale", State: "ready", Login: "synthetic key expired; run the provider login"}, DiagnosisLogin, DiagnosisScopeProvider, DiagnosisNextLogin, "tailscale"},
		{"no answer", RuntimeItem{Path: "widget/web/server", State: "ready", Answering: "no", AnswerDetail: "HTTP 502"}, DiagnosisNoAnswer, DiagnosisScopeTask, DiagnosisNextInspect, "widget/web/server"},
		{"failed tunnel task", RuntimeItem{Path: "widget/web/tunnel", Kind: "endpoint", State: "failed", Reason: long}, DiagnosisFailed, DiagnosisScopeTask, DiagnosisNextInvestigate, "widget/web/tunnel"},
		{"exit code", RuntimeItem{Path: "widget/web/server", State: "exited", ExitCode: &one}, DiagnosisFailed, DiagnosisScopeTask, DiagnosisNextInvestigate, "widget/web/server"},
		{"missing intended tunnel", RuntimeItem{Path: "widget/web/tunnel", Kind: "endpoint", State: "idle", Lifecycle: "tunnel intended on but not running"}, DiagnosisTunnelLifecycle, DiagnosisScopeTask, DiagnosisNextInvestigate, "widget/web/tunnel"},
		// An operation awaiting reconciliation is inspected, never repeated.
		{"awaiting reconciliation", RuntimeItem{Path: "widget/web/tunnel", Kind: "endpoint", State: "pending", Lifecycle: "needs reconciliation"}, DiagnosisTunnelLifecycle, DiagnosisScopeTask, DiagnosisNextInspect, "widget/web/tunnel"},
		{"missing task", RuntimeItem{Path: "widget/web/server", State: "missing"}, DiagnosisTaskMissing, DiagnosisScopeTask, DiagnosisNextInspect, "widget/web/server"},
	} {
		d := runtimeDiagnosis(tc.item)
		if d == nil || d.Cause != tc.cause || d.Scope != tc.scope || d.Next != tc.next || d.Target != tc.target {
			t.Errorf("%s: %+v", tc.name, d)
			continue
		}
		for _, evidence := range []string{tc.item.Reason, tc.item.Error, tc.item.AnswerDetail, tc.item.Login, tc.item.Lifecycle} {
			if !strings.Contains(d.Detail, strings.TrimSpace(evidence)) {
				t.Errorf("%s: evidence %q lost from %q", tc.name, evidence, d.Detail)
			}
		}
	}
	for _, item := range []RuntimeItem{
		{Path: "widget/web/server", State: "starting"},
		{Path: "widget/web/server", State: "checking"},
		{Path: "widget/web/server", State: "ready", Answering: "yes"},
		{Path: "widget/web/server", State: "exited", ExitCode: &zero},
		{Path: "widget/web/server", State: "idle"},
		{Path: "widget/web/tunnel", Kind: "endpoint", State: "disabled", Lifecycle: "disabled"},
		// A closed tunnel's login waits until it is opened.
		{Path: "widget/web/tunnel", Kind: "endpoint", State: "idle", Login: "synthetic login"},
	} {
		if d := runtimeDiagnosis(item); d != nil {
			t.Errorf("transient or healthy %s %s diagnosed: %+v", item.Path, item.State, d)
		}
	}
}

// Runner startup is recorded where the runner was read, and survives into
// JSON for consumers that never see the in-process flag.
func TestRuntimeRunnerStartingDiagnosisInJSON477(t *testing.T) {
	items := RuntimeDiagnose(runtimeTaskDiagnostics([]RuntimeItem{
		{Collection: "sample", Path: "widget/web/server", State: "starting", runnerStarting: true},
		{Collection: "sample", Path: "widget/api/server", State: "starting", runnerStarting: true},
	}))
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []RuntimeItem
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, item := range decoded {
		d := item.Diagnosis
		if item.State != "checking" || d == nil || d.Cause != DiagnosisRunnerStarting || d.Scope != DiagnosisScopeRunner || d.Next != DiagnosisNextInspect || !strings.Contains(d.Detail, "task state is unavailable") {
			t.Fatalf("runner startup not structured: %s", data)
		}
	}
	// A diagnosis read back from JSON is kept as it is.
	if again := RuntimeDiagnose(decoded); again[0].Diagnosis.Cause != DiagnosisRunnerStarting {
		t.Fatal("recorded diagnosis replaced")
	}
}

// A named tunnel's recorded exposure follows its declared access instead of
// always reporting unknown.
func TestRecordedTunnelExposureFollowsDeclaredAccess477(t *testing.T) {
	for _, tc := range []struct {
		entry           tunnelPolicyEntry
		exposure, basis string
	}{
		{tunnelPolicyEntry{Provider: "ngrok", Mode: "domain", Access: "public", Options: tunnelProviderOptions{Domain: "web.example.test"}}, ExposurePublic, ExposureDeclared},
		{tunnelPolicyEntry{Provider: "devtunnel", Mode: "temporary", Access: "account"}, ExposureAccount, ExposureDeclared},
		{tunnelPolicyEntry{Provider: "tailscale", Mode: "serve", Access: "tailnet", Inputs: tunnelInputRefs{Socket: "/synthetic/tailscaled.sock", NodeID: "synthetic-node", DNSName: "node.synthetic.ts.net"}}, ExposureTailnet, ExposureDeclared},
		{tunnelPolicyEntry{Provider: "cloudflare", Mode: "named", Access: "protected", Options: tunnelProviderOptions{Hostname: "web.example.test", ZoneID: "synthetic-zone"}}, ExposureProtected, ExposureDeclared},
		{tunnelPolicyEntry{Provider: "ngrok", Mode: "domain", Access: "unknown", Options: tunnelProviderOptions{Domain: "web.example.test"}}, ExposureUnknown, ""},
	} {
		t.Run(tc.entry.Provider+"/"+tc.entry.Access, func(t *testing.T) {
			c := runtimeFixture(t)
			if err := c.SetTunnelPolicy("widget", "web", "preview", tc.entry, false); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, item := range c.recordedTunnelItems(c.runtimeDeclarations()) {
				if item.ManagedTunnel && item.TunnelName == "preview" {
					found = true
					if item.Exposure != tc.exposure || item.ExposureBasis != tc.basis {
						t.Fatalf("exposure %q basis %q, want %q %q", item.Exposure, item.ExposureBasis, tc.exposure, tc.basis)
					}
				}
			}
			if !found {
				t.Fatal("named tunnel not listed")
			}
		})
	}
}

// Refused configuration names its owner: the repository whose declarations
// were refused, or the collection for its own settings, never a placeholder.
func TestRuntimeDeclarationErrorTargetsItsOwner477(t *testing.T) {
	c := runtimeFixture(t)
	collection := filepath.Base(c.Collection)
	for dir, want := range map[string]string{"widget": "widget", "": collection} {
		item := c.runtimeDeclarationError(dir, errors.New("synthetic refusal"))
		d := RuntimeDiagnose([]RuntimeItem{item})[0].Diagnosis
		if d == nil || d.Cause != DiagnosisDeclaration || d.Next != DiagnosisNextEdit || d.Target != want || d.Detail != "synthetic refusal" {
			t.Errorf("dir %q: %+v, want target %q", dir, d, want)
		}
		// An error without text is reported without a diagnosis.
		if item := c.runtimeDeclarationError(dir, errors.New("")); item.Kind != "configuration" || item.Diagnosis != nil {
			t.Errorf("dir %q: empty error: %+v", dir, item)
		}
	}
}

// The status reads attach diagnoses: the collection's own read and the
// workspace sweep both carry the runner's failed task with its cause.
func TestRuntimeStatusReadsAttachDiagnoses477(t *testing.T) {
	c := runtimeFixture(t)
	fixtureFile(t, c.Config.Runtime.Binary, `#!/bin/sh
if [ "$1" = --version ]; then echo 'dekit 0.10.0'; exit; fi
shift 3
case "$*" in
 'runner status') echo '{"status":"running"}' ;;
 'ls') echo '{"tasks":[{"path":"existing/web/main","state":"failed","exit_code":17,"reason":"synthetic exit"}]}' ;;
 *) exit 99 ;;
esac
`, 0755)
	task := runtimeTask{RuntimeItem: RuntimeItem{Collection: filepath.Base(c.Collection), Dir: "existing", Repo: "existing", Path: "existing/web/main", Group: "existing/web", Kind: "service"}}
	task.Log = filepath.Join(c.runtimeRoot(), "logs", "existing", "web", "main.log")
	data, err := json.Marshal(runtimeManifest{Schema: 1, Root: c.runtimeRoot(), Binary: c.Config.Runtime.Binary, Tasks: []runtimeTask{task}})
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(c.runtimeRoot(), "manifest.json"), string(data), 0600)
	check := func(source string, items []RuntimeItem) {
		t.Helper()
		for _, item := range items {
			if item.Path == "existing/web/main" {
				if d := item.Diagnosis; d == nil || d.Cause != DiagnosisFailed || d.Next != DiagnosisNextInvestigate || d.Target != item.Path || !strings.Contains(d.Detail, "synthetic exit") {
					t.Fatalf("%s: failed task not diagnosed: %+v", source, item)
				}
				return
			}
		}
		t.Fatalf("%s: failed task missing: %+v", source, items)
	}
	check("collection read", c.RuntimeStatus())
	var snapshot StatusSnapshot
	c.statusRuntime(&snapshot, true)
	check("workspace sweep", snapshot.Runtime)
}

// A live hosting session serves its recorded definition: narrowing the
// policy does not hide that the running tunnel still reaches further.
func TestRecordedLiveTunnelKeepsWiderExposure477(t *testing.T) {
	c := runtimeFixture(t)
	served := testTunnelDefinition()
	served.Owner = c.tunnelOwner()
	narrowed := served.Entry.Policy
	narrowed.Access = "protected"
	if err := c.SetTunnelPolicy("widget", "web", "preview", narrowed, false); err != nil {
		t.Fatal(err)
	}
	digest, err := served.digest()
	if err != nil {
		t.Fatal(err)
	}
	exposure := func() string {
		t.Helper()
		for _, item := range c.recordedTunnelItems(c.runtimeDeclarations()) {
			if item.ManagedTunnel && item.TunnelName == "preview" {
				return item.Exposure + "/" + item.ExposureBasis
			}
		}
		t.Fatal("named tunnel not listed")
		return ""
	}
	write := func(active *tunnelAddress) {
		t.Helper()
		state := tunnelState{Schema: 1, Owner: served.Owner, Entries: []tunnelEntryState{{Key: served.Entry.Key, Provider: "cloudflare", Mode: "named", Definition: digest, Registered: true, Active: active,
			Operation: &tunnelOperation{ID: "start", Action: "start", Definition: digest, Lifecycle: &tunnelLifecycleOperation{Definition: served, Stages: []string{"start", "event-started", "publish"}}}}}}
		state.Entries[0].Operation.Lifecycle.Before, _ = tunnelSnapshotForEvent(nil)
		data, err := encodeTunnelState(state, served.Owner)
		if err != nil {
			t.Fatal(err)
		}
		fixtureFile(t, c.tunnelJournalPath(), string(data), 0600)
	}
	address, err := parseTunnelAddress("https://web.example.test")
	if err != nil {
		t.Fatal(err)
	}
	write(&address)
	// Its basis is the recorded definition, not the narrower declaration.
	if got := exposure(); got != ExposurePublic+"/"+ExposureRecorded {
		t.Fatalf("live public session shown as %q", got)
	}
	// Without a hosting session only the declared access applies.
	write(nil)
	if got := exposure(); got != ExposureProtected+"/"+ExposureDeclared {
		t.Fatalf("closed tunnel shown as %q", got)
	}
}
