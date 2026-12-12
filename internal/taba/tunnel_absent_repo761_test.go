package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func absentRepoProjectPolicy(socket string) string {
	return "schema = 1\n" + tailscaleDoctorPolicy(socket) + strings.ReplaceAll(tailscaleDoctorPolicy(socket), "widget.web.", "widget.api.")
}

func absentRepoMember(t *testing.T, root, name string, widget bool) *Context {
	t.Helper()
	member := filepath.Join(root, name)
	if owner := filepath.Join(root, ".bare/harness.git"); fileExists(owner) {
		fixtureGit(t, "--git-dir="+owner, "worktree", "add", "-q", "--detach", filepath.Join(member, "harness"), "main")
	} else {
		fixtureFile(t, filepath.Join(member, CollectionDescriptorFile), "schema_version=1\nproject='..'\n", 0644)
	}
	repos := []string{"orders"}
	if widget {
		repos = append(repos, "widget")
	}
	for _, repo := range repos {
		dir := filepath.Join(member, repo)
		fixtureFile(t, filepath.Join(dir, ".harness/dekit.tasks.yaml"), "tasks:\n web/server:\n  cmd: [echo, synthetic]\n  ready: {http: 'http://127.0.0.1:3000/health'}\n", 0644)
		fixtureGit(t, "-C", dir, "init", "-q", "-b", "main")
		fixtureGit(t, "-C", dir, "remote", "add", "origin", "https://example.invalid/"+repo+".git")
	}
	c, err := OpenCollection(member)
	if err != nil {
		t.Fatal(err)
	}
	c.Config.Runtime.Backend = "dekit"
	return c
}

func attachedTunnelProject(t *testing.T) string {
	t.Helper()
	root := realPath(t, t.TempDir())
	source := filepath.Join(root, "source")
	fixtureFile(t, filepath.Join(source, "taba.toml"), "# Synthetic harness\n", 0644)
	registry := "repos:\n  - name: harness\n    remote: https://example.invalid/harness.git\n    default_ref: origin/main\n"
	for _, repo := range []string{"widget", "orders"} {
		registry += "  - name: " + repo + "\n    remote: https://example.invalid/" + repo + ".git\n    default_ref: origin/main\n"
	}
	fixtureFile(t, filepath.Join(source, ".harness-repos.yml"), registry, 0644)
	fixtureGit(t, "-C", source, "init", "-q", "-b", "main")
	fixtureGit(t, "-C", source, "add", "-A")
	fixtureGit(t, "-C", source, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "synthetic harness")
	fixtureGit(t, "clone", "-q", "--bare", source, filepath.Join(root, ".bare/harness.git"))
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version=1\nmode='harness'\n[harness]\nowner='.bare/harness.git'\nref='main'\n", 0644)
	return root
}

func absentRepoManagedRows(c *Context) []RuntimeItem {
	rows := []RuntimeItem{}
	for _, item := range c.RuntimeStatus() {
		if item.ManagedTunnel {
			rows = append(rows, item)
		}
	}
	return rows
}

func absentRepoDiagnostic(t *testing.T, c *Context, tunnel string) NamedTunnelDiagnostic {
	t.Helper()
	diagnostics, err := c.NamedTunnelDiagnostics()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diagnostics {
		if d.Tunnel == tunnel {
			return d
		}
	}
	t.Fatalf("doctor does not list %s: %+v", tunnel, diagnostics)
	return NamedTunnelDiagnostic{}
}

func TestInheritedTunnelDefaultForAbsentRepositoryIsLeftOut(t *testing.T) {
	socket := doctorTunnelSocket(t)
	for mode, project := range map[string]func(*testing.T) string{
		"local":    func(t *testing.T) string { return localProject(t).Root },
		"attached": attachedTunnelProject,
	} {
		t.Run(mode, func(t *testing.T) {
			root := project(t)
			with, without := absentRepoMember(t, root, "one", true), absentRepoMember(t, root, "two", false)
			for _, c := range []*Context{with, without} {
				if c.Project == nil || !sameCanonicalPath(c.Project.Root, root) {
					t.Fatal("member does not share the project root", c.Collection)
				}
			}
			fixtureFile(t, filepath.Join(root, ".config/tunnels.toml"), absentRepoProjectPolicy(socket), 0600)

			if d := absentRepoDiagnostic(t, with, "widget/web/tailnet"); d.State != NamedTunnelStateOK || d.Scope != "project" {
				t.Fatalf("declared service: %+v", d)
			}
			if d := absentRepoDiagnostic(t, with, "widget/api/tailnet"); d.State != NamedTunnelStateProblem || !strings.Contains(problemText(d), "service widget/api is not declared") {
				t.Fatalf("undeclared service on a present repository lost its problem: %+v", d)
			}
			if rows := absentRepoManagedRows(with); len(rows) != 2 {
				t.Fatalf("member with widget: %+v", rows)
			}

			entries, err := without.effectiveTunnels(nil)
			if err != nil || len(entries) != 0 {
				t.Fatalf("inherited entries for an absent repository: %+v, %v", entries, err)
			}
			if diagnostics, err := without.NamedTunnelDiagnostics(); err != nil || len(diagnostics) != 0 {
				t.Fatalf("doctor reports an absent repository's tunnels: %+v, %v", diagnostics, err)
			}
			if rows := absentRepoManagedRows(without); len(rows) != 0 {
				t.Fatalf("svc/status list an absent repository's tunnels: %+v", rows)
			}
			if text := RuntimeText(without.RuntimeStatus()); strings.Contains(text, "tunnel-") || strings.Contains(text, "retained cleanup") {
				t.Fatalf("svc text lists an absent repository's tunnel:\n%s", text)
			}
		})
	}
}

func TestCollectionTunnelOverrideForAbsentRepositoryStaysDiagnostic(t *testing.T) {
	socket := doctorTunnelSocket(t)
	root := localProject(t).Root
	c := absentRepoMember(t, root, "two", false)
	fixtureFile(t, filepath.Join(root, ".config/tunnels.toml"), absentRepoProjectPolicy(socket), 0600)
	fixtureFile(t, filepath.Join(c.Collection, ".config/tunnels.toml"), "schema = 1\n"+tailscaleDoctorPolicy(socket)+"[starts.widget.api]\ntailnet = false\n", 0600)

	override := absentRepoDiagnostic(t, c, "widget/web/tailnet")
	if override.Scope != "collection" || override.State != NamedTunnelStateProblem || !strings.Contains(problemText(override), "repository widget is not checked out in this collection") {
		t.Fatalf("collection override: %+v", override)
	}
	if diagnostics, err := c.NamedTunnelDiagnostics(); err != nil || len(diagnostics) != 1 {
		t.Fatalf("a start selection kept an inherited default listed: %+v, %v", diagnostics, err)
	}
	if rows := absentRepoManagedRows(c); len(rows) != 1 || rows[0].Source != filepath.Join(c.Collection, ".config/tunnels.toml") {
		t.Fatalf("svc rows: %+v", rows)
	}
}

func TestRetainedTunnelForRemovedRepositoryKeepsCleanup(t *testing.T) {
	f := newDerivedFixture(t)
	d, _ := derivedDefinition(t, f.beta, "tailnet")
	port := derivedTargetPort(t, d)
	if _, err := f.beta.Tunnel(TunnelOptions{Service: "web", Name: "tailnet", Public: true}); err != nil {
		t.Fatal(err)
	}
	if !derivedServes(t, f.daemon, port) {
		t.Fatal("fixture tunnel is not served")
	}
	if err := os.RemoveAll(filepath.Join(f.beta.Collection, "widget")); err != nil {
		t.Fatal(err)
	}

	rows := absentRepoManagedRows(f.beta)
	if len(rows) != 1 || rows[0].TunnelName != "tailnet" || !rows[0].Registered || rows[0].Lifecycle == "" {
		t.Fatalf("svc rows after removing the repository: %+v", rows)
	}
	diagnostics, err := f.beta.NamedTunnelDiagnostics()
	if err != nil || len(diagnostics) != 1 || diagnostics[0].Tunnel != "widget/web/tailnet" {
		t.Fatalf("doctor after removing the repository: %+v, %v", diagnostics, err)
	}

	if _, err := f.beta.Tunnel(TunnelOptions{Service: "widget/web", Name: "tailnet", Action: "unregister"}); err != nil {
		t.Fatal("retained cleanup is not runnable:", err)
	}
	if derivedServes(t, f.daemon, port) {
		t.Fatal("cleanup left the listener served")
	}
	if e := acceptanceEntry(t, f.beta, "tailnet"); e.needsCleanup() {
		t.Fatalf("cleanup left obligations: %+v", e)
	}
	if rows := absentRepoManagedRows(f.beta); len(rows) != 0 {
		t.Fatalf("svc rows after cleanup: %+v", rows)
	}
	if diagnostics, err := f.beta.NamedTunnelDiagnostics(); err != nil || len(diagnostics) != 0 {
		t.Fatalf("doctor after cleanup: %+v, %v", diagnostics, err)
	}
}

func TestUnreadableTunnelJournalLeavesInheritedDefaultsListed(t *testing.T) {
	socket := doctorTunnelSocket(t)
	root := localProject(t).Root
	c := absentRepoMember(t, root, "two", false)
	fixtureFile(t, filepath.Join(root, ".config/tunnels.toml"), absentRepoProjectPolicy(socket), 0600)
	fixtureFile(t, c.tunnelJournalPath(), "not a journal", 0600)

	entries, err := c.effectiveTunnels(nil)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries with an unreadable journal: %+v, %v", entries, err)
	}
	if diagnostics, err := c.NamedTunnelDiagnostics(); err != nil || len(diagnostics) != 2 {
		t.Fatalf("doctor with an unreadable journal: %+v, %v", diagnostics, err)
	}
}

func TestInheritedTunnelDefaultNamingAnAliasFollowsTheCheckout(t *testing.T) {
	socket := doctorTunnelSocket(t)
	root := localProject(t).Root
	fixtureFile(t, filepath.Join(root, ".taba/config/repos.yml"), "repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n    aliases: [gadget]\n", 0644)
	with, without := absentRepoMember(t, root, "one", true), absentRepoMember(t, root, "two", false)
	fixtureFile(t, filepath.Join(root, ".config/tunnels.toml"), "schema = 1\n"+strings.ReplaceAll(tailscaleDoctorPolicy(socket), "widget.web.", "gadget.web."), 0600)

	if d := absentRepoDiagnostic(t, with, "gadget/web/tailnet"); !strings.Contains(problemText(d), "by an alias") {
		t.Fatalf("alias of a checked-out repository: %+v", d)
	}
	if diagnostics, err := without.NamedTunnelDiagnostics(); err != nil || len(diagnostics) != 0 {
		t.Fatalf("alias of an absent repository: %+v, %v", diagnostics, err)
	}
}

func TestInheritedTunnelDefaultStaysWhenTheCheckoutCannotBeInspected(t *testing.T) {
	socket := doctorTunnelSocket(t)
	for _, folder := range []string{"widget", "ext.widget", "gadget", "ext.gadget"} {
		t.Run(folder, func(t *testing.T) {
			root := localProject(t).Root
			fixtureFile(t, filepath.Join(root, ".taba/config/repos.yml"), "repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n    aliases: [gadget]\n", 0644)
			c := absentRepoMember(t, root, "two", false)
			fixtureFile(t, filepath.Join(c.Collection, folder, ".git"), "gitdir: "+filepath.Join(root, "missing-owner")+"\n", 0644)
			fixtureFile(t, filepath.Join(root, ".config/tunnels.toml"), absentRepoProjectPolicy(socket), 0600)

			if entries, err := c.effectiveTunnels(nil); err != nil || len(entries) != 2 {
				t.Fatalf("a checkout that cannot be inspected hid its tunnels: %+v, %v", entries, err)
			}
			if diagnostics, err := c.NamedTunnelDiagnostics(); err != nil || len(diagnostics) != 2 {
				t.Fatalf("doctor with a checkout that cannot be inspected: %+v, %v", diagnostics, err)
			}
		})
	}
}
