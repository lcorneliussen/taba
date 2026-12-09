package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

func TestReviewActivityHeadLine(t *testing.T) {
	head := "0123456789abcdef0123456789abcdef01234567"
	other := "fedcba9876543210fedcba9876543210fedcba98"
	zero, two, round := 0, 2, 3
	for _, tc := range []struct {
		name  string
		head  string
		state taba.ReviewStatus
		err   error
		want  string
	}{
		{"no review", head, taba.ReviewStatus{State: "none", PRHead: head}, nil,
			"Head 0123456; independent local review still required"},
		{"stale head", head, taba.ReviewStatus{State: "stale", Verdict: "pass", Blockers: &zero, Round: &round, ReviewHead: other, PRHead: head}, nil,
			"Head 0123456; independent local review still required (latest local review covers fedcba9)"},
		{"changes requested", head, taba.ReviewStatus{State: "current", Verdict: "changes-requested", Blockers: &two, Round: &round, ReviewHead: head, PRHead: head}, nil,
			"Head 0123456; independent local review still required (latest local review: changes-requested, blockers 2)"},
		{"current pass", head, taba.ReviewStatus{State: "current", Verdict: "pass", Blockers: &zero, Round: &round, ReviewHead: head, PRHead: head}, nil,
			"Head 0123456; independent local review current: pass (round 3)"},
		{"current pass with notes", head, taba.ReviewStatus{State: "current", Verdict: "pass-with-notes", Blockers: &zero, Round: &round, ReviewHead: head, PRHead: head}, nil,
			"Head 0123456; independent local review current: pass-with-notes (round 3)"},
		{"changes requested without receipt", head, taba.ReviewStatus{State: "untrusted", Verdict: "changes-requested", Blockers: &two, Round: &round, ReviewHead: head, PRHead: head}, nil,
			"Head 0123456; independent local review still required (latest local review: changes-requested, blockers 2)"},
		{"pass without receipt", head, taba.ReviewStatus{State: "untrusted", Verdict: "pass", Blockers: &zero, Round: &round, ReviewHead: head, PRHead: head}, nil,
			"Head 0123456; independent local review still required (latest local review for this head has no local receipt)"},
		{"head moved to the reviewed head between reads", head, taba.ReviewStatus{State: "current", Verdict: "pass", Blockers: &zero, Round: &round, ReviewHead: other, PRHead: other}, nil,
			"Head 0123456; independent local review still required (PR head moved to fedcba9; rerun review activity)"},
		{"head moved away from the reviewed head between reads", head, taba.ReviewStatus{State: "stale", Verdict: "pass", Blockers: &zero, Round: &round, ReviewHead: head, PRHead: other}, nil,
			"Head 0123456; independent local review still required (PR head moved to fedcba9; rerun review activity)"},
		{"status unavailable", head, taba.ReviewStatus{}, errors.New("gh: offline"),
			"Head 0123456; independent local review still required (local review status unavailable: gh: offline)"},
		{"short head", "abc", taba.ReviewStatus{State: "none"}, nil,
			"Head abc; independent local review still required"},
		{"empty head", "", taba.ReviewStatus{State: "none"}, nil,
			"Head (unknown); independent local review still required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := reviewActivityHeadLine(tc.head, tc.state, tc.err); got != tc.want {
				t.Fatalf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestReviewActivityCommandReportsLocalGate(t *testing.T) {
	head := "0123456789abcdef0123456789abcdef01234567"
	stale := "fedcba9876543210fedcba9876543210fedcba98"
	comment := func(reviewHead, verdict string, blockers int) string {
		return fmt.Sprintf(`{"comments":[{"body":"<!-- wtc-review v1 head=%s verdict=%s blockers=%d round=2 -->","createdAt":"2026-12-01T00:00:00Z","url":"https://github.com/example/app/pull/7#issuecomment-42"}]}`, reviewHead, verdict, blockers) //taba:allow-wtc: the review status line is wire format the parser reads
	}
	for _, tc := range []struct {
		name, comments, want string
		receipt              bool
	}{
		{"no review", `{"comments":[]}`, "independent local review still required\n", false},
		{"stale head", comment(stale, "pass", 0), "still required (latest local review covers fedcba9)", true},
		{"changes requested", comment(head, "changes-requested", 1), "still required (latest local review: changes-requested, blockers 1)", false},
		{"current pass without receipt", comment(head, "pass", 0), "has no local receipt", false},
		{"current pass", comment(head, "pass", 0), "Head 0123456; independent local review current: pass (round 2)\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			collection := filepath.Join(t.TempDir(), "sample")
			bin := filepath.Join(t.TempDir(), "bin")
			for _, dir := range []string{filepath.Join(collection, "harness"), filepath.Join(collection, "app", ".git"), bin} {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path, body string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(path, []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(collection, "harness", ".harness-repos.yml"), "repos:\n  - name: app\n    remote: https://github.com/example/app.git\n", 0644)
			fixture := t.TempDir()
			write(filepath.Join(fixture, "comments.json"), tc.comments, 0600)
			write(filepath.Join(bin, "gh"), `#!/bin/sh
case "$*" in
 'pr view 7 --repo example/app --json headRefOid,reviewRequests,statusCheckRollup') echo '{"headRefOid":"`+head+`","reviewRequests":[],"statusCheckRollup":[]}' ;;
 'pr view 7 --repo example/app --json headRefOid') echo '{"headRefOid":"`+head+`"}' ;;
 'pr view 7 --repo example/app --json comments') cat "$ACTIVITY_FIXTURE/comments.json" ;;
 'api repos/example/app/commits/`+head+`/check-runs?per_page=100 --paginate --slurp') echo '[{"total_count":0,"check_runs":[]}]' ;;
 'api repos/example/app/pulls/7/reviews?per_page=100 --paginate --slurp') echo '[[]]' ;;
 'api graphql '*) echo '[{"data":{"repository":{"pullRequest":{"headRefOid":"`+head+`","reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}}]' ;;
 *) echo "unexpected fake-gh invocation: $*" >&2; exit 96 ;;
esac
`, 0700)
			if tc.receipt {
				reviewHead := head
				if tc.name == "stale head" {
					reviewHead = stale
				}
				h := sha256.New()
				for _, field := range []string{"github", "example/app", "7", reviewHead, "42", "pass"} {
					h.Write([]byte(field))
					h.Write([]byte{0})
				}
				dir := filepath.Join(collection, ".taba-review-posted")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(dir, hex.EncodeToString(h.Sum(nil))), "", 0600)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("ACTIVITY_FIXTURE", fixture)
			out := captureReviewActivityStdout(t, func() error {
				oldArgs := os.Args
				t.Cleanup(func() { os.Args = oldArgs })
				os.Args = []string{"taba", "review", "activity", "app", "7", "--collection", collection}
				return run()
			})
			if !strings.HasPrefix(out, "Head 0123456; ") || !strings.Contains(out, tc.want) {
				t.Fatalf("output %q does not contain %q", out, tc.want)
			}
		})
	}
}

func captureReviewActivityStdout(t *testing.T, fn func() error) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := fn()
	os.Stdout = old
	w.Close()
	out, _ := io.ReadAll(r)
	if runErr != nil {
		t.Fatalf("review activity: %v\n%s", runErr, out)
	}
	return string(out)
}
