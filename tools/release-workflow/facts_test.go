package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const stubGH = `#!/usr/bin/env bash
echo "$*" >> "$GH_LOG"
case "$*" in
  *"--hostname github.com repos/example-owner/example-repo/issues/902/comments"*"--slurp"*) echo "${GH_CLAIM_COMMENTS:-[[]]}" ;;
  *"--hostname github.com repos/example-owner/example-repo/issues/902 "*) echo '{"repository_url":"https://api.github.com/repos/example-owner/example-repo","number":902,"comments":'"${GH_COMMENT_COUNT:-0}"',"state":"open","labels":[],"assignees":[],"pull_request":{}}' ;;
  *actions/workflows/ci.yml/runs*) echo '{"workflow_runs":[]}' ;;
  *"/check-runs?"*) printf '{"total_count":2,"check_runs":[{"name":"a"}]}\n{"total_count":2,"check_runs":[{"name":"b"}]}\n' ;;
  *"/status?"*) echo '{"total_count":0,"statuses":[]}' ;;
  *"/actions/runs/4242/jobs?filter=all"*) echo '{"jobs":[{"name":"merge","run_attempt":1,"conclusion":"failure"},{"name":"merge","run_attempt":2,"conclusion":"success"},{"name":"plan","run_attempt":2,"conclusion":"success"}]}' ;;
  *"/actions/runs/4242/attempts/2") echo '{"id":4242,"run_attempt":2}' ;;
  "pr list"*) cat "$GH_PULLS" ;;
  *"/releases?"*) echo "v0.2.12-rc.8 published" ;;
  *"/issues/902/comments"*) echo '[{"html_url":"https://github.com/example-owner/example-repo/pull/902#issuecomment-5","body":"record","created_at":"2026-12-01T10:00:00Z","author_association":"OWNER","user":{"login":"maintainer","type":"User"}}]' ;;
  "api graphql"*) echo '{"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":0,"nodes":[]}}}}}' ;;
  *) echo "unexpected gh $*" >&2; exit 2 ;;
esac
`

func runFacts(t *testing.T, f *fixture, sha string, pulls []map[string]any, mode ...string) (string, string) {
	t.Helper()
	out, calls, err := factsRun(t, f, sha, pulls, nil, mode...)
	if err != nil {
		t.Fatal(err)
	}
	return out, calls
}

func factsRun(t *testing.T, f *fixture, sha string, pulls []map[string]any, env []string, mode ...string) (string, string, error) {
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
	cmd := exec.Command("bash", append([]string{script, "0.2.12-rc.9", sha, out}, mode...)...)
	cmd.Dir = f.dir
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_REPOSITORY="+repo, "GH_LOG="+log, "GH_PULLS="+f.file("pulls.json", pulls))
	cmd.Env = append(cmd.Env, env...)
	if output, err := cmd.CombinedOutput(); err != nil {
		return out, "", fmt.Errorf("facts.sh: %w\n%s", err, output)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return out, string(calls), nil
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

func TestFactsForAMergeReadTheOpenPullRequestAtTheHead(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	f := newFixture(t)
	head := strings.Repeat("b", 40)
	closed := pull(r, "CLOSED", head, "")
	open := pull(r, "OPEN", head, "")
	open["number"] = 902
	out, calls := runFacts(t, f, head, []map[string]any{closed, open}, "merge")
	for _, want := range []string{"isDraft,updatedAt,", "ci.yml/runs?head_sha=" + head + "&event=pull_request", "commits/" + head + "/check-runs", "commits/" + head + "/status",
		"issues/902/comments", "number=902", "--hostname github.com repos/" + repo + "/issues/902 "} {
		if !strings.Contains(calls, want) {
			t.Errorf("gh calls lack %q:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "event=push") || strings.Contains(calls, "actions/runs/") {
		t.Errorf("merge facts read publish facts:\n%s", calls)
	}
	var checks checkRuns
	data, _ := os.ReadFile(filepath.Join(out, "checks.json"))
	if err := json.Unmarshal(data, &checks); err != nil || checks.TotalCount != 2 || len(checks.CheckRuns) != 2 {
		t.Errorf("check runs of every page: %s, %v", data, err)
	}
	data, _ = os.ReadFile(filepath.Join(out, "claim.json"))
	if _, err := CheckClaim(data, pullItem, 902, "", "", false); err != nil {
		t.Errorf("claim %s: %v", data, err)
	}

	reserved := `GH_CLAIM_COMMENTS=[[{"id":5,"body":"Edit: session-6001. <!-- work-claim:v1 actor=77 revision=6001 --> State: claimed. Expires: 2999-01-01T00:00:00Z","user":{"id":41898282,"login":"github-actions[bot]"}}]]`
	out, _, err := factsRun(t, f, head, []map[string]any{closed, open}, []string{reserved, "GH_COMMENT_COUNT=1"}, "merge")
	if err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(out, "claim.json"))
	if c, err := CheckClaim(data, pullItem, 902, "6001", "77", true); err != nil || c.Comment != "5" || c.Revision != "6001" || c.Expires != "2999-01-01T00:00:00Z" {
		t.Errorf("the reservation work_claim.py reports: %s, %+v, %v", data, c, err)
	}

	_, _, err = factsRun(t, f, head, []map[string]any{closed, open}, []string{`GH_CLAIM_COMMENTS=[[{"id":1}]]`}, "merge")
	if err == nil || !strings.Contains(err.Error(), "the work claim of pull request #902 cannot be read") || !strings.Contains(err.Error(), `"conflict"`) {
		t.Errorf("a refused claim status: %v", err)
	}

	out, calls = runFacts(t, f, strings.Repeat("c", 40), []map[string]any{closed, open}, "merge")
	data, _ = os.ReadFile(filepath.Join(out, "claim.json"))
	if strings.Contains(calls, "/comments") || strings.Contains(calls, "--hostname") {
		t.Errorf("no open pull request at the head: calls\n%s\nclaim %s", calls, data)
	}
	if _, err := CheckClaim(data, pullItem, 902, "", "", false); err == nil {
		t.Errorf("no open pull request at the head: claim %s accepted", data)
	}
}

func TestFactsForAPublishReadTheReleaseMergeRunNamedByTheCommit(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	f := newFixture(t)
	notes := f.notesCommit(r, nil)
	git(t, f.dir, "checkout", "-q", "main")
	git(t, f.dir, "merge", "-q", "--no-ff", "-m", "Merge pull request #901\n\nRelease-merge-run: 4242", notes)
	merge := git(t, f.dir, "rev-parse", "HEAD")
	merged := pull(r, "MERGED", notes, merge)
	merged["number"] = 902
	out, calls := runFacts(t, f, merge, []map[string]any{merged})
	if !strings.Contains(calls, "actions/runs/4242/jobs?filter=all") || !strings.Contains(calls, "actions/runs/4242/attempts/2") || strings.Contains(calls, "attempts/1") {
		t.Errorf("gh calls:\n%s", calls)
	}
	data, _ := os.ReadFile(filepath.Join(out, "merge-runs.json"))
	var attempts []workflowRun
	if err := json.Unmarshal(data, &attempts); err != nil || len(attempts) != 1 || attempts[0].RunAttempt != 2 {
		t.Errorf("merge runs %s, %v", data, err)
	}

	out, calls = runFacts(t, f, f.cutoff, []map[string]any{})
	data, _ = os.ReadFile(filepath.Join(out, "merge-runs.json"))
	if strings.Contains(calls, "actions/runs/") || strings.TrimSpace(string(data)) != "[]" {
		t.Errorf("no trailer: calls\n%s\nruns %s", calls, data)
	}
}
