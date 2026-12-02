package wtc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func localReviewFixture(t *testing.T) (c *Context, collection, pushed, local, ghLog string) {
	t.Helper()
	collection = filepath.Join(t.TempDir(), "sample")
	harness := filepath.Join(collection, "harness")
	repo := filepath.Join(collection, "app")
	for _, dir := range []string{harness, repo} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(harness, ".harness-repos.yml"), []byte("repos:\n  - name: app\n    remote: https://github.com/example/app.git\n    default_ref: main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(name, body string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-m", "change "+name)
		return git("rev-parse", "HEAD")
	}
	git("init", "-b", "main")
	git("config", "user.email", "example@example.invalid")
	git("config", "user.name", "Example")
	commit("README.md", "base\n")
	git("switch", "-c", "feature")
	pushed = commit("feature.go", "package feature\n")
	local = commit("feature.go", "package feature\n\nfunc Fixed() {}\n")

	bin := t.TempDir()
	ghLog = filepath.Join(bin, "requests.log")
	launcher := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_GH_LOG"
case "$*" in
  *'--json title,body'*) printf '{"title":"Feature","body":"Adds a feature.","baseRefName":"main","headRefOid":"%s","headRefName":"feature","url":"https://github.com/example/app/pull/7"}\n' "$FAKE_PR_HEAD" ;;
  *'--json headRefOid,statusCheckRollup'*) printf '{"headRefOid":"%s","statusCheckRollup":[]}\n' "$FAKE_PR_HEAD" ;;
  *'--json headRefOid,reviewRequests'*) printf 'hosted activity must not be read for a local bundle\n' >&2; exit 9 ;;
  *'--json headRefOid'*) printf '{"headRefOid":"%s"}\n' "$FAKE_PR_HEAD" ;;
  *'--paginate --slurp'*) printf '[[]]\n' ;;
  *'api graphql'*'nameWithOwner'*) printf '%s\n' '{"data":{"repository":{"id":"R_app","nameWithOwner":"example/app","pullRequest":{"number":7,"baseRepository":{"id":"R_app","nameWithOwner":"example/app"}}}}}' ;;
  *'issues/comments/301'*) cat > "$FAKE_GH_BODY"; printf '{"id":301,"html_url":"https://github.com/example/app/pull/7#issuecomment-301"}\n' ;;
  *'issues/7/comments'*) cat > "$FAKE_GH_BODY"; printf '{"id":301,"html_url":"https://github.com/example/app/pull/7#issuecomment-301"}\n' ;;
  *) printf 'unexpected args: %s\n' "$*" >&2; exit 4 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(launcher), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GH_LOG", ghLog)
	t.Setenv("FAKE_GH_BODY", filepath.Join(bin, "last-body.json"))
	t.Setenv("FAKE_PR_HEAD", pushed)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("WTC_FORGE_MIN_INTERVAL", "0")
	var err error
	if c, err = OpenCollection(collection); err != nil {
		t.Fatal(err)
	}
	return c, collection, pushed, local, ghLog
}

func TestLocalReviewIsPostedOnlyOnceItsCommitIsThePRHead(t *testing.T) {
	c, collection, pushed, local, ghLog := localReviewFixture(t)
	bundle, err := c.BuildReviewBundle(ReviewBundleOptions{Repo: "app", PR: "7", Base: "main", Public: true, NoCatchUp: true, Local: true})
	if err != nil {
		t.Fatal(err)
	}
	m := bundle.Manifest
	if !m.Local || m.HeadSHA != local || m.PR != "7" || m.HeadBranch != "feature" {
		t.Fatalf("local bundle manifest: %+v", m)
	}
	if env, err := os.ReadFile(filepath.Join(bundle.Dir, "manifest.env")); err != nil || !strings.Contains(string(env), "LOCAL='true'") {
		t.Fatalf("manifest.env does not mark the bundle local: %s %v", env, err)
	}
	if text, err := os.ReadFile(filepath.Join(bundle.Dir, "pr.md")); err != nil || !strings.Contains(string(text), "Adds a feature.") {
		t.Fatalf("local bundle lost the PR text: %s %v", text, err)
	}
	if !LocalReviewBundle(bundle.Dir) || LocalReviewBundle(t.TempDir()) {
		t.Fatal("LocalReviewBundle misread the manifest")
	}
	if err := c.PrepareHostedReviewBundle(bundle.Dir); err != nil {
		t.Fatalf("hosted preflight blocked a local bundle: %v", err)
	}

	summary := "**Local review: pass**\n\n`wtc-review v1 head=" + local + " verdict=pass blockers=0 round=1 lead=test:`\n"
	if err := os.WriteFile(filepath.Join(bundle.Dir, "summary.md"), []byte(summary), 0644); err != nil {
		t.Fatal(err)
	}
	for _, opt := range []ReviewPostOptions{{}, {Force: true}, {Mode: "progress"}, {Mode: "failed", Reason: "stopped"}} {
		if _, err := c.PostReviewBundle(bundle.Dir, opt); err == nil || !strings.Contains(err.Error(), "push exactly that commit") {
			t.Fatalf("posted %+v before the local commit was pushed: %v", opt, err)
		}
	}
	if requests, _ := os.ReadFile(ghLog); strings.Contains(string(requests), "issues/") || strings.Contains(string(requests), "-X ") {
		t.Fatalf("an unpushed local review wrote to the PR: %s", requests)
	}
	if reviewReceiptExists(collection, "github", "example/app", "7", local, "301", "pass") {
		t.Fatal("receipt before the push")
	}

	t.Setenv("FAKE_PR_HEAD", local)
	posted, err := c.PostReviewBundle(bundle.Dir, ReviewPostOptions{})
	if err != nil || posted.CommentID != "301" {
		t.Fatalf("post after push: %+v %v", posted, err)
	}
	if !reviewReceiptExists(collection, "github", "example/app", "7", local, "301", "pass") {
		t.Fatal("no receipt for the pushed local review")
	}
	comments := `[{"body":"` + "`wtc-review v1 head=" + local + " verdict=pass blockers=0 round=1 lead=test:`" + `","url":"https://github.com/example/app/pull/7#issuecomment-301","createdAt":"2026-12-02T10:00:00Z"}]`
	status, err := ParseReviewStatusComments([]byte(comments), 7, local, "github", "example/app", collection, true)
	if err != nil || status.State != "current" {
		t.Fatalf("pushed local review does not open the gate: %+v %v", status, err)
	}

	t.Setenv("FAKE_PR_HEAD", pushed)
	if _, err := c.PostReviewBundle(bundle.Dir, ReviewPostOptions{Force: true}); err == nil {
		t.Fatal("forced a local review onto another head")
	}
}

func TestLocalBundleOfThePushedHeadIsOrdinary(t *testing.T) {
	c, _, _, local, _ := localReviewFixture(t)
	t.Setenv("FAKE_PR_HEAD", local)
	bundle, err := c.BuildReviewBundle(ReviewBundleOptions{Repo: "app", PR: "7", Base: "main", Public: true, NoCatchUp: true, Local: true})
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Manifest.Local {
		t.Fatalf("a bundle of the PR head was marked local: %+v", bundle.Manifest)
	}
}

func TestLocalBundleNeedsAPR(t *testing.T) {
	c, _, _, _, _ := localReviewFixture(t)
	if _, err := c.BuildReviewBundle(ReviewBundleOptions{Repo: "app", Base: "main", Public: true, NoCatchUp: true, Local: true}); err == nil || !strings.Contains(err.Error(), "--local needs a PR") {
		t.Fatalf("branch-only --local: %v", err)
	}
}

func TestLocalBundleSkipsCatchUp(t *testing.T) {
	c, collection, _, local, _ := localReviewFixture(t)
	repo := filepath.Join(collection, "app")
	origin := filepath.Join(t.TempDir(), "origin.git")
	for _, args := range [][]string{{"init", "--bare", "-b", "main", origin}, {"-C", repo, "remote", "add", "origin", origin}, {"-C", repo, "push", "-q", "origin", "main", "feature~1:refs/heads/feature"}, {"-C", repo, "branch", "-q", "--set-upstream-to=origin/feature"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}
	pushedBefore, _ := exec.Command("git", "-C", origin, "rev-parse", "feature").Output()
	bundle, err := c.BuildReviewBundle(ReviewBundleOptions{Repo: "app", PR: "7", Base: "main", Public: true, Local: true})
	if err != nil {
		t.Fatal(err)
	}
	pushedAfter, _ := exec.Command("git", "-C", origin, "rev-parse", "feature").Output()
	head, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if string(pushedAfter) != string(pushedBefore) || strings.TrimSpace(string(head)) != local || bundle.Manifest.HeadSHA != local {
		t.Fatalf("--local ran catch-up: origin %s -> %s, HEAD %s", pushedBefore, pushedAfter, head)
	}
}

func TestLocalBundleWithoutThePRHeadLeavesTheCheckoutAlone(t *testing.T) {
	c, collection, _, _, _ := localReviewFixture(t)
	repo := filepath.Join(collection, "app")
	if out, err := exec.Command("git", "-C", repo, "switch", "-q", "main").CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	t.Setenv("FAKE_PR_HEAD", "")
	if _, err := c.BuildReviewBundle(ReviewBundleOptions{Repo: "app", PR: "7", Base: "main", Public: true, Local: true}); err == nil || !strings.Contains(err.Error(), "--local needs the PR head") {
		t.Fatalf("--local without a PR head: %v", err)
	}
	if branch, _ := exec.Command("git", "-C", repo, "branch", "--show-current").Output(); strings.TrimSpace(string(branch)) != "main" {
		t.Fatalf("refused --local still switched the worktree to %s", branch)
	}
}
