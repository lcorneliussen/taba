package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const stubGH = `#!/usr/bin/env bash
echo "$*" >> "$GH_LOG"
case "$*" in
  *actions/workflows/ci.yml/runs*) echo '{"workflow_runs":[]}' ;;
  "pr list"*) cat "$GH_PULLS" ;;
  *"/releases?"*) echo "v0.2.12-rc.8 published" ;;
  *"/issues/902/comments"*) echo '[{"html_url":"https://github.com/example-owner/example-repo/pull/902#issuecomment-5","body":"record","created_at":"2026-12-01T10:00:00Z","author_association":"OWNER","user":{"login":"maintainer","type":"User"}}]' ;;
  "api graphql"*) echo '{"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":0,"nodes":[]}}}}}' ;;
  *) echo "unexpected gh $*" >&2; exit 2 ;;
esac
`

func runFacts(t *testing.T, f *fixture, sha string, pulls []map[string]any) (string, string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(stubGH), 0o755); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("facts.sh")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "facts")
	log := filepath.Join(t.TempDir(), "gh.log")
	cmd := exec.Command("bash", script, "0.2.12-rc.9", sha, out)
	cmd.Dir = f.dir
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_REPOSITORY="+repo, "GH_LOG="+log, "GH_PULLS="+f.file("pulls.json", pulls))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("facts.sh: %v\n%s", err, output)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return out, string(calls)
}

func TestFactsFetchReviewEvidenceOfThePullRequestMergedAsTheCommit(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	f := newFixture(t)
	git(t, f.dir, "tag", "v0.2.12-rc.8", f.cutoff)
	sha := strings.Repeat("b", 40)
	first := pull(r, "MERGED", f.cutoff, strings.Repeat("a", 40))
	second := pull(r, "MERGED", f.cutoff, sha)
	second["number"] = 902
	out, calls := runFacts(t, f, sha, []map[string]any{first, second})
	if !strings.Contains(calls, "issues/902/comments") || !strings.Contains(calls, "number=902") || strings.Contains(calls, "901") {
		t.Errorf("gh calls:\n%s", calls)
	}
	var comments []IssueComment
	data, _ := os.ReadFile(filepath.Join(out, "comments.json"))
	if err := json.Unmarshal(data, &comments); err != nil || len(comments) != 1 || comments[0].AuthorAssociation != "OWNER" ||
		comments[0].URL != "https://github.com/"+repo+"/pull/902#issuecomment-5" || comments[0].Author.Login != "maintainer" {
		t.Errorf("comments %s, %v", data, err)
	}
	tags, _ := os.ReadFile(filepath.Join(out, "tags"))
	if strings.TrimSpace(string(tags)) != "v0.2.12-rc.8 "+f.cutoff {
		t.Errorf("tags %q", tags)
	}

	out, calls = runFacts(t, f, strings.Repeat("c", 40), []map[string]any{first, second})
	data, _ = os.ReadFile(filepath.Join(out, "comments.json"))
	if strings.Contains(calls, "/comments") || strings.TrimSpace(string(data)) != "[]" {
		t.Errorf("no pull request merged as the commit: calls\n%s\ncomments %s", calls, data)
	}
}
