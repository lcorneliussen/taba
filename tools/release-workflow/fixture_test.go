package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

const repo = "example-owner/example-repo"

type fixture struct {
	t      *testing.T
	dir    string
	cutoff string
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Example", "GIT_AUTHOR_EMAIL=dev@example.invalid",
		"GIT_COMMITTER_NAME=Example", "GIT_COMMITTER_EMAIL=dev@example.invalid",
		"GIT_AUTHOR_DATE=2026-12-01T10:00:00Z", "GIT_COMMITTER_DATE=2026-12-01T10:00:00Z")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "README.md"), "example\n")
	write(t, filepath.Join(dir, notesDir, "0.2.11.md"), "# taba 0.2.11\n")
	write(t, filepath.Join(dir, notesDir, "unreleased", "101-example.md"), "## Fixes\n\n- Example fix.\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "base")
	write(t, filepath.Join(dir, "main.go"), "package main\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "feature")
	f := &fixture{t: t, dir: dir, cutoff: git(t, dir, "rev-parse", "HEAD")}
	git(t, dir, "update-ref", "refs/remotes/origin/main", f.cutoff)
	return f
}

func (f *fixture) notesCommit(r Release, extra map[string]string) string {
	f.t.Helper()
	git(f.t, f.dir, "checkout", "-q", "--detach", f.cutoff)
	write(f.t, filepath.Join(f.dir, r.Notes), "# taba "+r.Version+"\n\n## Fixes\n\n- Example fix.\n")
	if r.Kind == kindStable {
		git(f.t, f.dir, "rm", "-q", notesDir+"/unreleased/101-example.md")
	}
	for path, text := range extra {
		write(f.t, filepath.Join(f.dir, path), text)
	}
	git(f.t, f.dir, "add", "-A")
	git(f.t, f.dir, "commit", "-q", "-m", "notes "+r.Version)
	sha := git(f.t, f.dir, "rev-parse", "HEAD")
	git(f.t, f.dir, "checkout", "-q", "main")
	return sha
}

func (f *fixture) merge(notes string) string {
	f.t.Helper()
	git(f.t, f.dir, "checkout", "-q", "main")
	git(f.t, f.dir, "merge", "-q", "--no-ff", "-m", "merge release notes", notes)
	sha := git(f.t, f.dir, "rev-parse", "HEAD")
	git(f.t, f.dir, "update-ref", "refs/remotes/origin/main", sha)
	return sha
}

func (f *fixture) file(name string, v any) string {
	f.t.Helper()
	path := filepath.Join(f.t.TempDir(), name)
	var data []byte
	switch v := v.(type) {
	case string:
		data = []byte(v)
	default:
		var err error
		if data, err = json.Marshal(v); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func ciRun(id int64, sha, status, conclusion string) map[string]any {
	return map[string]any{
		"id": id, "head_sha": sha, "path": ciWorkflow, "event": "push", "head_branch": "main",
		"status": status, "conclusion": conclusion, "html_url": fmt.Sprintf("https://github.com/%s/actions/runs/%d", repo, id),
		"repository": map[string]string{"full_name": repo}, "head_repository": map[string]string{"full_name": repo},
	}
}

func runs(rs ...map[string]any) map[string]any {
	if rs == nil {
		rs = []map[string]any{}
	}
	return map[string]any{"workflow_runs": rs}
}

func person(login string) map[string]any { return map[string]any{"login": login, "is_bot": false} }

func bot() map[string]any { return map[string]any{"login": "app/github-actions", "is_bot": true} }

func pull(r Release, state, head, merge string, reviews ...map[string]any) map[string]any {
	p := map[string]any{
		"number": 901, "state": state, "url": "https://github.com/" + repo + "/pull/901",
		"headRefName": r.Branch, "headRefOid": head, "baseRefName": "main", "isCrossRepository": false,
		"isDraft": false, "updatedAt": "2026-12-01T11:00:00Z",
		"author": bot(), "reviews": reviews,
	}
	if reviews == nil {
		p["reviews"] = []map[string]any{}
	}
	if state == "MERGED" {
		p["mergedBy"] = person("example-owner")
		p["mergeCommit"] = map[string]string{"oid": merge}
	}
	return p
}

func reviewOf(login, state, commit string) map[string]any {
	return map[string]any{"author": person(login), "state": state, "commit": map[string]string{"oid": commit}}
}

func mustRelease(t *testing.T, version string) Release {
	t.Helper()
	r, err := ParseRelease("", version)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const recordFormat = "**Local review: done**\n\n`wtc-review v1 head=%s verdict=%s blockers=%d round=1 lead=agent:model`\n\ntaba:allow-wtc: review records keep this format\n"

func recordLine(head, verdict string, blockers int) string {
	return fmt.Sprintf(recordFormat, head, verdict, blockers)
}

var commentID int64 = 7000

func comment(body, association, login, at string) IssueComment {
	commentID++
	return IssueComment{URL: fmt.Sprintf("https://github.com/%s/pull/901#issuecomment-%d", repo, commentID),
		Body: body, CreatedAt: at, AuthorAssociation: association, Author: account{Login: login, Type: "User"}}
}

func botComment(body string) IssueComment {
	c := comment(body, "OWNER", "review-bot[bot]", "2026-12-01T10:00:00Z")
	c.Author.Type = "Bot"
	return c
}

func (t ReviewThreads) with(total, read int) ReviewThreads {
	t.Data.Repository.PullRequest.ReviewThreads.TotalCount = total
	t.Data.Repository.PullRequest.ReviewThreads.Nodes = make([]struct {
		IsResolved bool `json:"isResolved"`
	}, read)
	for i := range t.Data.Repository.PullRequest.ReviewThreads.Nodes {
		t.Data.Repository.PullRequest.ReviewThreads.Nodes[i].IsResolved = true
	}
	return t
}

func resolvedThreads(total, unresolved int) ReviewThreads {
	t := ReviewThreads{}.with(total, total)
	for i := 0; i < unresolved; i++ {
		t.Data.Repository.PullRequest.ReviewThreads.Nodes[i].IsResolved = false
	}
	return t
}
