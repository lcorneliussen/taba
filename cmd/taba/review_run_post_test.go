package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewRunPostUpdatesOneCommentOnSuccessAndFailure(t *testing.T) {
	collection := filepath.Join(t.TempDir(), "sample")
	for _, dir := range []string{
		filepath.Join(collection, "harness"),
		filepath.Join(collection, "app"),
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	// A public run reads a snapshot of the reviewed head, so the fixture
	// repository holds a real commit; the forge reports that head.
	app := filepath.Join(collection, "app")
	if err := os.WriteFile(filepath.Join(app, "feature.go"), []byte("package app\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "-m", "fixture"}} {
		if out, err := exec.Command("git", append([]string{"-C", app}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}
	out, err := exec.Command("git", "-C", app, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(out))
	if err := os.WriteFile(filepath.Join(collection, "harness", ".harness-repos.yml"), []byte("repos:\n  - name: app\n    remote: https://github.com/example/app.git\n"), 0644); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	forgeLog := filepath.Join(bin, "forge.log")
	gh := `#!/bin/sh
case "$*" in
  *'pr view 7'*'--json headRefOid,reviewRequests,statusCheckRollup'*)
    if [ "${FAKE_HOSTED_WAITING:-}" = 1 ]; then
      echo '{"headRefOid":"1234567890abcdef1234567890abcdef12345678","reviewRequests":[{"login":"copilot-pull-request-reviewer"}],"statusCheckRollup":[]}'
    else
      echo '{"headRefOid":"1234567890abcdef1234567890abcdef12345678","reviewRequests":[],"statusCheckRollup":[]}'
    fi ;;
  *'pr view 7'*'--json headRefOid'*) echo '{"headRefOid":"1234567890abcdef1234567890abcdef12345678"}' ;;
  *'commits/1234567890abcdef1234567890abcdef12345678/check-runs?per_page=100 --paginate --slurp'*) echo '[{"total_count":0,"check_runs":[]}]' ;;
  *'pulls/7/reviews?per_page=100'*) echo '[[]]' ;;
  *'api graphql'*'nameWithOwner'*) echo '{"data":{"repository":{"id":"R_app","nameWithOwner":"example/app","pullRequest":{"number":7,"baseRepository":{"id":"R_app","nameWithOwner":"example/app"}}}}}' ;;
  *'api graphql'*)
    if [ "${FAKE_HOSTED_THREAD:-}" = 1 ]; then
      echo '[{"data":{"repository":{"pullRequest":{"headRefOid":"1234567890abcdef1234567890abcdef12345678","reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"thread","isResolved":false,"isOutdated":true,"path":"feature.go","line":null,"comments":{"nodes":[{"body":"Keep important constraint","url":"https://github.com/example/app/pull/7#discussion_r1","author":{"login":"copilot-pull-request-reviewer"},"originalCommit":{"oid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}]}}]}}}}}]'
    else
      echo '[{"data":{"repository":{"pullRequest":{"headRefOid":"1234567890abcdef1234567890abcdef12345678","reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}]'
    fi ;;
  *'pulls/7/comments?per_page=100'*) echo '[[]]' ;;
  *'issues/7/comments'*)
    body=$(cat)
    printf 'POST %s\n' "$body" >> "$FAKE_FORGE_LOG"
    echo '{"id":301,"html_url":"https://github.com/example/app/pull/7#issuecomment-301"}' ;;
  *'issues/comments/301'*)
    body=$(cat)
    printf 'PATCH %s\n' "$body" >> "$FAKE_FORGE_LOG"
    echo '{"id":301,"html_url":"https://github.com/example/app/pull/7#issuecomment-301"}' ;;
  *) echo "unexpected gh args: $*" >&2; exit 2 ;;
esac
`
	gh = strings.ReplaceAll(gh, "1234567890abcdef1234567890abcdef12345678", head)
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(gh), 0755); err != nil {
		t.Fatal(err)
	}
	agent := `#!/bin/sh
case "$(basename "$3")" in
  lead.md)
    if [ "${FAKE_REVIEW_FAIL:-}" = 1 ]; then exit 3; fi
    printf '**Local review: pass**\n' > "$4/summary.md"
    printf 'pass\n' > "$4/verdict" ;;
  *)
    printf '{"concern":"code","status":"ok","findings":[]}\n' > "$4/findings/code.json" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "review-agent"), []byte(agent), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_FORGE_LOG", forgeLog)
	t.Setenv("WTC_REVIEW_AGENT_CMD", filepath.Join(bin, "review-agent"))
	// Public reviewers receive only allowlisted variables.
	t.Setenv("WTC_REVIEW_ENV", "FAKE_REVIEW_FAIL")
	oldArgs := os.Args
	t.Cleanup(func() { os.Args = oldArgs })
	for _, tc := range []struct {
		name     string
		fail     bool
		lastLine string
	}{
		{"success", false, "verdict=pass"},
		{"failure", true, "verdict=error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bundle := filepath.Join(collection, tc.name)
			if err := os.MkdirAll(filepath.Join(bundle, "concerns"), 0755); err != nil {
				t.Fatal(err)
			}
			manifest := map[string]any{
				"repo": "app", "pr": "7", "forge": "github", "slug": "example/app",
				"head_sha": head, "round": 1,
				"repo_dir": app, "public": true,
			}
			data, _ := json.Marshal(manifest)
			if err := os.WriteFile(filepath.Join(bundle, "manifest.json"), data, 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bundle, "concerns", "code.md"), []byte("---\nid: code\ntier: fast\n---\nReview code.\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if tc.fail {
				t.Setenv("FAKE_REVIEW_FAIL", "1")
			} else {
				t.Setenv("FAKE_REVIEW_FAIL", "")
			}
			if err := os.WriteFile(forgeLog, nil, 0644); err != nil {
				t.Fatal(err)
			}
			os.Args = []string{"wtc", "review", "run", bundle, "--collection", collection, "--post", "--strong", "test:", "--standard", "test:", "--fast", "test:", "--lead", "test:"}
			err := run()
			if (err != nil) != tc.fail {
				t.Fatalf("run error: %v; want failure %t", err, tc.fail)
			}
			body, err := os.ReadFile(forgeLog)
			if err != nil {
				t.Fatal(err)
			}
			log := string(body)
			if strings.Count(log, "POST ") != 1 || !strings.Contains(log, "verdict=pending") || !strings.Contains(log, tc.lastLine) {
				t.Fatalf("unexpected comment lifecycle: %s", log)
			}
			if tc.fail && strings.Count(log, "PATCH ") != 1 || !tc.fail && strings.Count(log, "PATCH ") != 2 {
				t.Fatalf("expected updates on one comment: %s", log)
			}
		})
	}
	t.Setenv("FAKE_HOSTED_WAITING", "1")
	t.Setenv("FAKE_REVIEW_FAIL", "")
	if err := os.WriteFile(forgeLog, nil, 0644); err != nil {
		t.Fatal(err)
	}
	os.Args = []string{"wtc", "review", "run", filepath.Join(collection, "success"), "--collection", collection, "--post", "--fast", "test:", "--lead", "test:"}
	if err := run(); err == nil || !strings.Contains(err.Error(), "hosted review is waiting") {
		t.Fatalf("active hosted review wasn't deferred: %v", err)
	}
	log, _ := os.ReadFile(forgeLog)
	if len(log) != 0 {
		t.Fatalf("deferred run posted progress/failure: %s", log)
	}
	evidence := filepath.Join(collection, "success", "prior", "hosted-reviews.md")
	snapshot, err := os.ReadFile(evidence)
	if err != nil || !strings.Contains(string(snapshot), "Copilot: waiting") {
		t.Fatalf("deferred evidence missing: %s %v", snapshot, err)
	}
	t.Setenv("FAKE_HOSTED_WAITING", "")
	t.Setenv("FAKE_HOSTED_THREAD", "1")
	if err := run(); err == nil || !strings.Contains(err.Error(), "open hosted review threads") {
		t.Fatalf("open hosted thread wasn't deferred: %v", err)
	}
	snapshot, err = os.ReadFile(evidence)
	if err != nil || !strings.Contains(string(snapshot), "Keep important constraint") || !strings.Contains(string(snapshot), "outdated: true") {
		t.Fatalf("open thread not saved: %s %v", snapshot, err)
	}
	log, _ = os.ReadFile(forgeLog)
	if len(log) != 0 {
		t.Fatalf("open-thread deferral posted progress/failure: %s", log)
	}
	t.Setenv("FAKE_HOSTED_THREAD", "")
	manifestPath := filepath.Join(collection, "success", "manifest.json")
	data, _ := os.ReadFile(manifestPath)
	var branchManifest map[string]any
	if err := json.Unmarshal(data, &branchManifest); err != nil {
		t.Fatal(err)
	}
	branchManifest["pr"] = ""
	data, _ = json.Marshal(branchManifest)
	if err := os.WriteFile(manifestPath, data, 0644); err != nil {
		t.Fatal(err)
	}
	os.Args = []string{"wtc", "review", "run", filepath.Join(collection, "success"), "--collection", collection, "--fast", "test:", "--lead", "test:"}
	if err := run(); err != nil {
		t.Fatalf("branch-only run failed default preflight: %v", err)
	}
}

func TestReviewRunPostRefusesALocalBundle(t *testing.T) {
	collection := filepath.Join(t.TempDir(), "sample")
	app := filepath.Join(collection, "app")
	bundle := filepath.Join(collection, "local-bundle")
	for _, dir := range []string{filepath.Join(collection, "harness"), filepath.Join(app, ".git"), bundle} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(collection, "harness", ".harness-repos.yml"), []byte("repos:\n  - name: app\n    remote: https://github.com/example/app.git\n"), 0644); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"repo": "app", "pr": "7", "forge": "github", "slug": "example/app", "head_sha": "1234567890abcdef1234567890abcdef12345678", "round": 1, "repo_dir": app, "public": true, "local": true})
	if err := os.WriteFile(filepath.Join(bundle, "manifest.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	forgeLog := filepath.Join(bin, "forge.log")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$FAKE_FORGE_LOG\"\nexit 2\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_FORGE_LOG", forgeLog)
	oldArgs := os.Args
	t.Cleanup(func() { os.Args = oldArgs })
	os.Args = []string{"wtc", "review", "run", bundle, "--collection", collection, "--post"}
	if err := run(); err == nil || !strings.Contains(err.Error(), "run without --post, push") {
		t.Fatalf("run --post on a local bundle: %v", err)
	}
	if calls, _ := os.ReadFile(forgeLog); len(calls) != 0 {
		t.Fatalf("run --post on a local bundle reached the forge: %s", calls)
	}
}
