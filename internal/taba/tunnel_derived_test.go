package taba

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
	"slices"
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

// A project default may omit the Tailscale Serve listener port.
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
	// Configure the project default through ConfigureProjectTunnel, the
	// entry point of `project configure tunnel`.
	dir := t.TempDir()
	for name, body := range map[string]string{"tailnet": fmt.Sprintf(derivedTailnetDefinition, socket), "external": derivedExternalDefinition} {
		file := filepath.Join(dir, name+".toml")
		fixtureFile(t, file, body, 0600)
		if _, err := f.alpha.ConfigureProjectTunnel(ProjectTunnelOptions{Service: "web", Name: name, DefinitionFile: file}); err != nil {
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
	ops     []string // "create <id>" and "delete <id>" in call order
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
		f.ops = append(f.ops, "create "+id)
		return reply(200, tunnel(body.Ports[0].Number))
	case http.MethodGet:
		if port, exists := f.tunnels[id]; exists {
			return reply(200, tunnel(port))
		}
		return reply(404, "{}")
	case http.MethodDelete:
		delete(f.tunnels, id)
		f.deleted = append(f.deleted, id)
		f.ops = append(f.ops, "delete "+id)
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

	// When status cannot resolve the service target, it shows the recorded
	// derived name and compares the policies as written: no false change.
	unresolved := RuntimeItem{Collection: "alpha", Repo: "widget", Dir: "widget", Group: "widget/web", Path: "widget/web/server", Kind: "service"}
	found := false
	for _, item := range f.alpha.recordedTunnelItems([]RuntimeItem{unresolved}) {
		if item.ManagedTunnel && item.TunnelName == "external" {
			found = true
			if item.DesiredDefinitionID != "" || item.TunnelRegistration != names["alpha"] || !slices.Equal(item.TunnelDerived, []string{tunnelDerivedRegistration}) || strings.Contains(item.Lifecycle, "definition changed") {
				t.Fatalf("unresolved status row %+v", item)
			}
		}
	}
	if !found {
		t.Fatal("missing unresolved status row")
	}

	// Configuring the same project default again is inert: the retained
	// registration is not cleaned up just because its name was derived.
	resave := filepath.Join(t.TempDir(), "external.toml")
	fixtureFile(t, resave, derivedExternalDefinition, 0600)
	if _, err := f.alpha.Tunnel(TunnelOptions{Service: "web", Name: "external", Action: "configure", Project: true, DefinitionFile: resave}); err != nil {
		t.Fatal(err)
	}
	if len(api.deleted) != 0 || !acceptanceEntry(t, f.alpha, "external").Registered {
		t.Fatal("re-saving an unchanged derived default cleaned up its registration", api.deleted)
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
	cleanup, create := slices.Index(api.ops, "delete "+names["beta"]), slices.Index(api.ops, "create widget-fixed")
	if cleanup < 0 || create < 0 || cleanup > create {
		t.Fatal("derived registration was not cleaned up before the explicit one", api.ops)
	}
}

// A persistent devtunnel registered before names were derived has no recorded
// name. While it is retained and its policy is unchanged, the upgrade keeps
// its definition: no new approval and no new URL.
func TestTunnelProjectDefaultKeepsUnnamedLegacyDevTunnelRegistration(t *testing.T) {
	f := newDerivedFixture(t)
	api := &fakeDevTunnels{tunnels: map[string]int{}}
	if err := derivedDevAction(t, f.alpha, api, "register", ""); err != nil {
		t.Fatal(err)
	}
	// Rewrite the record into the shape an earlier taba left behind.
	legacy := ""
	err := f.alpha.tunnelRuntimeStore().Update(context.Background(), func(s *tunnelState) error {
		e := lifecycleEntry(s, tunnelKey{"widget", "web", "external"})
		d := e.Operation.Lifecycle.Definition
		d.Entry.Policy.Options.Registration, d.Entry.Derived = "", nil
		digest, err := d.digest()
		if err != nil {
			return err
		}
		e.Operation.Lifecycle.Definition, e.Operation.Definition, e.Definition, e.Consent.Definition = d, digest, digest, digest
		if event := e.Operation.Lifecycle.Event; event != nil {
			event.Definition = digest
		}
		legacy = digest
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	d, digest := derivedDefinition(t, f.alpha, "external")
	if d.Entry.Policy.Options.Registration != "" || len(d.Entry.Derived) != 0 || digest != legacy {
		t.Fatalf("upgrade turned a retained unnamed registration into a definition change: %+v", d.Entry)
	}
	if item := derivedItem(t, f.alpha, "external"); item.Lifecycle != "" {
		t.Fatal("status reports a change for an unchanged legacy registration", item.Lifecycle)
	}
	// A changed written policy is a definition change anyway, so the
	// replacement gets a derived name rather than another unnamed one.
	policy := d.Entry.declaredPolicy()
	policy.Access = "account"
	if err := f.alpha.SetTunnelPolicy("widget", "web", "external", policy, false); err != nil {
		t.Fatal(err)
	}
	if d, digest = derivedDefinition(t, f.alpha, "external"); !slices.Equal(d.Entry.Derived, []string{tunnelDerivedRegistration}) || !devTunnelID(d.Entry.Policy.Options.Registration) || digest == legacy {
		t.Fatalf("changed policy kept the legacy unnamed definition: %+v", d.Entry)
	}
	// Once that registration is gone, the name is derived even for the
	// unchanged written policy: restore inheritance of the project default.
	if err := derivedDevAction(t, f.alpha, api, "unregister", ""); err != nil {
		t.Fatal(err)
	}
	if acceptanceEntry(t, f.alpha, "external").needsCleanup() {
		t.Fatal("unregister retained the legacy registration")
	}
	if err := f.alpha.mutateTunnelPolicy(false, func(p *tunnelPolicy) error {
		delete(p.Entries, tunnelKey{"widget", "web", "external"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if d, _ = derivedDefinition(t, f.alpha, "external"); !slices.Equal(d.Entry.Derived, []string{tunnelDerivedRegistration}) {
		t.Fatal("name not derived after the legacy registration was removed", d.Entry)
	}
}

// The listener port also derives from a literal x-wtc.url port; a target
// without a port cannot derive one.
func TestTunnelDerivedListenerPortFromLiteralURL(t *testing.T) {
	for _, tc := range []struct{ name, target, want string }{
		{"literal url port", "http://127.0.0.1:3000", ""},
		{"no explicit port", "http://127.0.0.1", "cannot be derived"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := runtimeFixture(t)
			fixtureFile(t, filepath.Join(c.Collection, "widget/.harness/dekit.tasks.yaml"), "tasks:\n web/server:\n  cmd: [echo, synthetic]\n  x-wtc: {url: '"+tc.target+"'}\n", 0644)
			entry := tunnelPolicyEntry{Provider: "tailscale", Mode: "serve", Access: "tailnet", Inputs: tunnelInputRefs{Socket: "/synthetic/tailscaled.sock", NodeID: "synthetic-node", DNSName: "node.synthetic.ts.net"}}
			if err := c.SetTunnelPolicy("widget", "web", "preview", entry, false); err != nil {
				t.Fatal(err)
			}
			plan, err := c.namedTunnelPlan()
			if err != nil {
				t.Fatal(err)
			}
			entries, err := c.effectiveTunnels(plan)
			if err != nil || len(entries) != 1 {
				t.Fatal(entries, err)
			}
			d, err := c.tunnelDefinitionFor(entries[0], plan)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want error mentioning %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil || d.Entry.Policy.Options.ListenerPort != 3000 || !slices.Equal(d.Entry.Derived, []string{tunnelDerivedListenerPort}) {
				t.Fatalf("listener port not derived from the literal URL: %+v %v", d.Entry, err)
			}
		})
	}
}
