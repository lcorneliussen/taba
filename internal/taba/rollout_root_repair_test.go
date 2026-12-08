package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rolloutRepairFixture is a workspace whose "conflict" collection sat idle
// while the control root moved: its generated env names a stale root. It
// returns the stale root and the root the receiving policy allows.
func rolloutRepairFixture(t *testing.T) (*Context, string, string) {
	t.Helper()
	c, stale := statusSweepFixture(t)
	collection := filepath.Join(c.Workspace, "conflict")
	location, err := DiscoverLocation(collection)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := (ReceivingContext{Project: location.Project, Collection: location.Collection}).resolveEnvironment(false, false)
	if err != nil {
		t.Fatal(err)
	}
	return c, stale, scope.Root
}

// rolloutRepairOptions is the rollout sweep without the steps that reach
// outside the fixture or are irrelevant to the env: tool installs, the release
// doctor, status pane reloads, and skills, MCP and secrets rendering. Agent
// state comes from panes, a stub, instead of herdr.
func rolloutRepairOptions(dryRun bool, panes CatchUpPanes) CatchUpOptions {
	opt := RolloutOptions(dryRun)
	opt.InstallTools, opt.UpgradeDoctor, opt.ReloadStatus = false, false, false
	opt.NoSkills, opt.NoMCP, opt.NoSecrets = true, true, true
	opt.Panes = panes
	return opt
}

func rolloutRepairRows(report CatchUpReport, collection string) []CatchUpRow {
	var rows []CatchUpRow
	for _, row := range report.Outcomes {
		if row.Collection == collection {
			rows = append(rows, row)
		}
	}
	return rows
}

func readFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func TestRolloutOptionsRepairGeneratedRoots664(t *testing.T) {
	if !RolloutOptions(true).RepairGeneratedRoots || !RolloutOptions(false).RepairGeneratedRoots {
		t.Fatal("rollout does not repair generated roots")
	}
}

func TestRolloutDryRunPreviewsGeneratedRootRepair664(t *testing.T) {
	c, stale, root := rolloutRepairFixture(t)
	collection := filepath.Join(c.Workspace, "conflict")
	marker := statusSweepHook(t, collection)
	before := statusSweepTree(t, collection)
	report, _ := c.CatchUp(rolloutRepairOptions(true, &fakeCatchUpPanes{}))
	rows := rolloutRepairRows(report, "conflict")
	if len(rows) != 1 || rows[0].Outcome != "planned" || rows[0].Repo != "control-root" ||
		rows[0].Reason != "would repair control root "+stale+" → "+root+"; the rest of this collection's rollout runs after the repair" {
		t.Fatalf("dry run did not preview the repair: %+v", rows)
	}
	statusSweepSameTree(t, before, statusSweepTree(t, collection))
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("dry run ran a hook in the repaired collection")
	}
	if _, err := OpenCollectionContext(t.Context(), collection); err == nil {
		t.Fatal("dry run repaired the collection")
	}
}

func TestRolloutRepairsGeneratedRootAndContinues664(t *testing.T) {
	c, stale, root := rolloutRepairFixture(t)
	collection := filepath.Join(c.Workspace, "conflict")
	local := filepath.Join(collection, ".env.collection.local")
	fixtureFile(t, local, "# mine\nEDITOR=vi\n", 0600)
	report, _ := c.CatchUp(rolloutRepairOptions(false, &fakeCatchUpPanes{}))
	rows := rolloutRepairRows(report, "conflict")
	if len(rows) < 2 || rows[0].Outcome != "repaired-root" || rows[0].Reason != "repaired control root "+stale+" → "+root {
		t.Fatalf("repair not reported first: %+v", rows)
	}
	swept, env := false, false
	for _, row := range rows[1:] {
		if row.Kind == "repo" && (row.Outcome == "updated" || row.Outcome == "current") {
			swept = true
		}
		if row.Kind == "hook" && row.Repo == "env" && row.Outcome == "ok" {
			env = true
		}
		if row.Outcome == "failed" || row.Outcome == "needs-owner" {
			t.Fatalf("repaired collection not swept cleanly: %+v", row)
		}
	}
	if !swept || !env {
		t.Fatalf("rollout did not continue through the env stage after the repair: %+v", rows)
	}
	if _, err := OpenCollectionContext(t.Context(), collection); err != nil {
		t.Fatalf("repaired collection does not open: %v", err)
	}
	if env := readFixture(t, filepath.Join(collection, ".env.collection")); strings.Contains(env, stale) {
		t.Fatalf("stale root survived the repair:\n%s", env)
	}
	if got := readFixture(t, local); got != "# mine\nEDITOR=vi\n" {
		t.Fatalf("local env rewritten: %q", got)
	}
}

func TestRolloutLeavesStaleLocalRootToOwner664(t *testing.T) {
	c, stale, _ := rolloutRepairFixture(t)
	collection := filepath.Join(c.Workspace, "conflict")
	local := filepath.Join(collection, ".env.collection.local")
	fixtureFile(t, local, "TABA_CONFIG_ROOT='"+stale+"'\n", 0600)
	generated := readFixture(t, filepath.Join(collection, ".env.collection"))
	for _, dryRun := range []bool{true, false} {
		report, _ := c.CatchUp(rolloutRepairOptions(dryRun, &fakeCatchUpPanes{}))
		rows := rolloutRepairRows(report, "conflict")
		if len(rows) != 1 || rows[0].Outcome != "needs-owner" || rows[0].Reason != catchUpOpenFailurePrefix+unreadableLocalRoot {
			t.Fatalf("dry run %v: stale local root not handed to its owner: %+v", dryRun, rows)
		}
		if report.ExitStatus != 1 {
			t.Fatalf("dry run %v: needs-owner did not fail the rollout", dryRun)
		}
		if got := readFixture(t, local); got != "TABA_CONFIG_ROOT='"+stale+"'\n" {
			t.Fatalf("local env rewritten: %q", got)
		}
		if got := readFixture(t, filepath.Join(collection, ".env.collection")); got != generated {
			t.Fatalf("generated env repaired beside a stale local root:\n%s", got)
		}
	}
}

func TestRolloutKeepsRefusalWhenGeneratedRootsDisagree664(t *testing.T) {
	c, _, _ := rolloutRepairFixture(t)
	collection := filepath.Join(c.Workspace, "conflict")
	env := filepath.Join(collection, ".env.collection")
	other := filepath.Join(t.TempDir(), "other-root")
	if err := os.Mkdir(other, 0755); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, env, readFixture(t, env)+"TABA_CONFIG_ROOT='"+other+"'\n", 0644)
	generated := readFixture(t, env)
	report, _ := c.CatchUp(rolloutRepairOptions(false, &fakeCatchUpPanes{}))
	rows := rolloutRepairRows(report, "conflict")
	if len(rows) != 1 || rows[0].Outcome != "failed" || rows[0].Reason != catchUpOpenFailurePrefix+unreadableGeneratedRoot {
		t.Fatalf("ambiguous old root repaired: %+v", rows)
	}
	if got := readFixture(t, env); got != generated {
		t.Fatalf("ambiguous generated env rewritten:\n%s", got)
	}
}

func TestRolloutLeavesBusyCollectionsRootUnrepaired664(t *testing.T) {
	c, _, _ := rolloutRepairFixture(t)
	collection := filepath.Join(c.Workspace, "conflict")
	before := statusSweepTree(t, collection)
	report, _ := c.CatchUp(rolloutRepairOptions(false, &fakeCatchUpPanes{busy: map[string]string{"conflict": "working"}}))
	rows := rolloutRepairRows(report, "conflict")
	if len(rows) != 1 || rows[0].Outcome != "needs-owner" || !strings.Contains(rows[0].Reason, "agent working") {
		t.Fatalf("busy collection repaired: %+v", rows)
	}
	statusSweepSameTree(t, before, statusSweepTree(t, collection))
}

func TestOrdinaryCatchUpNeverRepairsGeneratedRoots664(t *testing.T) {
	c, _, _ := rolloutRepairFixture(t)
	collection := filepath.Join(c.Workspace, "conflict")
	before := statusSweepTree(t, collection)
	opt := rolloutRepairOptions(false, &fakeCatchUpPanes{})
	opt.RepairGeneratedRoots = false
	report, _ := c.CatchUp(opt)
	rows := rolloutRepairRows(report, "conflict")
	if len(rows) != 1 || rows[0].Outcome != "failed" || rows[0].Reason != catchUpOpenFailurePrefix+unreadableGeneratedRoot {
		t.Fatalf("catch-up without repair changed its row: %+v", rows)
	}
	statusSweepSameTree(t, before, statusSweepTree(t, collection))
}

func TestGeneratedControlRootNeedsOneOldRoot664(t *testing.T) {
	dir := t.TempDir()
	for _, tt := range []struct {
		env, want string
		ok        bool
	}{
		{"WTC_CONFIG_ROOT='/a'\nTABA_CONFIG_ROOT='/a'\n", "/a", true}, // taba:allow-wtc: the legacy root alias is still read
		{"TABA_CONFIG_ROOT=/b\n", "/b", true},
		{"WTC_CONFIG_ROOT='/a'\nTABA_CONFIG_ROOT='/b'\n", "", false}, // taba:allow-wtc: the legacy root alias is still read
		{"COLLECTION_PORT_BASE=4100\n", "", false},
	} {
		fixtureFile(t, filepath.Join(dir, ".env.collection"), tt.env, 0644)
		if got, ok := generatedControlRoot(dir); got != tt.want || ok != tt.ok {
			t.Fatalf("%q: got %q %v", tt.env, got, ok)
		}
	}
}

// rolloutRepairRendered is the generated env a fresh render of the repaired
// collection produces.
func rolloutRepairRendered(t *testing.T, collection string) string {
	t.Helper()
	target, err := OpenCollectionContext(t.Context(), collection)
	if err != nil {
		t.Fatalf("repaired collection does not open: %v", err)
	}
	data, err := target.RenderEnv()
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRolloutRepairRestoresProviderHintsWithoutEnvStage664(t *testing.T) {
	c, stale, root := rolloutRepairFixture(t)
	collection := filepath.Join(c.Workspace, "conflict")
	if err := os.MkdirAll(filepath.Join(root, "gh"), 0700); err != nil {
		t.Fatal(err)
	}
	harness := filepath.Join(collection, "harness")
	fixtureFile(t, filepath.Join(harness, "in-flight.txt"), "work in progress\n", 0644)
	fixtureGit(t, "-C", harness, "add", "in-flight.txt")
	fixtureGit(t, "-C", harness, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "detached work")
	report, _ := c.CatchUp(rolloutRepairOptions(false, &fakeCatchUpPanes{}))
	rows := rolloutRepairRows(report, "conflict")
	if len(rows) < 2 || rows[0].Outcome != "repaired-root" {
		t.Fatalf("repair not reported: %+v", rows)
	}
	for _, row := range rows {
		if row.Kind == "hook" && row.Repo == "env" {
			t.Fatalf("env stage ran for a harness left to its owner: %+v", rows)
		}
	}
	if rows[len(rows)-1].Kind == "version" {
		rows = rows[:len(rows)-1]
	}
	if last := rows[len(rows)-1]; last.Kind != "repo" || last.Outcome != "needs-owner" {
		t.Fatalf("detached work not left to its owner: %+v", rows)
	}
	env := readFixture(t, filepath.Join(collection, ".env.collection"))
	if !strings.Contains(env, "GH_CONFIG_DIR='"+filepath.Join(root, "gh")+"'") || strings.Contains(env, stale) {
		t.Fatalf("provider hints not restored after repair:\n%s", env)
	}
	if want := rolloutRepairRendered(t, collection); env != want {
		t.Fatalf("repaired env differs from a fresh render:\n%s\nwant:\n%s", env, want)
	}
}

func TestRolloutKeepsRefusalWhenRepairRefuses664(t *testing.T) {
	c, _, _ := rolloutRepairFixture(t)
	collection := filepath.Join(c.Workspace, "conflict")
	env := filepath.Join(collection, ".env.collection")
	fixtureFile(t, env, readFixture(t, env)+"EXTRA=\"$(id)\"\n", 0644)
	generated := readFixture(t, env)
	for _, dryRun := range []bool{true, false} {
		report, _ := c.CatchUp(rolloutRepairOptions(dryRun, &fakeCatchUpPanes{}))
		rows := rolloutRepairRows(report, "conflict")
		if len(rows) != 1 || rows[0].Outcome != "failed" || rows[0].Reason != catchUpOpenFailurePrefix+rolloutRootRepairRefused {
			t.Fatalf("dry run %v: nonliteral generated env repaired: %+v", dryRun, rows)
		}
		if got := readFixture(t, env); got != generated {
			t.Fatalf("dry run %v: refused repair rewrote the env:\n%s", dryRun, got)
		}
	}
}
