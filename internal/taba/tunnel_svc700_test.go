package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNamedTunnelSharedProjectOptionsWarn(t *testing.T) {
	tailscale := tunnelPolicyEntry{Provider: "tailscale", Mode: "serve", Access: "tailnet", Options: tunnelProviderOptions{ListenerPort: 8673}}
	devtunnel := tunnelPolicyEntry{Provider: "devtunnel", Mode: "persistent", Access: "account", Options: tunnelProviderOptions{Registration: "shared-name"}}
	for _, tc := range []struct {
		name, scope, target string
		policy              tunnelPolicyEntry
		want                string
	}{
		{"project listener with port_env", "project", "http://127.0.0.1:$WIDGET_PORT", tailscale, "options.listener_port = 8673"},
		{"project listener with url_env", "project", "$WIDGET_URL", tailscale, "options.listener_port = 8673"},
		{"project listener with literal url", "project", "http://127.0.0.1:3000", tailscale, ""},
		{"collection listener", "collection", "http://127.0.0.1:$WIDGET_PORT", tailscale, ""},
		{"project registration", "project", "http://127.0.0.1:3000", devtunnel, "options.registration"},
		{"collection registration", "collection", "http://127.0.0.1:3000", devtunnel, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := NamedTunnelDiagnostic{Target: tc.target, Policy: "the project tunnel policy", State: NamedTunnelStateOK}
			namedTunnelSharedOptions(&d, tunnelEffectiveEntry{Scope: tc.scope, Policy: tc.policy})
			if tc.want == "" {
				if len(d.Problems) != 0 || d.State != NamedTunnelStateOK {
					t.Fatalf("unexpected warning: %+v", d)
				}
				return
			}
			if d.State != NamedTunnelStateProblem || len(d.Problems) != 1 || !strings.Contains(d.Problems[0].Problem, tc.want) || !strings.Contains(d.Problems[0].Fix, "derives its own") {
				t.Fatalf("want %q: %+v", tc.want, d)
			}
		})
	}
}

func TestTunnelStartStartsOnlyItsTargetTask(t *testing.T) {
	c := namedTargetFixture(t, "{url: 'http://127.0.0.1:3000'}", "")
	fixtureFile(t, filepath.Join(c.Collection, "widget/.harness/dekit.tasks.yaml"), `tasks:
 web/server:
  cmd: [echo, synthetic]
  x-wtc: {url: 'http://127.0.0.1:3000'} # taba:allow-wtc: task metadata key
 web/devtunnel:
  cmd: [echo, synthetic]
  autostart: false
`, 0644)
	if _, err := c.renderRuntime(); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(c.runtimeRoot(), "fake-tasks.json"), `{"tasks":[{"path":"widget/web/server","state":"ready"}]}`, 0600)
	if _, err := namedTargetStart(t, c); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(c.runtimeRoot(), "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(calls), "widget/web/server") || strings.Contains(string(calls), "devtunnel") || strings.Contains(string(calls), "widget/web/**") {
		t.Fatalf("tunnel start did not start only its target task:\n%s", calls)
	}
}

func TestTunnelRefusesTaskPathAndNamesService(t *testing.T) {
	c := namedTargetFixture(t, "{url: 'http://127.0.0.1:3000'}", "")
	for _, action := range []string{"start", "stop", "register"} {
		_, err := c.Tunnel(TunnelOptions{Service: "widget/web/server", Name: "preview", Action: action})
		if err == nil || !strings.Contains(err.Error(), "widget/web/server is a task of service widget/web; name the service instead") {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if err := runtimeServiceTaskPath("widget/web"); err != nil {
		t.Fatal(err)
	}
}

func TestTunnelActionOutputKeepsRunnerState(t *testing.T) {
	c := namedTargetFixture(t, "{url: 'http://127.0.0.1:3000'}", "")
	if _, err := c.renderRuntime(); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(c.runtimeRoot(), "fake-tasks.json"), `{"tasks":[{"path":"widget/web/server","state":"ready"}]}`, 0600)
	fixtureFile(t, filepath.Join(c.runtimeRoot(), "running"), "", 0600)
	definition := filepath.Join(t.TempDir(), "preview.toml")
	fixtureFile(t, definition, `schema = 1
[tunnels.widget.web.preview]
provider = "tailscale"
mode = "serve"
access = "tailnet"
[tunnels.widget.web.preview.options]
listener_port = 8443
`, 0600)
	result, err := c.Tunnel(TunnelOptions{Service: "widget/web", Name: "preview", Action: "configure", DefinitionFile: definition})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range result.Items {
		if item.Path == "widget/web/server" {
			if item.State != "ready" {
				t.Fatalf("configure output shows %q for a ready service", item.State)
			}
			return
		}
	}
	t.Fatalf("configure output has no service row: %+v", result.Items)
}

func TestTunnelCollectionStopIsShownAsStoppedHere(t *testing.T) {
	key := tunnelKey{"widget", "web", "tailnet"}
	project := tunnelPolicy{Source: "/synthetic/project/.config/tunnels.toml", Entries: map[tunnelKey]tunnelPolicyEntry{key: {Provider: "tailscale", Mode: "serve", Access: "tailnet", StartWithService: true}}}
	for _, tc := range []struct {
		name            string
		start           bool
		projectStarts   map[tunnelKey]bool
		collectionOff   bool
		wantStoppedHere bool
	}{
		{"collection stop of a start-with-service default", true, nil, true, true},
		{"collection stop of a project start selection", false, map[tunnelKey]bool{key: true}, true, true},
		{"collection stop of an entry that never starts", false, nil, true, false},
		{"project start-off", true, map[tunnelKey]bool{key: false}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := project
			p.Entries = map[tunnelKey]tunnelPolicyEntry{key: {Provider: "tailscale", Mode: "serve", Access: "tailnet", StartWithService: tc.start}}
			p.Starts = tc.projectStarts
			collection := tunnelPolicy{Source: "/synthetic/collection/.config/tunnels.toml"}
			if tc.collectionOff {
				collection.Starts = map[tunnelKey]bool{key: false}
			}
			entries, err := effectiveTunnelPolicy(p, collection, map[string]bool{"widget/web": true})
			if err != nil || len(entries) != 1 {
				t.Fatal(entries, err)
			}
			if entries[0].StoppedHere != tc.wantStoppedHere {
				t.Fatalf("StoppedHere = %v", entries[0].StoppedHere)
			}
		})
	}
	text := RuntimeText([]RuntimeItem{{Collection: "c", Group: "widget/web", Path: "widget/web/tunnel-tailnet", Kind: "endpoint", State: "idle", TunnelStoppedHere: true}})
	if !strings.Contains(text, "start-off (stopped here)") {
		t.Fatal(text)
	}
}
