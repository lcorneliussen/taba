package taba

import (
	"os"
	"os/exec"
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
	// A repository sibling: its docs, scripts and CI are checked, its source
	// code, changelog and untracked files are not.
	widget := filepath.Join(c.Collection, "widget")
	writeConventionFixture(t, filepath.Join(widget, "README.md"), "# widget\n\nStart with:\n\n    wtc status\n")
	writeConventionFixture(t, filepath.Join(widget, "docs", "intro.md"), "Open it as a wtc collection.\n")
	writeConventionFixture(t, filepath.Join(widget, "main.go"), "// wtc status\n")
	writeConventionFixture(t, filepath.Join(widget, "CHANGELOG.md"), "- wtc status\n")
	writeConventionFixture(t, filepath.Join(widget, "scripts", "dev"), "#!/bin/sh\necho $WTC_COLLECTION\n")
	writeConventionFixture(t, filepath.Join(widget, "docs", "removed.md"), "wtc status\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "README.md", "docs", "main.go", "CHANGELOG.md", "scripts", ".harness"}} {
		if out, err := exec.Command("git", append([]string{"-C", widget}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	writeConventionFixture(t, filepath.Join(widget, "NOTES.md"), "wtc status\n")
	// Deleted but not staged: still listed by git, gone from the worktree.
	// The rest of the repository is still checked.
	if err := os.Remove(filepath.Join(widget, "docs", "removed.md")); err != nil {
		t.Fatal(err)
	}

	got, err := c.ConventionFindings()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"generated-state", "harness-config", "harness-hooks", "harness-pin", "harness-references", "harness-references", "harness-skills", "local-references", "mise-tool-key", "repo-references", "repo-references", "repo-references", "scope-file", "skill-base-digest", "task-metadata"}
	if ids := findingIDs(got); strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("findings = %v, want %v", ids, want)
	}
	for _, f := range got {
		switch f.ID {
		case "harness-references", "repo-references":
			want, ok := map[string]struct {
				detail string
				review bool
			}{
				"harness/hooks/wtc/env.post.sh": {"1 WTC_ variable(s), 1 wtc command(s), 1 old skill name(s), 2 other mention(s) of wtc; lines 1, 2, 3", false},
				// The mise key names the old repository: a mention, not a name to
				// migrate here (mise-tool-key covers it).
				"harness/wtc.toml":          {"1 other mention(s) of wtc; line 2", true},
				"demo/widget/README.md":     {"1 wtc command(s); line 5", false},
				"demo/widget/docs/intro.md": {"1 other mention(s) of wtc; line 1", true},
				"demo/widget/scripts/dev":   {"1 WTC_ variable(s); line 2", false},
			}[f.Path]
			if !ok || f.Detail != want.detail || f.Review != want.review {
				t.Fatalf("unexpected reference finding: %+v", f)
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
			"state = '.wtc-status.json'\n")
	// Longer names that contain a skill name are not skill names. They still
	// say wtc, so they are other mentions for review.
	writeConventionFixture(t, filepath.Join(c.Harness, "hooks", "names.txt"),
		"see my-wtc-status, wtc-status_old and wtc-statusbar\n")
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
	want := map[string]string{
		"harness/skills.md":       "9 old skill name(s); lines 1, 2, 3",
		"harness/hooks/names.txt": "3 other mention(s) of wtc; line 1",
	}
	if len(refs) != len(want) {
		t.Fatalf("harness-references = %+v, want %v", refs, want)
	}
	for _, r := range refs {
		if want[r.Path] != r.Detail {
			t.Fatalf("harness-references = %+v, want %v", refs, want)
		}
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

func TestReferenceDetailCapsLineNumbers(t *testing.T) {
	r := references{cmds: 12}
	for i := 1; i <= 12; i++ {
		r.lines = append(r.lines, i)
	}
	if got, want := r.detail(), "12 wtc command(s); lines 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, +2 more"; got != want {
		t.Fatalf("detail = %q, want %q", got, want)
	}
	if got, want := (references{mentions: 1, lines: []int{4}}).detail(), "1 other mention(s) of wtc; line 4"; got != want {
		t.Fatalf("detail = %q, want %q", got, want)
	}
}

func TestRepoReferenceFileSkipsOnlyLockfiles(t *testing.T) {
	for name, want := range map[string]bool{
		"yarn.lock": false, "Cargo.lock": false, "pnpm-lock.yaml": false, "package-lock.json": false,
		"scripts/unlock.sh": true, "docs/locking.md": true, "BLOCKERS.md": true,
	} {
		if got := repoReferenceFile(name); got != want {
			t.Errorf("repoReferenceFile(%q) = %v, want %v", name, got, want)
		}
	}
}

// A symlink is skipped; a file that cannot be read becomes a finding for
// the repository instead of stopping doctor.
func TestRepoReferenceFindingsSkipSymlinksAndReportReadErrors(t *testing.T) {
	c := fixture(t)
	widget := filepath.Join(c.Collection, "widget")
	writeConventionFixture(t, filepath.Join(widget, "README.md"), "wtc status\n")
	if err := os.Symlink("README.md", filepath.Join(widget, "LINK.md")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "README.md", "LINK.md"}} {
		if out, err := exec.Command("git", append([]string{"-C", widget}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	got, err := c.ConventionFindings()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range got {
		if f.ID == "repo-references" {
			paths = append(paths, f.Path)
		}
	}
	if strings.Join(paths, ",") != "demo/widget/README.md" {
		t.Fatalf("repo-references = %v", paths)
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads unreadable files")
	}
	if err := os.Chmod(filepath.Join(widget, "README.md"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(widget, "README.md"), 0644) })
	got, err = c.ConventionFindings()
	if err != nil {
		t.Fatalf("a read error stopped the check: %v", err)
	}
	for _, f := range got {
		if f.ID == "repo-references" && f.Path == "demo/widget" && strings.HasPrefix(f.Detail, "not checked: ") && !f.Blocked {
			return
		}
	}
	t.Fatalf("no not-checked finding for the repository: %+v", got)
}

func TestHarnessReferencesSkipVariablesWithoutTabaForm(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review.md")
	body := "WTC_REVIEW_STATS_FILE WTC_RETIRE_SESSION WTC_DEV_SOURCE WTC_GATEWAY_GIT WTC_AGENT_ENV\nWTC_DEV_BUILD WTC_COLLECTION\n" // taba:allow-wtc: names the old variables doctor looks for
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := countAllReferences(path)
	if err != nil {
		t.Fatal(err)
	}
	if r.vars != 2 || len(r.lines) != 1 || r.lines[0] != 2 {
		t.Fatalf("variables without a TABA_ form were counted: %+v", r)
	}
}
