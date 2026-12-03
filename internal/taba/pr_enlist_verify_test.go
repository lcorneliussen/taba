package taba

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type enlistLookupCall struct{ forge, slug, number string }

func stubEnlistLookup(t *testing.T, head prForgeHead, err error) *[]enlistLookupCall {
	t.Helper()
	var calls []enlistLookupCall
	previous := enlistForgeLookup
	enlistForgeLookup = func(_ context.Context, forge, slug, number string) (prForgeHead, error) {
		calls = append(calls, enlistLookupCall{forge, slug, number})
		return head, err
	}
	t.Cleanup(func() { enlistForgeLookup = previous })
	return &calls
}

func TestEnlistVerifiedRefusesBranchThatIsNotTheHead(t *testing.T) {
	c, _ := enlistedIdentityFixture(t, true)
	calls := stubEnlistLookup(t, prForgeHead{Branch: "feature/real", URL: "https://github.com/example/widget/pull/7", Title: "Synthetic"}, nil)
	_, warning, err := c.EnlistPRVerified(PRRecord{Repo: "widget", Number: "7", Branch: "main"})
	if err == nil || !strings.Contains(err.Error(), `"feature/real"`) || !strings.Contains(err.Error(), `"main"`) || warning != "" {
		t.Fatalf("base branch accepted or head not named: %v, %q", err, warning)
	}
	if len(*calls) != 1 || (*calls)[0] != (enlistLookupCall{"github.com", "example/widget", "7"}) {
		t.Fatalf("forge lookup = %+v", *calls)
	}
	if records, err := c.ListPRs(); err != nil || len(records) != 0 {
		t.Fatalf("refused enlistment wrote a row: %+v, %v", records, err)
	}
}

func TestEnlistVerifiedFillsOmittedFieldsFromForge(t *testing.T) {
	c, checkout := enlistedIdentityFixture(t, true)
	// The checkout sits on an unrelated branch: the forge's head wins.
	fixtureGit(t, "-C", checkout, "switch", "-q", "-c", "unrelated")
	// The forge's URL differs from the one derived from the remote.
	stubEnlistLookup(t, prForgeHead{Branch: "feature/real", URL: "https://github.com/Example/Widget/pull/7", Title: "Synthetic  forge\ttitle"}, nil)
	got, warning, err := c.EnlistPRVerified(PRRecord{Repo: "widget", Number: "7"})
	want := PRRecord{Repo: "widget", Number: "7", Branch: "feature/real", URL: "https://github.com/Example/Widget/pull/7", Title: "Synthetic forge title"}
	if err != nil || warning != "" || got != want {
		t.Fatalf("enlist = %+v, %q, %v; want %+v", got, warning, err, want)
	}
	// An explicit head branch and explicit metadata are kept.
	explicit := PRRecord{Repo: "widget", Number: "7", Branch: "feature/real", URL: "https://github.com/example/widget/pull/7/files", Title: "Own title"}
	if got, _, err = c.EnlistPRVerified(explicit); err != nil || got != explicit {
		t.Fatalf("explicit values = %+v, %v", got, err)
	}
}

func TestEnlistVerifiedKeepsCheckedOutHeadAndReviewAlias(t *testing.T) {
	c, checkout := enlistedIdentityFixture(t, true)
	stubEnlistLookup(t, prForgeHead{Branch: "topic", Title: "Synthetic"}, nil)
	if got, _, err := c.EnlistPRVerified(PRRecord{Repo: "widget", Number: "7"}); err != nil || got.Branch != "topic" {
		t.Fatalf("checked-out head = %+v, %v", got, err)
	}
	// A review collection's local name tracks the PR head on its remote.
	fixtureGit(t, "-C", checkout, "update-ref", "refs/remotes/origin/feature/real", "HEAD")
	fixtureGit(t, "-C", checkout, "switch", "-q", "-c", "wtc-pr-7-review", "--track", "origin/feature/real")
	stubEnlistLookup(t, prForgeHead{Branch: "feature/real", Title: "Synthetic"}, nil)
	for _, branch := range []string{"", "wtc-pr-7-review", "feature/real"} {
		want := branch
		if want == "" {
			want = "wtc-pr-7-review"
		}
		if got, _, err := c.EnlistPRVerified(PRRecord{Repo: "widget", Number: "7", Branch: branch}); err != nil || got.Branch != want {
			t.Fatalf("branch %q = %+v, %v; want %q", branch, got, err, want)
		}
	}
	if _, _, err := c.EnlistPRVerified(PRRecord{Repo: "widget", Number: "7", Branch: "topic"}); err == nil {
		t.Fatal("a branch that does not track the head was accepted")
	}
}

func TestEnlistVerifiedFallsBackWithWarningWhenForgeFails(t *testing.T) {
	c, _ := enlistedIdentityFixture(t, true)
	for _, head := range []prForgeHead{{}, {Title: "no head branch"}} {
		var lookupErr error
		if head.Title == "" {
			lookupErr = errors.New("synthetic offline failure synthetic-secret")
		}
		stubEnlistLookup(t, head, lookupErr)
		got, warning, err := c.EnlistPRVerified(PRRecord{Repo: "widget", Number: "7", Branch: "anything"})
		if err != nil || !strings.Contains(warning, "unverified") || strings.Contains(warning, "synthetic-secret") {
			t.Fatalf("fallback = %v, warning %q", err, warning)
		}
		want := PRRecord{Repo: "widget", Number: "7", Branch: "anything", URL: "https://github.com/example/widget/pull/7"}
		if got != want {
			t.Fatalf("offline enlistment = %+v, want %+v", got, want)
		}
	}
	// No forge repository at all: no lookup, still enlisted unverified.
	calls := stubEnlistLookup(t, prForgeHead{Branch: "never"}, nil)
	got, warning, err := c.EnlistPRVerified(PRRecord{Repo: "unknown", Number: "3"})
	if err != nil || !strings.Contains(warning, "unverified") || len(*calls) != 0 || got.Branch != "" {
		t.Fatalf("unknown repository = %+v, %q, %v, calls %+v", got, warning, err, *calls)
	}
}

func TestEnlistVerifiedPreservesMergeEvidence(t *testing.T) {
	c, _ := enlistedIdentityFixture(t, true)
	merge, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	markers := "# merged-pr widget 7 2026-11-01T12:00:00Z SUCCESS\n" +
		"# merged-commit widget 7 " + merge + " main\n" +
		"# merged-head widget 7 " + merge + " " + head + "\n"
	fixtureFile(t, c.PRFile(), "widget 7 main https://github.com/example/widget/pull/7\n"+markers, 0644)
	stubEnlistLookup(t, prForgeHead{Branch: "topic", URL: "https://github.com/example/widget/pull/7", Title: "Synthetic title"}, nil)
	got, warning, err := c.EnlistPRVerified(PRRecord{Repo: "widget", Number: "7"})
	want := PRRecord{Repo: "widget", Number: "7", Branch: "topic", URL: "https://github.com/example/widget/pull/7", Title: "Synthetic title",
		MergedOn: "2026-11-01T12:00:00Z", FinalChecks: "SUCCESS", MergeCommit: merge, MergeBase: "main", MergeHead: head}
	if err != nil || warning != "" || got != want {
		t.Fatalf("re-enlist = %+v, %q, %v; want %+v", got, warning, err, want)
	}
	if data, err := os.ReadFile(c.PRFile()); err != nil || !strings.Contains(string(data), markers) {
		t.Fatalf("merge evidence changed: %s, %v", data, err)
	}
}

func TestEnlistVerifiedReadsURLOnlyReferenceFromRecordedURL(t *testing.T) {
	c := fixture(t)
	url := "https://github.com/example/reference/pull/7"
	if _, err := c.EnlistPR(PRRecord{Repo: "reference", Number: "7", URL: url}); err != nil {
		t.Fatal(err)
	}
	calls := stubEnlistLookup(t, prForgeHead{Branch: "feature/ref", URL: url, Title: "Reference"}, nil)
	got, warning, err := c.EnlistPRVerified(PRRecord{Repo: "reference", Number: "7"})
	if err != nil || warning != "" || got.Branch != "feature/ref" || got.Title != "Reference" || len(*calls) != 1 || (*calls)[0].slug != "example/reference" {
		t.Fatalf("reference = %+v, %q, %v, calls %+v", got, warning, err, *calls)
	}
}

func TestEnlistForgeLookupParsesProviders(t *testing.T) {
	gh, err := enlistParseGitHub([]byte(`{"number":7,"headRefName":"feature/x","url":"https://github.com/example/widget/pull/7","title":"T"}`), "7")
	if err != nil || gh != (prForgeHead{Branch: "feature/x", URL: "https://github.com/example/widget/pull/7", Title: "T"}) {
		t.Fatalf("github = %+v, %v", gh, err)
	}
	if _, err := enlistParseGitHub([]byte(`{"number":8,"headRefName":"x"}`), "7"); err == nil {
		t.Fatal("github accepted another PR number")
	}
	bb, err := enlistParseBitbucket([]byte(`{"id":7,"title":"T","source":{"branch":{"name":"feature/x"}},"links":{"html":{"href":"https://bitbucket.org/ws/widget/pull-requests/7"}}}`), "7")
	if err != nil || bb != (prForgeHead{Branch: "feature/x", URL: "https://bitbucket.org/ws/widget/pull-requests/7", Title: "T"}) {
		t.Fatalf("bitbucket = %+v, %v", bb, err)
	}
	if _, err := enlistParseBitbucket([]byte(`{"id":8}`), "7"); err == nil {
		t.Fatal("bitbucket accepted another PR number")
	}
}

func TestEnlistForgeLookupRunsGitHubView(t *testing.T) {
	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '"+calls+"'\nprintf '{\"number\":7,\"headRefName\":\"feature/x\",\"url\":\"https://github.com/example/widget/pull/7\",\"title\":\"T\"}\\n'\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	head, err := enlistForgeLookupContext(context.Background(), "github.com", "example/widget", "7")
	if err != nil || head.Branch != "feature/x" {
		t.Fatalf("lookup = %+v, %v", head, err)
	}
	if raw, _ := os.ReadFile(calls); !strings.Contains(string(raw), "pr view 7 --repo example/widget --json number,headRefName,url,title,state,isDraft\n") {
		t.Fatalf("gh argv = %s", raw)
	}
}

// The shipped procedures once told agents to pass the base as --branch (#539).
func TestShippedDefaultsNeverEnlistWithWorkingBranch(t *testing.T) {
	wrong := regexp.MustCompile(`pr enlist[^\n]*--branch[ =]<working-branch>`)
	checked := 0
	err := filepath.WalkDir("defaults", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "pr enlist") {
			checked++
		}
		if wrong.Match(data) {
			t.Errorf("%s enlists with --branch <working-branch>; the flag is the PR head branch", path)
		}
		return nil
	})
	if err != nil || checked < 3 {
		t.Fatalf("defaults walk = %v, %d files mention pr enlist", err, checked)
	}
}
