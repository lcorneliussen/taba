package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE=2026-01-02T03:04:05Z", "GIT_AUTHOR_DATE=2026-01-02T03:04:05Z")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestSourceVersionIsAnEdgeVersionOfTheNextRelease(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "--quiet")
	gitIn(t, repo, "commit", "--quiet", "--allow-empty", "-m", "first")
	if _, err := sourceVersion(t.Context(), repo); err == nil {
		t.Fatal("a checkout without a release tag got a version")
	}
	edge := regexp.MustCompile(`^\d+\.\d+\.\d+-edge\.\d{14}\.g[0-9a-f]{12}$`)
	for _, tc := range []struct{ tag, want string }{
		{"v1.2.3-rc.4", "1.2.3-edge.20260102030405.g"},
		{"v1.2.3", "1.2.4-edge.20260102030405.g"},
	} {
		gitIn(t, repo, "tag", tc.tag)
		gitIn(t, repo, "commit", "--quiet", "--allow-empty", "-m", "after "+tc.tag)
		got, err := sourceVersion(t.Context(), repo)
		if err != nil {
			t.Fatal(err)
		}
		if want := tc.want + gitIn(t, repo, "rev-parse", "HEAD")[:12]; got != want || !edge.MatchString(got) {
			t.Errorf("after %s: got %s, want %s", tc.tag, got, want)
		}
	}
}

func TestBuildSourceStampsTheVersion(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the taba command")
	}
	out := filepath.Join(t.TempDir(), "taba")
	if err := buildSource(t.Context(), filepath.Join("..", ".."), "9.9.9-rc.1", out); err != nil {
		t.Fatal(err)
	}
	got, err := exec.Command(out, "--version").Output()
	if err != nil || strings.TrimSpace(string(got)) != "taba version 9.9.9-rc.1" {
		t.Fatalf("%v: %s", err, got)
	}
}
