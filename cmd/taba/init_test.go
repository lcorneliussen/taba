package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

// initEnv isolates a test from the machine: no host, no mise, no per-user
// state, and init never finds a terminal unless the test supplies one.
func initEnv(t *testing.T) string {
	t.Helper()
	clearHosts(t, false)
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("TABA_DATA_HOME", filepath.Join(work, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(work, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(work, "share"))
	t.Setenv("HOME", filepath.Join(work, "home"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(work, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"HERDR_ENV", "TABA_COLLECTION", "TABA_MULTIPLEXER", "TABA_HARNESS_REPO",
		"WTC_COLLECTION", "WTC_MULTIPLEXER", "WTC_HARNESS_REPO", "WTC_DATA_HOME"} { // taba:allow-wtc: both spellings are read, so both are cleared
		t.Setenv(name, "")
	}
	writeFile(t, filepath.Join(work, "gitconfig"), "[user]\n\tname = Fixture\n\temail = fixture@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n")
	interactive, input, cliVersion := initInteractive, initInput, version
	t.Cleanup(func() { initInteractive, initInput, version = interactive, input, cliVersion })
	initInteractive = func() bool { return false }
	return filepath.Join(work, "places")
}

// initCLI runs the whole command tree in dir, as the binary would.
func initCLI(t *testing.T, dir string, args ...string) (string, string, error) {
	t.Helper()
	t.Chdir(dir)
	var asJSON bool
	root := newRootCommand(&asJSON)
	root.SetArgs(args)
	capture := func(stream **os.File) func() string {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		previous := *stream
		*stream = w
		var buf bytes.Buffer
		done := make(chan struct{})
		go func() { _, _ = io.Copy(&buf, r); close(done) }()
		return func() string { *stream = previous; w.Close(); <-done; return buf.String() }
	}
	stdout, stderr := capture(&os.Stdout), capture(&os.Stderr)
	err := root.Execute()
	return stdout(), stderr(), err
}

type initEnvelope struct {
	OK      bool          `json:"ok"`
	Data    taba.InitPlan `json:"data"`
	Summary string        `json:"summary"`
}

func decodeInit(t *testing.T, out string) initEnvelope {
	t.Helper()
	var env initEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("not an init envelope: %v\n%s", err, out)
	}
	return env
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// syntheticRemote is a bare repository with one commit on main, and a
// checkout of it beside it. files go into that commit.
func syntheticRemote(t *testing.T, parent, name string, files map[string]string) (remote, checkout string) {
	t.Helper()
	remote = filepath.Join(parent, "remotes", name+".git")
	checkout = filepath.Join(parent, "checkouts", name)
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "init", "-q", "--bare", "-b", "main")
	if err := os.MkdirAll(filepath.Dir(checkout), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, filepath.Dir(checkout), "clone", "-q", remote, name)
	for path, content := range files {
		writeFile(t, filepath.Join(checkout, path), strings.ReplaceAll(content, "{remote}", remote))
	}
	git(t, checkout, "add", "-A")
	git(t, checkout, "commit", "-q", "--allow-empty", "-m", "initial")
	git(t, checkout, "push", "-q", "origin", "main")
	return remote, checkout
}

// treeOf lists every path under dir, so a test can tell what a command wrote.
func treeOf(t *testing.T, dir string) []string {
	t.Helper()
	var paths []string
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if rel, _ := filepath.Rel(dir, path); rel != "." {
			paths = append(paths, rel)
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return paths
}

// initPlaces makes one directory of every location kind init tells apart.
func initPlaces(t *testing.T, base string) map[taba.InitPlace]string {
	t.Helper()
	places := map[taba.InitPlace]string{}
	mk := func(place taba.InitPlace, name string) string {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		places[place] = dir
		return dir
	}
	mk(taba.InitEmptyFolder, "empty")
	checkout := mk(taba.InitGitCheckout, "checkout")
	git(t, checkout, "init", "-q")
	git(t, checkout, "commit", "-q", "--allow-empty", "-m", "initial")
	git(t, checkout, "remote", "add", "origin", "https://example.invalid/example-org/checkout.git")
	adhoc := filepath.Join(base, "adhoc")
	if _, err := taba.InitAdHoc(adhoc); err != nil {
		t.Fatal(err)
	}
	places[taba.InitAdHocCollection] = adhoc
	root := mk(taba.InitProjectRoot, "project")
	writeFile(t, filepath.Join(root, taba.ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n")
	member := filepath.Join(root, "task")
	writeFile(t, filepath.Join(member, taba.CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n")
	places[taba.InitMemberCollection] = member
	writeFile(t, filepath.Join(mk(taba.InitUnrelatedFolder, "unrelated"), "notes.txt"), "mine\n")
	conflict := mk(taba.InitConflictLocation, "conflict")
	writeFile(t, filepath.Join(conflict, taba.ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n")
	writeFile(t, filepath.Join(conflict, taba.CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n")
	incompleteRoot := filepath.Join(base, "incomplete-root")
	writeFile(t, filepath.Join(incompleteRoot, taba.ProjectDescriptorFile), "schema_version = 99\n")
	incomplete := filepath.Join(incompleteRoot, "task")
	writeFile(t, filepath.Join(incomplete, taba.CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n")
	places[taba.InitIncompleteProject] = incomplete
	return places
}

// TestInitDetectsEveryLocation: each location kind is detected, offers only
// its own options, and init and project init say exactly the same there.
// Without a terminal and a choice flag a place with options exits non-zero
// listing them.
func TestInitDetectsEveryLocation(t *testing.T) {
	places := initPlaces(t, initEnv(t))
	cases := []struct {
		place   taba.InitPlace
		options []taba.InitChoice
		fails   bool
	}{
		{taba.InitEmptyFolder, []taba.InitChoice{taba.InitLocal, taba.InitRemote}, true},
		{taba.InitGitCheckout, []taba.InitChoice{taba.InitAdopt}, true},
		{taba.InitAdHocCollection, []taba.InitChoice{taba.InitPromote}, true},
		{taba.InitProjectRoot, nil, false},
		{taba.InitMemberCollection, nil, false},
		{taba.InitUnrelatedFolder, nil, true},
		{taba.InitConflictLocation, nil, true},
		{taba.InitIncompleteProject, nil, true},
	}
	for _, tc := range cases {
		t.Run(string(tc.place), func(t *testing.T) {
			dir := places[tc.place]
			before := treeOf(t, dir)
			short, _, shortErr := initCLI(t, dir, "init", "--json")
			long, _, longErr := initCLI(t, dir, "project", "init", "--json")
			if short != long || fmt.Sprint(shortErr) != fmt.Sprint(longErr) {
				t.Fatalf("init and project init differ:\n%s %v\n%s %v", short, shortErr, long, longErr)
			}
			if (shortErr != nil) != tc.fails {
				t.Fatalf("error = %v, want failure %v\n%s", shortErr, tc.fails, short)
			}
			env := decodeInit(t, short)
			if env.Data.Place != tc.place || env.OK == tc.fails {
				t.Fatalf("detected %s (ok %v), want %s:\n%s", env.Data.Place, env.OK, tc.place, short)
			}
			var offered []taba.InitChoice
			for _, o := range env.Data.Options {
				offered = append(offered, o.Choice)
			}
			if !slices.Equal(offered, tc.options) {
				t.Fatalf("offers %v, want %v", offered, tc.options)
			}
			if len(tc.options) > 0 {
				for _, o := range env.Data.Options {
					if !strings.Contains(shortErr.Error(), strings.Fields(o.Flag)[0]) {
						t.Errorf("refusal does not list %s: %v", o.Flag, shortErr)
					}
				}
			}
			if tc.place == taba.InitUnrelatedFolder && (!slices.Contains(env.Data.Blocking, "notes.txt") || !strings.Contains(env.Summary, "new --standalone")) {
				t.Errorf("refusal does not name the file and the alternative:\n%s", env.Summary)
			}
			// Text mode prints the same findings for people.
			text, _, textErr := initCLI(t, dir, "init")
			textLong, _, _ := initCLI(t, dir, "project", "init")
			if text != textLong || (textErr != nil) != tc.fails || !strings.Contains(text, "Found: "+taba.PlacePhrase(tc.place)) {
				t.Fatalf("text: %v\n%s\n%s", textErr, text, textLong)
			}
			if after := treeOf(t, dir); !slices.Equal(before, after) {
				t.Fatalf("detection wrote files:\nbefore %v\nafter  %v", before, after)
			}
			// A choice that does not fit is refused, naming what does.
			for _, choice := range []string{"--local", "--adopt", "--promote"} {
				if slices.Contains(tc.options, taba.InitChoice(strings.TrimPrefix(choice, "--"))) {
					continue
				}
				if _, _, err := initCLI(t, dir, "init", choice, "--dry-run", "--json"); err == nil {
					t.Errorf("%s was accepted at %s", choice, tc.place)
				}
			}
		})
	}
}

// TestInitDryRunMatchesWhatIsWritten: --local writes exactly what its dry run
// planned, keeps a mise.toml-only folder's file, reuses the release it selects
// rather than pinning again, and init and project init plan the same.
func TestInitDryRunMatchesWhatIsWritten(t *testing.T) {
	base := initEnv(t)
	version = "0.2.13"
	for _, tc := range []struct {
		name, mise string
		pinned     bool
	}{
		{"empty", "", true},
		{"mise-only", "[tools]\n\"github:lcorneliussen/taba\" = \"0.2.12\"\n", false},
		{"mise-other-tools", "[tools]\nnode = \"24\"\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(base, tc.name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.mise != "" {
				writeFile(t, filepath.Join(dir, "mise.toml"), tc.mise)
			}
			before := treeOf(t, dir)
			dry, _, err := initCLI(t, dir, "init", "--local", "--dry-run", "--json")
			if err != nil {
				t.Fatal(err)
			}
			dryLong, _, _ := initCLI(t, dir, "project", "init", "--local", "--dry-run", "--json")
			if dry != dryLong {
				t.Fatalf("plans differ:\n%s\n%s", dry, dryLong)
			}
			if after := treeOf(t, dir); !slices.Equal(before, after) {
				t.Fatalf("dry run wrote %v", after)
			}
			plan := decodeInit(t, dry).Data
			if tc.mise != "" && !slices.Equal(plan.Kept, []string{"mise.toml"}) {
				t.Fatalf("mise.toml not kept: %+v", plan)
			}
			// Without a terminal a choice still needs --yes.
			if _, _, err := initCLI(t, dir, "init", "--local"); err == nil || !strings.Contains(err.Error(), "--yes") {
				t.Fatalf("applied without --yes: %v", err)
			}
			if _, _, err := initCLI(t, dir, "init", "--local", "--yes", "--json"); err != nil {
				t.Fatal(err)
			}
			planned := map[string]bool{}
			for _, s := range plan.Steps {
				rel, err := filepath.Rel(dir, s.Path)
				if err != nil {
					t.Fatal(err)
				}
				planned[rel] = true
				if _, err := os.Stat(s.Path); err != nil {
					t.Errorf("planned %s %s was not written: %v", s.Action, rel, err)
				}
			}
			for _, path := range treeOf(t, dir) {
				covered := false
				for p := path; p != "."; p = filepath.Dir(p) {
					covered = covered || planned[p]
				}
				if !covered && path != ".taba" && path != ".taba/config" {
					t.Errorf("wrote %s, which the plan did not name", path)
				}
			}
			_, pinErr := os.Stat(filepath.Join(dir, ".taba", "config", ".taba-version"))
			if (pinErr == nil) != tc.pinned {
				t.Errorf("pin written = %v, want %v", pinErr == nil, tc.pinned)
			}
			if tc.mise != "" {
				if data, _ := os.ReadFile(filepath.Join(dir, "mise.toml")); string(data) != tc.mise {
					t.Errorf("mise.toml changed: %q", data)
				}
			}
			show, _, err := initCLI(t, dir, "project", "show", "--json")
			if err != nil || decodeInspection(t, show).Data.Location != "project" {
				t.Fatalf("not a project root afterwards: %v\n%s", err, show)
			}
		})
	}
	// .tool-versions selects the release the same way.
	dir := filepath.Join(base, "asdf")
	writeFile(t, filepath.Join(dir, ".tool-versions"), "taba 0.2.11\n")
	out, _, err := initCLI(t, dir, "init", "--local", "--dry-run", "--json")
	if plan := decodeInit(t, out).Data; err != nil || plan.KeptVersion != "0.2.11" {
		t.Fatalf(".tool-versions: %v %+v", err, plan)
	}
}

// TestInitPromotesAnAdHocCollection: init and project init plan the same
// promotion, a dry run writes nothing, and --yes applies it: the ad-hoc
// collection, whose parent holds other folders, moves down into main/ of a
// project rooted at its own folder.
func TestInitPromotesAnAdHocCollection(t *testing.T) {
	places := initPlaces(t, initEnv(t))
	dir := places[taba.InitAdHocCollection]
	before := treeOf(t, dir)
	dry, _, err := initCLI(t, dir, "init", "--promote", "--dry-run", "--json")
	dryLong, _, _ := initCLI(t, dir, "project", "init", "--promote", "--dry-run", "--json")
	if err != nil || dry != dryLong {
		t.Fatalf("dry run: %v\n%s\n%s", err, dry, dryLong)
	}
	plan := decodeInit(t, dry).Data
	if plan.Choice != taba.InitPromote || plan.Promote == nil || plan.Promote.Layout != taba.PromoteMoveDown || plan.Promote.Collection != filepath.Join(dir, "main") {
		t.Fatalf("plan: %+v", plan.Promote)
	}
	if after := treeOf(t, dir); !slices.Equal(before, after) {
		t.Fatalf("dry run changed files:\nbefore %v\nafter  %v", before, after)
	}
	if _, _, err := initCLI(t, dir, "init", "--promote"); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("applied without --yes: %v", err)
	}
	if _, _, err := initCLI(t, dir, "init", "--promote", "--collection", "first", "--yes"); err != nil {
		t.Fatal(err)
	}
	member := filepath.Join(dir, "first")
	if out, _, err := initCLI(t, member, "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "member-collection" {
		t.Fatalf("not a member: %v\n%s", err, out)
	}
	if out, _, err := initCLI(t, dir, "init"); err != nil || !strings.Contains(out, "nothing to initialize") {
		t.Fatalf("rerun at the new root: %v\n%s", err, out)
	}
}

// TestInitAsksOnATerminal: with a terminal init offers the options, takes the
// default, shows the plan and writes only after a yes.
func TestInitAsksOnATerminal(t *testing.T) {
	base := initEnv(t)
	initInteractive = func() bool { return true }
	declined := filepath.Join(base, "declined")
	if err := os.MkdirAll(declined, 0o755); err != nil {
		t.Fatal(err)
	}
	initInput = strings.NewReader("\nn\n")
	_, prompts, err := initCLI(t, declined, "init")
	if err == nil || !strings.Contains(prompts, "Options:") || !strings.Contains(prompts, "Plan for --local") || !strings.Contains(prompts, "Apply this plan?") {
		t.Fatalf("declined: %v\n%s", err, prompts)
	}
	if entries, _ := os.ReadDir(declined); len(entries) != 0 {
		t.Fatalf("declined plan wrote %v", entries)
	}
	accepted := filepath.Join(base, "accepted")
	if err := os.MkdirAll(accepted, 0o755); err != nil {
		t.Fatal(err)
	}
	initInput = strings.NewReader("1\ny\n")
	if out, _, err := initCLI(t, accepted, "project", "init"); err != nil || !strings.Contains(out, "done: ad-hoc project") {
		t.Fatalf("accepted: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(accepted, taba.ProjectDescriptorFile)); err != nil {
		t.Fatal(err)
	}
	// --json never asks, even on a terminal.
	initInput = strings.NewReader("1\ny\n")
	quiet := filepath.Join(base, "quiet")
	if err := os.MkdirAll(quiet, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, quiet, "init", "--json"); err == nil {
		t.Fatal("--json picked an option")
	}
}

// TestAdHocProjectEndToEnd: init in an empty folder, a collection from the
// root, add-repo inside it registering for the whole project, and a second
// collection from the root reusing that repository.
func TestAdHocProjectEndToEnd(t *testing.T) {
	base := initEnv(t)
	_, checkout := syntheticRemote(t, base, "api", map[string]string{"README.md": "api\n"})
	root := filepath.Join(base, "example")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, root, "init", "--local", "--yes"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, root, "new", "xy", "--no-open", "--json"); err != nil {
		t.Fatal(err)
	}
	xy := filepath.Join(root, "xy")
	if out, _, err := initCLI(t, xy, "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "member-collection" {
		t.Fatalf("xy is not a member: %v\n%s", err, out)
	}
	if _, _, err := initCLI(t, xy, "add-repo", "--target", "main", checkout, "--json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(xy, "api", "README.md")); err != nil {
		t.Fatalf("xy has no api worktree: %v", err)
	}
	owner := filepath.Join(root, ".bare", "api.git")
	if got := git(t, root, "--git-dir="+owner, "rev-parse", "--is-bare-repository"); got != "true" {
		t.Fatalf("no project owner: %s", got)
	}
	if common := git(t, filepath.Join(xy, "api"), "rev-parse", "--path-format=absolute", "--git-common-dir"); !sameFile(common, owner) {
		t.Fatalf("api worktree hangs off %s, not the project owner", common)
	}
	registry, err := os.ReadFile(filepath.Join(root, ".taba", "config", "repos.yml"))
	if err != nil || !strings.Contains(string(registry), "name: api") {
		t.Fatalf("project registry: %v\n%s", err, registry)
	}
	if data, _ := os.ReadFile(filepath.Join(filepath.Dir(base), "data", "repos.yml")); strings.Contains(string(data), "api") {
		t.Fatalf("an ad-hoc project wrote the per-user registry:\n%s", data)
	}
	if _, _, err := initCLI(t, root, "new", "yz", "api", "--no-open", "--json"); err != nil {
		t.Fatal(err)
	}
	yz := filepath.Join(root, "yz")
	if _, err := os.Stat(filepath.Join(yz, "api", "README.md")); err != nil {
		t.Fatalf("yz has no api worktree: %v", err)
	}
	show, _, err := initCLI(t, yz, "project", "show", "--json")
	inspection := decodeInspection(t, show)
	if err != nil || inspection.Data.Location != "member-collection" || inspection.Data.Project == nil || !sameFile(inspection.Data.Project.Root, root) || len(inspection.Data.Repos) != 1 {
		t.Fatalf("project show from yz: %v\n%s", err, show)
	}
	rootShow, _, err := initCLI(t, root, "project", "show", "--json")
	if err != nil || decodeInspection(t, rootShow).Data.Location != "project" {
		t.Fatalf("project show at the root: %v\n%s", err, rootShow)
	}
	// A sibling created from a member belongs to the project too.
	if _, _, err := initCLI(t, xy, "new", "zz", "--no-open", "--json"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := initCLI(t, filepath.Join(root, "zz"), "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "member-collection" {
		t.Fatalf("zz is not a member: %v\n%s", err, out)
	}
	// Rerunning init in the project changes nothing and says so.
	if out, _, err := initCLI(t, root, "init"); err != nil || !strings.Contains(out, "nothing to initialize") {
		t.Fatalf("rerun at the root: %v\n%s", err, out)
	}
	// An unknown name is refused rather than guessed.
	if _, _, err := initCLI(t, xy, "add-repo", "web", "--json"); err == nil || !strings.Contains(err.Error(), "does not list it") {
		t.Fatalf("unknown name: %v", err)
	}
}

func sameFile(a, b string) bool {
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// TestInitFromProjectRepository: --remote clones the project repository,
// creates the first collection and completes an interrupted rerun; an
// ordinary repository is refused and its clone removed.
func TestInitFromProjectRepository(t *testing.T) {
	base := initEnv(t)
	remote, _ := syntheticRemote(t, base, "example-harness", map[string]string{
		".harness-repos.yml": "schema_version: 1\nrepos:\n  - name: example-harness\n    remote: {remote}\n    default_ref: origin/main\n",
		".taba-version":      "0.2.12\n",
		"taba.toml":          "",
	})
	plain, _ := syntheticRemote(t, base, "app", map[string]string{"README.md": "app\n"})
	root := filepath.Join(base, "workspace")
	writeFile(t, filepath.Join(root, "mise.toml"), "[tools]\n")
	dry, _, err := initCLI(t, root, "init", "--remote", remote, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if dryLong, _, _ := initCLI(t, root, "project", "init", "--remote", remote, "--dry-run", "--json"); dry != dryLong {
		t.Fatalf("plans differ:\n%s\n%s", dry, dryLong)
	}
	if entries := treeOf(t, root); !slices.Equal(entries, []string{"mise.toml"}) {
		t.Fatalf("dry run wrote %v", entries)
	}
	plan := decodeInit(t, dry).Data
	if _, _, err := initCLI(t, root, "init", "--remote", remote, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	for _, s := range plan.Steps {
		if _, err := os.Stat(s.Path); err != nil {
			t.Errorf("planned %s %s missing: %v", s.Action, s.Path, err)
		}
	}
	harness := filepath.Join(root, "main", "harness")
	if head, tip := git(t, harness, "rev-parse", "HEAD"), git(t, root, "--git-dir="+filepath.Join(root, ".bare", "example-harness.git"), "rev-parse", "origin/main"); head != tip {
		t.Fatalf("harness at %s, want origin/main %s", head, tip)
	}
	if fetch := git(t, root, "--git-dir="+filepath.Join(root, ".bare", "example-harness.git"), "config", "remote.origin.fetch"); fetch != "+refs/heads/*:refs/remotes/origin/*" {
		t.Fatalf("fetch refspec %q", fetch)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "mise.toml")); string(data) != "[tools]\n" {
		t.Fatalf("mise.toml changed: %q", data)
	}
	// A rerun finds every step done.
	again, _, err := initCLI(t, root, "init", "--remote", remote, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range decodeInit(t, again).Data.Steps {
		if (s.Action == "clone" || s.Action == "checkout" || s.Action == "write") && !s.Done {
			t.Errorf("rerun would repeat %s %s", s.Action, s.Path)
		}
	}
	if _, _, err := initCLI(t, root, "init", "--remote", remote, "--yes", "--json"); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	// A project that has its owner and root selection but not this
	// collection gets it from a rerun naming it, with a relative remote.
	rel, err := filepath.Rel(root, remote)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, root, "init", "--remote", rel, "--collection", "second", "--ref", "origin/main", "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "second", "harness", ".harness-repos.yml")); err != nil {
		t.Fatalf("second collection: %v", err)
	}
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, other, "init", "--remote", plain, "--yes", "--json"); err == nil || !strings.Contains(err.Error(), "not a project repository") {
		t.Fatalf("ordinary repository accepted: %v", err)
	}
	if entries := treeOf(t, other); len(entries) != 0 {
		t.Fatalf("refused setup left %v", entries)
	}
}

// TestNewStandalone: one ad-hoc collection, in the current directory or a
// named folder, never inside a project.
func TestNewStandalone(t *testing.T) {
	base := initEnv(t)
	_, checkout := syntheticRemote(t, base, "api", map[string]string{"README.md": "api\n"})
	here := filepath.Join(base, "here")
	if err := os.MkdirAll(here, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, here, "new", "--standalone", "--json"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := initCLI(t, here, "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "standalone-ad-hoc" {
		t.Fatalf("current directory: %v\n%s", err, out)
	}
	// A named folder is relative to the current directory; a checkout given
	// by path takes its remote's default branch without a terminal.
	if _, _, err := initCLI(t, base, "new", "--standalone", "named", checkout, "--json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "named", "api", "README.md")); err != nil {
		t.Fatalf("named folder lacks api: %v", err)
	}
	// A standalone collection records its repositories in the per-user
	// registry, not a project registry; this checks that.
	if data, err := os.ReadFile(filepath.Join(filepath.Dir(base), "data", "repos.yml")); err != nil || !strings.Contains(string(data), "api") {
		t.Fatalf("per-user registry: %v\n%s", err, data)
	}
	busy := filepath.Join(base, "busy")
	writeFile(t, filepath.Join(busy, "notes.txt"), "mine\n")
	if _, _, err := initCLI(t, busy, "new", "--standalone"); err == nil {
		t.Fatal("a folder with other files became a collection")
	}
	root := filepath.Join(base, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, root, "init", "--local", "--yes"); err != nil {
		t.Fatal(err)
	}
	// Inside a project it stays standalone: not enlisted, with its own
	// registry and its own secrets root.
	if _, _, err := initCLI(t, root, "new", "--standalone", "inside", "--json"); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "inside")
	if out, _, err := initCLI(t, inside, "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "standalone-ad-hoc" {
		t.Fatalf("inside a project: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(inside, taba.CollectionDescriptorFile)); !os.IsNotExist(err) {
		t.Fatalf("the standalone collection was enlisted: %v", err)
	}
	env, err := os.ReadFile(filepath.Join(inside, ".env.collection"))
	if err != nil || !strings.Contains(string(env), "TABA_CONFIG_ROOT='"+filepath.Join(inside, ".config")+"'") {
		t.Fatalf("secrets root is not the collection's own: %v\n%s", err, env)
	}
	if _, _, err := initCLI(t, here, "new", "--standalone", "--issue", "x-1"); err == nil {
		t.Fatal("--standalone took --issue")
	}
}

// TestInitRemoteResumesAnInterruptedSetup: a run that stopped after cloning,
// or after creating the collection but before mise install finished, is
// completed by a rerun rather than reported as done.
func TestInitRemoteResumesAnInterruptedSetup(t *testing.T) {
	base := initEnv(t)
	remote, _ := syntheticRemote(t, base, "example-harness", map[string]string{
		".harness-repos.yml": "schema_version: 1\nrepos:\n  - name: example-harness\n    remote: {remote}\n    default_ref: origin/main\n",
		".taba-version":      "0.2.12\n",
		"taba.toml":          "",
	})

	// Only the clone: init alone refuses the leftover, --remote completes it.
	cloned := filepath.Join(base, "cloned")
	if err := os.MkdirAll(filepath.Join(cloned, ".bare"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, cloned, "clone", "-q", "--bare", remote, filepath.Join(cloned, ".bare", "example-harness.git"))
	if out, _, err := initCLI(t, cloned, "init", "--json"); err == nil || !slices.Contains(decodeInit(t, out).Data.Blocking, ".bare") {
		t.Fatalf("leftover clone not named: %v\n%s", err, out)
	}
	dry, _, err := initCLI(t, cloned, "init", "--remote", remote, "--dry-run", "--json")
	if plan := decodeInit(t, dry).Data; err != nil || !plan.Resumed || !plan.Steps[0].Done {
		t.Fatalf("resume plan: %v\n%s", err, dry)
	}
	if _, _, err := initCLI(t, cloned, "init", "--remote", remote, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cloned, "main", "harness", ".harness-repos.yml")); err != nil {
		t.Fatalf("resumed setup has no collection: %v", err)
	}

	// mise install fails once, after the collection exists.
	stub := filepath.Join(base, "stub")
	calls := filepath.Join(base, "mise-calls")
	writeFile(t, filepath.Join(stub, "mise"), "#!/bin/sh\necho \"$1\" >> "+calls+"\nif [ \"$1\" = install ] && [ ! -e "+filepath.Join(base, "mise-ok")+" ]; then echo 'download failed' >&2; exit 1; fi\nexit 0\n")
	if err := os.Chmod(filepath.Join(stub, "mise"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub+":/usr/bin:/bin")
	failed := filepath.Join(base, "failed")
	if err := os.MkdirAll(failed, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, failed, "init", "--remote", remote, "--yes", "--json"); err == nil || !strings.Contains(err.Error(), "mise install failed") {
		t.Fatalf("first run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(failed, "main", "harness")); err != nil {
		t.Fatalf("the failure was not after the collection: %v", err)
	}
	again, _, err := initCLI(t, failed, "init", "--remote", remote, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range decodeInit(t, again).Data.Steps {
		if s.Action == "run" && s.Done {
			t.Fatalf("rerun would skip the setup that failed:\n%s", again)
		}
	}
	// The rerun repeats the setup itself, not only the install: an output of
	// setup that went missing comes back.
	env := filepath.Join(failed, "main", ".env.collection")
	if err := os.Remove(env); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(base, "mise-ok"), "")
	if _, _, err := initCLI(t, failed, "init", "--remote", remote, "--yes", "--json"); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if _, err := os.Stat(env); err != nil {
		t.Fatalf("rerun did not repeat the collection setup: %v", err)
	}
	log, _ := os.ReadFile(calls)
	if strings.Count(string(log), "install\n") != 2 {
		t.Fatalf("mise install ran %d times, want 2:\n%s", strings.Count(string(log), "install\n"), log)
	}

	// A folder that does not exist yet inside a checkout is refused too.
	checkout := filepath.Join(base, "checkout")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, checkout, "init", "-q")
	out, _, err := initCLI(t, checkout, "init", "new-folder", "--local", "--yes", "--json")
	if err == nil || decodeInit(t, out).Data.Place != taba.InitUnrelatedFolder {
		t.Fatalf("new folder inside a checkout: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(checkout, "new-folder")); !os.IsNotExist(err) {
		t.Fatalf("init wrote inside the checkout: %v", err)
	}
}
