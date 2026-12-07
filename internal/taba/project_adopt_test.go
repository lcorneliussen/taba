package taba

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// adoptTestEnv isolates Git and the CLI from the machine.
func adoptTestEnv(t *testing.T) string {
	t.Helper()
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("HOME", filepath.Join(work, "home"))
	t.Setenv("TABA_DATA_HOME", filepath.Join(work, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(work, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(work, "share"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(work, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"HERDR_ENV", "TABA_COLLECTION", "TABA_CONFIG_ROOT", "TABA_HARNESS_REPO", "WTC_COLLECTION", "WTC_CONFIG_ROOT", "WTC_HARNESS_REPO", "WTC_DATA_HOME"} { // taba:allow-wtc: both spellings are read, so both are cleared
		t.Setenv(name, "")
	}
	fixtureFile(t, filepath.Join(work, "gitconfig"), "[user]\n\tname = Fixture\n\temail = fixture@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n", 0o644)
	return work
}

func adoptGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// adoptTestCheckout is a checkout with an unpublished commit, a stash,
// staged, unstaged and untracked changes and an ignored .env.
func adoptTestCheckout(t *testing.T, base string) string {
	t.Helper()
	remote := filepath.Join(base, "remotes", "app.git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	adoptGit(t, remote, "init", "-q", "--bare", "-b", "main")
	checkout := filepath.Join(base, "app")
	adoptGit(t, base, "clone", "-q", remote, checkout)
	fixtureFile(t, filepath.Join(checkout, ".gitignore"), ".env\n", 0o644)
	fixtureFile(t, filepath.Join(checkout, "README.md"), "app\n", 0o644)
	adoptGit(t, checkout, "add", "-A")
	adoptGit(t, checkout, "commit", "-q", "-m", "initial")
	adoptGit(t, checkout, "push", "-q", "origin", "main")
	adoptGit(t, checkout, "switch", "-q", "-c", "feature")
	fixtureFile(t, filepath.Join(checkout, "feature.txt"), "unpublished\n", 0o644)
	adoptGit(t, checkout, "add", "feature.txt")
	adoptGit(t, checkout, "commit", "-q", "-m", "unpublished")
	fixtureFile(t, filepath.Join(checkout, "stashed.txt"), "stashed\n", 0o644)
	adoptGit(t, checkout, "add", "stashed.txt")
	adoptGit(t, checkout, "stash", "push", "-q")
	fixtureFile(t, filepath.Join(checkout, "staged.txt"), "staged\n", 0o644)
	adoptGit(t, checkout, "add", "staged.txt")
	fixtureFile(t, filepath.Join(checkout, "README.md"), "app\nedited\n", 0o644)
	fixtureFile(t, filepath.Join(checkout, "untracked.txt"), "untracked\n", 0o644)
	fixtureFile(t, filepath.Join(checkout, ".env"), "TOKEN=fixture\n", 0o600)
	return checkout
}

func adoptTestState(t *testing.T, dir string) string {
	t.Helper()
	return strings.Join([]string{
		adoptGit(t, dir, "branch", "--show-current"),
		adoptGit(t, dir, "status", "--porcelain=v1", "--untracked-files=all"),
		adoptGit(t, dir, "for-each-ref", "--format=%(objectname) %(refname)"),
		adoptGit(t, dir, "stash", "list", "--format=%H"),
	}, "\n--\n")
}

// TestAdoptionResumesAfterEveryStep: an adoption stopped part way through
// staging, or after any later step up to its verification, is recognized
// where it ran, and a rerun completes the same adoption with the
// same result: no second owner, nothing moved twice, nothing lost.
func TestAdoptionResumesAfterEveryStep(t *testing.T) {
	if testing.Short() {
		t.Skip("replays a whole adoption once per interruption point")
	}
	for _, step := range []string{"staging", "staged", "owner", "worktree", "linked", "config", "metadata", "verified"} {
		t.Run(step, func(t *testing.T) {
			base := adoptTestEnv(t)
			root := adoptTestCheckout(t, base)
			before := adoptTestState(t, root)
			plan, err := PlanInit(InitOptions{Dir: root, Choice: InitAdopt, Config: []string{".env"}})
			if err != nil {
				t.Fatal(err)
			}
			stop := errors.New("interrupted")
			adoptCheckpoint = func(at string) error {
				if at == step {
					return stop
				}
				return nil
			}
			t.Cleanup(func() { adoptCheckpoint = func(string) error { return nil } })
			if _, err := ApplyInit(plan); !errors.Is(err, stop) {
				t.Fatalf("not interrupted at %s: %v", step, err)
			}
			adoptCheckpoint = func(string) error { return nil }

			detected, err := DetectInit(root)
			if err != nil || detected.Place != InitGitCheckout || !detected.Resumed || !detected.Offers(InitAdopt) {
				t.Fatalf("interrupted adoption not recognized: %v %+v", err, detected)
			}
			// A rerun without --config still moves what the journal selected.
			plan, err = PlanInit(InitOptions{Dir: root, Choice: InitAdopt})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ApplyInit(plan); err != nil {
				t.Fatalf("rerun: %v", err)
			}
			worktree := filepath.Join(root, "main", "app")
			if after := adoptTestState(t, worktree); after != before {
				t.Fatalf("state changed:\nbefore:\n%s\nafter:\n%s", before, after)
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			if strings.Join(names, " ") != ".bare .config .taba main" {
				t.Fatalf("project root holds %v", names)
			}
			if bare, _ := os.ReadDir(filepath.Join(root, ".bare")); len(bare) != 1 {
				t.Fatalf(".bare holds %d owners", len(bare))
			}
			if target, err := os.Readlink(filepath.Join(worktree, ".env")); err != nil || target != filepath.Join(root, ".config", "app", ".env") {
				t.Fatalf(".env: %q %v", target, err)
			}
			if info, err := os.Stat(filepath.Join(root, ".config", "app", ".env")); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("scoped .env: %v", err)
			}
			if location, err := DiscoverLocation(root); err != nil || location.Kind != LocationProject {
				t.Fatalf("not a project root: %v %+v", err, location)
			}
		})
	}
}

// TestAdoptionRefusesAChangedCheckout: an adoption whose plan is stale
// changes nothing.
func TestAdoptionRefusesAChangedCheckout(t *testing.T) {
	base := adoptTestEnv(t)
	root := adoptTestCheckout(t, base)
	plan, err := PlanInit(InitOptions{Dir: root, Choice: InitAdopt})
	if err != nil {
		t.Fatal(err)
	}
	adoptGit(t, root, "switch", "-q", "main")
	if _, err := ApplyInit(plan); err == nil || !strings.Contains(err.Error(), "HEAD moved") {
		t.Fatalf("stale plan applied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		t.Fatalf(".git moved: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, adoptStaging)); !os.IsNotExist(err) {
		t.Fatalf("staging folder created: %v", err)
	}
}

// TestAdoptProcessesSeesTheParentShell: the shell that started the command
// is reported when it works in a subfolder of the checkout, since that
// folder moves. The test runs itself as the command, from such a shell.
func TestAdoptProcessesSeesTheParentShell(t *testing.T) {
	if root := os.Getenv("TABA_TEST_ADOPT_PROCESSES_ROOT"); root != "" {
		fmt.Printf("parent=%d\n%s\n", os.Getppid(), strings.Join(adoptProcesses(root), "\n"))
		return
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("processes are only checked on Linux and macOS")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The shell waits for the command instead of replacing itself with it.
	shell := exec.Command("/bin/sh", "-c", `"$0" -test.run='^TestAdoptProcessesSeesTheParentShell$'; exit $?`, os.Args[0])
	shell.Dir = filepath.Join(root, "sub")
	shell.Env = append(os.Environ(), "TABA_TEST_ADOPT_PROCESSES_ROOT="+root)
	out, err := shell.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var parent int
	if _, err := fmt.Sscanf(string(out), "parent=%d", &parent); err != nil {
		t.Fatalf("no parent reported: %v\n%s", err, out)
	}
	if want := fmt.Sprintf("process %d works in sub", parent); !strings.Contains(string(out), want) {
		t.Fatalf("parent shell not reported, want %q:\n%s", want, out)
	}
}
