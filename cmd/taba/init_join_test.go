package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

func leaveCollectionEnv(t *testing.T, collection string) {
	t.Helper()
	for name := range loadGeneratedEnv(t, collection) {
		if strings.HasSuffix(name, "_CONFIG_ROOT") {
			t.Setenv(name, "")
		}
	}
}

func TestInitPromotesAFolderOfAdHocCollectionsTogether(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	leaveCollectionEnv(t, source)
	if _, _, err := initCLI(t, workspace, "new", "--standalone", "other", "api", "--json"); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(workspace, "other")
	git(t, filepath.Join(other, "api"), "switch", "-q", "-c", "other-work")

	out, _, err := initCLI(t, workspace, "doctor")
	if err != nil || !strings.Contains(out, "2 ad-hoc collections (other, source)") || !strings.Contains(out, "init --promote --dry-run") {
		t.Fatalf("doctor in the folder: %v\n%s", err, out)
	}
	out, _, err = initCLI(t, workspace, "init", "--json")
	if plan := decodeInit(t, out).Data; err == nil || plan.Place != taba.InitAdHocFolder || !plan.Offers(taba.InitPromote) {
		t.Fatalf("init in the folder without a choice: %v %+v", err, plan)
	}
	before := treeOf(t, workspace)
	out, _, err = initCLI(t, workspace, "init", "--promote", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	plan := decodeInit(t, out).Data
	if plan.Promote == nil || plan.Promote.Layout != taba.PromoteParent || plan.Promote.Root != workspace || len(plan.Joins) != 1 {
		t.Fatalf("plan: %+v, joins %+v", plan.Promote, plan.Joins)
	}
	if after := treeOf(t, workspace); !slices.Equal(before, after) {
		t.Fatal("the dry run changed files")
	}
	loadGeneratedEnv(t, other)
	text, _, err := initCLI(t, other, "init", "--promote", "--dry-run")
	if err != nil || !strings.Contains(text, "Promote 2 ad-hoc collections into a project at "+workspace) || !strings.Contains(text, "other and source, each staying in place") {
		t.Fatalf("the plan from inside a sibling is not the group plan: %v\n%s", err, text)
	}
	if out, _, err = initCLI(t, other, "init", "--promote", "--yes"); err != nil || !strings.Contains(out, "joined: ") {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	for _, dir := range []string{source, other} {
		if root := memberOf(t, dir); root != workspace {
			t.Fatalf("%s belongs to %s", dir, root)
		}
	}
	if branch := git(t, filepath.Join(other, "api"), "branch", "--show-current"); branch != "other-work" {
		t.Fatalf("other's api is on %q", branch)
	}
}

func TestInitJoinsALaterAdHocCollection(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	if _, _, err := initCLI(t, source, "init", "--promote", "--yes"); err != nil {
		t.Fatal(err)
	}
	leaveCollectionEnv(t, source)
	if _, _, err := initCLI(t, workspace, "new", "--standalone", "late", "api", "--json"); err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(workspace, "late")
	out, _, err := initCLI(t, late, "init", "--json")
	if plan := decodeInit(t, out).Data; plan.Place != taba.InitAdHocCollection || !plan.Offers(taba.InitJoin) || plan.Offers(taba.InitPromote) {
		t.Fatalf("an ad-hoc collection in a project root: %v %+v", err, plan)
	}
	if _, _, err := initCLI(t, late, "init", "--promote", "--dry-run"); err == nil || !strings.Contains(err.Error(), "--join") {
		t.Fatalf("--promote inside a project root: %v", err)
	}
	if _, _, err := initCLI(t, late, "init", "--join", "--collection", "x", "--dry-run"); err == nil {
		t.Fatal("--collection was accepted with --join")
	}
	out, _, err = initCLI(t, workspace, "doctor")
	if err != nil || !strings.Contains(out, "init --join --dry-run") {
		t.Fatalf("doctor at the project root: %v\n%s", err, out)
	}
	out, _, err = initCLI(t, workspace, "init", "--join", "--dry-run", "--json")
	if plan := decodeInit(t, out).Data; err != nil || len(plan.Joins) != 1 || plan.Joins[0].Collection != late {
		t.Fatalf("join plan from the root: %v %+v", err, plan.Joins)
	}
	if out, _, err = initCLI(t, late, "init", "--join", "--yes"); err != nil || !strings.Contains(out, "done: joined late") {
		t.Fatalf("join: %v\n%s", err, out)
	}
	if root := memberOf(t, late); root != workspace {
		t.Fatalf("late belongs to %s", root)
	}
}

func TestDoctorNamesTheAdHocSiblingsAndASecretsRootApart(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	leaveCollectionEnv(t, source)
	shared := filepath.Join(workspace, ".config")
	for _, name := range []string{"one", "two", "three"} {
		if _, _, err := initCLI(t, workspace, "new", "--standalone", name, "api", "--json"); err != nil {
			t.Fatal(err)
		}
		if name == "three" {
			continue
		}
		dir := filepath.Join(workspace, name)
		config, err := os.ReadDir(filepath.Join(dir, taba.AdHocConfigDir))
		if err != nil {
			t.Fatal(err)
		}
		settings := filepath.Join(dir, taba.AdHocConfigDir, "taba.toml")
		for _, e := range config {
			if strings.HasSuffix(e.Name(), ".toml") {
				settings = filepath.Join(dir, taba.AdHocConfigDir, e.Name())
			}
		}
		writeFile(t, settings, "[secrets]\nroot = \""+shared+"\"\nallow_external = true\n")
		if _, err := taba.RepairGeneratedEnvironment(dir, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(source, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	doctor := func(name string) []map[string]any {
		t.Helper()
		c, err := taba.OpenCollection(filepath.Join(workspace, name))
		if err != nil {
			t.Fatal(err)
		}
		return adHocChecks(c)
	}
	group := "one of 4 ad-hoc collections in " + workspace + " that promotion takes together (one, source, three, two)"
	for _, name := range []string{"one", "source", "three"} {
		if checks := doctor(name); checks[0]["ok"] != false || !strings.Contains(checks[0]["detail"].(string), group) || !strings.Contains(checks[0]["detail"].(string), "init --promote --dry-run") {
			t.Fatalf("%s ad-hoc row: %+v", name, checks[0])
		}
	}
	checks := doctor("source")
	if len(checks) != 2 || checks[1]["name"] != "secrets-root" || !strings.Contains(checks[1]["detail"].(string), "source uses "+filepath.Join(source, ".config")+", not the shared "+shared) {
		t.Fatalf("source secrets-root row: %+v", checks)
	}
	missing := filepath.Join(workspace, "three", ".config")
	checks = doctor("three")
	if len(checks) != 2 || checks[1]["detail"] != "three has no secrets root (default "+missing+" does not exist): it gets none of the credentials in the shared folder "+shared+"; name the shared folder as its [secrets].root or promote the collections together" {
		t.Fatalf("three secrets-root row: %+v", checks)
	}
	for _, name := range []string{"one", "two"} {
		if checks := doctor(name); len(checks) != 1 {
			t.Fatalf("%s uses the shared folder but got: %+v", name, checks)
		}
	}
}

func TestStatusHeaderSaysAdHoc(t *testing.T) {
	snapshot := taba.StatusSnapshot{Collection: "task", AdHoc: true}
	if table := statusTable(snapshot, true, 120); !strings.Contains(strings.SplitN(table, "\n", 2)[0], "task · "+taba.StatusAdHocLabel) {
		t.Fatalf("table header:\n%s", table)
	}
	if markdown := snapshot.Markdown(); !strings.Contains(markdown, taba.StatusAdHocNote) {
		t.Fatalf("markdown:\n%s", markdown)
	}
	model := statusTUIModel{snapshot: snapshot}
	if header := model.headerLine(); !strings.Contains(header, "task · "+taba.StatusAdHocLabel) {
		t.Fatalf("TUI header: %s", header)
	}
	model.all = true
	if header := model.headerLine(); strings.Contains(header, taba.StatusAdHocLabel) {
		t.Fatalf("a workspace sweep is labelled ad-hoc: %s", header)
	}
	snapshot.AdHoc = false
	if table := statusTable(snapshot, true, 120); strings.Contains(table, taba.StatusAdHocLabel) {
		t.Fatalf("a member collection is labelled ad-hoc:\n%s", table)
	}
}

func TestInitTextListsEveryBlocker(t *testing.T) {
	text := initText(taba.InitPlan{Choice: taba.InitPromote, Blocking: []string{".bare/stray.git: not the owner of a repository of these collections; move it out", "other: its setting status.return_merged = true conflicts with status.return_merged = false from source"}})
	if !strings.Contains(text, "In the way:\n  .bare/stray.git: not the owner") || !strings.Contains(text, "\n  other: its setting status.return_merged") {
		t.Fatalf("the blockers are not listed one per line:\n%s", text)
	}
	text = initText(taba.InitPlan{Choice: taba.InitPromote, Promote: &taba.PromotePlan{
		Layout:        taba.PromoteMoveDown,
		Source:        "/example/ws/source",
		InTheWay:      []taba.PromoteEntry{{Entry: "notes.txt", Detail: "not a collection, move it out"}},
		GroupBlocking: []string{"other: its setting status.return_merged = true conflicts with status.return_merged = false from source"},
	}})
	if !strings.Contains(text, "because of:\n  notes.txt: not a collection, move it out\n  other: its setting status.return_merged") {
		t.Fatalf("what keeps the group from promoting in place is not listed together:\n%s", text)
	}
}
