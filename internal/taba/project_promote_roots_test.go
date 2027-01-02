package taba

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/envcompat"
)

func inheritRoots(t *testing.T, values ...string) {
	t.Helper()
	for i, name := range rootAliases {
		t.Setenv(name, values[i%len(values)])
	}
}

func generatedRoot(t *testing.T, collection string) string {
	t.Helper()
	root := envcompat.Assignments(mustRead(t, filepath.Join(collection, ".env.collection")))[rootAliases[0]]
	if root == "" {
		t.Fatalf("%s generates no secrets root", collection)
	}
	return root
}

func checkMembers(t *testing.T, root string, collections ...string) {
	t.Helper()
	for _, dir := range collections {
		if location, err := DiscoverLocation(dir); err != nil || location.Kind != LocationCollection || location.Project.Root != root {
			t.Fatalf("%s is not a member: %v %+v", dir, err, location)
		}
		c, err := OpenCollection(dir)
		if err != nil {
			t.Fatalf("%s does not open in a refreshed shell: %v", dir, err)
		}
		if scope, err := c.ValidateControlRoot(); err != nil || scope.Root != filepath.Join(root, ".config") || generatedRoot(t, dir) != scope.Root {
			t.Fatalf("%s does not use the project's secrets root: %v %+v", dir, err, scope)
		}
	}
}

func checkRefreshHint(t *testing.T, plan InitPlan) {
	t.Helper()
	if !slices.ContainsFunc(plan.Next, func(n string) bool { return strings.Contains(n, "unset "+strings.Join(rootAliases, " ")) }) {
		t.Fatalf("nothing says how to refresh open shells: %q", plan.Next)
	}
}

func TestGroupPromotionFromAnyMembersShell(t *testing.T) {
	for _, member := range []string{"source", "other"} {
		t.Run(member, func(t *testing.T) {
			f := newPromoteFixture(t, false)
			old := generatedRoot(t, filepath.Join(f.workspace, member))
			inheritRoots(t, old)
			before := joinTestSnapshot(t, f.workspace)
			plan, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote, DryRun: true})
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Base(plan.Promote.Source) != "source" || joinTestSnapshot(t, f.workspace) != before {
				t.Fatalf("preview changed files or chose another settings source: %+v", plan.Promote)
			}
			checkRefreshHint(t, plan)
			if plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote}); err != nil {
				t.Fatal(err)
			}
			if _, err := ApplyInit(plan); err != nil {
				t.Fatal(err)
			}
			for _, name := range rootAliases {
				if os.Getenv(name) != old {
					t.Fatalf("the caller's %s is now %q", name, os.Getenv(name))
				}
			}
			inheritRoots(t, "")
			checkMembers(t, f.workspace, f.source, f.other)
		})
	}
}

func TestPromoteThenNewFromTheOtherMembersShell(t *testing.T) {
	f := newPromoteFixture(t, false)
	inheritRoots(t, generatedRoot(t, f.other))
	plan, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	_, result, _, err := PromoteThenNew(plan, NewOptions{Slug: "xy", Repos: []string{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	inheritRoots(t, "")
	checkMembers(t, f.workspace, f.source, f.other, result.Collection)
}

func TestPromotionRefusesRootsOfNoMemberBeforeChangingAnything(t *testing.T) {
	cases := map[string]struct {
		crowded bool
		roots   func(f promoteFixture, foreign string) []string
		want    string
	}{
		"unrelated":             {false, func(f promoteFixture, foreign string) []string { return []string{foreign} }, "no collection in this promotion"},
		"unrelated first name":  {false, func(f promoteFixture, foreign string) []string { return []string{foreign, ""} }, "no collection in this promotion"},
		"unrelated second name": {false, func(f promoteFixture, foreign string) []string { return []string{"", foreign} }, "no collection in this promotion"},
		"unrelated beside a member's": {false, func(f promoteFixture, foreign string) []string {
			return []string{filepath.Join(f.other, ".config"), foreign}
		}, "no collection in this promotion"},
		"two members' roots": {false, func(f promoteFixture, _ string) []string {
			return []string{filepath.Join(f.source, ".config"), filepath.Join(f.other, ".config")}
		}, "name different secrets roots"},
		"inside a member's root": {false, func(f promoteFixture, _ string) []string { return []string{filepath.Join(f.source, ".config", "app")} }, "no collection in this promotion"},
		"relative":               {false, func(promoteFixture, string) []string { return []string{".config"} }, "no collection in this promotion"},
		"a sibling left out":     {true, func(f promoteFixture, _ string) []string { return []string{filepath.Join(f.other, ".config")} }, "no collection in this promotion"},
	}
	fixtures := map[bool]promoteFixture{false: newPromoteFixture(t, false), true: newPromoteFixture(t, true)}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := fixtures[c.crowded]
			foreign := filepath.Join(f.base, "elsewhere")
			if err := os.MkdirAll(foreign, 0o755); err != nil {
				t.Fatal(err)
			}
			dir := f.workspace
			if c.crowded {
				dir = f.source
			}
			t.Chdir(f.source)
			clean, err := PlanInit(InitOptions{Dir: dir, Choice: InitPromote})
			if err != nil {
				t.Fatal(err)
			}
			inheritRoots(t, c.roots(f, foreign)...)
			before := joinTestSnapshot(t, f.base)
			_, previewErr := PlanInit(InitOptions{Dir: dir, Choice: InitPromote, DryRun: true})
			_, applyErr := ApplyInit(clean)
			for at, err := range map[string]error{"preview": previewErr, "apply": applyErr} {
				if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "Nothing was changed") || !strings.Contains(err.Error(), "unset ") || strings.Contains(err.Error(), "allow_external") {
					t.Fatalf("%s not refused with %q: %v", at, c.want, err)
				}
			}
			if after := joinTestSnapshot(t, f.base); after != before {
				t.Fatalf("a refused promotion changed files:\n%s\nwas:\n%s", after, before)
			}
		})
	}
}

func interruptPromotion(t *testing.T, dir, step string) error {
	t.Helper()
	plan, err := PlanInit(InitOptions{Dir: dir, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("interrupted; no files changed")
	promoteCheckpoint = func(at string) error {
		if at == step {
			return stop
		}
		return nil
	}
	t.Cleanup(func() { promoteCheckpoint = func(string) error { return nil } })
	_, err = ApplyInit(plan)
	promoteCheckpoint = func(string) error { return nil }
	if !errors.Is(err, stop) {
		t.Fatalf("not interrupted at %s: %v", step, err)
	}
	return err
}

func forgetJournalRoots(t *testing.T, root string) {
	t.Helper()
	path := filepath.Join(root, promoteStaging, promoteJournalFile)
	var journal map[string]any
	if err := json.Unmarshal(mustRead(t, path), &journal); err != nil {
		t.Fatal(err)
	}
	if _, ok := journal["roots"]; !ok {
		t.Fatal("the journal does not record the verified roots")
	}
	delete(journal, "roots")
	data, err := json.Marshal(journal)
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, path, string(data), 0o600)
}

func TestGroupPromotionResumesFromAnyMembersShell(t *testing.T) {
	if testing.Short() {
		t.Skip("replays a whole group promotion once per interruption point")
	}
	for _, c := range []struct {
		member, step string
		recorded     bool
	}{
		{"source", "config", true},
		{"other", "owners", true},
		{"other", "config", true},
		{"other", "verified", true},
		{"source", "secrets", false},
		{"other", "owners", false},
		{"other", "config", false},
	} {
		t.Run(c.member+"/"+c.step+map[bool]string{true: "", false: "/older journal"}[c.recorded], func(t *testing.T) {
			f := newPromoteFixture(t, false)
			inheritRoots(t, generatedRoot(t, filepath.Join(f.workspace, c.member)))
			err := interruptPromotion(t, f.workspace, c.step)
			if msg := err.Error(); strings.Contains(msg, "no files changed") || !strings.Contains(msg, "stopped partway") || !strings.Contains(msg, "init --promote") || !strings.Contains(msg, f.workspace) {
				t.Fatalf("the error misreports a partial promotion: %v", err)
			}
			if !c.recorded {
				forgetJournalRoots(t, f.workspace)
			}
			plan, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
			if err != nil {
				t.Fatal(err)
			}
			checkRefreshHint(t, plan)
			if _, err := ApplyInit(plan); err != nil {
				t.Fatalf("rerun: %v", err)
			}
			inheritRoots(t, "")
			checkMembers(t, f.workspace, f.source, f.other)
		})
	}
}

func TestOlderJournalKeepsAnExternalSecretsRoot(t *testing.T) {
	if testing.Short() {
		t.Skip("replays a whole promotion once per interruption point")
	}
	for _, c := range []struct {
		crowded, relative bool
		step              string
	}{
		{false, false, "owners"},
		{false, false, "config"},
		{true, false, "owners"},
		{true, true, "staged"},
		{true, false, "moved"},
		{true, true, "config"},
	} {
		t.Run(map[bool]string{false: "parent/", true: "move-down/"}[c.crowded]+c.step, func(t *testing.T) {
			f := newPromoteFixture(t, c.crowded)
			vault := filepath.Join(f.base, "vault")
			if err := os.Rename(filepath.Join(f.source, ".config"), vault); err != nil {
				t.Fatal(err)
			}
			configured := vault
			dir, _ := f.collection(c.crowded)
			if c.relative {
				var err error
				if configured, err = filepath.Rel(filepath.Join(dir, ".taba", "config"), vault); err != nil {
					t.Fatal(err)
				}
			}
			settings := mustConfigInput(filepath.Join(f.source, AdHocConfigDir))
			fixtureFile(t, settings, string(mustRead(t, settings))+"\n[secrets]\nroot = \""+configured+"\"\nallow_external = true\n", 0o644)
			if _, err := RepairGeneratedEnvironment(f.source, false); err != nil {
				t.Fatal(err)
			}
			inheritRoots(t, vault)
			_ = interruptPromotion(t, dir, c.step)
			forgetJournalRoots(t, dir)
			inheritRoots(t, filepath.Join(f.base, "elsewhere"))
			if _, err := PlanInit(InitOptions{Dir: dir, Choice: InitPromote}); err == nil || !strings.Contains(err.Error(), "no collection in this promotion") {
				t.Fatalf("an unrelated root was not refused: %v", err)
			}
			inheritRoots(t, vault)
			plan, err := PlanInit(InitOptions{Dir: dir, Choice: InitPromote})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ApplyInit(plan); err != nil {
				t.Fatalf("rerun: %v", err)
			}
		})
	}
}

func TestResumedPromotionStillRefusesAnUnrelatedRoot(t *testing.T) {
	f := newPromoteFixture(t, false)
	_ = interruptPromotion(t, f.workspace, "config")
	before := joinTestSnapshot(t, f.workspace)
	inheritRoots(t, filepath.Join(f.base, "elsewhere"))
	if _, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote}); err == nil || !strings.Contains(err.Error(), "no collection in this promotion") {
		t.Fatalf("not refused: %v", err)
	}
	if joinTestSnapshot(t, f.workspace) != before {
		t.Fatal("a refused rerun changed files")
	}
}

func TestPromotionSaysHowToFinishAnInterruptedJoin(t *testing.T) {
	f := newPromoteFixture(t, false)
	third := filepath.Join(f.workspace, "third")
	if _, err := InitAdHoc(third); err != nil {
		t.Fatal(err)
	}
	joinTestAdd(t, third, "file://"+filepath.Join(f.base, "remotes", "app.git"))
	inheritRoots(t, generatedRoot(t, f.other))
	plan, err := PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("interrupted; no files changed")
	joined := 0
	joinCheckpoint = func(at string) error {
		if at == "registry" {
			joined++
		}
		if joined == 2 {
			return stop
		}
		return nil
	}
	t.Cleanup(func() { joinCheckpoint = func(string) error { return nil } })
	_, err = ApplyInit(plan)
	joinCheckpoint = func(string) error { return nil }
	if !errors.Is(err, stop) || strings.Contains(err.Error(), "no files changed") || !strings.Contains(err.Error(), "unset ") || !strings.Contains(err.Error(), "other joined the project before it") || strings.Count(err.Error(), "init --join") != 1 {
		t.Fatalf("the error does not say once how to finish: %v", err)
	}
	inheritRoots(t, "")
	if plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitJoin}); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
	checkMembers(t, f.workspace, f.source, f.other, third)
}

func TestPromotionInPlaceOfItsSecretsNeedsNoRefresh(t *testing.T) {
	f := newPromoteFixture(t, true)
	inheritRoots(t, generatedRoot(t, f.source))
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(plan.Next, func(n string) bool { return strings.Contains(n, "unset ") }) {
		t.Fatalf("the secrets root stays, but the plan asks for a refresh: %q", plan.Next)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatal(err)
	}
}
