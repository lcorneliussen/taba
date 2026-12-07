package taba

import (
	"os"
	"path/filepath"
	"testing"
)

// The live view decides from the file system alone whether to open a
// standalone checkout behind its loading frame (#455): it must find a
// checkout's .git at or above the start, follow Git's environment, and leave
// a folder without either to the synchronous error path.
func TestStatusGitCheckoutLikely(t *testing.T) {
	t.Setenv("GIT_DIR", "")
	t.Setenv("GIT_WORK_TREE", "")
	root := t.TempDir()
	if StatusGitCheckoutLikely(root) {
		t.Skip("the test's temporary folder lies inside a Git checkout")
	}
	plain := filepath.Join(root, "plain", "nested")
	checkout := filepath.Join(root, "app")
	worktree := filepath.Join(root, "linked")
	for _, dir := range []string{plain, filepath.Join(checkout, ".git"), filepath.Join(checkout, "src", "deep"), worktree} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	// A linked worktree's .git is a file.
	if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: /elsewhere\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for start, want := range map[string]bool{
		plain:                                    false,
		checkout:                                 true,
		filepath.Join(checkout, "src", "deep"):   true,
		worktree:                                 true,
		filepath.Join(root, "missing", "folder"): false,
	} {
		if got := StatusGitCheckoutLikely(start); got != want {
			t.Errorf("StatusGitCheckoutLikely(%s) = %v, want %v", start, got, want)
		}
	}
	t.Setenv("GIT_DIR", filepath.Join(checkout, ".git"))
	if !StatusGitCheckoutLikely(plain) {
		t.Error("GIT_DIR names a repository, but the probe ignored it")
	}
}
