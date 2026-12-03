package taba

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// autoEnlistFixture is a collection whose harness is on branch topic, with an
// owner whose origin names the forge. A PR #7 for topic exists on the forge,
// opened outside any skill. gh answers list calls with the open list and view
// calls with view; it records every call.
func autoEnlistFixture(t *testing.T, forge string, draft bool, view string) (*Context, string) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	c := newWorkspaceFixture(t)
	fixtureGit(t, "-C", c.Harness, "switch", "-qc", "topic")
	owner := filepath.Join(c.Workspace, ".bare", "agent-harness.git")
	fixtureGit(t, "--git-dir="+owner, "remote", "set-url", "origin", "git@"+forge+":example/agent-harness.git")
	bin := t.TempDir()
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("AUTO_ENLIST_CALLS", calls)
	list := fmt.Sprintf(`[{"number":7,"headRefName":"topic","state":"OPEN","isDraft":%v,"title":"Synthetic change","baseRefName":"main","statusCheckRollup":[]}]`, draft)
	if view == "" {
		view = fmt.Sprintf(`{"number":7,"headRefName":"topic","url":"https://github.com/example/agent-harness/pull/7","title":"Synthetic change","state":"OPEN","isDraft":%v,"baseRefName":"main","statusCheckRollup":[]}`, draft)
	}
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$AUTO_ENLIST_CALLS\"\ncase \"$2\" in\nlist) printf '%s\\n' '"+list+"' ;;\nview) printf '%s\\n' '"+view+"' ;;\n*) exit 3 ;;\nesac\n", 0755)
	fixtureFile(t, filepath.Join(bin, "bb"), "#!/bin/sh\nexit 3\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if forge == "bitbucket.org" {
		t.Setenv("BB_USERNAME", "fixture")
		t.Setenv("BB_API_TOKEN", "synthetic")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"values":[{"id":7,"state":"OPEN","draft":%v,"title":"Synthetic change","source":{"branch":{"name":"topic"}},"destination":{"branch":{"name":"main"}}}]}`, draft)
		}))
		old := statusBBAPI
		statusBBAPI = server.URL
		t.Cleanup(func() { statusBBAPI = old; server.Close() })
		state := "OPEN"
		if draft {
			state = "DRAFT"
		}
		autoEnlistStubLookup(t, prForgeHead{Branch: "topic", URL: "https://bitbucket.org/example/agent-harness/pull-requests/7", Title: "Synthetic change", State: state})
	}
	return c, calls
}

// autoEnlistStubLookup answers the live PR read with head and counts reads.
func autoEnlistStubLookup(t *testing.T, head prForgeHead) *int {
	t.Helper()
	reads := new(int)
	old := enlistForgeLookup
	enlistForgeLookup = func(context.Context, string, string, string) (prForgeHead, error) {
		*reads++
		return head, nil
	}
	t.Cleanup(func() { enlistForgeLookup = old })
	return reads
}

// autoEnlistSibling adds collection name to the workspace with its harness
// checked out by git worktree add args.
func autoEnlistSibling(t *testing.T, c *Context, name string, args ...string) string {
	t.Helper()
	dir := filepath.Join(c.Workspace, name)
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(c.Workspace, ".bare", "agent-harness.git")
	fixtureGit(t, append(append([]string{"--git-dir=" + owner, "worktree", "add", "-q"}, args[:len(args)-1]...), filepath.Join(dir, "harness"), args[len(args)-1])...)
	return dir
}

func autoEnlistRow(t *testing.T, snapshot StatusSnapshot) StatusPRRow {
	t.Helper()
	if len(snapshot.PRs) != 1 {
		t.Fatalf("want one PR row: %+v", snapshot.PRs)
	}
	return snapshot.PRs[0]
}

func TestStatusAutoEnlistsBranchPROnceWithForgeURLAndTitle(t *testing.T) {
	for _, forge := range []string{"github.com", "bitbucket.org"} {
		for _, draft := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/draft=%v", forge, draft), func(t *testing.T) {
				c, _ := autoEnlistFixture(t, forge, draft, "")
				url := "https://github.com/example/agent-harness/pull/7"
				if forge == "bitbucket.org" {
					url = "https://bitbucket.org/example/agent-harness/pull-requests/7"
				}
				snapshot, _, err := c.StatusLiveSnapshot(false, true)
				if err != nil {
					t.Fatal(err)
				}
				row := autoEnlistRow(t, snapshot)
				if row.NotEnlisted || row.EnlistCommand != "" || row.EnlistHold != "" || row.Number != "7" || row.Draft != draft || row.Title != "Synthetic change" || row.DisplayTitle != "Synthetic change" {
					t.Fatalf("enlisted PR is not an ordinary row: %+v", row)
				}
				if row.URL == nil || *row.URL != url {
					t.Fatalf("row URL: %v", row.URL)
				}
				if markdown := snapshot.Markdown(); strings.Contains(markdown, "not enlisted") || !strings.Contains(markdown, "#7") {
					t.Fatalf("markdown does not show an ordinary PR row:\n%s", markdown)
				}
				records, err := c.ListPRs()
				if err != nil {
					t.Fatal(err)
				}
				if len(records) != 1 || records[0] != (PRRecord{Repo: "agent-harness", Number: "7", Branch: "topic", URL: url, Title: "Synthetic change"}) {
					t.Fatalf("enlisted record: %+v", records)
				}
				first, err := os.ReadFile(c.PRFile())
				if err != nil {
					t.Fatal(err)
				}
				info, _ := os.Stat(c.PRFile())
				// Later passes, scoped and preview alike, keep the one entry
				// and leave the file as it is.
				for pass := 0; pass < 2; pass++ {
					snapshot, _, err = c.StatusLiveSnapshot(false, true)
					if err != nil {
						t.Fatal(err)
					}
					if row := autoEnlistRow(t, snapshot); row.NotEnlisted || row.Number != "7" {
						t.Fatalf("pass %d: %+v", pass, row)
					}
				}
				if _, err := c.StatusForgePreview(); err != nil {
					t.Fatal(err)
				}
				again, _ := os.ReadFile(c.PRFile())
				later, _ := os.Stat(c.PRFile())
				if string(again) != string(first) || !later.ModTime().Equal(info.ModTime()) {
					t.Fatalf("later passes rewrote the PR file:\n%s\n%s", first, again)
				}
			})
		}
	}
}

func TestStatusAutoEnlistHoldsWhatItCannotSettle(t *testing.T) {
	const claimed = "agent-harness 7 topic https://github.com/example/agent-harness/pull/7 Synthetic change\n"
	for _, tc := range []struct {
		name, view, hold string
		setup            func(t *testing.T, c *Context) string
	}{
		{name: "enlisted in another collection", hold: "it is enlisted in collection other", setup: func(t *testing.T, c *Context) string {
			dir := autoEnlistSibling(t, c, "other", "--detach", "origin/main")
			fixtureFile(t, filepath.Join(dir, ".wtc-prs"), prHeader+claimed, 0644)
			return dir
		}},
		{name: "enlisted under an alias in another collection", hold: "it is enlisted in collection other", setup: func(t *testing.T, c *Context) string {
			dir := autoEnlistSibling(t, c, "other", "--detach", "origin/main")
			fixtureFile(t, filepath.Join(dir, ".wtc-prs"), "reference 7 - https://github.com/EXAMPLE/agent-harness/pull/7\n", 0644)
			return dir
		}},
		{name: "branch checked out in another collection", hold: "branch topic is also checked out in collection other", setup: func(t *testing.T, c *Context) string {
			return autoEnlistSibling(t, c, "other", "-f", "topic")
		}},
		{name: "another collection cannot be checked", hold: "collection other cannot be checked for this PR", setup: func(t *testing.T, c *Context) string {
			dir := autoEnlistSibling(t, c, "other", "--detach", "origin/main")
			if err := os.Mkdir(filepath.Join(dir, ".wtc-prs"), 0755); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		{name: "closed on the forge", hold: "it is not open on github.com",
			view: `{"number":7,"headRefName":"topic","url":"https://github.com/example/agent-harness/pull/7","title":"Synthetic change","state":"CLOSED","isDraft":false}`},
		{name: "merged on the forge", hold: "it is not open on github.com",
			view: `{"number":7,"headRefName":"topic","url":"https://github.com/example/agent-harness/pull/7","title":"Synthetic change","state":"MERGED","isDraft":false}`},
		{name: "head is another branch", hold: "its head branch is not topic",
			view: `{"number":7,"headRefName":"elsewhere","url":"https://github.com/example/agent-harness/pull/7","title":"Synthetic change","state":"OPEN","isDraft":false}`},
		{name: "forge read fails", hold: "its state could not be confirmed with github.com", view: `not json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := autoEnlistFixture(t, "github.com", false, tc.view)
			sibling, before := "", []byte(nil)
			if tc.setup != nil {
				sibling = tc.setup(t, c)
				before, _ = os.ReadFile(filepath.Join(sibling, ".wtc-prs"))
			}
			for pass := 0; pass < 2; pass++ {
				snapshot, _, err := c.StatusLiveSnapshot(false, true)
				if err != nil {
					t.Fatal(err)
				}
				row := autoEnlistRow(t, snapshot)
				if !row.NotEnlisted || row.EnlistHold != tc.hold || !strings.Contains(row.EnlistCommand, "pr enlist 'agent-harness' 7 --branch 'topic'") {
					t.Fatalf("held PR lacks its reason or the manual command: %+v", row)
				}
				if !strings.Contains(row.DisplayTitle, "not enlisted ("+tc.hold+")") || !strings.Contains(snapshot.Markdown(), "_not enlisted_ ("+tc.hold+")") {
					t.Fatalf("hold not shown: %s\n%s", row.DisplayTitle, snapshot.Markdown())
				}
			}
			if _, err := os.Stat(c.PRFile()); !os.IsNotExist(err) {
				t.Fatalf("held PR was enlisted: %v", err)
			}
			if sibling != "" {
				if after, _ := os.ReadFile(filepath.Join(sibling, ".wtc-prs")); string(after) != string(before) {
					t.Fatalf("sibling enlistment changed:\n%s\n%s", before, after)
				}
				// A local ownership hold is settled before any live PR read.
				if raw, _ := os.ReadFile(calls); strings.Contains(string(raw), "pr view") {
					t.Fatalf("ownership hold read the PR from the forge: %s", raw)
				}
			}
		})
	}
}

func TestStatusAutoEnlistRespectsForgeAllowance(t *testing.T) {
	for _, denial := range []string{"spent", "cooling"} {
		t.Run(denial, func(t *testing.T) {
			c, calls := autoEnlistFixture(t, "github.com", false, "")
			// Discovery itself has been read; only the enlistment read is denied.
			if _, err := c.StatusForgePreview(); err != nil {
				t.Fatal(err)
			}
			if denial == "spent" {
				// One call per hour, already taken.
				t.Setenv("WTC_FORGE_MIN_INTERVAL", "3600")
				fixtureFile(t, statusForgeStatePath("budget", "github.com"), fmt.Sprintf("0 %d\n", time.Now().UnixNano()), 0600)
			} else {
				statusForgeCool("github.com", time.Hour)
			}
			snapshot, _, err := c.StatusLiveSnapshot(false, true)
			if err != nil {
				t.Fatal(err)
			}
			if row := autoEnlistRow(t, snapshot); !row.NotEnlisted || row.EnlistHold != "forge reads are paused; a later pass tries again" {
				t.Fatalf("denied allowance row: %+v", row)
			}
			if raw, _ := os.ReadFile(calls); strings.Contains(string(raw), "pr view") {
				t.Fatalf("denied allowance read the PR: %s", raw)
			}
			if _, err := os.Stat(c.PRFile()); !os.IsNotExist(err) {
				t.Fatalf("denied allowance enlisted: %v", err)
			}
		})
	}
}

func TestStatusAutoEnlistKeepsUnrelatedSiblingEntries(t *testing.T) {
	c, _ := autoEnlistFixture(t, "github.com", false, "")
	// Another collection's entries for other PRs, or for the same number in
	// another repository, do not hold this PR back.
	dir := autoEnlistSibling(t, c, "other", "--detach", "origin/main")
	sibling := "agent-harness 8 feature https://github.com/example/agent-harness/pull/8\nwidget 7 - https://github.com/example/widget/pull/7\n"
	fixtureFile(t, filepath.Join(dir, ".wtc-prs"), sibling, 0644)
	snapshot, _, err := c.StatusLiveSnapshot(false, true)
	if err != nil {
		t.Fatal(err)
	}
	if row := autoEnlistRow(t, snapshot); row.NotEnlisted {
		t.Fatalf("unrelated sibling entries held the PR: %+v", row)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, ".wtc-prs")); string(after) != sibling {
		t.Fatalf("sibling enlistment changed: %s", after)
	}
}

func TestStatusAutoEnlistReadOnlyViews(t *testing.T) {
	t.Run("workspace sweep", func(t *testing.T) {
		c, calls := autoEnlistFixture(t, "github.com", false, "")
		if _, _, err := c.StatusLiveSnapshot(true, true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(c.PRFile()); !os.IsNotExist(err) {
			t.Fatalf("workspace sweep enlisted: %v", err)
		}
		if raw, _ := os.ReadFile(calls); strings.Contains(string(raw), "pr view") {
			t.Fatalf("workspace sweep read the PR to enlist it: %s", raw)
		}
	})
	t.Run("preview", func(t *testing.T) {
		c, _ := autoEnlistFixture(t, "github.com", false, "")
		snapshot, err := c.StatusForgePreview()
		if err != nil {
			t.Fatal(err)
		}
		if row := autoEnlistRow(t, snapshot); !row.NotEnlisted || row.EnlistHold != "" {
			t.Fatalf("preview row: %+v", row)
		}
		if _, err := os.Stat(c.PRFile()); !os.IsNotExist(err) {
			t.Fatalf("preview enlisted: %v", err)
		}
	})
	t.Run("standalone checkout", func(t *testing.T) {
		dir := statusStandaloneFixture(t, "https://github.com/example/app.git", statusStandalonePRs)
		reads := autoEnlistStubLookup(t, prForgeHead{Branch: "topic", URL: "https://github.com/example/app/pull/7", Title: "Synthetic change", State: "OPEN"})
		c := statusStandaloneOpen(t, dir)
		if _, _, err := c.StatusLiveSnapshot(false, true); err != nil {
			t.Fatal(err)
		}
		if *reads != 0 {
			t.Fatal("standalone status tried to enlist")
		}
		for _, name := range []string{".wtc-prs", ".taba-prs"} {
			if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				t.Fatalf("standalone status wrote %s: %v", name, err)
			}
		}
	})
}

// autoEnlistFetchOverSSH lets the owner keep a forge origin while fetches read
// the local source repository.
func autoEnlistFetchOverSSH(t *testing.T, c *Context) {
	t.Helper()
	ssh := filepath.Join(t.TempDir(), "fixture-ssh")
	fixtureFile(t, ssh, "#!/bin/sh\nexec git upload-pack \"$AUTO_ENLIST_SOURCE\"\n", 0755)
	t.Setenv("AUTO_ENLIST_SOURCE", filepath.Join(c.Workspace, "source-agent-harness"))
	t.Setenv("GIT_SSH_COMMAND", ssh)
	t.Setenv("GIT_SSH_VARIANT", "simple")
}

func autoEnlistCatchUpRows(report CatchUpReport) []CatchUpRow {
	var rows []CatchUpRow
	for _, row := range report.Outcomes {
		if row.Kind == "enlist" {
			rows = append(rows, row)
		}
	}
	return rows
}

func TestCatchUpAutoEnlistsBranchPR(t *testing.T) {
	c, _ := autoEnlistFixture(t, "github.com", true, "")
	autoEnlistFetchOverSSH(t, c)
	opt := CatchUpOptions{Repos: []string{"harness"}, NoSkills: true, NoMCP: true, NoEnv: true, NoSecrets: true}
	report, err := c.CatchUp(opt)
	if err != nil || report.ExitStatus != 0 {
		t.Fatalf("catch-up failed: %+v %v", report, err)
	}
	rows := autoEnlistCatchUpRows(report)
	if len(rows) != 1 || rows[0].Outcome != "updated" || rows[0].Reason != `enlisted PR #7 found on branch "topic"` {
		t.Fatalf("enlist outcome: %+v", rows)
	}
	for _, row := range report.Outcomes {
		if row.Kind == "repo" && (row.Outcome != "current" || row.TargetRef != "origin/main") {
			t.Fatalf("draft PR branch was not kept: %+v", row)
		}
	}
	want := []PRRecord{{Repo: "agent-harness", Number: "7", Branch: "topic", URL: "https://github.com/example/agent-harness/pull/7", Title: "Synthetic change"}}
	if records, err := c.ListPRs(); err != nil || len(records) != 1 || records[0] != want[0] {
		t.Fatalf("enlisted record: %+v %v", records, err)
	}
	first, _ := os.ReadFile(c.PRFile())
	report, err = c.CatchUp(opt)
	if err != nil || len(autoEnlistCatchUpRows(report)) != 0 {
		t.Fatalf("second catch-up: %+v %v", report, err)
	}
	if again, _ := os.ReadFile(c.PRFile()); string(again) != string(first) {
		t.Fatalf("second catch-up rewrote the PR file:\n%s\n%s", first, again)
	}
	// Status then shows it as an ordinary row.
	snapshot, _, err := c.StatusLiveSnapshot(false, true)
	if err != nil {
		t.Fatal(err)
	}
	if row := autoEnlistRow(t, snapshot); row.NotEnlisted {
		t.Fatalf("status row after catch-up: %+v", row)
	}
}

func TestCatchUpDryRunDoesNotEnlist(t *testing.T) {
	c, calls := autoEnlistFixture(t, "github.com", false, "")
	report, _ := c.CatchUp(CatchUpOptions{Repos: []string{"harness"}, DryRun: true, NoSkills: true, NoMCP: true, NoEnv: true, NoSecrets: true})
	if rows := autoEnlistCatchUpRows(report); len(rows) != 0 {
		t.Fatalf("dry run enlisted: %+v", rows)
	}
	if _, err := os.Stat(c.PRFile()); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote the PR file: %v", err)
	}
	if raw, _ := os.ReadFile(calls); strings.Contains(string(raw), "pr view") {
		t.Fatalf("dry run read the PR to enlist it: %s", raw)
	}
}

func TestCatchUpAutoEnlistHoldsAmbiguousOwnership(t *testing.T) {
	c, _ := autoEnlistFixture(t, "github.com", false, "")
	autoEnlistSibling(t, c, "other", "-f", "topic")
	var report CatchUpReport
	report.Initiator = c.Collection
	c.catchUpAutoEnlist(&report, catchUpTarget{collection: "main", path: c.Harness, repo: "agent-harness", harness: true}, "topic")
	rows := autoEnlistCatchUpRows(report)
	if len(rows) != 1 || rows[0].Outcome != "skipped" || report.ExitStatus != 0 ||
		!strings.Contains(rows[0].Reason, "branch topic is also checked out in collection other") ||
		!strings.Contains(rows[0].Reason, "pr enlist 'agent-harness' 7 --branch 'topic'") {
		t.Fatalf("ambiguous ownership not held with the manual command: %+v", report)
	}
	if _, err := os.Stat(c.PRFile()); !os.IsNotExist(err) {
		t.Fatalf("held PR was enlisted: %v", err)
	}
}

// A Bitbucket branch without an enlisted PR is found by branch, enlisted, and
// its state read.
func TestCatchUpAutoEnlistsBitbucketBranchPR(t *testing.T) {
	c, _ := autoEnlistFixture(t, "bitbucket.org", true, "")
	bin := t.TempDir()
	fixtureFile(t, filepath.Join(bin, "bb"), "#!/bin/sh\nprintf '%s\\n' '{\"state\":\"OPEN\",\"draft\":true,\"source\":{\"commit\":{\"hash\":\"abc\"}},\"destination\":{\"branch\":{\"name\":\"main\"}}}'\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	target := catchUpTarget{collection: "main", path: c.Harness, repo: "agent-harness", harness: true}
	if got := c.catchUpPRState(target, "topic"); got.state != "UNKNOWN" {
		t.Fatalf("unenlisted Bitbucket branch was guessed: %+v", got)
	}
	var report CatchUpReport
	report.Initiator = c.Collection
	c.catchUpAutoEnlist(&report, target, "topic")
	if rows := autoEnlistCatchUpRows(report); len(rows) != 1 || rows[0].Outcome != "updated" {
		t.Fatalf("enlist outcome: %+v", report)
	}
	records, err := c.ListPRs()
	if err != nil || len(records) != 1 || records[0].URL != "https://bitbucket.org/example/agent-harness/pull-requests/7" || records[0].Title != "Synthetic change" || records[0].Branch != "topic" {
		t.Fatalf("enlisted record: %+v %v", records, err)
	}
	if got := c.catchUpPRState(target, "topic"); got.state != "DRAFT" || got.base != "main" {
		t.Fatalf("enlisted Bitbucket PR not read: %+v", got)
	}
}

func TestCatchUpMayEnlistOnlyOwnCollectionOutsideDryRunAndSweeps(t *testing.T) {
	c := &Context{Collection: "/workspace/main"}
	own := catchUpTarget{collection: "main"}
	for _, tc := range []struct {
		name   string
		c      *Context
		t      catchUpTarget
		opt    CatchUpOptions
		enlist bool
	}{
		{"own collection", c, own, CatchUpOptions{}, true},
		{"named own collection", c, own, CatchUpOptions{Collections: []string{"main"}}, true},
		{"dry run", c, own, CatchUpOptions{DryRun: true}, false},
		{"workspace sweep", c, own, CatchUpOptions{All: true}, false},
		{"rollout", c, own, RolloutOptions(false), false},
		{"another collection", c, catchUpTarget{collection: "other"}, CatchUpOptions{Collections: []string{"other"}}, false},
		{"standalone", &Context{Collection: "/workspace/main", Standalone: true}, own, CatchUpOptions{}, false},
	} {
		if got := catchUpMayEnlist(tc.c, tc.t, tc.opt); got != tc.enlist {
			t.Errorf("%s: may enlist = %v, want %v", tc.name, got, tc.enlist)
		}
	}
}

func TestEnlistForgeLookupReadsLiveState(t *testing.T) {
	gh, err := enlistParseGitHub([]byte(`{"number":7,"headRefName":"topic","url":"u","title":"T","state":"OPEN","isDraft":true}`), "7")
	if err != nil || gh.State != "DRAFT" {
		t.Fatalf("github draft = %+v, %v", gh, err)
	}
	gh, _ = enlistParseGitHub([]byte(`{"number":7,"state":"MERGED"}`), "7")
	if gh.State != "MERGED" {
		t.Fatalf("github merged = %+v", gh)
	}
	bb, err := enlistParseBitbucket([]byte(`{"id":7,"state":"OPEN","draft":true,"source":{"branch":{"name":"topic"}}}`), "7")
	if err != nil || bb.State != "DRAFT" {
		t.Fatalf("bitbucket draft = %+v, %v", bb, err)
	}
	bb, _ = enlistParseBitbucket([]byte(`{"id":7,"state":"DECLINED","draft":true}`), "7")
	if bb.State != "DECLINED" {
		t.Fatalf("bitbucket declined = %+v", bb)
	}
}

// autoEnlistDirect calls automatic enlistment for PR #7 on the harness branch
// topic, as status does after discovery.
func autoEnlistDirect(c *Context) (autoEnlistResult, error) {
	return c.autoEnlistBranchPR(context.Background(), "agent-harness", "harness", "topic", "github.com", "example/agent-harness", "7")
}

var autoEnlistOpenHead = prForgeHead{Branch: "topic", URL: "https://github.com/example/agent-harness/pull/7", Title: "Synthetic change", State: "OPEN"}

// A record for the PR written while the forge read runs (a manual enlist or
// another pass) is found again under the PR lock and kept as it is.
func TestAutoEnlistKeepsRecordWrittenDuringForgeRead(t *testing.T) {
	c, _ := autoEnlistFixture(t, "github.com", false, "")
	old := enlistForgeLookup
	enlistForgeLookup = func(context.Context, string, string, string) (prForgeHead, error) {
		if _, err := c.EnlistPR(PRRecord{Repo: "reference", Number: "7", URL: "https://github.com/EXAMPLE/agent-harness/pull/7", Title: "Earlier title"}); err != nil {
			t.Error(err)
		}
		return autoEnlistOpenHead, nil
	}
	t.Cleanup(func() { enlistForgeLookup = old })
	result, err := autoEnlistDirect(c)
	if err != nil || result.Hold != "" || result.Written || result.Record.Repo != "reference" || result.Record.Title != "Earlier title" {
		t.Fatalf("concurrent record not kept: %+v %v", result, err)
	}
	records, err := c.ListPRs()
	if err != nil || len(records) != 1 || records[0].Repo != "reference" {
		t.Fatalf("PR file after concurrent enlist: %+v %v", records, err)
	}
}

func TestAutoEnlistHoldsUnverifiableOrUncheckableEntries(t *testing.T) {
	const mismatched = "agent-harness 7 - https://bitbucket.org/example/agent-harness/pull-requests/7\n"
	for _, tc := range []struct {
		name, hold string
		setup      func(t *testing.T, c *Context)
	}{
		{"own entry cannot be verified", "an enlisted entry with the same number cannot be verified", func(t *testing.T, c *Context) {
			fixtureFile(t, c.PRFile(), prHeader+mismatched, 0644)
		}},
		{"sibling entry cannot be verified", "collection other has an entry with the same number that cannot be verified", func(t *testing.T, c *Context) {
			dir := autoEnlistSibling(t, c, "other", "--detach", "origin/main")
			fixtureFile(t, filepath.Join(dir, ".wtc-prs"), prHeader+mismatched, 0644)
		}},
		{"unopenable sibling with a PR file", "collection broken cannot be checked for this PR", func(t *testing.T, c *Context) {
			dir := filepath.Join(c.Workspace, "broken")
			fixtureFile(t, filepath.Join(dir, "harness", ".git"), "gitdir: "+filepath.Join(dir, "missing")+"\n", 0644)
			fixtureFile(t, filepath.Join(dir, ".wtc-prs"), prHeader, 0644)
			if _, err := OpenCollection(dir); err == nil {
				t.Fatal("fixture sibling must fail to open")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := autoEnlistFixture(t, "github.com", false, "")
			autoEnlistStubLookup(t, autoEnlistOpenHead)
			tc.setup(t, c)
			before, _ := os.ReadFile(c.PRFile())
			result, err := autoEnlistDirect(c)
			if err != nil || result != (autoEnlistResult{Hold: tc.hold}) {
				t.Fatalf("got %+v %v, want hold %q", result, err, tc.hold)
			}
			if after, _ := os.ReadFile(c.PRFile()); string(after) != string(before) {
				t.Fatalf("held PR changed the PR file:\n%s\n%s", before, after)
			}
		})
	}
}

// A collection that cannot be opened and has no PR file holds nothing this
// collection could take, so it does not block enlistment.
func TestAutoEnlistIgnoresUnopenableSiblingWithoutPRFile(t *testing.T) {
	c, _ := autoEnlistFixture(t, "github.com", false, "")
	autoEnlistStubLookup(t, autoEnlistOpenHead)
	dir := filepath.Join(c.Workspace, "broken")
	fixtureFile(t, filepath.Join(dir, "harness", ".git"), "gitdir: "+filepath.Join(dir, "missing")+"\n", 0644)
	result, err := autoEnlistDirect(c)
	if err != nil || result.Hold != "" || !result.Written || result.Record.Number != "7" {
		t.Fatalf("unopenable sibling without PR file held enlistment: %+v %v", result, err)
	}
}

func TestAutoEnlistReportsUnwritablePRFile(t *testing.T) {
	c, _ := autoEnlistFixture(t, "github.com", false, "")
	autoEnlistStubLookup(t, autoEnlistOpenHead)
	// The lock exists, so only the write of the PR file itself fails.
	fixtureFile(t, filepath.Join(c.Collection, ".wtc-prs.lock"), "", 0600)
	if err := os.Chmod(c.Collection, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(c.Collection, 0755) })
	if result, err := autoEnlistDirect(c); err == nil || result.Hold != "" {
		t.Fatalf("unwritable PR file: %+v %v", result, err)
	}
	var report CatchUpReport
	report.Initiator = c.Collection
	c.catchUpAutoEnlist(&report, catchUpTarget{collection: "main", path: c.Harness, repo: "agent-harness", harness: true}, "topic")
	rows := autoEnlistCatchUpRows(report)
	if len(rows) != 1 || rows[0].Outcome != "skipped" || report.ExitStatus != 0 || !strings.Contains(rows[0].Reason, "the PR file could not be written; run ") {
		t.Fatalf("catch-up write failure: %+v", report)
	}
	if _, err := os.Stat(c.PRFile()); !os.IsNotExist(err) {
		t.Fatalf("PR file appeared: %v", err)
	}
}

// A PR already enlisted without a branch value is found by number and URL, so
// catch-up adds no enlist row, skips the live PR read (branch discovery still
// lists open PRs) and does not rewrite the file.
func TestCatchUpDoesNotReportExistingEnlistmentAsEnlisted(t *testing.T) {
	c, _ := autoEnlistFixture(t, "github.com", false, "")
	reads := autoEnlistStubLookup(t, autoEnlistOpenHead)
	fixtureFile(t, c.PRFile(), prHeader+"agent-harness 7 - https://github.com/example/agent-harness/pull/7 Synthetic change\n", 0644)
	before, _ := os.ReadFile(c.PRFile())
	target := catchUpTarget{collection: "main", path: c.Harness, repo: "agent-harness", harness: true}
	for pass := 0; pass < 2; pass++ {
		var report CatchUpReport
		report.Initiator = c.Collection
		c.catchUpAutoEnlist(&report, target, "topic")
		if rows := autoEnlistCatchUpRows(report); len(rows) != 0 {
			t.Fatalf("pass %d reported an existing enlistment: %+v", pass, rows)
		}
	}
	if *reads != 0 {
		t.Fatalf("existing enlistment was read from the forge %d times", *reads)
	}
	if after, _ := os.ReadFile(c.PRFile()); string(after) != string(before) {
		t.Fatalf("PR file changed:\n%s\n%s", before, after)
	}
}
