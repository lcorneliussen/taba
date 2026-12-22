package taba

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type promoteFixture struct {
	base, workspace, source, other string
	appOwner, webCheckout          string
}

func newPromoteFixture(t *testing.T, crowded bool) promoteFixture {
	t.Helper()
	f := promoteFixture{base: adoptTestEnv(t)}
	f.workspace = filepath.Join(f.base, "ws")
	f.source = filepath.Join(f.workspace, "source")
	f.other = filepath.Join(f.workspace, "other")
	app := filepath.Join(f.base, "remotes", "app.git")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	adoptGit(t, app, "init", "-q", "--bare", "-b", "main")
	seed := filepath.Join(f.base, "seed")
	adoptGit(t, f.base, "clone", "-q", app, seed)
	fixtureFile(t, filepath.Join(seed, ".gitignore"), ".env\n", 0o644)
	fixtureFile(t, filepath.Join(seed, "README.md"), "app\n", 0o644)
	adoptGit(t, seed, "add", "-A")
	adoptGit(t, seed, "commit", "-q", "-m", "initial")
	adoptGit(t, seed, "push", "-q", "origin", "main")
	web := filepath.Join(f.base, "remotes", "web.git")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	adoptGit(t, web, "init", "-q", "--bare", "-b", "main")
	f.webCheckout = filepath.Join(f.base, "code", "web")
	adoptGit(t, f.base, "clone", "-q", web, f.webCheckout)
	fixtureFile(t, filepath.Join(f.webCheckout, "index.html"), "web\n", 0o644)
	adoptGit(t, f.webCheckout, "add", "-A")
	adoptGit(t, f.webCheckout, "commit", "-q", "-m", "initial")
	adoptGit(t, f.webCheckout, "push", "-q", "origin", "main")
	fixtureFile(t, filepath.Join(f.webCheckout, "wip.txt"), "the user's own work\n", 0o644)

	for _, dir := range []string{f.source, f.other} {
		if _, err := InitAdHoc(dir); err != nil {
			t.Fatal(err)
		}
		c, err := OpenCollection(dir)
		if err != nil {
			t.Fatal(err)
		}
		repos := []string{"app"}
		if _, err := c.RegisterAdHocRepo(AdHocRepoOptions{Spec: "file://" + app, Target: "main"}); err != nil {
			t.Fatal(err)
		}
		if dir == f.source {
			if _, err := c.RegisterAdHocRepo(AdHocRepoOptions{Spec: f.webCheckout, Target: "main"}); err != nil {
				t.Fatal(err)
			}
			repos = append(repos, "web")
		}
		if _, err := c.AddRepositories(AddRepoOptions{Repos: repos}); err != nil {
			t.Fatal(err)
		}
	}
	f.appOwner = adoptGit(t, filepath.Join(f.source, "app"), "rev-parse", "--path-format=absolute", "--git-common-dir")
	if other := adoptGit(t, filepath.Join(f.other, "app"), "rev-parse", "--path-format=absolute", "--git-common-dir"); other != f.appOwner {
		t.Fatalf("the fixture's collections do not share app's owner: %s %s", f.appOwner, other)
	}
	wt := filepath.Join(f.source, "app")
	adoptGit(t, wt, "switch", "-q", "-c", "feature")
	fixtureFile(t, filepath.Join(wt, "feature.txt"), "unpublished\n", 0o644)
	adoptGit(t, wt, "add", "feature.txt")
	adoptGit(t, wt, "commit", "-q", "-m", "unpublished")
	adoptGit(t, wt, "branch", "-q", "--set-upstream-to=origin/main", "feature")
	fixtureFile(t, filepath.Join(f.appOwner, "hooks", "pre-commit"), "#!/bin/sh\nexit 0\n", 0o755)
	fixtureFile(t, filepath.Join(f.appOwner, "config"), string(mustRead(t, filepath.Join(f.appOwner, "config")))+"[promote]\n\tflag\n", 0o644)
	fixtureFile(t, filepath.Join(f.source, ".wtc", "config", "wtc.toml"), "[status]\nreturn_merged = false\n", 0o644) // taba:allow-wtc: the legacy config folder of an existing ad-hoc collection
	fixtureFile(t, filepath.Join(f.source, ".wtc", "config", "hooks", "env.post"), "#!/bin/sh\nexit 0\n", 0o755)      // taba:allow-wtc: the legacy config folder of an existing ad-hoc collection
	for i, name := range []string{"stash-a.txt", "stash-b.txt"} {
		fixtureFile(t, filepath.Join(wt, name), strings.Repeat("s", i+1)+"\n", 0o644)
		adoptGit(t, wt, "add", name)
		adoptGit(t, wt, "stash", "push", "-q")
	}
	fixtureFile(t, filepath.Join(wt, "staged.txt"), "staged\n", 0o644)
	adoptGit(t, wt, "add", "staged.txt")
	fixtureFile(t, filepath.Join(wt, "README.md"), "app\nedited\n", 0o644)
	fixtureFile(t, filepath.Join(wt, "untracked.txt"), "untracked\n", 0o644)
	fixtureFile(t, filepath.Join(f.source, ".config", "app", ".env"), "TOKEN=fixture\n", 0o600)
	c, err := OpenCollection(f.source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.LinkSecrets(SecretLinkOptions{}); err != nil {
		t.Fatal(err)
	}
	if crowded {
		fixtureFile(t, filepath.Join(f.workspace, "notes.txt"), "not a collection\n", 0o644)
	} else {
		fixtureFile(t, filepath.Join(f.workspace, "mise.toml"), "[tools]\n", 0o644)
	}
	return f
}

func (f promoteFixture) collection(crowded bool) (root, collection string) {
	if crowded {
		return f.source, filepath.Join(f.source, "main")
	}
	return f.workspace, f.source
}

func checkPromoted(t *testing.T, f promoteFixture, crowded bool, before, webBefore, otherBefore string) {
	t.Helper()
	root, collection := f.collection(crowded)
	location, err := DiscoverLocation(collection)
	if err != nil || location.Kind != LocationCollection || location.Project == nil || location.Project.Root != root || location.Project.Mode != "local" {
		t.Fatalf("not a member of the local project at %s: %v %+v", root, err, location)
	}
	inspection, err := InspectProject(root, true)
	if err != nil || inspection.Location != LocationProject || len(inspection.Repos) != 2 {
		t.Fatalf("project show at the root: %v %+v", err, inspection)
	}
	app := filepath.Join(collection, "app")
	if after := adoptTestState(t, app); after != before {
		t.Fatalf("app state changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if got := adoptGit(t, app, "stash", "list", "--format=%s"); strings.Count(got, "\n") != 1 {
		t.Fatalf("both stashes should survive: %q", got)
	}
	for _, repo := range []string{"app", "web"} {
		owner := filepath.Join(root, ".bare", repo+".git")
		if common := adoptGit(t, filepath.Join(collection, repo), "rev-parse", "--path-format=absolute", "--git-common-dir"); common != owner {
			t.Fatalf("%s hangs off %s, not the project owner %s", repo, common, owner)
		}
		if got := adoptGit(t, root, "--git-dir="+owner, "config", "--get-all", "remote.origin.fetch"); got != "+refs/heads/*:refs/remotes/origin/*" {
			t.Fatalf("%s owner fetches %q", repo, got)
		}
		if got := adoptGit(t, root, "--git-dir="+owner, "config", "--get", "remote.origin.url"); !strings.HasSuffix(got, repo+".git") {
			t.Fatalf("%s owner's origin is %s", repo, got)
		}
		if mirror, _ := gitOutput("--git-dir="+owner, "config", "--get", "remote.origin.mirror"); mirror != "" {
			t.Fatalf("%s owner still mirrors", repo)
		}
		adoptGit(t, root, "--git-dir="+owner, "fetch", "-q", "origin")
	}
	if got := adoptGit(t, app, "rev-parse", "--abbrev-ref", "feature@{upstream}"); got != "origin/main" {
		t.Fatalf("feature lost its upstream: %q", got)
	}
	if info, err := os.Stat(filepath.Join(root, ".bare", "app.git", "hooks", "pre-commit")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("the owner's hook was not carried over: %v", err)
	}
	if got := adoptGit(t, app, "config", "--bool", "promote.flag"); got != "true" {
		t.Fatalf("a valueless boolean became %q", got)
	}
	if settings := string(mustRead(t, filepath.Join(root, ".taba", "config", "taba.toml"))); !strings.Contains(settings, "return_merged = false") || fileExists(filepath.Join(root, ".taba", "config", legacySettingsFile)) {
		t.Fatalf("settings were not carried over: %q", settings)
	}
	if c, err := OpenCollection(collection); err != nil || c.Config.Status.ReturnMerged == nil || *c.Config.Status.ReturnMerged {
		t.Fatalf("the member collection does not read the carried settings: %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, ".taba", "config", "hooks", "env.post")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("the configuration folder's hook was not carried over: %v", err)
	}
	if got := adoptTestState(t, filepath.Join(collection, "web")); got != webBefore {
		t.Fatalf("web state changed:\nbefore:\n%s\nafter:\n%s", webBefore, got)
	}
	kept, otherKind, otherOwner := 1, LocationAdHoc, f.appOwner
	if !crowded {
		kept, otherKind, otherOwner = 0, LocationCollection, filepath.Join(root, ".bare", "app.git")
	}
	if entries, _ := os.ReadDir(filepath.Join(f.appOwner, "worktrees")); len(entries) != kept {
		t.Fatalf("the per-user owner should keep %d worktrees: %v", kept, entries)
	}
	if after := adoptTestState(t, filepath.Join(f.other, "app")); after != otherBefore {
		t.Fatalf("the other ad-hoc collection changed:\nbefore:\n%s\nafter:\n%s", otherBefore, after)
	}
	if location, err := DiscoverLocation(f.other); err != nil || location.Kind != otherKind {
		t.Fatalf("other is %v, not %s: %+v", err, otherKind, location)
	}
	if common := adoptGit(t, filepath.Join(f.other, "app"), "rev-parse", "--path-format=absolute", "--git-common-dir"); common != otherOwner {
		t.Fatalf("other's app hangs off %s, not %s", common, otherOwner)
	}
	if _, err := os.Stat(filepath.Join(f.webCheckout, "wip.txt")); err != nil {
		t.Fatalf("the user's checkout lost its own work: %v", err)
	}
	if got := adoptGit(t, f.webCheckout, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Fatalf("the user's checkout still lists the moved worktree:\n%s", got)
	}
	registry, err := os.ReadFile(filepath.Join(root, ".taba", "config", "repos.yml"))
	if err != nil || !strings.Contains(string(registry), "name: web") || strings.Contains(string(registry), "owner:") || !strings.Contains(string(registry), "local project") {
		t.Fatalf("project registry: %v\n%s", err, registry)
	}
	for _, dir := range []string{filepath.Join(collection, ".wtc", "config"), filepath.Join(root, promoteStaging)} { // taba:allow-wtc: the legacy config folder must not be left behind
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("%s is left over: %v", dir, err)
		}
	}
	secret := filepath.Join(root, ".config", "app", ".env")
	if target, err := os.Readlink(filepath.Join(app, ".env")); err != nil || target != secret {
		t.Fatalf("app/.env links to %q, not %s: %v", target, secret, err)
	}
	if data, err := os.ReadFile(filepath.Join(app, ".env")); err != nil || string(data) != "TOKEN=fixture\n" {
		t.Fatalf("secret lost: %v %q", err, data)
	}
	env, err := os.ReadFile(filepath.Join(collection, ".env.collection"))
	if err != nil || !strings.Contains(string(env), "TABA_CONFIG_ROOT='"+filepath.Join(root, ".config")+"'") && !strings.Contains(string(env), "TABA_CONFIG_ROOT="+filepath.Join(root, ".config")) {
		t.Fatalf("generated env does not name the project's secrets root: %v\n%s", err, env)
	}
	c, err := OpenCollection(collection)
	if err != nil || !c.LocalProject() {
		t.Fatalf("collection does not open as a member: %v", err)
	}
}

func TestPromoteAdHocCollection(t *testing.T) {
	for _, crowded := range []bool{false, true} {
		name := "parent-becomes-root"
		if crowded {
			name = "moves-one-level-down"
		}
		t.Run(name, func(t *testing.T) {
			f := newPromoteFixture(t, crowded)
			before := adoptTestState(t, filepath.Join(f.source, "app"))
			webBefore := adoptTestState(t, filepath.Join(f.source, "web"))
			otherBefore := adoptTestState(t, filepath.Join(f.other, "app"))
			plan, err := PlanInit(InitOptions{Dir: filepath.Join(f.source, "app"), Choice: InitPromote})
			if err != nil {
				t.Fatal(err)
			}
			root, collection := f.collection(crowded)
			p := plan.Promote
			wantLayout := PromoteParent
			if crowded {
				wantLayout = PromoteMoveDown
			}
			if p.Layout != wantLayout || p.Root != root || p.Collection != collection || plan.Directory != root {
				t.Fatalf("plan: %+v", p)
			}
			if !crowded && (!slices.Equal(p.Siblings, []string{"other"}) || !slices.Equal(p.Kept, []string{"mise.toml"})) {
				t.Fatalf("parent plan keeps %v and %v", p.Siblings, p.Kept)
			}
			if p.Repos[0].Changes != 3 || p.Repos[0].Branch != "feature" || p.Repos[0].Others != 1 || p.Repos[1].Others != 1 {
				t.Fatalf("repositories: %+v", p.Repos)
			}
			if _, err := os.Lstat(filepath.Join(root, ".bare")); !os.IsNotExist(err) {
				t.Fatal("planning wrote .bare")
			}
			if _, err := ApplyInit(plan); err != nil {
				t.Fatal(err)
			}
			checkPromoted(t, f, crowded, before, webBefore, otherBefore)
			if again, err := DetectInit(collection); err != nil || again.Place != InitMemberCollection {
				t.Fatalf("rerun after promotion: %v %+v", err, again)
			}
			if crowded {
				entries, _ := os.ReadDir(root)
				var names []string
				for _, e := range entries {
					names = append(names, e.Name())
				}
				if strings.Join(names, " ") != ".bare .config .taba main" {
					t.Fatalf("project root holds %v", names)
				}
			}
		})
	}
}

func TestPromotionResumesAfterEveryStep(t *testing.T) {
	if testing.Short() {
		t.Skip("replays a whole promotion once per interruption point")
	}
	steps := map[bool][]string{
		false: {"baseline", "owner", "owners", "relink", "linked", "config", "secrets", "metadata", "verified"},
		true:  {"baseline", "owner", "owners", "relink", "linked", "staging", "staged", "moved", "config", "secrets", "metadata", "verified"},
	}
	for _, crowded := range []bool{false, true} {
		for _, step := range steps[crowded] {
			t.Run(map[bool]string{false: "parent", true: "move-down"}[crowded]+"/"+step, func(t *testing.T) {
				f := newPromoteFixture(t, crowded)
				before := adoptTestState(t, filepath.Join(f.source, "app"))
				webBefore := adoptTestState(t, filepath.Join(f.source, "web"))
				otherBefore := adoptTestState(t, filepath.Join(f.other, "app"))
				plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
				if err != nil {
					t.Fatal(err)
				}
				stop := errors.New("interrupted")
				promoteCheckpoint = func(at string) error {
					if at == step {
						return stop
					}
					return nil
				}
				t.Cleanup(func() { promoteCheckpoint = func(string) error { return nil } })
				if _, err := ApplyInit(plan); !errors.Is(err, stop) {
					t.Fatalf("not interrupted at %s: %v", step, err)
				}
				promoteCheckpoint = func(string) error { return nil }
				root, collection := f.collection(crowded)
				for _, dir := range []string{root, filepath.Join(root, ".config")} {
					detected, err := DetectInit(dir)
					if err != nil || !detected.Resumed || !detected.Offers(InitPromote) {
						t.Fatalf("interrupted promotion not recognized from %s: %v %+v", dir, err, detected)
					}
				}
				plan, err = PlanInit(InitOptions{Dir: root, Choice: InitPromote})
				if err != nil {
					t.Fatal(err)
				}
				if !plan.Resumed || plan.Promote.Collection != collection {
					t.Fatalf("resumed plan: %+v", plan.Promote)
				}
				if _, err := ApplyInit(plan); err != nil {
					t.Fatalf("rerun: %v", err)
				}
				checkPromoted(t, f, crowded, before, webBefore, otherBefore)
			})
		}
	}
}

func TestPromotionRefusesBeforeMovingAnything(t *testing.T) {
	cases := map[string]func(t *testing.T, f promoteFixture){
		"merge in progress": func(t *testing.T, f promoteFixture) {
			record := adoptGit(t, filepath.Join(f.source, "app"), "rev-parse", "--path-format=absolute", "--git-dir")
			fixtureFile(t, filepath.Join(record, "MERGE_HEAD"), adoptGit(t, filepath.Join(f.source, "app"), "rev-parse", "HEAD")+"\n", 0o644)
		},
		"index lock": func(t *testing.T, f promoteFixture) {
			record := adoptGit(t, filepath.Join(f.source, "app"), "rev-parse", "--path-format=absolute", "--git-dir")
			fixtureFile(t, filepath.Join(record, "index.lock"), "", 0o644)
		},
		"shallow owner": func(t *testing.T, f promoteFixture) {
			fixtureFile(t, filepath.Join(f.appOwner, "shallow"), adoptGit(t, filepath.Join(f.source, "app"), "rev-parse", "main")+"\n", 0o644)
		},
		"shallow owner of a repository with no checkout": func(t *testing.T, f promoteFixture) {
			adoptGit(t, f.source, "-C", filepath.Join(f.source, "app"), "worktree", "remove", "--force", filepath.Join(f.source, "app"))
			fixtureFile(t, filepath.Join(f.appOwner, "shallow"), adoptGit(t, filepath.Join(f.other, "app"), "rev-parse", "main")+"\n", 0o644)
		},
		"submodules": func(t *testing.T, f promoteFixture) {
			fixtureFile(t, filepath.Join(f.source, "app", ".gitmodules"), "", 0o644)
		},
		"stray staging folder": func(t *testing.T, f promoteFixture) {
			fixtureFile(t, filepath.Join(f.workspace, "notes.txt"), "", 0o644)
			fixtureFile(t, filepath.Join(f.source, promoteStaging, "notes"), "", 0o644)
		},
		"secrets root set inside the collection": func(t *testing.T, f promoteFixture) {
			fixtureFile(t, filepath.Join(f.source, ".wtc", "config", "wtc.toml"), "[secrets]\nroot = \""+filepath.Join(f.source, "secrets")+"\"\n", 0o644) // taba:allow-wtc: the legacy config folder of an existing ad-hoc collection
			if _, err := RepairGeneratedEnvironment(f.source, false); err != nil {
				t.Fatal(err)
			}
		},
		"owners folder in a collection that moves down": func(t *testing.T, f promoteFixture) {
			fixtureFile(t, filepath.Join(f.workspace, "notes.txt"), "", 0o644)
			fixtureFile(t, filepath.Join(f.source, ".bare", "app.git", "HEAD"), "ref: refs/heads/main\n", 0o644)
		},
		"secrets root pinned locally": func(t *testing.T, f promoteFixture) {
			fixtureFile(t, filepath.Join(f.source, ".env.collection.local"), "TABA_CONFIG_ROOT="+filepath.Join(f.source, ".config")+"\n", 0o644)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPromoteFixture(t, false)
			setup(t, f)
			snapshot := func() string {
				var paths []string
				_ = filepath.Walk(f.workspace, func(path string, info os.FileInfo, err error) error {
					if err == nil && !strings.Contains(path, string(filepath.Separator)+".git") {
						paths = append(paths, path)
					}
					return nil
				})
				return strings.Join(paths, "\n")
			}
			before := snapshot()
			plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
			if err == nil || len(plan.Blocking) == 0 || !strings.Contains(err.Error(), "Nothing was changed") {
				t.Fatalf("not refused: %v %+v", err, plan.Blocking)
			}
			if after := snapshot(); after != before {
				t.Fatal("a refused plan changed files")
			}
		})
	}
}

func TestPromoteThenNew(t *testing.T) {
	f := newPromoteFixture(t, false)
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := PromoteThenNew(plan, NewOptions{Slug: "other"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("an existing folder name was accepted: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.workspace, ProjectDescriptorFile)); !os.IsNotExist(err) {
		t.Fatal("a refused name still promoted")
	}
	applied, result, creating, err := PromoteThenNew(plan, NewOptions{Slug: "xy", Repos: []string{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	if !applied.Applied || creating == nil || result.Collection != filepath.Join(f.workspace, "xy") {
		t.Fatalf("result: %+v %+v", applied, result)
	}
	for _, dir := range []string{f.source, result.Collection} {
		if location, err := DiscoverLocation(dir); err != nil || location.Kind != LocationCollection || location.Project.Root != f.workspace {
			t.Fatalf("%s is not a member: %v %+v", dir, err, location)
		}
	}
	if common := adoptGit(t, filepath.Join(result.Collection, "app"), "rev-parse", "--path-format=absolute", "--git-common-dir"); common != filepath.Join(f.workspace, ".bare", "app.git") {
		t.Fatalf("the new collection's app hangs off %s", common)
	}
	adoptGit(t, filepath.Join(result.Collection, "app"), "rev-parse", "--verify", "feature")
}

func TestPromotionKeepsTheParentsSharedConfig(t *testing.T) {
	for name, pin := range map[string]bool{"named as the root": true, "no own secrets": false} {
		t.Run(name, func(t *testing.T) {
			f := newPromoteFixture(t, false)
			shared := filepath.Join(f.workspace, ".config")
			if err := os.Rename(filepath.Join(f.source, ".config"), shared); err != nil {
				t.Fatal(err)
			}
			fixtureFile(t, filepath.Join(shared, "gh", "hosts.yml"), "github.com: {}\n", 0o600)
			if pin {
				fixtureFile(t, filepath.Join(f.source, ".wtc", "config", "wtc.toml"), "[status]\nreturn_merged = false\n\n[secrets]\nroot = \""+shared+"\"\nallow_external = true\n", 0o644) // taba:allow-wtc: the legacy config folder of an existing ad-hoc collection
				if _, err := RepairGeneratedEnvironment(f.source, false); err != nil {
					t.Fatal(err)
				}
			}
			before := adoptTestState(t, filepath.Join(f.source, "app"))
			webBefore := adoptTestState(t, filepath.Join(f.source, "web"))
			otherBefore := adoptTestState(t, filepath.Join(f.other, "app"))
			plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
			if err != nil {
				t.Fatal(err)
			}
			if p := plan.Promote; p.Layout != PromoteParent || !p.SharedSecrets || len(plan.Blocking) > 0 {
				t.Fatalf("plan: %+v, blocking %v", p, plan.Blocking)
			}
			if _, err := ApplyInit(plan); err != nil {
				t.Fatal(err)
			}
			checkPromoted(t, f, false, before, webBefore, otherBefore)
			if _, err := os.Stat(filepath.Join(shared, "gh", "hosts.yml")); err != nil {
				t.Fatalf("the shared .config lost its content: %v", err)
			}
		})
	}
}

func TestPromotionMovesDownPastAParentConfigItDoesNotShare(t *testing.T) {
	for name, setup := range map[string]func(f promoteFixture){
		"own secrets": func(f promoteFixture) {},
		"external root": func(f promoteFixture) {
			vault := filepath.Join(f.base, "vault")
			if err := os.Rename(filepath.Join(f.source, ".config"), vault); err != nil {
				t.Fatal(err)
			}
			fixtureFile(t, filepath.Join(f.source, ".wtc", "config", "wtc.toml"), "[secrets]\nroot = \""+vault+"\"\nallow_external = true\n", 0o644) // taba:allow-wtc: the legacy config folder of an existing ad-hoc collection
			if _, err := RepairGeneratedEnvironment(f.source, false); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPromoteFixture(t, false)
			setup(f)
			fixtureFile(t, filepath.Join(f.workspace, ".config", "unrelated"), "x\n", 0o600)
			plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
			if err != nil {
				t.Fatal(err)
			}
			if p := plan.Promote; p.Layout != PromoteMoveDown || p.SharedSecrets {
				t.Fatalf("plan: %+v", p)
			}
		})
	}
}

func TestPromotionKeepsAnExternalSecretsRoot(t *testing.T) {
	f := newPromoteFixture(t, false)
	external := filepath.Join(f.base, "vault")
	fixtureFile(t, filepath.Join(external, "app", ".env"), "fixture\n", 0o600)
	fixtureFile(t, filepath.Join(f.source, ".wtc", "config", "wtc.toml"), "[secrets]\nroot = \""+external+"\"\nallow_external = true\n", 0o644) // taba:allow-wtc: the legacy config folder of an existing ad-hoc collection
	if _, err := RepairGeneratedEnvironment(f.source, false); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	c, err := OpenCollection(f.source)
	if err != nil || !sameCanonicalPath(c.ConfigRoot, external) {
		t.Fatalf("the member's secrets root is not the external one: %v %+v", err, c)
	}
	if _, err := os.Stat(filepath.Join(external, "app", ".env")); err != nil {
		t.Fatal("the external secrets root was touched")
	}
}

func TestPromotionToleratesChangesToASharedOwner(t *testing.T) {
	f := newPromoteFixture(t, false)
	before := adoptTestState(t, filepath.Join(f.source, "app"))
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("interrupted")
	promoteCheckpoint = func(at string) error {
		if at == "baseline" {
			return stop
		}
		return nil
	}
	t.Cleanup(func() { promoteCheckpoint = func(string) error { return nil } })
	if _, err := ApplyInit(plan); !errors.Is(err, stop) {
		t.Fatalf("not interrupted: %v", err)
	}
	promoteCheckpoint = func(string) error { return nil }
	if _, err := os.Lstat(filepath.Join(f.workspace, ".bare", "app.git")); !os.IsNotExist(err) {
		t.Fatalf("app was mirrored before the interruption: %v", err)
	}
	upstream := filepath.Join(f.base, "upstream-app")
	adoptGit(t, f.base, "clone", "-q", filepath.Join(f.base, "remotes", "app.git"), upstream)
	fixtureFile(t, filepath.Join(upstream, "later.txt"), "later\n", 0o644)
	adoptGit(t, upstream, "add", "-A")
	adoptGit(t, upstream, "commit", "-q", "-m", "later")
	adoptGit(t, upstream, "push", "-q", "origin", "main")
	other := filepath.Join(f.other, "app")
	adoptGit(t, other, "fetch", "-q", "origin")
	adoptGit(t, other, "switch", "-q", "-c", "elsewhere")
	fixtureFile(t, filepath.Join(other, "elsewhere.txt"), "elsewhere\n", 0o644)
	adoptGit(t, other, "add", "elsewhere.txt")
	adoptGit(t, other, "commit", "-q", "-m", "work in the other collection")
	fixtureFile(t, filepath.Join(other, "stashed.txt"), "stashed\n", 0o644)
	adoptGit(t, other, "add", "stashed.txt")
	adoptGit(t, other, "stash", "push", "-q")
	adoptGit(t, other, "tag", "later")
	otherBefore := adoptTestState(t, other)
	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatalf("changes to the shared owner broke the rerun: %v", err)
	}
	app := filepath.Join(f.source, "app")
	if got := adoptTestState(t, app); strings.Split(got, "\n--\n")[1] != strings.Split(before, "\n--\n")[1] {
		t.Fatalf("app's own work changed:\nbefore:\n%s\nafter:\n%s", before, got)
	}
	adoptGit(t, app, "rev-parse", "--verify", "elsewhere")
	adoptGit(t, app, "rev-parse", "--verify", "refs/tags/later")
	if after := adoptTestState(t, other); after != otherBefore {
		t.Fatalf("the other collection changed:\nbefore:\n%s\nafter:\n%s", otherBefore, after)
	}
}

func TestPromotionFingerprintLeavesOutRemoteTrackingRefs(t *testing.T) {
	f := newPromoteFixture(t, false)
	app := filepath.Join(f.source, "app")
	_, local, _, err := adoptFingerprint(app, true)
	if err != nil {
		t.Fatal(err)
	}
	_, all, _, err := adoptFingerprint(app, false)
	if err != nil {
		t.Fatal(err)
	}
	upstream := filepath.Join(f.base, "upstream-app")
	adoptGit(t, f.base, "clone", "-q", filepath.Join(f.base, "remotes", "app.git"), upstream)
	adoptGit(t, upstream, "commit", "-q", "--allow-empty", "-m", "later")
	adoptGit(t, upstream, "push", "-q", "origin", "main")
	adoptGit(t, app, "fetch", "-q", "origin")
	_, localFetched, _, err := adoptFingerprint(app, true)
	if err != nil {
		t.Fatal(err)
	}
	_, allFetched, _, err := adoptFingerprint(app, false)
	if err != nil {
		t.Fatal(err)
	}
	if localFetched != local || allFetched == all {
		t.Fatalf("a fetch that moves only origin/main: local %v, every ref %v", localFetched != local, allFetched != all)
	}
	adoptGit(t, app, "branch", "-q", "moved", "HEAD")
	if _, localMoved, _, err := adoptFingerprint(app, true); err != nil || localMoved == local {
		t.Fatalf("a new local branch did not change the local fingerprint: %v", err)
	}
}
