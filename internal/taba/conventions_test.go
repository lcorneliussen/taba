package taba

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestConventionsDocMatchesTheList(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "conventions.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	start := strings.Index(doc, "<!-- conventions:begin")
	end := strings.Index(doc, "<!-- conventions:end -->")
	if start < 0 || end < start {
		t.Fatal("docs/conventions.md has no generated section")
	}
	start += strings.Index(doc[start:], "\n") + 1
	if got, want := strings.TrimSpace(doc[start:end]), strings.TrimSpace(ConventionsMarkdown()); got != want {
		t.Fatal("docs/conventions.md is out of date; replace the text between its markers with the output of `go run ./cmd/taba conventions`")
	}
}

func TestConventionsAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Conventions {
		if c.ID == "" || seen[c.ID] {
			t.Fatalf("missing or duplicate id: %+v", c)
		}
		seen[c.ID] = true
		switch c.Support {
		case SupportBoth, SupportBothNewWins, SupportOldOnly, SupportNew, SupportBothShip:
		default:
			t.Fatalf("%s: unknown support %q", c.ID, c.Support)
		}
		if c.Owner != "you" && c.Owner != "taba" {
			t.Fatalf("%s: owner %q", c.ID, c.Owner)
		}
		if c.Old == "" || c.Migrate == "" || strings.Contains(c.Migrate, "|") {
			t.Fatalf("%s: needs old name and a migration step without table pipes", c.ID)
		}
	}
}

func findingIDs(findings []ConventionFinding) []string {
	var ids []string
	for _, f := range findings {
		ids = append(ids, f.ID)
	}
	sort.Strings(ids)
	return ids
}

func TestConventionFindingsInAnUnmigratedProject(t *testing.T) {
	c := fixture(t)
	writeConventionFixture(t, filepath.Join(c.Harness, "wtc.toml"), "[mise.tools]\n\"github:lcorneliussen/wtc-cli\" = \"0.2.0\"\n")
	writeConventionFixture(t, filepath.Join(c.Harness, ".wtc-cli-version"), "0.2.0\n")
	writeConventionFixture(t, filepath.Join(c.Harness, "overlays", "skills", "wtc-pr", ".wtc-base.sha256"), "x\n")
	writeConventionFixture(t, filepath.Join(c.Harness, "hooks", "wtc", "env.post.sh"), "echo \"$WTC_COLLECTION\"\nwtc status --json\n# a wtc collection is a task; run /wtc-start; clone wtc-cli\n")
	writeConventionFixture(t, filepath.Join(c.Harness, "release-notes", "old.md"), "wtc status\n")
	writeConventionFixture(t, filepath.Join(c.Harness, "CHANGELOG.md"), "- wtc status gained --json\n")
	writeConventionFixture(t, filepath.Join(c.Collection, "WTC-SCOPE.md"), "task\n")
	writeConventionFixture(t, filepath.Join(c.Collection, ".env.collection.local"), "WTC_PANES=full\n")
	writeConventionFixture(t, filepath.Join(c.Collection, ".wtc", "skills", "x"), "")
	writeConventionFixture(t, filepath.Join(c.Collection, "widget", ".harness", "dekit.tasks.yaml"), "tasks:\n  web:\n    x-wtc: {}\n")

	got, err := c.ConventionFindings()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"generated-state", "harness-config", "harness-hooks", "harness-pin", "harness-references", "harness-skills", "local-references", "mise-tool-key", "scope-file", "skill-base-digest", "task-metadata"}
	if ids := findingIDs(got); strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("findings = %v, want %v", ids, want)
	}
	for _, f := range got {
		switch f.ID {
		case "harness-references":
			if f.Path != "harness/hooks/wtc/env.post.sh" || f.Detail != "1 WTC_ variable(s), 1 wtc command(s), 1 old skill name(s)" {
				t.Fatalf("references counted the noun, a repository name or release notes: %+v", f)
			}
		case "harness-hooks", "generated-state", "task-metadata":
			if !f.Blocked {
				t.Fatalf("%s has no taba name yet and should be waiting", f.ID)
			}
		case "harness-config", "harness-pin", "scope-file", "skill-base-digest", "mise-tool-key":
			if f.Blocked {
				t.Fatalf("%s can be migrated now", f.ID)
			}
		case "harness-skills":
			if f.Blocked == tabaSkillNames() {
				t.Fatalf("harness-skills waits exactly until the release names skills taba-*: %+v", f)
			}
		}
	}
}

func TestCountOldSkillNamesMatchesWholeNamesOnly(t *testing.T) {
	if oldSkillName == nil {
		t.Fatal("this release ships no taba-* skills to compare against")
	}
	for _, tc := range []struct {
		line string
		want int
	}{
		{"wtc-status", 1},
		{"run /wtc-status now", 1},
		{"`wtc-status`", 1},
		{`"wtc-status"`, 1},
		{"(wtc-pr)", 1},
		{"skills/wtc-pr/SKILL.md", 1},
		{"done with wtc-status.", 1},
		{"wtc-status wtc-pr", 2},
		{"wtc-status,wtc-pr", 2},
		{"wtc-status/wtc-pr", 2},
		{"/wtc-start;/wtc-open|wtc-catch-up", 3},
		{"ein wtc-status für", 1},

		{"wtc-status-501", 0},
		{"f'wtc-status-{os.getuid()}'", 0},
		{"$TMPDIR/wtc-status-501/cool.json", 0},
		{"my-wtc-status", 0},
		{"wtc-status_old", 0},
		{"old_wtc-status", 0},
		{"wtc-statusbar", 0},
		{"xwtc-status", 0},
		{"wtc-statusé", 0},
		{".wtc-status.json", 0},
		{"wtc-cli", 0},
		{"a wtc collection", 0},
		{"", 0},

		{"wtc-status-501 and /wtc-status", 1},
		{"wtc-pr-wtc-status", 0},
	} {
		if got := countOldSkillNames(tc.line); got != tc.want {
			t.Errorf("countOldSkillNames(%q) = %d, want %d", tc.line, got, tc.want)
		}
	}
}

// A skill name that is part of a longer name, such as taba's own status
// cache directory, is not an old skill invocation (#547).
func TestHarnessReferencesCountOnlyWholeOldSkillNames(t *testing.T) {
	c := fixture(t)
	writeConventionFixture(t, filepath.Join(c.Harness, "hooks", "cooldown.py"),
		"path = Path(tempfile.gettempdir()) / f'wtc-status-{os.getuid()}' / f'cool-{key}.json'\n"+
			"cache = \"$TMPDIR/wtc-status-501/cool.json\"\n"+
			"see my-wtc-status, wtc-status_old, wtc-statusbar and .wtc-status.json\n")
	writeConventionFixture(t, filepath.Join(c.Harness, "skills.md"),
		"run /wtc-status, then `wtc-pr`; \"wtc-start\" (wtc-open)\n"+
			"wtc-status/wtc-pr wtc-catch-up,wtc-retire\n"+
			"wtc-status.\n")

	got, err := c.ConventionFindings()
	if err != nil {
		t.Fatal(err)
	}
	var refs []ConventionFinding
	for _, f := range got {
		if f.ID == "harness-references" {
			refs = append(refs, f)
		}
	}
	if len(refs) != 1 || refs[0].Path != "harness/skills.md" || refs[0].Detail != "9 old skill name(s)" {
		t.Fatalf("harness-references = %+v, want only harness/skills.md with 9 old skill name(s)", refs)
	}
}

func TestConventionFindingsInAMigratedProject(t *testing.T) {
	c := fixture(t)
	writeConventionFixture(t, filepath.Join(c.Harness, "taba.toml"), "[mise.tools]\n\"github:lcorneliussen/taba\" = \"0.2.0\"\n")
	writeConventionFixture(t, filepath.Join(c.Harness, ".taba-version"), "0.2.0\n")
	writeConventionFixture(t, filepath.Join(c.Harness, "hooks", "env.post.sh"), "taba status --json\necho \"$TABA_COLLECTION\"\n")
	writeConventionFixture(t, filepath.Join(c.Collection, "SCOPE.md"), "task\n")
	got, err := c.ConventionFindings()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("a migrated project has findings: %+v", got)
	}
}

func TestUserConventionFindings(t *testing.T) {
	root := t.TempDir()
	config, data, control := filepath.Join(root, "config"), filepath.Join(root, "data"), filepath.Join(root, "control")
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_DATA_HOME", data)
	if got := UserConventionFindings(control); len(got) != 0 {
		t.Fatalf("nothing on disk: %+v", got)
	}
	for _, dir := range []string{filepath.Join(config, "wtc"), filepath.Join(data, "wtc")} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeConventionFixture(t, filepath.Join(control, "wtc.env"), "")
	got := UserConventionFindings(control)
	if ids := strings.Join(findingIDs(got), ","); ids != "control-root-env,user-config-dir,user-data-dir" {
		t.Fatalf("findings = %s", ids)
	}
	// An explicit data home replaces the wtc-named default.
	t.Setenv("TABA_DATA_HOME", filepath.Join(root, "elsewhere"))
	if ids := strings.Join(findingIDs(UserConventionFindings(control)), ","); ids != "control-root-env,user-config-dir" {
		t.Fatalf("with a data home override: %s", ids)
	}
}

func writeConventionFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}
