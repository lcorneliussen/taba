package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

const adoptSecret = "SECRET=never-printed"

// adoptFixture is a checkout of app with everything adoption must keep: an
// unpublished commit on a feature branch, a local-only branch, a tag, a
// stash, staged, unstaged and untracked changes, an ignored .env readable
// only by its owner, ignored build output and a log, tracked and untracked
// symlinks, local Git configuration and a hook.
func adoptFixture(t *testing.T, base string) (checkout, remote string) {
	t.Helper()
	remote, checkout = syntheticRemote(t, base, "app", map[string]string{"README.md": "app\n", ".gitignore": ".env\nbuild/\n*.log\n"})
	git(t, checkout, "switch", "-q", "-c", "feature")
	writeFile(t, filepath.Join(checkout, "feature.txt"), "unpublished\n")
	if err := os.Symlink("README.md", filepath.Join(checkout, "tracked-link")); err != nil {
		t.Fatal(err)
	}
	git(t, checkout, "add", "-A")
	git(t, checkout, "commit", "-q", "-m", "unpublished work")
	git(t, checkout, "branch", "local-only")
	git(t, checkout, "tag", "v1")
	writeFile(t, filepath.Join(checkout, "stashed.txt"), "stashed\n")
	git(t, checkout, "add", "stashed.txt")
	git(t, checkout, "stash", "push", "-q", "-m", "kept")
	writeFile(t, filepath.Join(checkout, "staged.txt"), "staged\n")
	git(t, checkout, "add", "staged.txt")
	writeFile(t, filepath.Join(checkout, "README.md"), "app\nedited\n")
	writeFile(t, filepath.Join(checkout, "untracked.txt"), "untracked\n")
	if err := os.Symlink("README.md", filepath.Join(checkout, "untracked-link")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(checkout, ".env"), adoptSecret+"\n")
	if err := os.Chmod(filepath.Join(checkout, ".env"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(checkout, "build", "out.bin"), "built\n")
	writeFile(t, filepath.Join(checkout, "debug.log"), "log\n")
	git(t, checkout, "config", "adopt.marker", "kept")
	writeFile(t, filepath.Join(checkout, ".git", "hooks", "pre-commit"), "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(filepath.Join(checkout, ".git", "hooks", "pre-commit"), 0o755); err != nil {
		t.Fatal(err)
	}
	return checkout, remote
}

// gitState is what native Git commands report about a checkout.
func gitState(t *testing.T, dir string) string {
	t.Helper()
	return strings.Join([]string{
		git(t, dir, "branch", "--show-current"),
		git(t, dir, "status", "--porcelain=v1", "--untracked-files=all"),
		git(t, dir, "for-each-ref", "--format=%(objectname) %(refname)"),
		git(t, dir, "stash", "list", "--format=%H %gs"),
		git(t, dir, "log", "--format=%H %s", "-3"),
		git(t, dir, "config", "adopt.marker"),
	}, "\n--\n")
}

func entriesOf(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// TestAdoptCheckoutInPlace: a checkout becomes a local project in place,
// with nothing lost, only the selected ignored file moved, and the dry run
// naming everything it writes. Native Git keeps working in the moved
// checkout, and another collection reuses the same owner.
func TestAdoptCheckoutInPlace(t *testing.T) {
	base := initEnv(t)
	root, _ := adoptFixture(t, base)
	before := gitState(t, root)
	tree := treeOf(t, root)

	dry, _, err := initCLI(t, root, "init", "--adopt", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if long, _, _ := initCLI(t, root, "project", "init", "--adopt", "--dry-run", "--json"); long != dry {
		t.Fatalf("init and project init plan differently:\n%s\n%s", dry, long)
	}
	plan := decodeInit(t, dry).Data
	a := plan.Adopt
	if a == nil || a.Repo != "app" || a.Branch != "feature" || a.Changes != 4 || a.DefaultRef != "origin/main" {
		t.Fatalf("adopt plan: %+v", a)
	}
	if len(a.Config) != 1 || a.Config[0].Path != ".env" || a.Config[0].Mode != "0600" || a.Config[0].Selected {
		t.Fatalf("configuration candidates: %+v", a.Config)
	}
	var ignored []string
	for _, f := range a.Ignored {
		ignored = append(ignored, f.Path+":"+f.Kind)
	}
	if !slices.Equal(ignored, []string{"build:directory", "debug.log:file"}) {
		t.Fatalf("other ignored paths: %v", ignored)
	}
	if after := treeOf(t, root); !slices.Equal(tree, after) {
		t.Fatalf("dry run changed files:\nbefore %v\nafter  %v", tree, after)
	}
	text, _, err := initCLI(t, root, "init", "--adopt", "--config", ".env", "--dry-run")
	if err != nil || !strings.Contains(text, ".config/app/.env") || !strings.Contains(text, "permissions 0600 kept") {
		t.Fatalf("plan text: %v\n%s", err, text)
	}
	selected, _, err := initCLI(t, root, "init", "--adopt", "--config", ".env", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	plan = decodeInit(t, selected).Data

	out, errOut, err := initCLI(t, root, "init", "--adopt", "--config", ".env", "--yes", "--json")
	if err != nil {
		t.Fatalf("adopt: %v\n%s\n%s", err, out, errOut)
	}
	for _, output := range []string{dry, text, selected, out, errOut} {
		if strings.Contains(output, "never-printed") {
			t.Fatalf("a secret value was printed:\n%s", output)
		}
	}
	if got := entriesOf(t, root); !slices.Equal(got, []string{".bare", ".config", ".taba", "main"}) {
		t.Fatalf("project root holds %v", got)
	}
	for _, s := range plan.Steps {
		if s.Action == "move" || s.Action == "write" {
			if _, err := os.Lstat(s.Path); err != nil {
				t.Errorf("planned %s %s missing: %v", s.Action, s.Path, err)
			}
		}
	}
	worktree := filepath.Join(root, "main", "app")
	if after := gitState(t, worktree); after != before {
		t.Fatalf("Git state changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	owner := filepath.Join(root, ".bare", "app.git")
	if common := git(t, worktree, "rev-parse", "--path-format=absolute", "--git-common-dir"); !sameFile(common, owner) {
		t.Fatalf("worktree hangs off %s", common)
	}
	if got := git(t, root, "--git-dir="+owner, "rev-parse", "--is-bare-repository"); got != "true" {
		t.Fatalf("owner is not bare: %s", got)
	}
	if info, err := os.Stat(filepath.Join(owner, "hooks", "pre-commit")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("hook lost: %v", err)
	}
	// The selected file moved and is linked back, permissions and contents
	// kept; every other ignored path stayed as it was.
	scoped := filepath.Join(root, ".config", "app", ".env")
	if target, err := os.Readlink(filepath.Join(worktree, ".env")); err != nil || target != scoped {
		t.Fatalf(".env link: %q %v", target, err)
	}
	if info, err := os.Stat(scoped); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("scoped .env: %v %v", info, err)
	}
	if data, _ := os.ReadFile(filepath.Join(worktree, ".env")); string(data) != adoptSecret+"\n" {
		t.Fatalf(".env contents changed")
	}
	for _, path := range []string{"build/out.bin", "debug.log"} {
		if info, err := os.Lstat(filepath.Join(worktree, path)); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s did not stay in the worktree: %v", path, err)
		}
	}
	for _, link := range []string{"tracked-link", "untracked-link"} {
		if target, err := os.Readlink(filepath.Join(worktree, link)); err != nil || target != "README.md" {
			t.Errorf("%s: %q %v", link, target, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, ".taba-adopting")); !os.IsNotExist(err) {
		t.Fatalf("staging folder left behind: %v", err)
	}
	// Native Git keeps working: commit the staged change on the same branch.
	git(t, worktree, "commit", "-q", "-m", "after adoption")
	if log := git(t, worktree, "log", "--format=%s", "-2"); log != "after adoption\nunpublished work" {
		t.Fatalf("log after commit: %s", log)
	}
	show, _, err := initCLI(t, root, "project", "show", "--json")
	inspection := decodeInspection(t, show)
	if err != nil || inspection.Data.Location != "project" || len(inspection.Data.Repos) != 1 || inspection.Data.Repos[0].Name != "app" {
		t.Fatalf("project show at the root: %v\n%s", err, show)
	}
	if out, _, err := initCLI(t, filepath.Join(root, "main"), "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "member-collection" {
		t.Fatalf("project show in main: %v\n%s", err, out)
	}
	if _, _, err := initCLI(t, root, "new", "other", "app", "--no-open", "--json"); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "other", "app")
	if common := git(t, other, "rev-parse", "--path-format=absolute", "--git-common-dir"); !sameFile(common, owner) {
		t.Fatalf("other/app hangs off %s, not the adopted owner", common)
	}
	if got := entriesOf(t, filepath.Join(root, ".bare")); !slices.Equal(got, []string{"app.git"}) {
		t.Fatalf(".bare holds %v", got)
	}
	if out, _, err := initCLI(t, root, "init"); err != nil || !strings.Contains(out, "nothing to initialize") || !strings.Contains(out, "--remote <url>") {
		t.Fatalf("rerun at the root: %v\n%s", err, out)
	}
	if _, _, err := initCLI(t, root, "init", "--adopt", "--yes"); err == nil {
		t.Fatal("a project root was adopted again")
	}
}

// adoptProjectRepository is a project repository whose registry lists app
// from appRemote, or only itself when appRemote is empty.
func adoptProjectRepository(t *testing.T, base, name, appRemote string) string {
	t.Helper()
	registry := "schema_version: 1\nrepos:\n  - name: " + name + "\n    remote: {remote}\n    default_ref: origin/main\n"
	if appRemote != "" {
		registry += "  - name: app\n    remote: " + appRemote + "\n    default_ref: origin/main\n"
	}
	remote, _ := syntheticRemote(t, base, name, map[string]string{".harness-repos.yml": registry, ".taba-version": "0.2.12\n", "taba.toml": ""})
	return remote
}

// TestAdoptThenAttachProjectRepository: an adopted project attaches an
// existing project repository later, reusing the adopted owner and checkout
// with their local work. A project repository that does not list the
// adopted repository is refused and leaves the project as it was.
func TestAdoptThenAttachProjectRepository(t *testing.T) {
	base := initEnv(t)
	root, appRemote := adoptFixture(t, base)
	before := gitState(t, root)
	if _, _, err := initCLI(t, root, "init", "--adopt", "--config", ".env", "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(root, "main", "app")

	unrelated := adoptProjectRepository(t, base, "unrelated-project", "")
	tree := treeOf(t, root)
	if _, _, err := initCLI(t, root, "init", "--remote", unrelated, "--yes", "--json"); err == nil || !strings.Contains(err.Error(), "does not list app") {
		t.Fatalf("unrelated project repository: %v", err)
	}
	if after := treeOf(t, root); !slices.Equal(tree, after) {
		t.Fatalf("a refused attach changed files:\nbefore %v\nafter  %v", tree, after)
	}

	project := adoptProjectRepository(t, base, "example-project", appRemote)
	dry, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if after := treeOf(t, root); !slices.Equal(tree, after) {
		t.Fatalf("attach dry run changed files")
	}
	if _, _, err := initCLI(t, root, "project", "init", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	for _, s := range decodeInit(t, dry).Data.Steps {
		_, err := os.Lstat(s.Path)
		if (s.Action == "remove") == (err == nil) {
			t.Errorf("planned %s %s: %v", s.Action, s.Path, err)
		}
	}
	if got := entriesOf(t, filepath.Join(root, ".bare")); !slices.Equal(got, []string{"app.git", "example-project.git"}) {
		t.Fatalf(".bare holds %v: a duplicate owner was cloned", got)
	}
	show, _, err := initCLI(t, root, "project", "show", "--json")
	inspection := decodeInspection(t, show)
	if err != nil || inspection.Data.Location != "project" || inspection.Data.Project == nil || inspection.Data.Project.Harness != "example-project" || len(inspection.Data.Repos) != 2 {
		t.Fatalf("project show after attaching: %v\n%s", err, show)
	}
	if out, _, err := initCLI(t, filepath.Join(root, "main"), "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "member-collection" {
		t.Fatalf("main after attaching: %v\n%s", err, out)
	}
	if after := gitState(t, worktree); after != before {
		t.Fatalf("Git state changed by attaching:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if data, err := os.ReadFile(filepath.Join(worktree, ".env")); err != nil || string(data) != adoptSecret+"\n" {
		t.Fatalf(".env after attaching: %v", err)
	}
	if _, _, err := initCLI(t, root, "new", "third", "app", "--no-open", "--json"); err != nil {
		t.Fatal(err)
	}
	if common := git(t, filepath.Join(root, "third", "app"), "rev-parse", "--path-format=absolute", "--git-common-dir"); !sameFile(common, filepath.Join(root, ".bare", "app.git")) {
		t.Fatalf("third/app hangs off %s", common)
	}
	// A rerun completes rather than repeats.
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatalf("rerun: %v", err)
	}
}

// TestAdoptAndAttachInOneRun: --adopt --remote adopts and attaches together.
func TestAdoptAndAttachInOneRun(t *testing.T) {
	base := initEnv(t)
	root, appRemote := adoptFixture(t, base)
	// The checkout itself tracks paths the new layout uses: its own main/app
	// and .mise/config.toml move into the worktree like everything else.
	writeFile(t, filepath.Join(root, "main", "app", "notes.txt"), "tracked\n")
	writeFile(t, filepath.Join(root, ".mise", "config.toml"), "[tools]\n")
	git(t, root, "add", "main/app/notes.txt", ".mise/config.toml")
	git(t, root, "commit", "-q", "-m", "paths the layout also uses")
	before := gitState(t, root)
	project := adoptProjectRepository(t, base, "example-project", appRemote)
	if _, _, err := initCLI(t, root, "init", "--adopt", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"main/app/main/app/notes.txt", "main/app/.mise/config.toml"} {
		if _, err := os.Stat(filepath.Join(root, path)); err != nil {
			t.Errorf("tracked %s did not move with the worktree: %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "main", "harness", ".harness-repos.yml")); err != nil {
		t.Fatalf("no project repository checkout: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, taba.ProjectDescriptorFile)); !os.IsNotExist(err) {
		t.Fatalf("the local descriptor stayed: %v", err)
	}
	if after := gitState(t, filepath.Join(root, "main", "app")); after != before {
		t.Fatalf("Git state changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// TestAdoptRefusesUnsupportedCheckouts: every unsupported layout is refused
// before anything moves, with the reason.
func TestAdoptRefusesUnsupportedCheckouts(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a fresh checkout per unsupported layout and waits on a real process scan")
	}
	base := initEnv(t)
	n := 0
	fresh := func(t *testing.T) string {
		n++
		_, checkout := syntheticRemote(t, filepath.Join(base, fmt.Sprint(n)), "app", map[string]string{"README.md": "app\n", ".gitignore": "*.local\n"})
		return checkout
	}
	// diverge leaves branches main and other changing README differently.
	diverge := func(t *testing.T, dir string) {
		git(t, dir, "switch", "-q", "-c", "other")
		writeFile(t, filepath.Join(dir, "README.md"), "other\n")
		git(t, dir, "commit", "-q", "-am", "other")
		git(t, dir, "switch", "-q", "main")
		writeFile(t, filepath.Join(dir, "README.md"), "main\n")
		git(t, dir, "commit", "-q", "-am", "main")
	}
	cases := []struct {
		name, reason string
		setup        func(t *testing.T, dir string) string
	}{
		{"linked worktrees", "linked worktrees", func(t *testing.T, dir string) string {
			git(t, dir, "worktree", "add", "-q", "--detach", filepath.Join(filepath.Dir(dir), "extra"))
			return dir
		}},
		{"a linked worktree itself", ".git is a file", func(t *testing.T, dir string) string {
			extra := filepath.Join(filepath.Dir(dir), "extra")
			git(t, dir, "worktree", "add", "-q", "--detach", extra)
			return extra
		}},
		{"a merge in progress", "a merge is in progress", func(t *testing.T, dir string) string {
			diverge(t, dir)
			_ = exec.Command("git", "-C", dir, "merge", "other").Run()
			return dir
		}},
		{"a rebase in progress", "a rebase is in progress", func(t *testing.T, dir string) string {
			diverge(t, dir)
			_ = exec.Command("git", "-C", dir, "rebase", "other").Run()
			return dir
		}},
		{"a cherry-pick in progress", "a cherry-pick is in progress", func(t *testing.T, dir string) string {
			diverge(t, dir)
			_ = exec.Command("git", "-C", dir, "cherry-pick", "other").Run()
			return dir
		}},
		{"a revert in progress", "a revert is in progress", func(t *testing.T, dir string) string {
			writeFile(t, filepath.Join(dir, "README.md"), "v2\n")
			git(t, dir, "commit", "-q", "-am", "v2")
			writeFile(t, filepath.Join(dir, "README.md"), "v3\n")
			git(t, dir, "commit", "-q", "-am", "v3")
			_ = exec.Command("git", "-C", dir, "revert", "--no-edit", "HEAD~1").Run()
			return dir
		}},
		{"Git LFS", "Git LFS", func(t *testing.T, dir string) string {
			if err := os.MkdirAll(filepath.Join(dir, ".git", "lfs", "objects"), 0o755); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		{"a sparse checkout", "a sparse checkout", func(t *testing.T, dir string) string {
			git(t, dir, "config", "core.sparseCheckout", "true")
			return dir
		}},
		{"per-worktree configuration", "per-worktree configuration", func(t *testing.T, dir string) string {
			git(t, dir, "config", "extensions.worktreeConfig", "true")
			return dir
		}},
		{"a split index", "a split index", func(t *testing.T, dir string) string {
			git(t, dir, "config", "core.splitIndex", "true")
			return dir
		}},
		{"a bisect in progress", "a bisect is in progress", func(t *testing.T, dir string) string {
			git(t, dir, "bisect", "start")
			return dir
		}},
		{"a running Git command", "index.lock", func(t *testing.T, dir string) string {
			writeFile(t, filepath.Join(dir, ".git", "index.lock"), "")
			return dir
		}},
		{"submodules", "submodules", func(t *testing.T, dir string) string {
			writeFile(t, filepath.Join(dir, ".gitmodules"), "")
			return dir
		}},
		{"no origin", "no origin remote", func(t *testing.T, dir string) string {
			git(t, dir, "remote", "remove", "origin")
			return dir
		}},
		{"a nested checkout", "nested inside the Git checkout", func(t *testing.T, dir string) string {
			outer := filepath.Dir(dir)
			git(t, outer, "init", "-q")
			return dir
		}},
		{"inside shared owners", "holds shared owners", func(t *testing.T, dir string) string {
			if err := os.MkdirAll(filepath.Join(filepath.Dir(dir), ".bare"), 0o755); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		{"a staging folder in the way", ".taba-adopting exists", func(t *testing.T, dir string) string {
			writeFile(t, filepath.Join(dir, ".taba-adopting", "mine.txt"), "mine\n")
			return dir
		}},
		{"an absolute symlink into the checkout", "points into the checkout by absolute path", func(t *testing.T, dir string) string {
			if err := os.Symlink(filepath.Join(dir, "README.md"), filepath.Join(dir, "absolute")); err != nil {
				t.Fatal(err)
			}
			git(t, dir, "add", "absolute")
			git(t, dir, "commit", "-q", "-m", "absolute link")
			return dir
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tc.setup(t, fresh(t))
			tree := treeOf(t, dir)
			out, _, err := initCLI(t, dir, "init", "--json")
			plan := decodeInit(t, out).Data
			if err == nil || plan.Place != taba.InitGitCheckout || len(plan.Options) != 0 || !strings.Contains(strings.Join(plan.Blocking, "\n"), tc.reason) {
				t.Fatalf("not refused for %q: %v\n%s", tc.reason, err, out)
			}
			if _, _, err := initCLI(t, dir, "init", "--adopt", "--yes"); err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("--adopt: %v", err)
			}
			if after := treeOf(t, dir); !slices.Equal(tree, after) {
				t.Fatalf("a refusal changed files:\nbefore %v\nafter  %v", tree, after)
			}
		})
	}
	// Configuration selection takes only ignored, untracked regular files.
	dir := fresh(t)
	writeFile(t, filepath.Join(dir, "notes.txt"), "not ignored\n")
	writeFile(t, filepath.Join(dir, "real.local"), "ignored\n")
	if err := os.Symlink("real.local", filepath.Join(dir, "link.local")); err != nil {
		t.Fatal(err)
	}
	for path, reason := range map[string]string{"README.md": "Git tracks it", "notes.txt": "not ignored", "link.local": "only regular files", "../outside": "escapes", "missing.local": "no such file"} {
		if _, _, err := initCLI(t, dir, "init", "--adopt", "--config", path, "--dry-run"); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("--config %s: %v, want %q", path, err, reason)
		}
	}
	if _, _, err := initCLI(t, dir, "init", "--local", "--config", "real.local", "--dry-run"); err == nil {
		t.Error("--config was accepted without --adopt")
	}
	// A process working inside the checkout stops the adoption.
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	sleeper := exec.Command("sleep", "30")
	sleeper.Dir = sub
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() })
	if _, _, err := initCLI(t, dir, "init", "--adopt", "--dry-run"); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("process %d works in sub", sleeper.Process.Pid)) {
		t.Fatalf("a process in the checkout: %v", err)
	}
}

// TestAttachRefusesWhatItCannotReuse: a project repository listing the
// adopted repository with another remote, local configuration attaching
// would drop, and a harness folder in the way are each refused with nothing
// changed; an attach that stopped after its clone and checkout is completed
// by a rerun.
func TestAttachRefusesWhatItCannotReuse(t *testing.T) {
	base := initEnv(t)
	root, appRemote := adoptFixture(t, base)
	if _, _, err := initCLI(t, root, "init", "--adopt", "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	elsewhere := adoptProjectRepository(t, base, "elsewhere-project", "https://example.invalid/example-org/app.git")
	project := adoptProjectRepository(t, base, "example-project", appRemote)
	refused := func(reason string, args ...string) {
		t.Helper()
		tree := treeOf(t, root)
		if _, _, err := initCLI(t, root, append([]string{"init", "--yes", "--json"}, args...)...); err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("attach %v: %v, want %q", args, err, reason)
		}
		if after := treeOf(t, root); !slices.Equal(tree, after) {
			t.Fatalf("a refused attach changed files:\nbefore %v\nafter  %v", tree, after)
		}
	}
	refused("lists app with remote https://example.invalid/example-org/app.git", "--remote", elsewhere)

	local := filepath.Join(root, ".taba", "config", "taba.toml")
	writeFile(t, local, "[secrets]\n")
	refused("has its own configuration", "--remote", project)
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}

	harness := filepath.Join(root, "main", "harness")
	writeFile(t, filepath.Join(harness, "mine.txt"), "mine\n")
	refused("is not a checkout of the project repository", "--remote", project)
	if err := os.RemoveAll(harness); err != nil {
		t.Fatal(err)
	}

	// An attach interrupted after cloning and checking out the project
	// repository: the local project is still intact and a rerun completes it.
	owner := filepath.Join(root, ".bare", "example-project.git")
	git(t, root, "clone", "-q", "--bare", project, owner)
	git(t, root, "--git-dir="+owner, "worktree", "add", "-q", "--detach", harness, "main")
	dry, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range decodeInit(t, dry).Data.Steps {
		if (s.Action == "clone" || s.Action == "checkout") && !s.Done {
			t.Errorf("rerun would repeat %s %s", s.Action, s.Path)
		}
	}
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, taba.ProjectDescriptorFile)); !os.IsNotExist(err) {
		t.Fatalf("the local descriptor stayed: %v", err)
	}
	if got := entriesOf(t, filepath.Join(root, ".bare")); !slices.Equal(got, []string{"app.git", "example-project.git"}) {
		t.Fatalf(".bare holds %v", got)
	}
}

// TestAdoptAsksOnATerminal: on a terminal adoption asks per configuration
// candidate and for an optional project repository; a no keeps the file in
// the worktree, a yes moves it.
func TestAdoptAsksOnATerminal(t *testing.T) {
	base := initEnv(t)
	initInteractive = func() bool { return true }
	for _, tc := range []struct {
		answer string
		moved  bool
	}{{"n", false}, {"y", true}} {
		t.Run(tc.answer, func(t *testing.T) {
			root, _ := adoptFixture(t, filepath.Join(base, tc.answer))
			initInput = strings.NewReader(tc.answer + "\n\ny\n")
			_, prompts, err := initCLI(t, root, "init", "--adopt")
			if err != nil || !strings.Contains(prompts, "Move .env (ignored, 0600)") || !strings.Contains(prompts, "Attach an existing project repository now?") || !strings.Contains(prompts, "Apply this plan?") {
				t.Fatalf("prompts: %v\n%s", err, prompts)
			}
			info, err := os.Lstat(filepath.Join(root, "main", "app", ".env"))
			if err != nil {
				t.Fatal(err)
			}
			if moved := info.Mode()&os.ModeSymlink != 0; moved != tc.moved {
				t.Fatalf(".env moved = %v, want %v", moved, tc.moved)
			}
			if _, err := os.Lstat(filepath.Join(root, ".config", "app", ".env")); (err == nil) != tc.moved {
				t.Fatalf("scoped .env present = %v, want %v", err == nil, tc.moved)
			}
		})
	}
}

// TestAttachNamesTheCollectionToComplete: an attach whose collection setup
// fails after the project repository took over says how to complete it,
// naming the collection, and that rerun completes it.
func TestAttachNamesTheCollectionToComplete(t *testing.T) {
	base := initEnv(t)
	root, appRemote := adoptFixture(t, base)
	if _, _, err := initCLI(t, root, "init", "--adopt", "--collection", "work", "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	project := adoptProjectRepository(t, base, "example-project", appRemote)
	// A receiving environment that is not a regular file stops the setup.
	blocker := filepath.Join(root, "work", ".env.collection.local")
	if err := os.Remove(blocker); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocker, 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json")
	if err == nil || !strings.Contains(err.Error(), "init --remote "+project+" --collection work") {
		t.Fatalf("no completion hint naming the collection: %v", err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--collection", "work", "--yes", "--json"); err != nil {
		t.Fatalf("completing: %v", err)
	}
	if out, _, err := initCLI(t, filepath.Join(root, "work"), "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "member-collection" {
		t.Fatalf("work after completing: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "work", ".env.collection")); err != nil {
		t.Fatalf("work was not set up: %v", err)
	}
}

// TestAdoptAndAttachNamesTheCollectionToComplete: when adopting and
// attaching in one run fails in the collection setup, the error gives the
// one completion that names the collection, not a plain rerun.
func TestAdoptAndAttachNamesTheCollectionToComplete(t *testing.T) {
	base := initEnv(t)
	root, appRemote := adoptFixture(t, base)
	// The project repository's env.pre hook is not executable, which stops
	// the collection setup only once that repository has taken over.
	project, _ := syntheticRemote(t, base, "example-project", map[string]string{
		".harness-repos.yml":   "schema_version: 1\nrepos:\n  - name: example-project\n    remote: {remote}\n    default_ref: origin/main\n  - name: app\n    remote: " + appRemote + "\n    default_ref: origin/main\n",
		".taba-version":        "0.2.12\n",
		"taba.toml":            "",
		"hooks/wtc/env.pre.sh": "#!/bin/sh\nexit 0\n", // taba:allow-wtc: the hook directory the CLI reads
	})
	_, _, err := initCLI(t, root, "init", "--adopt", "--collection", "work", "--remote", project, "--yes", "--json")
	if err == nil || !strings.Contains(err.Error(), "init --remote "+project+" --collection work") || strings.Contains(err.Error(), "at the project root") {
		t.Fatalf("want only the completion naming the collection: %v", err)
	}
	if err := os.Chmod(filepath.Join(root, "work", "harness", "hooks", "wtc", "env.pre.sh"), 0o755); err != nil { // taba:allow-wtc: the hook directory the CLI reads
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--collection", "work", "--yes", "--json"); err != nil {
		t.Fatalf("completing: %v", err)
	}
	if out, _, err := initCLI(t, filepath.Join(root, "work"), "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "member-collection" {
		t.Fatalf("work after completing: %v\n%s", err, out)
	}
}

func TestAttachReusesRegisteredProjectRepository(t *testing.T) {
	base := initEnv(t)
	root, appRemote := adoptFixture(t, base)
	if _, _, err := initCLI(t, root, "init", "--adopt", "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	project := adoptProjectRepository(t, base, "example-project", appRemote)
	source := filepath.Join(base, "project-checkout")
	git(t, base, "clone", "-q", project, source)
	member := filepath.Join(root, "main")
	if _, _, err := initCLI(t, member, "add-repo", "--target", "main", source, "--json"); err != nil {
		t.Fatal(err)
	}

	owner := filepath.Join(root, ".bare", "example-project.git")
	checkout := filepath.Join(member, "example-project")
	git(t, root, "--git-dir="+owner, "branch", "owner-marker", "HEAD")
	git(t, checkout, "config", "adopt.marker", "preserve")
	before := gitState(t, checkout)

	registry := filepath.Join(root, ".taba", "config", "repos.yml")
	saved, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), project) {
		t.Fatalf("registry did not record %s", project)
	}
	writeFile(t, registry, strings.Replace(string(saved), project, "https://example.invalid/other/example-project.git", 1))
	override := filepath.Join(root, "mise.toml")
	writeFile(t, override, "[tools]\n\"github:lcorneliussen/taba\" = \"0.2.11\"\n")
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json"); err == nil ||
		!strings.Contains(err.Error(), "local registry lists example-project with remote") ||
		!strings.Contains(err.Error(), "mise.toml, which overrides .mise/config.toml") {
		t.Fatalf("expected both attach conflicts, got %v", err)
	}
	config := filepath.Join(root, ".taba", "config", "taba.toml")
	writeFile(t, config, "[secrets]\n")
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json"); err == nil ||
		!strings.Contains(err.Error(), "local registry lists example-project with remote") ||
		!strings.Contains(err.Error(), "has its own configuration") {
		t.Fatalf("expected both registry and configuration conflicts, got %v", err)
	}
	for _, path := range []string{config, override} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	ownerEntry := "    remote: " + project
	explicitOwner := ownerEntry + "\n    owner: "
	if !strings.Contains(string(saved), ownerEntry) {
		t.Fatalf("could not find the project entry in %s", registry)
	}
	wrongOwner := filepath.Join(root, ".bare", "app.git")
	writeFile(t, registry, strings.Replace(string(saved), ownerEntry, explicitOwner+wrongOwner, 1))
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json"); err == nil ||
		!strings.Contains(err.Error(), "local registry lists example-project with owner") {
		t.Fatalf("expected owner conflict, got %v", err)
	}
	writeFile(t, registry, strings.Replace(string(saved), ownerEntry, explicitOwner+owner, 1))

	out, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range decodeInit(t, out).Data.Steps {
		if step.Action == "clone" && !step.Done {
			t.Fatal("attach would clone the project owner again")
		}
	}
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	harness := filepath.Join(member, "harness")
	if common := git(t, harness, "rev-parse", "--path-format=absolute", "--git-common-dir"); !sameFile(common, owner) {
		t.Fatalf("harness did not reuse the project owner: %s", common)
	}
	git(t, root, "--git-dir="+owner, "rev-parse", "--verify", "owner-marker")
	if _, err := os.Lstat(checkout); !os.IsNotExist(err) {
		t.Fatalf("the project repository is still checked out beside harness: %v", err)
	}
	if after := gitState(t, harness); after != before {
		t.Fatalf("the existing project checkout did not become harness unchanged: before %q, after %q", before, after)
	}
}
