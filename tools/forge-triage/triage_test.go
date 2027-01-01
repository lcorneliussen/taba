package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fixtureMap(t *testing.T) (*Snapshot, *ReleaseMap, string, string) {
	t.Helper()
	repo, commits := fixtureRepo(t)
	path := fixtureSnapshot(t, "forge.json", repo, commits)
	s, m, err := load(path, repo, filepath.Join("testdata", "notes"))
	if err != nil {
		t.Fatal(err)
	}
	return s, m, path, repo
}

func TestReleaseMapGolden(t *testing.T) {
	_, _, path, repo := fixtureMap(t)
	notes := filepath.Join("testdata", "notes")
	golden(t, "release-map.json", runFixture(t, "release-map", "-snapshot", path, "-git", repo, "-notes", notes, "-json"))
	golden(t, "release-map.md", runFixture(t, "release-map", "-snapshot", path, "-git", repo, "-notes", notes))

	if a, b := runFixture(t, "release-map", "-snapshot", path, "-git", repo, "-notes", notes), runFixture(t, "release-map", "-snapshot", path, "-git", repo, "-notes", notes); a != b {
		t.Fatal("release-map output is not deterministic")
	}
}

func TestReportGolden(t *testing.T) {
	_, _, path, repo := fixtureMap(t)
	notes := filepath.Join("testdata", "notes")
	golden(t, "report.md", runFixture(t, "report", "-snapshot", path, "-git", repo, "-notes", notes))
	golden(t, "report-0.2.0.md", runFixture(t, "report", "-snapshot", path, "-git", repo, "-notes", notes, "-milestone", "0.2.0"))
}

func TestDeltaGolden(t *testing.T) {
	_, _, path, repo := fixtureMap(t)
	golden(t, "delta.md", runFixture(t, "delta", "-snapshot", path, "-since", "2026-01-15T00:00:00Z"))
	before := fixtureSnapshot(t, "forge-before.json", repo, nil)
	golden(t, "delta-baseline.md", runFixture(t, "delta", "-snapshot", path, "-since", before))
}

func TestReleaseMapCases(t *testing.T) {
	_, m, _, _ := fixtureMap(t)
	cases := []struct {
		issue    int
		version  string
		release  string
		delivery string
		flags    []string
	}{
		{10, "0.1.0", "v0.1.0", DeliveryShipped, nil},

		{11, "0.2.0", "v0.2.0-rc.1", DeliveryShipped, []string{FlagBranchOnly}},

		{12, "0.2.0", "v0.2.0-rc.1", DeliveryPartial, nil},

		{13, "0.2.0", "v0.2.0-rc.2", DeliveryShipped, []string{FlagMissingCommit}},
		{14, "0.2.0", "v0.2.0", DeliveryShipped, nil},

		{15, "0.3.0", "v0.3.0-rc.1", DeliveryAwaitingRelease, nil},

		{16, "", "", DeliveryNone, nil},

		{17, "", "", DeliveryClosedUnlinked, []string{FlagClosedWithoutPR}},

		{18, "0.1.0", "v0.1.0", DeliveryPartial, []string{FlagReopened, FlagReopenedAfterRelease}},
		{19, "", "", DeliveryNotPlanned, []string{FlagClosedWithoutPR}},

		{21, Unreleased, Unreleased, DeliveryClosedEarly, nil},
		{22, "0.3.0", "v0.3.0-rc.1", DeliveryPrereleased, nil},

		{23, "0.1.0", "v0.1.0", DeliveryShipped, []string{FlagClosedWithoutPR}},
		{24, "", "", DeliveryClosedEarly, []string{FlagMissingCommit}},
	}
	for _, c := range cases {
		e := m.Entry(c.issue)
		if e == nil {
			t.Fatalf("#%d missing", c.issue)
		}
		if e.Version != c.version || e.Release != c.release || e.Delivery != c.delivery || !reflect.DeepEqual(e.Flags, c.flags) {
			t.Errorf("#%d = version %q release %q delivery %q flags %v, want %q %q %q %v", c.issue, e.Version, e.Release, e.Delivery, e.Flags, c.version, c.release, c.delivery, c.flags)
		}
	}
	if e := m.Entry(14); !strings.Contains(e.Disagreement, "0.1.0") {
		t.Errorf("#14 disagreement = %q, want the notes' 0.1.0 reported", e.Disagreement)
	}
	for _, n := range []int{10, 11, 12, 13, 15, 22, 23} {
		if d := m.Entry(n).Disagreement; d != "" {
			t.Errorf("#%d: unexpected disagreement %q", n, d)
		}
	}
	if !reflect.DeepEqual(m.Unknown, []int{99}) {
		t.Errorf("unknown = %v, want [99]", m.Unknown)
	}

	if want := []string{"v0.1.0", "v0.2.0-rc.1", "v0.2.0-rc.2", "v0.2.0", "v0.3.0-rc.1"}; !reflect.DeepEqual(m.Releases, want) {
		t.Errorf("releases = %v, want %v", m.Releases, want)
	}
}

func TestParseReleaseTag(t *testing.T) {
	for tag, want := range map[string]Release{
		"v0.2.12":      {Name: "v0.2.12", Version: "0.2.12"},
		"v0.2.12-rc.3": {Name: "v0.2.12-rc.3", Version: "0.2.12", RC: 3},
	} {
		got, ok := ParseReleaseTag(tag)
		if !ok || got != want {
			t.Errorf("ParseReleaseTag(%q) = %+v %v, want %+v", tag, got, ok, want)
		}
	}
	for _, tag := range []string{"0.2.12-edge.20261127154756.g71ccc59331a1", "v0.2.12-edge.1", "0.2.12", "v0.2.12-rc.0", "v0.2", "latest"} {
		if r, ok := ParseReleaseTag(tag); ok {
			t.Errorf("ParseReleaseTag(%q) = %+v, want no release", tag, r)
		}
	}
	rs := []Release{{Name: "v0.2.0", Version: "0.2.0"}, {Name: "v0.10.0-rc.1", Version: "0.10.0", RC: 1}, {Name: "v0.2.0-rc.10", Version: "0.2.0", RC: 10}, {Name: "v0.2.0-rc.2", Version: "0.2.0", RC: 2}}
	SortReleases(rs)
	var names []string
	for _, r := range rs {
		names = append(names, r.Name)
	}
	if want := []string{"v0.2.0-rc.2", "v0.2.0-rc.10", "v0.2.0", "v0.10.0-rc.1"}; !reflect.DeepEqual(names, want) {
		t.Errorf("release order = %v, want %v", names, want)
	}
}

func TestBranchIssue(t *testing.T) {
	for branch, want := range map[string]int{
		"710-forge-triage":              710,
		"issue-715-doctor-adhoc-fixes":  715,
		"feature/13-thing":              13,
		"user/issue-7-x":                7,
		"main":                          0,
		"fix-eighteen":                  0,
		"api-foh7-paging-clamp":         0,
		"release-0.2.12":                0,
		"dependabot/go_modules/x-1.2.3": 0,
	} {
		if got := BranchIssue(branch); got != want {
			t.Errorf("BranchIssue(%q) = %d, want %d", branch, got, want)
		}
	}
}

func TestClaimsAndNotes(t *testing.T) {
	at := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	issue := Issue{Comments: []Comment{
		{Body: "Work claim: issue-1-x. Scope: all. Expires: 2026-01-10T00:00:00Z", CreatedAt: at(1)},
		{Body: "Work claim released: #2 is merged on `main`.", CreatedAt: at(2)},
	}}
	if c := issue.ActiveClaim(); c != nil {
		t.Errorf("released claim is active: %+v", c)
	}
	issue.Comments = append(issue.Comments, Comment{Body: "Claim: device-1 / issue-1-y. Expires: 2026-01-20T08:00:00Z", CreatedAt: at(3)})
	c := issue.ActiveClaim()
	if c == nil || c.Expires == nil || !c.Expires.Equal(time.Date(2026, 1, 20, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("active claim = %+v, want one expiring 2026-01-20T08:00:00Z", c)
	}
	if n := issue.LastDeliveryNote(); n == nil || !strings.HasPrefix(n.Body, "Work claim released") {
		t.Errorf("last delivery note = %+v", n)
	}
	for body, want := range map[string]bool{
		"Delivered in #3.\n\nRemaining:\n- docs": true,
		"## Remaining\n\n- docs":                 true,
		"**Remaining:** docs":                    true,
		"Nothing remains.":                       false,
	} {
		if got := HasRemaining(body); got != want {
			t.Errorf("HasRemaining(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestListEntryIssuesSkipsProse(t *testing.T) {
	refs, err := ReadNotes(os.DirFS(filepath.Join("testdata", "notes")), "example/widget")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range refs {
		if r.Issue == 16 {
			t.Errorf("#16 is only mentioned in prose, got %+v", r)
		}
	}
}

func TestSnapshotPaginates(t *testing.T) {
	repo, _ := fixtureRepo(t)
	api := &fakeGraphQL{t: t, pages: map[string][]string{
		"issues(first:50": {
			`{"repository":{"issues":{"pageInfo":{"hasNextPage":true,"endCursor":"i1"},"nodes":[{"number":2,"title":"Two","state":"OPEN","author":{"login":"a"},"createdAt":"2026-01-02T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z","milestone":{"title":"0.2.0"},"labels":{"nodes":[{"name":"bug"}]},"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[{"id":"x1","author":{"login":"a"},"body":"first","createdAt":"2026-01-02T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z"}]},"timelineItems":{"nodes":[{"__typename":"ClosedEvent","createdAt":"2026-01-03T00:00:00Z","stateReason":"COMPLETED"},{"__typename":"ReopenedEvent","createdAt":"2026-01-04T00:00:00Z"}]}}]}}}`,
			`{"repository":{"issues":{"pageInfo":{"hasNextPage":false},"nodes":[{"number":1,"title":"One","state":"CLOSED","stateReason":"NOT_PLANNED","author":null,"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z","labels":{"nodes":[]},"comments":{"pageInfo":{"hasNextPage":false},"nodes":[]},"timelineItems":{"nodes":[]}}]}}}`,
		},
		"issue(number": {
			`{"repository":{"issue":{"comments":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"x2","author":{"login":"b"},"authorAssociation":"MEMBER","body":"second","createdAt":"2026-01-03T00:00:00Z","updatedAt":"2026-01-03T00:00:00Z"}]}}}}`,
		},
		"pullRequests(": {
			`{"repository":{"nameWithOwner":"example/widget","pullRequests":{"pageInfo":{"hasNextPage":false},"nodes":[{"number":3,"title":"Three","state":"MERGED","author":{"login":"a"},"createdAt":"2026-01-02T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z","mergedAt":"2026-01-02T00:00:00Z","headRefName":"2-two","baseRefName":"main","mergeCommit":{"oid":"abc"},"body":"Refs #1","milestone":{"title":"0.2.0"},"labels":{"nodes":[{"name":"internal-tooling"}]},"closingIssuesReferences":{"nodes":[{"number":7,"repository":{"nameWithOwner":"other/widget"}},{"number":2,"repository":{"nameWithOwner":"example/widget"}}]}}]}}}`,
		},
		"milestones(": {
			`{"repository":{"milestones":{"pageInfo":{"hasNextPage":false},"nodes":[{"number":1,"title":"0.2.0","state":"OPEN","issues":{"totalCount":1}}]}}}`,
		},
		"labels(first:100,after": {
			`{"repository":{"labels":{"pageInfo":{"hasNextPage":false},"nodes":[{"name":"bug","color":"d73a4a"}]}}}`,
		},
	}}
	s, err := TakeSnapshot(api, Git{Dir: repo}, "example/widget", fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Issues) != 2 || s.Issues[0].Number != 1 || s.Issues[0].Author != "ghost" || s.Issues[0].StateReason != "not_planned" {
		t.Fatalf("issues = %+v", s.Issues)
	}
	two := s.Issues[1]
	if !strings.Contains(issuesQuery, "author{login} authorAssociation body") || !strings.Contains(commentsQuery, "author{login} authorAssociation body") {
		t.Error("the snapshot queries do not request the comment author association")
	}
	if two.Comments[1].Role != "MEMBER" || two.Comments[0].Role != "" {
		t.Errorf("author association of the comments: %q, %q", two.Comments[0].Role, two.Comments[1].Role)
	}
	if len(two.Comments) != 2 || two.Comments[1].Body != "second" || two.Milestone != "0.2.0" || !two.Reopened() {
		t.Errorf("issue 2 = %+v", two)
	}
	if len(s.Pulls) != 1 || s.Pulls[0].State != "merged" || s.Pulls[0].MergeCommit != "abc" || !reflect.DeepEqual(s.Pulls[0].ClosingIssues, []int{2}) {
		t.Errorf("pulls = %+v", s.Pulls)
	}
	if p := s.Pulls[0]; p.Milestone != "0.2.0" || !reflect.DeepEqual(p.Labels, []string{labelInternalTooling}) || !reflect.DeepEqual(p.References, []int{1}) {
		t.Errorf("pull metadata = %+v", p)
	}
	if len(s.Tags) != 7 || !s.ObservedAt.Equal(fixedNow()) || s.Schema != SnapshotSchema {
		t.Errorf("tags = %d, observed %v, schema %d", len(s.Tags), s.ObservedAt, s.Schema)
	}
	for key, pages := range api.pages {
		if len(pages) != 0 {
			t.Errorf("%d unread %s pages", len(pages), key)
		}
	}

	path := filepath.Join(t.TempDir(), "s.json")
	if err := writeJSON(nil, path, s); err != nil {
		t.Fatal(err)
	}
	back, err := ReadSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, s) {
		t.Errorf("round trip differs")
	}
}

func TestReadSnapshotRefusesOtherSchemas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(path, []byte(`{"schema":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSnapshot(path); err == nil || !strings.Contains(err.Error(), "schema 2") {
		t.Fatalf("err = %v", err)
	}
}

type fakeGraphQL struct {
	t     *testing.T
	pages map[string][]string
}

func (f *fakeGraphQL) Query(query string, vars map[string]any, out any) error {
	for key, pages := range f.pages {
		if !strings.Contains(query, key) {
			continue
		}
		if len(pages) == 0 {
			f.t.Fatalf("no page left for %s (vars %v)", key, vars)
		}
		f.pages[key] = pages[1:]
		return json.Unmarshal([]byte(pages[0]), out)
	}
	f.t.Fatalf("unexpected query %s", query)
	return nil
}
