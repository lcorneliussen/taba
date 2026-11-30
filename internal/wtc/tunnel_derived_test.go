package wtc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// One project default, the shape a project writes once for every collection:
// Tailscale Serve on the tailnet without a listener port, and a persistent
// devtunnel without a registration name.
const derivedTailnetDefinition = `schema = 1
[tunnels.widget.web.tailnet]
provider = "tailscale"
mode = "serve"
access = "tailnet"
start_with_service = true
[tunnels.widget.web.tailnet.inputs]
socket = %q
node_id = "synthetic-node"
dns_name = "node.synthetic.ts.net"
`

const derivedExternalDefinition = `schema = 1
[tunnels.widget.web.external]
provider = "devtunnel"
mode = "persistent"
access = "public"
start_with_service = false
[tunnels.widget.web.external.inputs]
management_file = "provider/manage.token"
cleanup_file = "provider/cleanup.token"
`

// Before #582 the omitted listener port was refused when the policy was read.
func TestTunnelProjectDefaultAcceptsOmittedListenerPort(t *testing.T) {
	policy, err := parseTunnelPolicy("/synthetic/project/.config/tunnels.toml", []byte(fmt.Sprintf(derivedTailnetDefinition, "/synthetic/tailscaled.sock")))
	if err != nil {
		t.Fatal("project default without listener_port refused:", err)
	}
	entry := policy.Entries[tunnelKey{"widget", "web", "tailnet"}]
	if entry.Options.ListenerPort != 0 {
		t.Fatal("policy invented a listener port", entry.Options.ListenerPort)
	}
	for _, port := range []int{-1, 65536} {
		entry.Options.ListenerPort = port
		if entry.validate() == nil {
			t.Fatal("out-of-range explicit listener port accepted", port)
		}
	}
}

func TestDerivedDevTunnelIDIsProviderValidAndDistinct(t *testing.T) {
	key := tunnelKey{"widget", "web", "external"}
	base := derivedDevTunnelID("synthetic", "alpha", "tunnel-owner-a", key)
	if !devTunnelID(base) || !strings.HasPrefix(base, "synthetic-alpha-web-") {
		t.Fatal("unexpected derived name", base)
	}
	if again := derivedDevTunnelID("synthetic", "alpha", "tunnel-owner-a", key); again != base {
		t.Fatal("derivation is not deterministic", base, again)
	}
	distinct := map[string]string{base: "base"}
	for label, id := range map[string]string{
		"collection":     derivedDevTunnelID("synthetic", "beta", "tunnel-owner-b", key),
		"same name":      derivedDevTunnelID("synthetic", "alpha", "tunnel-owner-b", key),
		"user":           derivedDevTunnelID("other", "alpha", "tunnel-owner-a", key),
		"entry name":     derivedDevTunnelID("synthetic", "alpha", "tunnel-owner-a", tunnelKey{"widget", "web", "second"}),
		"repository":     derivedDevTunnelID("synthetic", "alpha", "tunnel-owner-a", tunnelKey{"gadget", "web", "external"}),
		"sanitized user": derivedDevTunnelID("Synthetic", "alpha", "tunnel-owner-a", key),
	} {
		if prior, seen := distinct[id]; seen {
			t.Fatalf("%s collides with %s: %s", label, prior, id)
		}
		distinct[id] = label
	}
	for _, tc := range []struct{ user, collection, service string }{
		{"Synthetic.User", "Issue_582--Tunnel.Defaults", "Web"},
		{`DOMAIN\synthetic`, "alpha", "web"},
		{strings.Repeat("u", 80), strings.Repeat("c", 80), strings.Repeat("s", 80)},
		{"", "", "--"},
		{"ünïcode", "-alpha-", "web."},
	} {
		id := derivedDevTunnelID(tc.user, tc.collection, "tunnel-owner-a", tunnelKey{"widget", "web", "external"})
		if !devTunnelID(id) || strings.Contains(id, "--") {
			t.Fatalf("derived name %q from %q is not provider-valid", id, tc)
		}
	}
	if id := derivedDevTunnelID("Synthetic.User", "Issue_582", "tunnel-owner-a", key); !strings.HasPrefix(id, "synthetic-user-issue-582-web-") {
		t.Fatal("sanitized name lost its readable prefix", id)
	}
}

type derivedFixture struct {
	alpha, beta *Context
	daemon      *acceptanceDaemon
	socket      string
}

// Two collections of one workspace share one project default. Each gets its
// own collection port from the registry: synthetic WIDGET_PORT values.
func newDerivedFixture(t *testing.T) derivedFixture {
	t.Helper()
	for _, name := range []string{"WTC_CONFIG_ROOT", "TABA_CONFIG_ROOT", "WTC_PROJECT_ROOT", "TABA_PROJECT_ROOT"} {
		t.Setenv(name, "")
	}
	user, login, answer := tunnelLocalUser, runtimeLoginCheck, runtimeAnswerCheck
	t.Cleanup(func() { tunnelLocalUser, runtimeLoginCheck, runtimeAnswerCheck = user, login, answer })
	runtimeLoginCheck = func(string) string { return "" }
	runtimeAnswerCheck = func(string) (bool, string) { return true, "" }
	tunnelLocalUser = func() string { return "Synthetic.User" }
	owner := newWorkspaceFixture(t)
	socket, daemon := acceptanceSocket(t)
	source := filepath.Join(owner.Workspace, "source-widget")
	fixtureFile(t, filepath.Join(source, ".harness/dekit.tasks.yaml"), "tasks:\n web/server:\n  cmd: [echo, synthetic]\n  x-wtc: {port_env: WIDGET_PORT}\n", 0644)
	fixtureGit(t, "-C", source, "add", "-A")
	fixtureGit(t, "-C", source, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "synthetic app")
	f := derivedFixture{daemon: daemon, socket: socket}
	for _, slug := range []string{"alpha", "beta"} {
		made, err := owner.NewCollection(NewOptions{Slug: slug, Repos: []string{"widget"}})
		if err != nil {
			t.Fatal(err)
		}
		c, err := OpenCollection(made.Collection)
		if err != nil {
			t.Fatal(err)
		}
		acceptanceRunner(t, c)
		scope, err := c.ValidateControlRoot()
		if err != nil {
			t.Fatal(err)
		}
		for _, ref := range []string{"provider/manage.token", "provider/cleanup.token"} {
			fixtureFile(t, filepath.Join(scope.Root, ref), "synthetic-token", 0600)
		}
		if slug == "alpha" {
			f.alpha = c
		} else {
			f.beta = c
		}
	}
	// The issue's reproduction: configure the project default through the CLI
	// writer. Before #582 the tailnet entry was refused here.
	dir := t.TempDir()
	for name, body := range map[string]string{"tailnet": fmt.Sprintf(derivedTailnetDefinition, socket), "external": derivedExternalDefinition} {
		file := filepath.Join(dir, name+".toml")
		fixtureFile(t, file, body, 0600)
		if _, err := f.alpha.Tunnel(TunnelOptions{Service: "web", Name: name, Action: "configure", Project: true, DefinitionFile: file}); err != nil {
			t.Fatal("configure project default", name, err)
		}
	}
	return f
}

// derivedDefinition resolves the current desired definition, as an action would.
func derivedDefinition(t *testing.T, c *Context, name string) (tunnelDefinition, string) {
	t.Helper()
	plan, err := c.namedTunnelPlan()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := c.effectiveTunnels(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Key.Name == name {
			d, err := c.tunnelDefinitionFor(entry, plan)
			if err != nil {
				t.Fatal(name, err)
			}
			digest, err := d.digest()
			if err != nil {
				t.Fatal(name, err)
			}
			return d, digest
		}
	}
	t.Fatal("missing effective entry", name)
	return tunnelDefinition{}, ""
}

// derivedItem is the row status shows for a named tunnel.
func derivedItem(t *testing.T, c *Context, name string) RuntimeItem {
	t.Helper()
	for _, item := range c.RuntimeStatus() {
		if item.ManagedTunnel && item.TunnelName == name {
			return item
		}
	}
	t.Fatal("missing status row", name)
	return RuntimeItem{}
}

func derivedTargetPort(t *testing.T, d tunnelDefinition) int {
	t.Helper()
	u, err := url.Parse(d.Target)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func derivedServes(t *testing.T, daemon *acceptanceDaemon, port int) bool {
	t.Helper()
	config, _ := daemon.snapshot()
	var serve struct {
		TCP map[string]json.RawMessage `json:"TCP"`
	}
	if err := json.Unmarshal([]byte(config), &serve); err != nil {
		t.Fatal(err)
	}
	_, ok := serve.TCP[strconv.Itoa(port)]
	return ok
}

func TestTunnelProjectDefaultDerivesStableTailscalePortPerCollection(t *testing.T) {
	f := newDerivedFixture(t)
	ports := map[string]int{}
	for name, c := range map[string]*Context{"alpha": f.alpha, "beta": f.beta} {
		d, digest := derivedDefinition(t, c, "tailnet")
		port := derivedTargetPort(t, d)
		if d.Entry.Scope != "project" || d.Entry.Policy.Options.ListenerPort != port || !reflect.DeepEqual(d.Entry.Derived, []string{tunnelDerivedListenerPort}) {
			t.Fatalf("%s: listener port not derived from the collection port: %+v", name, d.Entry)
		}
		if _, err := c.Tunnel(TunnelOptions{Service: "web", Name: "tailnet", Public: true}); err != nil {
			t.Fatal(name, err)
		}
		e := acceptanceEntry(t, c, "tailnet")
		if e.Definition != digest || e.Operation.Lifecycle.Definition.Entry.Policy.Options.ListenerPort != port {
			t.Fatal(name, "recorded definition is not the derived one")
		}
		if !derivedServes(t, f.daemon, port) {
			t.Fatal(name, "daemon does not serve the derived port", port)
		}
		// A restart resolves the same definition again: nothing to approve.
		if _, again := derivedDefinition(t, c, "tailnet"); again != digest {
			t.Fatal(name, "derived definition is not stable")
		}
		item := derivedItem(t, c, "tailnet")
		if item.TunnelListenerPort != port || !reflect.DeepEqual(item.TunnelDerived, []string{tunnelDerivedListenerPort}) || item.Lifecycle != "" {
			t.Fatalf("%s: status row %+v", name, item)
		}
		if text := RuntimeText([]RuntimeItem{item}); !strings.Contains(text, fmt.Sprintf("port %d (derived)", port)) {
			t.Fatal(name, "text status lacks derived port:", text)
		}
		ports[name] = port
	}
	if ports["alpha"] == ports["beta"] {
		t.Fatal("two collections derived the same listener port", ports)
	}

	// An explicit collection value wins over the derived one. The change is
	// a definition change: the derived listener is cleaned up, not left behind.
	explicit, _ := derivedDefinition(t, f.beta, "tailnet")
	policy := explicit.Entry.declaredPolicy()
	policy.Options.ListenerPort = 8443
	if err := f.beta.SetTunnelPolicy("widget", "web", "tailnet", policy, false); err != nil {
		t.Fatal(err)
	}
	d, _ := derivedDefinition(t, f.beta, "tailnet")
	if d.Entry.Scope != "collection" || d.Entry.Policy.Options.ListenerPort != 8443 || len(d.Entry.Derived) != 0 {
		t.Fatalf("explicit listener port lost precedence: %+v", d.Entry)
	}
	if item := derivedItem(t, f.beta, "tailnet"); item.TunnelListenerPort != 8443 || len(item.TunnelDerived) != 0 || !strings.Contains(item.Lifecycle, "definition changed") || !strings.Contains(RuntimeText([]RuntimeItem{item}), "port 8443 (explicit)") {
		t.Fatalf("status row %+v", item)
	}
	if _, err := f.beta.Tunnel(TunnelOptions{Service: "web", Name: "tailnet", Public: true}); err != nil {
		t.Fatal(err)
	}
	if derivedServes(t, f.daemon, ports["beta"]) || !derivedServes(t, f.daemon, 8443) || !derivedServes(t, f.daemon, ports["alpha"]) {
		t.Fatal("explicit override did not replace only beta's derived listener")
	}

	// A changed collection port changes the derived definition. The old
	// approval no longer applies and the provider is not touched.
	approved := acceptanceEntry(t, f.alpha, "tailnet")
	env := filepath.Join(f.alpha.Collection, ".env.collection")
	data, err := os.ReadFile(env)
	if err != nil {
		t.Fatal(err)
	}
	moved := ports["alpha"] + 50
	changed := strings.Replace(string(data), "WIDGET_PORT="+strconv.Itoa(ports["alpha"]), "WIDGET_PORT="+strconv.Itoa(moved), 1)
	if changed == string(data) {
		t.Fatal("fixture env lacks WIDGET_PORT")
	}
	fixtureFile(t, env, changed, 0600)
	d, digest := derivedDefinition(t, f.alpha, "tailnet")
	if d.Entry.Policy.Options.ListenerPort != moved || digest == approved.Definition {
		t.Fatal("changed collection port did not change the derived definition")
	}
	before, calls := f.daemon.snapshot()
	if _, err = f.alpha.Tunnel(TunnelOptions{Service: "web", Name: "tailnet", Public: true, ExpectedDefinition: approved.Definition}); err == nil || !strings.Contains(err.Error(), "definition changed") {
		t.Fatal("stale approval rebound a changed derived port", err)
	}
	if after, n := f.daemon.snapshot(); after != before || n != calls {
		t.Fatal("refused change reached the daemon")
	}
	if _, err = f.alpha.Tunnel(TunnelOptions{Service: "web", Name: "tailnet", Public: true, ExpectedDefinition: digest}); err != nil {
		t.Fatal(err)
	}
	if derivedServes(t, f.daemon, ports["alpha"]) || !derivedServes(t, f.daemon, moved) {
		t.Fatal("renewed approval did not clean up the old derived listener")
	}
}

// fakeDevTunnels is a synthetic devtunnel management API. It records the
// tunnel IDs it is asked to create and delete.
type fakeDevTunnels struct {
	mu      sync.Mutex
	tunnels map[string]int
	created []string
	deleted []string
}

func (f *fakeDevTunnels) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := strings.TrimPrefix(r.URL.Path, "/tunnels/")
	reply := func(status int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	tunnel := func(port int) string {
		return fmt.Sprintf(`{"tunnelId":%q,"clusterId":"usw2","accessTokens":{"host":"synthetic-host"},"ports":[{"portNumber":%d,"portForwardingUris":["https://%s-%d.usw2.devtunnels.ms/"]}]}`, id, port, id, port)
	}
	switch r.Method {
	case http.MethodPut:
		var body struct {
			Ports []struct {
				Number int `json:"portNumber"`
			} `json:"ports"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Ports) != 1 {
			return reply(400, "{}")
		}
		if _, exists := f.tunnels[id]; exists {
			return reply(409, "{}")
		}
		f.tunnels[id] = body.Ports[0].Number
		f.created = append(f.created, id)
		return reply(200, tunnel(body.Ports[0].Number))
	case http.MethodGet:
		if port, exists := f.tunnels[id]; exists {
			return reply(200, tunnel(port))
		}
		return reply(404, "{}")
	case http.MethodDelete:
		delete(f.tunnels, id)
		f.deleted = append(f.deleted, id)
		return reply(200, "{}")
	}
	return reply(400, "{}")
}

func derivedDevAction(t *testing.T, c *Context, api *fakeDevTunnels, action, expected string) error {
	t.Helper()
	p := c.tunnelProviders()
	p.HTTP = api
	return c.runManagedTunnel(context.Background(), TunnelOptions{Service: "web", Name: "external", Public: true, ExpectedDefinition: expected}, action, p)
}

func TestTunnelProjectDefaultDerivesStableDevTunnelRegistrationPerCollection(t *testing.T) {
	f := newDerivedFixture(t)
	api := &fakeDevTunnels{tunnels: map[string]int{}}
	names := map[string]string{}
	for name, c := range map[string]*Context{"alpha": f.alpha, "beta": f.beta} {
		d, digest := derivedDefinition(t, c, "external")
		id := d.Entry.Policy.Options.Registration
		if !devTunnelID(id) || !strings.HasPrefix(id, "synthetic-user-"+name+"-web-") || !reflect.DeepEqual(d.Entry.Derived, []string{tunnelDerivedRegistration}) {
			t.Fatalf("%s: registration not derived: %+v", name, d.Entry)
		}
		if err := derivedDevAction(t, c, api, "register", ""); err != nil {
			t.Fatal(name, err)
		}
		if got := api.created[len(api.created)-1]; got != id {
			t.Fatal(name, "provider registered", got, "not", id)
		}
		if e := acceptanceEntry(t, c, "external"); e.Definition != digest || e.Known == nil || !strings.HasPrefix(e.Known.URL, "https://"+id+"-") {
			t.Fatalf("%s: recorded registration %+v", name, e)
		}
		item := derivedItem(t, c, "external")
		if item.TunnelRegistration != id || !reflect.DeepEqual(item.TunnelDerived, []string{tunnelDerivedRegistration}) || item.Lifecycle != "" {
			t.Fatalf("%s: status row %+v", name, item)
		}
		if !strings.Contains(RuntimeText([]RuntimeItem{item}), "registration "+id+" (derived)") {
			t.Fatal(name, "text status lacks derived registration")
		}
		names[name] = id
	}
	if names["alpha"] == names["beta"] {
		t.Fatal("two collections derived the same registration", names)
	}

	// Restarts and upgrades reuse the recorded name while it is registered,
	// even when the derivation inputs differ now.
	tunnelLocalUser = func() string { return "renamed" }
	created := len(api.created)
	d, digest := derivedDefinition(t, f.alpha, "external")
	if d.Entry.Policy.Options.Registration != names["alpha"] || digest != acceptanceEntry(t, f.alpha, "external").Definition {
		t.Fatal("registered derived name was not reused", d.Entry.Policy.Options.Registration)
	}
	if err := derivedDevAction(t, f.alpha, api, "register", digest); err != nil {
		t.Fatal(err)
	}
	if len(api.created) != created || len(api.deleted) != 0 {
		t.Fatal("re-registering the same derived definition reached the provider", api.created, api.deleted)
	}
	// Once unregistered nothing is retained; the name derives afresh.
	if err := derivedDevAction(t, f.alpha, api, "unregister", ""); err != nil {
		t.Fatal(err)
	}
	if len(api.deleted) != 1 || api.deleted[0] != names["alpha"] {
		t.Fatal("unregister did not delete the derived registration", api.deleted)
	}
	if d, _ = derivedDefinition(t, f.alpha, "external"); !strings.HasPrefix(d.Entry.Policy.Options.Registration, "renamed-alpha-web-") {
		t.Fatal("unretained derived name was not derived afresh", d.Entry.Policy.Options.Registration)
	}

	// An explicit registration wins. Switching from the derived name is a
	// definition change: the old approval is refused and the derived
	// registration is deleted before the explicit one is created.
	approved := acceptanceEntry(t, f.beta, "external")
	policy := approved.Operation.Lifecycle.Definition.Entry.declaredPolicy()
	if policy.Options.Registration != "" {
		t.Fatal("declared policy kept the derived registration")
	}
	policy.Options.Registration = "widget-fixed"
	if err := f.beta.SetTunnelPolicy("widget", "web", "external", policy, false); err != nil {
		t.Fatal(err)
	}
	d, digest = derivedDefinition(t, f.beta, "external")
	if d.Entry.Policy.Options.Registration != "widget-fixed" || len(d.Entry.Derived) != 0 || digest == approved.Definition {
		t.Fatalf("explicit registration lost precedence: %+v", d.Entry)
	}
	if item := derivedItem(t, f.beta, "external"); !strings.Contains(item.Lifecycle, "definition changed") || !strings.Contains(RuntimeText([]RuntimeItem{item}), "registration widget-fixed (explicit)") {
		t.Fatalf("status row %+v", item)
	}
	deleted := len(api.deleted)
	if err := derivedDevAction(t, f.beta, api, "register", approved.Definition); err == nil || !strings.Contains(err.Error(), "definition changed") {
		t.Fatal("stale approval switched registrations", err)
	}
	if len(api.deleted) != deleted {
		t.Fatal("refused change reached the provider")
	}
	if err := derivedDevAction(t, f.beta, api, "register", digest); err != nil {
		t.Fatal(err)
	}
	if api.deleted[len(api.deleted)-1] != names["beta"] || api.created[len(api.created)-1] != "widget-fixed" {
		t.Fatal("derived registration was not cleaned up before the explicit one", api.created, api.deleted)
	}
}
