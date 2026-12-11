package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

func adHocSettings(t *testing.T, collection string) string {
	t.Helper()
	for _, dir := range []string{".wtc", ".taba"} { // taba:allow-wtc: ad-hoc collections keep their legacy config folder
		config := filepath.Join(collection, dir, "config")
		if !fileExists(config) {
			continue
		}
		for _, name := range []string{"wtc.toml", "taba.toml"} { // taba:allow-wtc: either settings file name is read
			if path := filepath.Join(config, name); fileExists(path) {
				return path
			}
		}
		return filepath.Join(config, "taba.toml")
	}
	t.Fatalf("%s has no configuration folder", collection)
	return ""
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

func newSixCollections(t *testing.T) (workspace string) {
	t.Helper()
	base := initEnv(t)
	api, _ := syntheticRemote(t, base, "api", map[string]string{"README.md": "api\n"})
	web, _ := syntheticRemote(t, base, "web", map[string]string{"README.md": "web\n"})
	workspace = filepath.Join(base, "ws")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, _, err := initCLI(t, workspace, "new", "--standalone", "alpha", "file://"+api, "file://"+web, "--json"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, name := range []string{"beta", "gamma", "delta", "epsilon", "zeta"} {
		if out, _, err := initCLI(t, workspace, "new", "--standalone", name, "api", "web", "--json"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	appendFile(t, adHocSettings(t, filepath.Join(workspace, "alpha")), "\n[status]\nreturn_merged = false\n")
	appendFile(t, adHocSettings(t, filepath.Join(workspace, "beta")), "\n[review]\nmax_rounds = 3\n")
	writeFile(t, filepath.Join(workspace, "gamma", ".config", "gh", "hosts.yml"), "example.com:\n  user: fixture\n")
	vault := filepath.Join(base, "vault")
	writeFile(t, filepath.Join(vault, "web", ".env"), "TOKEN=delta\n")
	writeFile(t, filepath.Join(workspace, "delta", ".config", "notes.txt"), "old\n")
	appendFile(t, adHocSettings(t, filepath.Join(workspace, "delta")), "\n[secrets]\nroot = \""+vault+"\"\nallow_external = true\n")
	git(t, filepath.Join(workspace, "epsilon", "api"), "switch", "-q", "-c", "work")
	writeFile(t, filepath.Join(workspace, "epsilon", "api", "draft.txt"), "uncommitted\n")
	for _, name := range []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta"} {
		leaveCollectionEnv(t, filepath.Join(workspace, name))
	}
	if err := os.Remove(filepath.Join(workspace, "delta", ".env.collection")); err != nil {
		t.Fatal(err)
	}
	return workspace
}

func TestPromotionPlanSummaryFitsOnOneScreen(t *testing.T) {
	workspace := newSixCollections(t)
	out, _, err := initCLI(t, workspace, "init", "--promote", "--dry-run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if lines := strings.Count(out, "\n"); lines > 20 {
		t.Fatalf("the summary takes %d lines:\n%s", lines, out)
	}
	for _, want := range []string{
		"Promote 6 ad-hoc collections into a project at " + workspace + "\n",
		"  settings  from alpha (",
		"merged in: review.max_rounds from beta",
		"  secrets   .config for all 6, holding 2 secrets; delta's " + filepath.Join(filepath.Dir(workspace), "vault") + " is copied in; gamma's own .config merges in\n",
		"all 6 get secrets from it that they lack now\n",
		"GH_CONFIG_DIR is then set for alpha, beta, delta, epsilon and zeta\n",
		"delta/.config is left over and no longer used\n",
		"  owners    2 repositories into .bare/ (2 copied from ",
		"  members   alpha, beta, delta, epsilon, gamma and zeta, each staying in place; 12 worktrees re-pointed\n",
		"1 with uncommitted work, which stays as it is: epsilon/api (1 path)\n",
		"Guarantees: nothing is re-cloned or reset;",
		"Details: --verbose lists every step.\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("the summary lacks %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"relink ", "uncommitted paths", "\x1b["} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("the summary has %q:\n%s", unwanted, out)
		}
	}
}

func TestPromotionPlanListsEachOwnerMergeOnce(t *testing.T) {
	workspace := newSixCollections(t)
	out, _, err := initCLI(t, workspace, "init", "--promote", "--dry-run", "--verbose")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "Details: --verbose") || strings.Count(out, "  relink   ") != 12 {
		t.Fatalf("--verbose does not list every step:\n%s", out)
	}
	for _, owner := range []string{".bare/api.git", ".bare/web.git"} {
		if n := strings.Count(out, "  clone    "+owner+" ") + strings.Count(out, "  merge    "+owner+" "); n != 1 {
			t.Fatalf("%s is copied or merged %d times:\n%s", owner, n, out)
		}
	}
	out, _, err = initCLI(t, workspace, "init", "--promote", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	env := decodeInit(t, out)
	plan := env.Data
	if len(plan.Steps) == 0 || plan.Promote == nil || plan.Promote.Summary == nil {
		t.Fatalf("--json lacks the steps or the summary: %+v", plan.Promote)
	}
	s := plan.Promote.Summary
	if s.Settings != "alpha" || len(s.Members) != 6 || len(s.Owners) != 2 || s.SecretsFiles != 2 {
		t.Fatalf("summary: %+v", s)
	}
	for _, o := range s.Owners {
		if o.Copied == "" || len(o.Merged) != 0 {
			t.Fatalf("owner %s is not copied once: %+v", o.Name, o)
		}
	}
	if !strings.Contains(env.Summary, "Promote 6 ad-hoc collections") {
		t.Fatalf("the JSON summary text is not the summary: %s", env.Summary)
	}
}

func TestPromotionSummaryColorAndWidth(t *testing.T) {
	plan := taba.InitPlan{Directory: "/example/ws", Choice: taba.InitPromote, DryRun: true, Blocking: nil, Promote: &taba.PromotePlan{
		Layout: taba.PromoteParent, Root: "/example/ws", Name: "alpha", Collection: "/example/ws/alpha",
		Summary: &taba.PromoteSummary{
			Settings: "alpha", Secrets: "/example/ws/.config", SecretsFiles: 1,
			Members: []taba.PromoteMember{{Name: "alpha", Relinked: 1, Gains: 1, Uncommitted: []taba.PromoteChanges{{Worktree: "/example/ws/alpha/api", Paths: 2}}}},
			Owners:  []taba.PromoteOwner{{Name: "api", Owner: "/example/ws/.bare/api.git"}},
		},
	}}
	plain := initTextAs(plan, initView{})
	if strings.Contains(plain, "\x1b[") || !strings.Contains(plain, "  owners    1 repository into .bare/ (1 cloned when first used)\n") || !strings.Contains(plain, "alpha gets secrets from it that it lacks now") {
		t.Fatalf("plain summary:\n%s", plain)
	}
	colored := initTextAs(plan, initView{color: true})
	if !strings.Contains(colored, "\x1b[33m1 with uncommitted work") || !strings.Contains(colored, "\x1b[1msettings\x1b[0m") {
		t.Fatalf("colored summary:\n%q", colored)
	}
	narrow := initTextAs(plan, initView{width: 60})
	for _, line := range strings.Split(narrow, "\n") {
		if len(line) > 60 {
			t.Fatalf("a line is wider than 60 columns: %q\n%s", line, narrow)
		}
	}
	if verbose := initTextAs(plan, initView{verbose: true}); strings.Contains(verbose, "Promote the ad-hoc collection") {
		t.Fatalf("--verbose shows the summary:\n%s", verbose)
	}
	blocked := initTextAs(taba.InitPlan{Choice: taba.InitPromote, Blocking: []string{"notes.txt: not a collection, move it out"}}, initView{color: true})
	if !strings.Contains(blocked, "\x1b[1;31mIn the way:\x1b[0m notes.txt") {
		t.Fatalf("the blocker is not marked:\n%q", blocked)
	}
}

func TestPromotionSummaryWhenTheCollectionMovesDown(t *testing.T) {
	_, source := newPromoteFixture(t, true)
	out, _, err := initCLI(t, source, "init", "--promote", "--dry-run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"Not in place: ", "; it moves down into main/\n", "  settings  source's registry, settings and hooks become the project's\n", "  members   source moves down into main/, by renaming; 1 worktree re-pointed\n", "main/api (1 path)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the summary lacks %q:\n%s", want, out)
		}
	}
}

func TestInitViewColorsOnlyATerminal(t *testing.T) {
	terminal := initTerminal
	t.Cleanup(func() { initTerminal = terminal })
	for _, c := range []struct {
		terminal      bool
		noColor, dumb string
		columns       string
		color         bool
		width         int
	}{
		{terminal: true, color: true, width: 120},
		{terminal: true, noColor: "1", width: 120},
		{terminal: true, dumb: "dumb", width: 120},
		{terminal: true, columns: "70", color: true, width: 120},
		{columns: "70", width: 70},
		{},
	} {
		initTerminal = func(*os.File) (bool, int) { return c.terminal, map[bool]int{true: 120}[c.terminal] }
		t.Setenv("NO_COLOR", c.noColor)
		t.Setenv("TERM", c.dumb)
		t.Setenv("COLUMNS", c.columns)
		if v := initViewFor(os.Stdout, false); v.color != c.color || v.width != c.width {
			t.Fatalf("%+v: color %v width %d", c, v.color, v.width)
		}
	}
}
