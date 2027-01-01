package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseReleaseAcceptsOnlyRCAndStableVersions(t *testing.T) {
	for _, tc := range []struct{ kind, version, tag, want string }{
		{"rc", "0.2.12-rc.9", "v0.2.12-rc.9", "rc"},
		{"stable", "0.2.12", "v0.2.12", "stable"},
		{"", "1.0.0-rc.10", "v1.0.0-rc.10", "rc"},
	} {
		r, err := ParseRelease(tc.kind, tc.version)
		if err != nil || r.Kind != tc.want || r.Tag != tc.tag || r.Branch != "release/"+tc.version || r.Notes != notesDir+"/"+tc.version+".md" {
			t.Errorf("ParseRelease(%q, %q) = %+v, %v", tc.kind, tc.version, r, err)
		}
	}
	for _, tc := range []struct{ kind, version string }{
		{"rc", "0.2.12"}, {"stable", "0.2.12-rc.9"}, {"", "v0.2.12"}, {"", "0.2.12-rc.0"}, {"", "0.2.12-rc.09"},
		{"", "0.2.12-beta.1"}, {"", "0.2.12+build"}, {"", "0.2.012"}, {"", "0.2"}, {"", ""}, {"", "0.2.12-rc.1; rm -rf /"},
	} {
		if r, err := ParseRelease(tc.kind, tc.version); err == nil {
			t.Errorf("ParseRelease(%q, %q) = %+v, want an error", tc.kind, tc.version, r)
		}
	}
}

func tagList(names ...string) []Tag {
	var tags []Tag
	for i, n := range names {
		tags = append(tags, Tag{Name: n, Commit: strings.Repeat(string(rune('a'+i%6)), 40)})
	}
	return tags
}

func TestCheckSequenceExpectsTheNextVersion(t *testing.T) {
	existing := tagList("v0.2.11", "v0.2.12-rc.7", "v0.2.12-rc.8", "0.2.12-rc.8.edge.20270101000000.g0123456789ab", "v0.3", "v9.9.9-beta")
	for version, wantErr := range map[string]string{
		"0.2.12-rc.9":  "",
		"0.2.12":       "",
		"0.3.0-rc.1":   "",
		"0.2.12-rc.10": "next release candidate of 0.2.12 is rc.9",
		"0.2.12-rc.7":  "not newer",
		"0.2.11":       "not newer",
		"0.2.10":       "not newer",
		"0.3.0-rc.2":   "next release candidate of 0.3.0 is rc.1",
	} {
		err := CheckSequence(mustRelease(t, version), existing)
		if wantErr == "" && err != nil || wantErr != "" && (err == nil || !strings.Contains(err.Error(), wantErr)) {
			t.Errorf("%s: error %v, want %q", version, err, wantErr)
		}
	}
	if err := CheckSequence(mustRelease(t, "0.2.12-rc.9"), tagList("v0.2.12")); err == nil {
		t.Error("a release candidate after the stable release was accepted")
	}
}

func TestTagActionNeverMovesATag(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	sha := strings.Repeat("a", 40)
	other := strings.Repeat("b", 40)
	tags := []Tag{{"v0.2.12-rc.8", other}}
	if got, err := TagAction(r, tags, sha); got != "create" || err != nil {
		t.Errorf("absent tag: %q, %v", got, err)
	}
	if got, err := TagAction(r, append(tags, Tag{r.Tag, sha}), sha); got != "exists" || err != nil {
		t.Errorf("tag at the commit: %q, %v", got, err)
	}
	if _, err := TagAction(r, append(tags, Tag{r.Tag, other}), sha); err == nil || !strings.Contains(err.Error(), "never moved") {
		t.Errorf("tag elsewhere: %v", err)
	}
	if _, err := TagAction(r, []Tag{{"v0.2.12-rc.10", other}}, sha); err == nil {
		t.Error("a newer release did not stop the tag")
	}
}

func TestCIEvidenceNeedsEveryPushRunOfTheExactCommitGreen(t *testing.T) {
	sha := strings.Repeat("c", 40)
	other := ciRun(9, strings.Repeat("d", 40), "completed", "success")
	fork := ciRun(8, sha, "completed", "success")
	fork["head_repository"] = map[string]string{"full_name": "someone/fork"}
	pr := ciRun(7, sha, "completed", "success")
	pr["event"] = "pull_request"
	for name, tc := range map[string]struct {
		runs    map[string]any
		wantErr string
	}{
		"green":            {runs(ciRun(1, sha, "completed", "success")), ""},
		"rerun green":      {runs(ciRun(1, sha, "completed", "success"), ciRun(2, sha, "completed", "success")), ""},
		"none":             {runs(), "none"},
		"other commit":     {runs(other), "none"},
		"fork or pr only":  {runs(fork, pr), "none"},
		"in progress":      {runs(ciRun(1, sha, "in_progress", "")), "wait for it"},
		"failed":           {runs(ciRun(1, sha, "completed", "failure")), "concluded failure"},
		"skipped":          {runs(ciRun(1, sha, "completed", "skipped")), "concluded skipped"},
		"one failed rerun": {runs(ciRun(1, sha, "completed", "success"), ciRun(2, sha, "completed", "cancelled")), "concluded cancelled"},
	} {
		data, _ := json.Marshal(tc.runs)
		url, err := CIEvidence(data, sha, repo)
		if tc.wantErr == "none" {
			if url != "" || err != nil {
				t.Errorf("%s: %q, %v; want no evidence and no error", name, url, err)
			}
			continue
		}
		if tc.wantErr == "" && (err != nil || !strings.HasPrefix(url, "https://github.com/"+repo+"/actions/runs/")) ||
			tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: %q, %v; want %q", name, url, err, tc.wantErr)
		}
	}
	if _, err := CIEvidence([]byte(`{}`), "abc", repo); err == nil {
		t.Error("a short SHA was accepted")
	}
}

func TestReviewEvidenceIsTheNewestTrustedReviewRecordOfTheFinalCommit(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	head, old := strings.Repeat("e", 40), strings.Repeat("f", 40)
	owner := func(body, at string) IssueComment {
		return comment(body, "OWNER", "maintainer", at)
	}
	pass := owner(recordLine(head, "pass", 0), "2026-12-01T10:00:00Z")
	for name, tc := range map[string]struct {
		author   map[string]any
		reviews  []map[string]any
		comments []IssueComment
		threads  ReviewThreads
		wantErr  string
	}{
		"owner authored, reviewed and recorded": {person("maintainer"), []map[string]any{reviewOf("maintainer", "COMMENTED", head)}, []IssueComment{pass}, resolvedThreads(2, 0), ""},
		"workflow authored":                     {bot(), nil, []IssueComment{pass}, resolvedThreads(0, 0), ""},
		"pass with notes":                       {bot(), nil, []IssueComment{owner(recordLine(head, "pass-with-notes", 0), "2026-12-01T10:00:00Z")}, resolvedThreads(0, 0), ""},
		"member":                                {bot(), nil, []IssueComment{comment(recordLine(head, "pass", 0), "MEMBER", "teammate", "2026-12-01T10:00:00Z")}, resolvedThreads(0, 0), ""},
		"no record":                             {bot(), []map[string]any{reviewOf("maintainer", "APPROVED", head)}, nil, resolvedThreads(0, 0), "no review record"},
		"record by a contributor":               {bot(), nil, []IssueComment{comment(recordLine(head, "pass", 0), "CONTRIBUTOR", "someone", "2026-12-01T10:00:00Z")}, resolvedThreads(0, 0), "not by a repository owner"},
		"copied record after the real one":      {bot(), nil, []IssueComment{pass, comment(recordLine(head, "pass", 0), "NONE", "someone", "2026-12-01T11:00:00Z")}, resolvedThreads(0, 0), "not by a repository owner"},
		"bot record":                            {bot(), nil, []IssueComment{botComment(recordLine(head, "pass", 0))}, resolvedThreads(0, 0), "not by a repository owner"},
		"stale record":                          {bot(), nil, []IssueComment{owner(recordLine(old, "pass", 0), "2026-12-01T10:00:00Z")}, resolvedThreads(0, 0), "not its final commit"},
		"short head":                            {bot(), nil, []IssueComment{owner(recordLine(head[:12], "pass", 0), "2026-12-01T10:00:00Z")}, resolvedThreads(0, 0), "not its final commit"},
		"newer pending round":                   {bot(), nil, []IssueComment{pass, owner(recordLine(head, "pending", 0), "2026-12-01T12:00:00Z")}, resolvedThreads(0, 0), "verdict pending"},
		"changes requested verdict":             {bot(), nil, []IssueComment{owner(recordLine(head, "changes-requested", 1), "2026-12-01T10:00:00Z")}, resolvedThreads(0, 0), "verdict changes-requested"},
		"blockers":                              {bot(), nil, []IssueComment{owner(recordLine(head, "pass", 1), "2026-12-01T10:00:00Z")}, resolvedThreads(0, 0), "open blockers"},
		"older failing round":                   {bot(), nil, []IssueComment{owner(recordLine(old, "changes-requested", 2), "2026-11-30T10:00:00Z"), pass}, resolvedThreads(0, 0), ""},
		"unresolved thread":                     {bot(), nil, []IssueComment{pass}, resolvedThreads(2, 1), "unresolved review threads"},
		"threads not all read":                  {bot(), nil, []IssueComment{pass}, ReviewThreads{}.with(101, 100), "cannot prove"},
		"github change request":                 {bot(), []map[string]any{reviewOf("other", "CHANGES_REQUESTED", head)}, []IssueComment{pass}, resolvedThreads(0, 0), "changes requested by other"},
		"change request then comment":           {bot(), []map[string]any{reviewOf("other", "CHANGES_REQUESTED", old), reviewOf("other", "COMMENTED", head)}, []IssueComment{pass}, resolvedThreads(0, 0), "changes requested by other"},
		"change request then approval":          {bot(), []map[string]any{reviewOf("other", "CHANGES_REQUESTED", old), reviewOf("other", "APPROVED", head)}, []IssueComment{pass}, resolvedThreads(0, 0), ""},
		"dismissed change request":              {bot(), []map[string]any{reviewOf("other", "DISMISSED", old), reviewOf("other", "COMMENTED", head)}, []IssueComment{pass}, resolvedThreads(0, 0), ""},
	} {
		p := pull(r, "MERGED", head, head, tc.reviews...)
		p["author"] = tc.author
		data, _ := json.Marshal([]map[string]any{p})
		pulls, err := ReadPulls(data, r)
		if err != nil || len(pulls) != 1 {
			t.Fatalf("%s: %v %v", name, pulls, err)
		}
		data, _ = json.Marshal(tc.comments)
		if tc.comments == nil {
			data = []byte("[]")
		}
		url, err := CheckReviewEvidence(pulls[0], data, tc.threads)
		if tc.wantErr == "" && (err != nil || !strings.Contains(url, "#issuecomment-")) || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: %q, %v; want %q", name, url, err, tc.wantErr)
		}
	}
}

func TestMergedNotesPullIsTheOneMergedAsTheCommit(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	head, merge := strings.Repeat("1", 40), strings.Repeat("2", 40)
	ok := pull(r, "MERGED", head, merge, reviewOf("maintainer", "COMMENTED", head))
	fork := pull(r, "MERGED", head, merge, reviewOf("maintainer", "COMMENTED", head))
	fork["isCrossRepository"] = true
	otherBase := pull(r, "MERGED", head, merge, reviewOf("maintainer", "COMMENTED", head))
	otherBase["baseRefName"] = "release"
	closed := pull(r, "CLOSED", head, "")
	for name, tc := range map[string]struct {
		pulls   []map[string]any
		wantErr string
	}{
		"merged":              {[]map[string]any{ok, closed}, ""},
		"second notes merge":  {[]map[string]any{pull(r, "MERGED", head, head), ok}, ""},
		"none":                {[]map[string]any{closed}, "was merged into main"},
		"fork":                {[]map[string]any{fork}, "was merged into main"},
		"other base":          {[]map[string]any{otherBase}, "was merged into main"},
		"only another commit": {[]map[string]any{pull(r, "MERGED", head, head, reviewOf("maintainer", "COMMENTED", head))}, "merged: #901 as " + head},
	} {
		data, _ := json.Marshal(tc.pulls)
		pulls, err := ReadPulls(data, r)
		if err != nil {
			t.Fatal(err)
		}
		_, err = MergedNotesPull(pulls, r, merge)
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: %v, want %q", name, err, tc.wantErr)
		}
	}
}

func TestNotesChangesAreOnlyTheReleaseNotes(t *testing.T) {
	rc, stable := mustRelease(t, "0.2.12-rc.9"), mustRelease(t, "0.2.12")
	fragment := Change{"D", notesDir + "/unreleased/101-example.md"}
	for name, tc := range map[string]struct {
		r       Release
		changes []Change
		ok      bool
	}{
		"rc adds notes":               {rc, []Change{{"A", rc.Notes}}, true},
		"stable consumes fragments":   {stable, []Change{{"A", stable.Notes}, fragment}, true},
		"rc removes a fragment":       {rc, []Change{{"A", rc.Notes}, fragment}, false},
		"code change":                 {rc, []Change{{"A", rc.Notes}, {"M", "cmd/taba/main.go"}}, false},
		"notes modified":              {rc, []Change{{"M", rc.Notes}}, false},
		"no notes":                    {stable, []Change{fragment}, false},
		"other notes file":            {rc, []Change{{"A", rc.Notes}, {"A", notesDir + "/0.2.13.md"}}, false},
		"stable removes another file": {stable, []Change{{"A", stable.Notes}, {"D", notesDir + "/0.2.11.md"}}, false},
	} {
		if err := CheckNotesChanges(tc.r, tc.changes); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	for text, ok := range map[string]bool{"# taba 0.2.12\n": true, "# taba 0.2.12\n\nbody": true, "# taba 0.2.12-rc.9\n": false, "taba 0.2.12": false} {
		if err := CheckNotesHeading(stable, text); (err == nil) != ok {
			t.Errorf("heading %q: %v", text, err)
		}
	}
}

func TestLifecycleMustPassForTheExactCommitAndVersion(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	sha := strings.Repeat("a", 40)
	if err := CheckLifecycle(r, sha, "pass", "0.2.12-rc.9", sha); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string][3]string{
		"fail":          {"fail", r.Version, sha},
		"incomplete":    {"incomplete", r.Version, sha},
		"error":         {"error", r.Version, sha},
		"skipped":       {"", r.Version, sha},
		"other version": {"pass", "0.2.12-rc.9.edge.20270101000000.gaaaaaaaaaaaa", sha},
		"other commit":  {"pass", r.Version, strings.Repeat("b", 40)},
		"no commit":     {"pass", r.Version, ""},
	} {
		if err := CheckLifecycle(r, sha, tc[0], tc[1], tc[2]); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
