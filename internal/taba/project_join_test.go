package taba

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func joinTestRemote(t *testing.T, base, name string) string {
	t.Helper()
	remote := filepath.Join(base, "remotes", name+".git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	adoptGit(t, remote, "init", "-q", "--bare", "-b", "main")
	seed := filepath.Join(base, "seed-"+name)
	adoptGit(t, base, "clone", "-q", remote, seed)
	fixtureFile(t, filepath.Join(seed, ".gitignore"), ".env\n", 0o644)
	adoptGit(t, seed, "add", "-A")
	adoptGit(t, seed, "commit", "-q", "-m", "initial")
	adoptGit(t, seed, "push", "-q", "origin", "main")
	return remote
}

func joinTestCommit(t *testing.T, worktree, branch, file string) {
	t.Helper()
	adoptGit(t, worktree, "switch", "-q", "-c", branch)
	fixtureFile(t, filepath.Join(worktree, file), branch+"\n", 0o644)
	adoptGit(t, worktree, "add", file)
	adoptGit(t, worktree, "commit", "-q", "-m", branch)
}

func joinTestAdd(t *testing.T, collection, spec string) {
	t.Helper()
	c, err := OpenCollection(collection)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := c.RegisterAdHocRepo(AdHocRepoOptions{Spec: spec, Target: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddRepositories(AddRepoOptions{Repos: []string{repo.Name}}); err != nil {
		t.Fatal(err)
	}
}

func joinTestLink(t *testing.T, collection string) {
	t.Helper()
	c, err := OpenCollection(collection)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.LinkSecrets(SecretLinkOptions{}); err != nil {
		t.Fatal(err)
	}
}

func joinTestHead(t *testing.T, dir string) string {
	t.Helper()
	return adoptGit(t, dir, "rev-parse", "HEAD") + " " + adoptGit(t, dir, "branch", "--show-current") + "\n" + adoptGit(t, dir, "status", "--porcelain=v1", "--untracked-files=all")
}

func joinTestCommonDir(t *testing.T, worktree string) string {
	t.Helper()
	return adoptGit(t, worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

func joinTestSnapshot(t *testing.T, dir string) string {
	t.Helper()
	var paths []string
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !strings.Contains(path, string(filepath.Separator)+".git") {
			paths = append(paths, path)
		}
		return nil
	})
	return strings.Join(paths, "\n")
}

func TestPromotionJoinsTheSiblingsWithTheirWork(t *testing.T) {
	f := newPromoteFixture(t, false)
	lib := joinTestRemote(t, f.base, "lib")
	joinTestAdd(t, f.other, "file://"+lib)
	joinTestCommit(t, filepath.Join(f.other, "app"), "other-work", "other.txt")
	fixtureFile(t, filepath.Join(f.other, "app", "scratch.txt"), "uncommitted\n", 0o644)
	fixtureFile(t, filepath.Join(f.other, ".config", "app", ".env"), "TOKEN=fixture\n", 0o600)
	fixtureFile(t, filepath.Join(f.other, ".config", "lib", ".env"), "LIB=1\n", 0o600)
	fixtureFile(t, filepath.Join(f.other, ".config", "gh", "hosts.yml"), "github.com: {}\n", 0o600)
	joinTestLink(t, f.other)
	appBefore := adoptTestState(t, filepath.Join(f.other, "app"))
	libBefore := joinTestHead(t, filepath.Join(f.other, "lib"))

	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Joins) != 1 || plan.Joins[0].Name != "other" || !plan.Joins[0].OwnSecrets {
		t.Fatalf("joins: %+v", plan.Joins)
	}
	if i := slices.IndexFunc(plan.Joins[0].Repos, func(r JoinRepo) bool { return r.Name == "lib" }); i < 0 || !plan.Joins[0].Repos[i].Added || !plan.Joins[0].Repos[i].Mirror {
		t.Fatalf("lib is not planned as a new repository with its own mirror: %+v", plan.Joins[0].Repos)
	}
	if !slices.ContainsFunc(plan.Steps, func(s InitStep) bool { return s.Action == "join" && s.Path == f.other }) {
		t.Fatalf("the plan does not show other joining: %+v", plan.Steps)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	root := f.workspace
	if location, err := DiscoverLocation(f.other); err != nil || location.Kind != LocationCollection || location.Project.Root != root {
		t.Fatalf("other is not a member: %v %+v", err, location)
	}
	if after := adoptTestState(t, filepath.Join(f.other, "app")); after != appBefore {
		t.Fatalf("other's app changed:\nbefore:\n%s\nafter:\n%s", appBefore, after)
	}
	if after := joinTestHead(t, filepath.Join(f.other, "lib")); after != libBefore {
		t.Fatalf("other's lib changed:\nbefore:\n%s\nafter:\n%s", libBefore, after)
	}
	for _, repo := range []string{"app", "lib"} {
		if common := joinTestCommonDir(t, filepath.Join(f.other, repo)); common != filepath.Join(root, ".bare", repo+".git") {
			t.Fatalf("other's %s hangs off %s", repo, common)
		}
	}
	inspection, err := InspectProject(root, true)
	if err != nil || len(inspection.Repos) != 3 {
		t.Fatalf("the project registry does not list app, web and lib: %v %+v", err, inspection.Repos)
	}
	for _, rel := range []string{"app/.env", "lib/.env", "gh/hosts.yml"} {
		if _, err := os.Stat(filepath.Join(root, ".config", rel)); err != nil {
			t.Fatalf("%s did not join the project's secrets root: %v", rel, err)
		}
	}
	for _, repo := range []string{"app", "lib"} {
		if target, err := os.Readlink(filepath.Join(f.other, repo, ".env")); err != nil || target != filepath.Join(root, ".config", repo, ".env") {
			t.Fatalf("other's %s/.env links to %q: %v", repo, target, err)
		}
	}
	for _, gone := range []string{filepath.Join(f.other, ".config"), filepath.Join(f.other, AdHocConfigDir), filepath.Join(f.other, joinStaging)} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s is left over: %v", gone, err)
		}
	}
	if c, err := OpenCollection(f.other); err != nil || !c.LocalProject() || !sameCanonicalPath(c.ConfigRoot, filepath.Join(root, ".config")) {
		t.Fatalf("other does not open as a member with the project's secrets root: %v", err)
	}
}

func TestJoinAddsALaterAdHocCollection(t *testing.T) {
	f := newPromoteFixture(t, false)
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	late, lateApp := joinTestLate(t, f)
	before := joinTestHead(t, lateApp)
	stash := adoptGit(t, lateApp, "rev-parse", "refs/stash")

	detected, err := DetectInit(late)
	if err != nil || detected.Place != InitAdHocCollection || !detected.Offers(InitJoin) || detected.Offers(InitPromote) {
		t.Fatalf("inside a project root an ad-hoc collection should offer --join only: %v %+v", err, detected)
	}
	if detected, err := DetectInit(f.workspace); err != nil || detected.Place != InitProjectRoot || !detected.Offers(InitJoin) {
		t.Fatalf("the project root should offer --join: %v %+v", err, detected)
	}
	dry, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitJoin, DryRun: true})
	if err != nil || len(dry.Joins) != 1 || dry.Joins[0].Collection != late {
		t.Fatalf("dry run from the root: %v %+v", err, dry.Joins)
	}
	if _, err := ApplyInit(dry); err != nil {
		t.Fatal(err)
	}
	if location, _ := DiscoverLocation(late); location.Kind != LocationAdHoc {
		t.Fatal("a dry run joined")
	}
	plan, err = PlanInit(InitOptions{Dir: late, Choice: InitJoin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	checkLateJoined(t, f, late, lateApp, before, stash)
}

func joinTestLate(t *testing.T, f promoteFixture) (string, string) {
	t.Helper()
	late := filepath.Join(f.workspace, "late")
	if _, err := InitAdHoc(late); err != nil {
		t.Fatal(err)
	}
	joinTestAdd(t, late, "file://"+filepath.Join(f.base, "remotes", "app.git"))
	app := filepath.Join(late, "app")
	if common := joinTestCommonDir(t, app); common != f.appOwner {
		t.Fatalf("late's app hangs off %s, not the per-user owner", common)
	}
	joinTestCommit(t, app, "late-work", "late.txt")
	fixtureFile(t, filepath.Join(app, "stashed.txt"), "stashed\n", 0o644)
	adoptGit(t, app, "add", "stashed.txt")
	adoptGit(t, app, "stash", "push", "-q", "-m", "late stash")
	fixtureFile(t, filepath.Join(app, "staged.txt"), "staged\n", 0o644)
	adoptGit(t, app, "add", "staged.txt")
	return late, app
}

func checkLateJoined(t *testing.T, f promoteFixture, late, app, before, stash string) {
	t.Helper()
	owner := filepath.Join(f.workspace, ".bare", "app.git")
	if location, err := DiscoverLocation(late); err != nil || location.Kind != LocationCollection {
		t.Fatalf("late is not a member: %v %+v", err, location)
	}
	if common := joinTestCommonDir(t, app); common != owner {
		t.Fatalf("late's app hangs off %s", common)
	}
	if after := joinTestHead(t, app); after != before {
		t.Fatalf("late's app changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if got := adoptGit(t, f.workspace, "--git-dir="+owner, "log", "-g", "--format=%H", "refs/stash"); !strings.Contains(got, stash) {
		t.Fatalf("late's stash %s is not in the project's owner:\n%s", stash, got)
	}
	adoptGit(t, f.workspace, "--git-dir="+owner, "rev-parse", "--verify", "late-work")
	adoptGit(t, f.workspace, "--git-dir="+owner, "rev-parse", "--verify", "feature")
	if entries, _ := os.ReadDir(filepath.Join(f.appOwner, "worktrees")); len(entries) != 0 {
		t.Fatalf("the per-user owner still has worktrees: %v", entries)
	}
	for _, gone := range []string{filepath.Join(late, AdHocConfigDir), filepath.Join(late, joinStaging)} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s is left over: %v", gone, err)
		}
	}
	if again, err := DetectInit(f.workspace); err != nil || again.Offers(InitJoin) {
		t.Fatalf("nothing should be left to join: %v %+v", err, again.Options)
	}
}

func TestJoinResumesAfterEveryStep(t *testing.T) {
	if testing.Short() {
		t.Skip("replays a whole join once per interruption point")
	}
	for _, step := range []string{"registry", "owner", "relink", "linked", "secrets", "verified", "member", "cleaned"} {
		t.Run(step, func(t *testing.T) {
			f := newPromoteFixture(t, false)
			plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ApplyInit(plan); err != nil {
				t.Fatal(err)
			}
			late, app := joinTestLate(t, f)
			before := joinTestHead(t, app)
			stash := adoptGit(t, app, "rev-parse", "refs/stash")
			plan, err = PlanInit(InitOptions{Dir: late, Choice: InitJoin})
			if err != nil {
				t.Fatal(err)
			}
			stop := errors.New("interrupted")
			joinCheckpoint = func(at string) error {
				if at == step {
					return stop
				}
				return nil
			}
			t.Cleanup(func() { joinCheckpoint = func(string) error { return nil } })
			if _, err := ApplyInit(plan); !errors.Is(err, stop) {
				t.Fatalf("not interrupted at %s: %v", step, err)
			}
			joinCheckpoint = func(string) error { return nil }
			for _, dir := range []string{late, app} {
				detected, err := DetectInit(dir)
				if err != nil || !detected.Resumed || !detected.Offers(InitJoin) {
					t.Fatalf("interrupted join not recognized from %s: %v %+v", dir, err, detected)
				}
			}
			if plan, err = PlanInit(InitOptions{Dir: app, Choice: InitJoin}); err != nil {
				t.Fatal(err)
			}
			if _, err := ApplyInit(plan); err != nil {
				t.Fatalf("rerun: %v", err)
			}
			checkLateJoined(t, f, late, app, before, stash)
		})
	}
}

func TestGroupPromotionRefusesConflictsBeforeChangingAnything(t *testing.T) {
	cases := map[string]struct {
		setup func(t *testing.T, f promoteFixture)
		want  string
	}{
		"one name for two remotes": {func(t *testing.T, f promoteFixture) {
			registry := filepath.Join(f.other, AdHocConfigDir, adHocRegistryFile)
			data := strings.Replace(string(mustRead(t, registry)), "remotes/app.git", "remotes/elsewhere/app.git", 1)
			fixtureFile(t, registry, data, 0o644)
		}, "it registers app as"},
		"a secret that differs at one path": {func(t *testing.T, f promoteFixture) {
			fixtureFile(t, filepath.Join(f.other, ".config", "app", ".env"), "TOKEN=other\n", 0o600)
		}, "differs from"},
		"a setting two members set differently": {func(t *testing.T, f promoteFixture) {
			fixtureFile(t, mustConfigInput(filepath.Join(f.other, AdHocConfigDir)), "[status]\nreturn_merged = true\n", 0o644)
		}, "other: its setting status.return_merged = true conflicts with status.return_merged = false from source"},
		"a branch that moved apart": {func(t *testing.T, f promoteFixture) {
			web2 := joinTestSecondWeb(t, f)
			joinTestCommit(t, f.webCheckout, "topic", "a.txt")
			adoptGit(t, f.webCheckout, "switch", "-q", "main")
			joinTestCommit(t, web2, "topic", "b.txt")
			adoptGit(t, web2, "switch", "-q", "main")
			joinTestAdd(t, f.other, web2)
		}, "neither contains the other"},
		"one branch checked out twice": {func(t *testing.T, f promoteFixture) {
			web2 := joinTestSecondWeb(t, f)
			joinTestAdd(t, f.other, web2)
			adoptGit(t, filepath.Join(f.source, "web"), "switch", "-q", "-c", "topic")
			adoptGit(t, filepath.Join(f.other, "web"), "switch", "-q", "-c", "topic")
		}, "is checked out both in"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPromoteFixture(t, false)
			c.setup(t, f)
			before := joinTestSnapshot(t, f.workspace)
			plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "Nothing was changed") {
				t.Fatalf("not refused with %q: %v %+v", c.want, err, plan.Blocking)
			}
			if after := joinTestSnapshot(t, f.workspace); after != before {
				t.Fatal("a refused plan changed files")
			}
		})
	}
}

func joinTestSecondWeb(t *testing.T, f promoteFixture) string {
	t.Helper()
	web2 := filepath.Join(f.base, "code", "web2")
	adoptGit(t, f.base, "clone", "-q", filepath.Join(f.base, "remotes", "web.git"), web2)
	return web2
}

func TestPromotionNamesWhatIsInTheWay(t *testing.T) {
	f := newPromoteFixture(t, true)
	adoptGit(t, f.base, "clone", "-q", "--bare", filepath.Join(f.base, "remotes", "web.git"), filepath.Join(f.workspace, ".bare", "stray.git"))
	fixtureFile(t, filepath.Join(f.workspace, ".config", "unrelated"), "x\n", 0o600)
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Promote
	if p.Layout != PromoteMoveDown {
		t.Fatalf("layout %s", p.Layout)
	}
	want := map[string]string{
		"notes.txt":                         "not a collection, move it out",
		filepath.Join(".bare", "stray.git"): "not the owner of a repository of these collections; move it out",
		".config":                           "a secrets root none of the collections here uses",
	}
	for entry, detail := range want {
		if !slices.ContainsFunc(p.InTheWay, func(e PromoteEntry) bool { return e.Entry == entry && strings.HasPrefix(e.Detail, detail) }) {
			t.Fatalf("%s is not named with %q: %+v", entry, detail, p.InTheWay)
		}
	}
	folder, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if folder.Place != InitAdHocFolder || err == nil || !strings.Contains(err.Error(), "notes.txt: not a collection, move it out") {
		t.Fatalf("from the folder: %v %+v", err, folder.Blocking)
	}
}

func TestPromotionTakesASiblingsOwnerAlong(t *testing.T) {
	f := newPromoteFixture(t, false)
	along := filepath.Join(f.workspace, ".bare", "web.git")
	adoptGit(t, f.base, "clone", "-q", "--bare", filepath.Join(f.base, "remotes", "web.git"), along)
	joinTestAdd(t, f.other, along)
	libOwner := filepath.Join(f.workspace, ".bare", "lib.git")
	adoptGit(t, f.base, "clone", "-q", "--mirror", joinTestRemote(t, f.base, "lib"), libOwner)
	joinTestAdd(t, f.other, libOwner)
	joinTestCommit(t, filepath.Join(f.other, "web"), "along-work", "along.txt")
	sourceWeb, otherWeb := filepath.Join(f.source, "web"), filepath.Join(f.other, "web")
	sourceBefore, otherBefore := joinTestHead(t, sourceWeb), adoptTestState(t, otherWeb)

	folder, err := DetectInit(f.workspace)
	if err != nil || folder.Place != InitAdHocFolder || !folder.Offers(InitPromote) {
		t.Fatalf("the folder of ad-hoc collections: %v %+v", err, folder)
	}
	plan, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Promote
	if p.Layout != PromoteParent || p.Root != f.workspace || len(plan.Joins) != 1 {
		t.Fatalf("plan from the folder: %+v, joins %+v", p, plan.Joins)
	}
	if len(p.Along) != 2 || !slices.ContainsFunc(p.Along, func(e PromoteEntry) bool {
		return e.Entry == filepath.Join(".bare", "web.git") && strings.Contains(e.Detail, "takes it along")
	}) {
		t.Fatalf("the sibling's owner is not taken along: %+v", p.Along)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	if got := adoptGit(t, f.workspace, "--git-dir="+libOwner, "config", "--get-all", "remote.origin.fetch"); got != "+refs/heads/*:refs/remotes/origin/*" {
		t.Fatalf("the mirror taken along for a repository only other has fetches %q", got)
	}
	if _, err := gitOutput("--git-dir="+libOwner, "config", "--get", "remote.origin.mirror"); err == nil {
		t.Fatal("the owner taken along is still a mirror")
	}
	for _, worktree := range []string{sourceWeb, otherWeb} {
		if common := joinTestCommonDir(t, worktree); common != along {
			t.Fatalf("%s hangs off %s, not the owner taken along", worktree, common)
		}
	}
	if after := joinTestHead(t, sourceWeb); after != sourceBefore {
		t.Fatalf("source's web changed:\nbefore:\n%s\nafter:\n%s", sourceBefore, after)
	}
	if after := adoptTestState(t, otherWeb); strings.Split(after, "\n--\n")[1] != strings.Split(otherBefore, "\n--\n")[1] {
		t.Fatalf("other's web changed:\nbefore:\n%s\nafter:\n%s", otherBefore, after)
	}
	adoptGit(t, f.workspace, "--git-dir="+along, "rev-parse", "--verify", "along-work")
	if got := adoptGit(t, f.workspace, "--git-dir="+along, "config", "--get-all", "remote.origin.fetch"); got != "+refs/heads/*:refs/remotes/origin/*" {
		t.Fatalf("the owner taken along fetches %q", got)
	}
	if got := adoptGit(t, f.webCheckout, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Fatalf("the user's checkout still lists source's worktree:\n%s", got)
	}
	for _, dir := range []string{f.source, f.other} {
		if location, err := DiscoverLocation(dir); err != nil || location.Kind != LocationCollection {
			t.Fatalf("%s is not a member: %v %+v", dir, err, location)
		}
	}
}

func TestStatusSnapshotSaysAdHocUntilPromoted(t *testing.T) {
	f := newPromoteFixture(t, false)
	snapshotOf := func(dir string) (StatusSnapshot, string) {
		t.Helper()
		c, err := OpenCollection(dir)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := c.StatusLocalSnapshot(false)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot, string(data)
	}
	if snapshot, data := snapshotOf(f.source); !snapshot.AdHoc || !strings.Contains(data, `"ad_hoc":true`) {
		t.Fatalf("an ad-hoc collection is not reported ad-hoc: %s", data)
	}
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{f.source, f.other} {
		if c, err := OpenCollection(dir); err != nil || c.AdHoc {
			t.Fatalf("%s still opens as ad-hoc after promotion: %v", dir, err)
		}
	}
}

func TestPromotionMovesTheLinksOfASiblingSharingItsSecretsRoot(t *testing.T) {
	f := newPromoteFixture(t, false)
	shared := filepath.Join(f.source, ".config")
	fixtureFile(t, mustConfigInput(filepath.Join(f.other, AdHocConfigDir)), "[secrets]\nroot = \""+shared+"\"\nallow_external = true\n", 0o644)
	if _, err := RepairGeneratedEnvironment(f.other, false); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(shared, "app", ".env"), "TOKEN=fixture\n", 0o600)
	joinTestLink(t, f.other)
	link := filepath.Join(f.other, "app", ".env")
	if target, err := os.Readlink(link); err != nil || target != filepath.Join(shared, "app", ".env") {
		t.Fatalf("fixture: other's app/.env links to %q: %v", target, err)
	}
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(link); err != nil || target != filepath.Join(f.workspace, ".config", "app", ".env") {
		t.Fatalf("other's app/.env links to %q after promotion: %v", target, err)
	}
	if data, err := os.ReadFile(link); err != nil || string(data) != "TOKEN=fixture\n" {
		t.Fatalf("other's app/.env does not resolve: %q %v", data, err)
	}
}

func joinTestDropOwner(t *testing.T, collection, repo string) {
	t.Helper()
	registry := filepath.Join(collection, AdHocConfigDir, adHocRegistryFile)
	var kept []string
	entry := ""
	for _, line := range strings.SplitAfter(string(mustRead(t, registry)), "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "- name: ") || strings.HasPrefix(trimmed, "name: ") {
			entry = strings.TrimSpace(strings.SplitN(trimmed, "name: ", 2)[1])
		}
		if entry == repo && strings.HasPrefix(strings.TrimSpace(line), "owner:") {
			continue
		}
		kept = append(kept, line)
	}
	fixtureFile(t, registry, strings.Join(kept, ""), 0o644)
	c, err := OpenCollection(collection)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := c.Repository(repo); err != nil || r.Owner != "" {
		t.Fatalf("the fixture still records an owner for %s: %v %+v", repo, err, r)
	}
}

func TestPromotionTakesAlongAnOwnerOnlyTheCheckoutNames(t *testing.T) {
	f := newPromoteFixture(t, false)
	libOwner := filepath.Join(f.workspace, ".bare", "lib.git")
	adoptGit(t, f.base, "clone", "-q", "--mirror", joinTestRemote(t, f.base, "lib"), libOwner)
	joinTestAdd(t, f.source, libOwner)
	joinTestAdd(t, f.other, libOwner)
	joinTestDropOwner(t, f.source, "lib")
	joinTestDropOwner(t, f.other, "lib")
	sourceLib, otherLib := filepath.Join(f.source, "lib"), filepath.Join(f.other, "lib")
	joinTestCommit(t, otherLib, "other-lib-work", "lib.txt")
	before := joinTestHead(t, otherLib)

	plan, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote, DryRun: true})
	if err != nil {
		t.Fatalf("an owner the checkouts use is refused: %v %+v", err, plan.Blocking)
	}
	p := plan.Promote
	if !slices.ContainsFunc(p.Along, func(e PromoteEntry) bool {
		return e.Entry == filepath.Join(".bare", "lib.git") && strings.Contains(e.Detail, "takes it along") && strings.Contains(e.Detail, "source") && strings.Contains(e.Detail, "other")
	}) {
		t.Fatalf("the owner is not listed as taken along: %+v", p.Along)
	}
	for _, worktree := range []string{sourceLib, otherLib} {
		if !slices.ContainsFunc(plan.Steps, func(s InitStep) bool {
			return s.Action == "note" && s.Path == worktree && strings.Contains(s.Detail, libOwner) && strings.Contains(s.Detail, "does not record")
		}) {
			t.Fatalf("the plan does not say %s's registry and checkout disagree: %+v", worktree, plan.Steps)
		}
	}

	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	for _, worktree := range []string{sourceLib, otherLib} {
		if common := joinTestCommonDir(t, worktree); common != libOwner {
			t.Fatalf("%s hangs off %s, not the owner taken along", worktree, common)
		}
	}
	if after := joinTestHead(t, otherLib); after != before {
		t.Fatalf("other's lib changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	adoptGit(t, f.workspace, "--git-dir="+libOwner, "rev-parse", "--verify", "other-lib-work")
	inspection, err := InspectProject(f.workspace, true)
	if err != nil || !slices.ContainsFunc(inspection.Repos, func(r ProjectRepository) bool { return r.Name == "lib" }) {
		t.Fatalf("the project registry does not list lib: %v %+v", err, inspection.Repos)
	}
}

func TestPromotionMergesSettingsOnlyOneMemberSets(t *testing.T) {
	f := newPromoteFixture(t, false)
	pin := `github:example/tool[asset_pattern=tool-*.tar.gz]`
	fixtureFile(t, mustConfigInput(filepath.Join(f.other, AdHocConfigDir)), "[status]\nreturn_merged = false\n\n[mise.tools]\n\""+pin+"\" = \"1.2.3\"\n", 0o644)
	key := `mise.tools."` + pin + `"`

	plan, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote, DryRun: true})
	if err != nil {
		t.Fatalf("an additive setting is refused: %v %+v", err, plan.Blocking)
	}
	if len(plan.Joins) != 1 || !slices.Equal(plan.Joins[0].Settings, []Setting{{Key: key, Value: `"1.2.3"`}}) {
		t.Fatalf("the pin is not planned as merged: %+v", plan.Joins)
	}
	if !slices.ContainsFunc(plan.Steps, func(s InitStep) bool {
		return s.Action == "merge" && strings.HasPrefix(s.Detail, key+` = "1.2.3" (from other)`)
	}) {
		t.Fatalf("the plan does not list the merged pin: %+v", plan.Steps)
	}
	if !slices.ContainsFunc(plan.Steps, func(s InitStep) bool {
		return s.Action == "move" && strings.HasPrefix(s.Detail, "source's registry, settings and hooks") && strings.Contains(s.Detail, "because it has the most configuration files, such as hooks, of the 2 collections here (1), and they must include every such file the others have")
	}) {
		t.Fatalf("the plan does not say whose configuration becomes the project's, and why: %+v", plan.Steps)
	}

	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	settings, err := collectionSettings(filepath.Join(f.workspace, ".taba", "config"))
	if err != nil {
		t.Fatal(err)
	}
	tools, _ := settings["mise"].(map[string]any)["tools"].(map[string]any)
	status, _ := settings["status"].(map[string]any)
	if tools[pin] != "1.2.3" || status["return_merged"] != false {
		t.Fatalf("the project's settings are not source's with other's pin merged in: %+v", settings)
	}
	for _, dir := range []string{f.source, f.other} {
		if data, err := os.ReadFile(filepath.Join(dir, "mise.toml")); err != nil || !strings.Contains(string(data), pin) {
			t.Fatalf("%s is set up without the merged pin: %v\n%s", dir, err, data)
		}
	}
}

func TestPromotionNamesEveryBlockerInOnePass(t *testing.T) {
	f := newPromoteFixture(t, false)
	adoptGit(t, f.base, "clone", "-q", "--bare", filepath.Join(f.base, "remotes", "web.git"), filepath.Join(f.workspace, ".bare", "stray.git"))
	fixtureFile(t, mustConfigInput(filepath.Join(f.other, AdHocConfigDir)), "[status]\nreturn_merged = true\n", 0o644)
	fixtureFile(t, filepath.Join(f.other, ".config", "app", ".env"), "TOKEN=other\n", 0o600)
	before := joinTestSnapshot(t, f.workspace)

	plan, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote, DryRun: true})
	if err == nil {
		t.Fatal("promoted with a stray owner, a conflicting setting and a differing secret")
	}
	for _, want := range []string{
		filepath.Join(".bare", "stray.git") + ": not the owner of a repository of these collections; move it out",
		"other: its setting status.return_merged = true conflicts with status.return_merged = false from source",
		filepath.Join(f.other, ".config", "app", ".env") + " differs from",
	} {
		if !slices.ContainsFunc(plan.Blocking, func(b string) bool { return strings.Contains(b, want) }) || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q is not named in the same pass: %v %+v", want, err, plan.Blocking)
		}
	}
	if after := joinTestSnapshot(t, f.workspace); after != before {
		t.Fatal("a refused plan changed files")
	}

	inside, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if inside.Promote.Layout != PromoteMoveDown || !slices.ContainsFunc(inside.Promote.GroupBlocking, func(b string) bool { return strings.Contains(b, "status.return_merged") }) {
		t.Fatalf("from inside a collection, what keeps the group from promoting in place is not named: %+v", inside.Promote)
	}
}

func TestGroupSourceSaysWhatDecided(t *testing.T) {
	member := func(t *testing.T, root, name, settings string, hooks int) {
		t.Helper()
		fixtureFile(t, filepath.Join(root, name, AdHocConfigDir, "taba.toml"), settings, 0o644)
		for i := range hooks {
			fixtureFile(t, filepath.Join(root, name, AdHocConfigDir, "hooks", fmt.Sprintf("hook-%d", i)), "#!/bin/sh\n", 0o755)
		}
	}
	cases := map[string]struct {
		setup        func(t *testing.T, root string)
		source, want string
	}{
		"files decide": {func(t *testing.T, root string) {
			member(t, root, "a", "x = 1\ny = 2\n", 0)
			member(t, root, "b", "", 1)
		}, "b", "it has the most configuration files, such as hooks, of the 2 collections here (1), and they must include every such file the others have"},
		"settings break a tie in files": {func(t *testing.T, root string) {
			member(t, root, "a", "x = 1\n", 1)
			member(t, root, "b", "x = 1\ny = 2\n", 1)
		}, "b", "it has as many configuration files as a (1), the most of the 2 collections here, and more settings (2); its files must include every such file the others have"},
		"no files": {func(t *testing.T, root string) {
			member(t, root, "a", "x = 1\n", 0)
			member(t, root, "b", "x = 1\ny = 2\n", 0)
		}, "b", "none of the 2 collections here has configuration files such as hooks, and it has the most settings (2)"},
		"a full tie": {func(t *testing.T, root string) {
			member(t, root, "a", "x = 1\n", 1)
			member(t, root, "b", "y = 1\n", 1)
		}, "a", "it has as many configuration files (1) and settings (1) as b, the most of the 2 collections here, and comes first by name"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			c.setup(t, root)
			if source, reason, _ := groupSource(root, []string{"b", "a"}); source != c.source || reason != c.want {
				t.Fatalf("got %s, %q", source, reason)
			}
		})
	}
}

func TestPromotionFollowsACheckoutAwayFromTheOwnerItsRegistryRecords(t *testing.T) {
	f := newPromoteFixture(t, false)
	remote := joinTestRemote(t, f.base, "lib")
	used := filepath.Join(f.base, "owners", "lib.git")
	recorded := filepath.Join(f.base, "elsewhere", "lib.git")
	adoptGit(t, f.base, "clone", "-q", "--mirror", remote, used)
	adoptGit(t, f.base, "clone", "-q", "--mirror", remote, recorded)
	joinTestAdd(t, f.source, used)
	registry := filepath.Join(f.source, AdHocConfigDir, adHocRegistryFile)
	fixtureFile(t, registry, strings.ReplaceAll(string(mustRead(t, registry)), used, recorded), 0o644)
	lib := filepath.Join(f.source, "lib")
	joinTestCommit(t, lib, "lib-work", "lib.txt")
	before := joinTestHead(t, lib)

	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatalf("a checkout off another owner than the recorded one is refused: %v %+v", err, plan.Blocking)
	}
	if !slices.ContainsFunc(plan.Steps, func(s InitStep) bool {
		return s.Action == "note" && s.Path == lib && strings.Contains(s.Detail, "uses the owner "+used+", not "+recorded+" that its registry entry records")
	}) {
		t.Fatalf("the plan does not say the checkout and its registry entry disagree: %+v", plan.Steps)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(f.workspace, ".bare", "lib.git")
	if common := joinTestCommonDir(t, lib); common != owner {
		t.Fatalf("lib hangs off %s, not the project's owner", common)
	}
	if after := joinTestHead(t, lib); after != before {
		t.Fatalf("lib changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	adoptGit(t, f.workspace, "--git-dir="+owner, "rev-parse", "--verify", "lib-work")
	if _, err := gitOutput("--git-dir="+recorded, "rev-parse", "--verify", "refs/heads/lib-work"); err == nil {
		t.Fatal("the owner the registry recorded was written to")
	}
}

func TestJoinSettingsRefusesAConflictAtApplyTime(t *testing.T) {
	project, member := filepath.Join(t.TempDir(), "project"), filepath.Join(t.TempDir(), "member")
	fixtureFile(t, filepath.Join(project, "taba.toml"), "[status]\nreturn_merged = false\n", 0o644)
	fixtureFile(t, filepath.Join(member, "taba.toml"), "[status]\nreturn_merged = true\n", 0o644)
	err := joinSettings(project, member)
	for _, want := range []string{"status.return_merged is false in " + filepath.Join(project, "taba.toml"), filepath.Join(member, "taba.toml") + " sets status.return_merged = true", "nothing was written to " + filepath.Join(project, "taba.toml"), "run init again"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal does not say %q: %v", want, err)
		}
	}
	if got := string(mustRead(t, filepath.Join(project, "taba.toml"))); got != "[status]\nreturn_merged = false\n" {
		t.Fatalf("the project's settings changed:\n%s", got)
	}
}

func TestARefusedJoinSaysItsSettingsWereMerged(t *testing.T) {
	f := newPromoteFixture(t, false)
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	late, _ := joinTestLate(t, f)
	fixtureFile(t, mustConfigInput(filepath.Join(late, AdHocConfigDir)), "[mise.tools]\nexample-tool = \"1.2.3\"\n", 0o644)
	plan, err = PlanInit(InitOptions{Dir: late, Choice: InitJoin})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(late, adoptStaging), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err == nil || !strings.Contains(err.Error(), "its settings mise.tools.example-tool are already merged into the project's") {
		t.Fatalf("the refusal does not name the settings already merged: %v", err)
	}
	settings, err := collectionSettings(filepath.Join(f.workspace, ".taba", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if tools, _ := settings["mise"].(map[string]any)["tools"].(map[string]any); tools["example-tool"] != "1.2.3" {
		t.Fatalf("the merged setting is not in the project's settings: %+v", settings)
	}
}

func TestJoinRendersMergedSettingsForTheMembersAlreadyThere(t *testing.T) {
	f := newPromoteFixture(t, false)
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	late, _ := joinTestLate(t, f)
	fixtureFile(t, mustConfigInput(filepath.Join(late, AdHocConfigDir)), "[mise.tools]\nexample-tool = \"1.2.3\"\n", 0o644)
	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitJoin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{f.source, f.other, late} {
		if data, err := os.ReadFile(filepath.Join(dir, "mise.toml")); err != nil || !strings.Contains(string(data), "example-tool") {
			t.Fatalf("%s does not render the setting merged by the join: %v\n%s", dir, err, data)
		}
	}
}

func TestJoinCompletesWhenAMemberCannotRenderMergedSettings(t *testing.T) {
	f := newPromoteFixture(t, false)
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	late, _ := joinTestLate(t, f)
	fixtureFile(t, mustConfigInput(filepath.Join(late, AdHocConfigDir)), "[mise.tools]\nexample-tool = \"1.2.3\"\n", 0o644)
	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitJoin})
	if err != nil {
		t.Fatal(err)
	}
	stuck := filepath.Join(f.other, "mise.toml")
	if err := os.Remove(stuck); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stuck, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err == nil || !strings.Contains(err.Error(), "other (") || !strings.Contains(err.Error(), "already a member, could not render the project's settings again") || !strings.Contains(err.Error(), "catch-up there") {
		t.Fatalf("the member that could not render the merged settings is not named: %v", err)
	}
	if location, err := DiscoverLocation(late); err != nil || location.Kind != LocationCollection {
		t.Fatalf("late did not join: %v %+v", err, location)
	}
	if data, err := os.ReadFile(filepath.Join(f.source, "mise.toml")); err != nil || !strings.Contains(string(data), "example-tool") {
		t.Fatalf("source does not render the merged setting: %v\n%s", err, data)
	}
}

func TestJoinWritesNoSettingWhenAnotherConflictsAtApply(t *testing.T) {
	f := newPromoteFixture(t, false)
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	late, _ := joinTestLate(t, f)
	fixtureFile(t, mustConfigInput(filepath.Join(late, AdHocConfigDir)), "[mise.tools]\nexample-tool = \"1.2.3\"\n", 0o644)
	later := filepath.Join(f.workspace, "later")
	if _, err := InitAdHoc(later); err != nil {
		t.Fatal(err)
	}
	laterConfig := mustConfigInput(filepath.Join(later, AdHocConfigDir))
	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitJoin})
	if err != nil || len(plan.Joins) != 2 {
		t.Fatalf("plan: %v %+v", err, plan.Joins)
	}
	project := mustConfigInput(filepath.Join(f.workspace, ".taba", "config"))
	before := string(mustRead(t, project))
	fixtureFile(t, laterConfig, "[status]\nreturn_merged = true\n", 0o644)
	if _, err := ApplyInit(plan); err == nil || !strings.Contains(err.Error(), "nothing was written to "+project) {
		t.Fatalf("a conflict found at apply time is not refused before writing: %v", err)
	}
	if after := string(mustRead(t, project)); after != before {
		t.Fatalf("the project's settings changed although the join was refused:\n%s", after)
	}
	fixtureFile(t, laterConfig, "", 0o644)
	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitJoin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{f.source, f.other, late, later} {
		if data, err := os.ReadFile(filepath.Join(dir, "mise.toml")); err != nil || !strings.Contains(string(data), "example-tool") {
			t.Fatalf("%s does not render the merged setting after the rerun: %v\n%s", dir, err, data)
		}
	}
}

func TestMergeSettingsNamesTheCollectionThatAddedAConflictingTable(t *testing.T) {
	project, a, b := filepath.Join(t.TempDir(), "project"), filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	fixtureFile(t, filepath.Join(project, "taba.toml"), "[status]\nreturn_merged = false\n", 0o644)
	fixtureFile(t, filepath.Join(a, "taba.toml"), "[mise.tools]\nexample-tool = \"1.2.3\"\n", 0o644)
	fixtureFile(t, filepath.Join(b, "taba.toml"), "[mise]\ntools = \"none\"\n", 0o644)
	_, err := mergeSettings(project, []string{a, b})
	if err == nil || !strings.Contains(err.Error(), "the setting mise.tools is a table in "+filepath.Join(a, "taba.toml")+", while "+filepath.Join(b, "taba.toml")+" sets mise.tools = \"none\"") {
		t.Fatalf("the refusal does not name the collection that added the table: %v", err)
	}
	if got := string(mustRead(t, filepath.Join(project, "taba.toml"))); got != "[status]\nreturn_merged = false\n" {
		t.Fatalf("the project's settings changed:\n%s", got)
	}
}

func TestJoinRendersSettingsAnEarlierRunMerged(t *testing.T) {
	f := newPromoteFixture(t, false)
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	late, _ := joinTestLate(t, f)
	lateConfig := filepath.Join(late, AdHocConfigDir)
	fixtureFile(t, mustConfigInput(lateConfig), "[mise.tools]\nexample-tool = \"1.2.3\"\n", 0o644)
	project := mustConfigInput(filepath.Join(f.workspace, ".taba", "config"))
	if err := joinSettings(filepath.Dir(project), lateConfig); err != nil {
		t.Fatal(err)
	}
	merged := string(mustRead(t, project))
	if data, _ := os.ReadFile(filepath.Join(f.source, "mise.toml")); strings.Contains(string(data), "example-tool") {
		t.Fatal("fixture: source already renders the setting an earlier run merged")
	}
	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitJoin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	if after := string(mustRead(t, project)); after != merged {
		t.Fatalf("the rerun wrote the project's settings again:\n%s", after)
	}
	for _, dir := range []string{f.source, f.other} {
		if data, err := os.ReadFile(filepath.Join(dir, "mise.toml")); err != nil || !strings.Contains(string(data), "example-tool") {
			t.Fatalf("%s does not render the setting an earlier run merged: %v\n%s", dir, err, data)
		}
	}
}

func TestPromotionComparesNothingWithAnOwnerInTheWay(t *testing.T) {
	f := newPromoteFixture(t, false)
	stray := filepath.Join(f.workspace, ".bare", "app.git")
	adoptGit(t, f.base, "clone", "-q", "--bare", filepath.Join(f.base, "remotes", "app.git"), stray)
	tree := adoptGit(t, f.base, "--git-dir="+stray, "rev-parse", "main^{tree}")
	apart := adoptGit(t, f.base, "--git-dir="+stray, "commit-tree", tree, "-m", "apart")
	adoptGit(t, f.base, "--git-dir="+stray, "update-ref", "refs/heads/feature", apart)

	plan, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote, DryRun: true})
	if err == nil || !slices.Contains(plan.Blocking, filepath.Join(".bare", "app.git")+": not the owner of a repository of these collections; move it out") {
		t.Fatalf("the unused owner is not named as in the way: %v %+v", err, plan.Blocking)
	}
	if slices.ContainsFunc(plan.Blocking, func(b string) bool { return strings.Contains(b, "neither contains the other") }) {
		t.Fatalf("branches are compared with an owner that is in the way: %+v", plan.Blocking)
	}
}
