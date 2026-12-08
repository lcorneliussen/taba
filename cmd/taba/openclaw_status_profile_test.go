package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/taba"
)

// Synthetic identifiers, each of which must stay out of the profile.
const profileCollection, profileRepo, profileOwner, profileTitle = "77-hidden-task", "secret-widget", "private-ws", "Confidential rollout plan"

// profileGateway is a gateway state dir with one collection: a worktree of a
// Bitbucket clone whose base counts as freshly fetched, so status stays off
// the network. It returns the state dir.
func profileGateway(t *testing.T) string {
	t.Helper()
	const collection, repo, owner = profileCollection, profileRepo, profileOwner
	for name, value := range map[string]string{"GIT_AUTHOR_NAME": "T", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "T", "GIT_COMMITTER_EMAIL": "t@example.com", "GIT_CONFIG_GLOBAL": "/dev/null"} {
		t.Setenv(name, value)
	}
	state := t.TempDir()
	t.Setenv("OPENCLAW_STATE_DIR", state)
	t.Chdir(t.TempDir())
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	clone := filepath.Join(state, "repos", repo)
	git(state, "init", "-q", "-b", "main", clone)
	git(clone, "commit", "-q", "--allow-empty", "-m", "init")
	git(clone, "remote", "add", "origin", "https://bitbucket.org/"+owner+"/"+repo+".git")
	git(clone, "update-ref", "refs/remotes/origin/main", "HEAD")
	worktree := filepath.Join(state, "worktrees", repo, collection)
	git(clone, "worktree", "add", "-q", "-b", openclaw.Branch(collection), worktree)
	// A fresh base needs no fetch: the test stays off the network.
	if err := os.WriteFile(filepath.Join(git(clone, "rev-parse", "--absolute-git-dir"), "wtc-base-fetched"), nil, 0o644); err != nil { // taba:allow-wtc: the marker name FetchBases reads
		t.Fatal(err)
	}

	return state
}

// taba status <name> --json under the gateway carries, per collection, where
// reading it spent its time: the same profile shape as taba status --json,
// with counts and durations only.
func TestGatewayStatusJSONCarriesProfilePerCollection(t *testing.T) {
	state := profileGateway(t)
	const collection, repo, owner, title = profileCollection, profileRepo, profileOwner, profileTitle

	old := openclaw.BitbucketPullRequest
	t.Cleanup(func() { openclaw.BitbucketPullRequest = old })
	openclaw.BitbucketPullRequest = func(_, _, _, _ string) (*openclaw.PullRequest, *openclaw.ReadRefusal, *openclaw.ReadFreshness) {
		time.Sleep(30 * time.Millisecond) //nolint:forbidigo // A forge read that takes measurable time.
		return &openclaw.PullRequest{Number: 41, State: "open", Title: title, URL: "https://bitbucket.org/" + owner + "/" + repo + "/pull-requests/41"}, nil, nil
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	err = gatewayStatus([]string{collection}, nil, true)
	os.Stdout = stdout
	_ = w.Close()
	out, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}

	var doc map[string]map[string]json.RawMessage
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	raw := doc[collection]["profile"]
	if raw == nil {
		t.Fatalf("no profile for %s:\n%s", collection, out)
	}
	var profile taba.StatusProfileReport
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&profile); err != nil {
		t.Fatalf("profile is not the status profile shape: %v\n%s", err, raw)
	}
	if profile.Schema != 1 || profile.Outcome != "complete" || profile.ActivePhase != "" {
		t.Errorf("schema %d, outcome %q, active phase %q", profile.Schema, profile.Outcome, profile.ActivePhase)
	}
	ph := profile.Phases
	sum := ph.FetchMS + ph.GitMS + ph.ForgeMS + ph.BuildsMS + ph.ServicesMS + ph.PublishMS + ph.OtherMS
	// Each phase rounds down to a millisecond on its own.
	if sum > profile.WallMS || profile.WallMS-sum > 7 {
		t.Errorf("phases add up to %d ms, wall %d ms", sum, profile.WallMS)
	}
	if ph.ForgeMS < 30 || ph.GitMS <= 0 || ph.BuildsMS != 0 || ph.PublishMS != 0 {
		t.Errorf("phases %+v", ph)
	}
	if len(profile.ForgeCalls) != 1 {
		t.Fatalf("forge calls %+v", profile.ForgeCalls)
	}
	if c := profile.ForgeCalls[0]; c.Kind != "pr" || c.Client != "other" || c.Count != 1 || c.Failed != 0 || c.TotalMS < 30 || c.MaxMS != c.TotalMS {
		t.Errorf("forge call %+v", c)
	}
	if profile.Budget != (taba.StatusProfileBudget{}) || profile.Waits != (taba.StatusProfileWaits{}) {
		t.Errorf("the gateway has no shared budget or cache lock: %+v %+v", profile.Budget, profile.Waits)
	}
	// The rest of the entry still names everything; the profile names none of it.
	if !strings.Contains(string(out), repo) || !strings.Contains(string(out), title) {
		t.Fatalf("status lost its facts:\n%s", out)
	}
	for _, private := range []string{collection, repo, owner, title, state, openclaw.Branch(collection), "bitbucket", "pull-requests"} {
		if strings.Contains(string(raw), private) {
			t.Errorf("profile contains %q: %s", private, raw)
		}
	}
	// Labels come only from the fixed lists.
	for _, c := range profile.ForgeCalls {
		if !slices.Contains([]string{"pr", "other"}, c.Kind) || !slices.Contains([]string{"gh", "twg", "bb", "rest", "other"}, c.Client) {
			t.Errorf("unlisted label %+v", c)
		}
	}
}

// The gateway's profile converts to the status profile shape, each duration
// rounded down to a millisecond.
func TestGatewayProfileReportConvertsDurations(t *testing.T) {
	r := openclaw.ProfileReport{Wall: 2500 * time.Millisecond, Calls: []openclaw.ProfileCalls{
		{ProfileCallKey: openclaw.ProfileCallKey{Kind: "pr", Client: "gh"}, Count: 2, Failed: 1, Total: 1999*time.Millisecond + 900*time.Microsecond, Max: 1200 * time.Millisecond},
	}}
	r.Phases[openclaw.ProfileFetch] = 100 * time.Millisecond
	r.Phases[openclaw.ProfileGit] = 300 * time.Millisecond
	r.Phases[openclaw.ProfileForge] = 2 * time.Second
	r.Phases[openclaw.ProfileServices] = 100 * time.Millisecond
	got := gatewayProfileReport(r)
	want := taba.StatusProfileReport{Schema: 1, Outcome: "complete", WallMS: 2500,
		Phases:     taba.StatusProfilePhases{FetchMS: 100, GitMS: 300, ForgeMS: 2000, ServicesMS: 100},
		ForgeCalls: []taba.StatusProfileCalls{{Kind: "pr", Client: "gh", Count: 2, Failed: 1, TotalMS: 1999, MaxMS: 1200}}}
	if a, b := mustJSON(t, got), mustJSON(t, want); a != b {
		t.Fatalf("report\n got %s\nwant %s", a, b)
	}
	if empty := gatewayProfileReport(openclaw.ProfileReport{}); empty.ForgeCalls == nil {
		t.Error("forge_calls must be a list, not null")
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// Each step of reading a collection is timed in its phase. The clock moves
// one second whenever the profile reads it, so a phase that is opened and
// closed gets time and one that is not wired gets none. The reads, in order:
// start; fetch open, close; git open; forge open; the forge call's start and
// end; forge close; git close; services open, close; git open (harness and
// workers), close; the report. Each open gives the second before it to the
// phase it interrupts or to other, so: fetch 1, git 3 (two around the
// nested read, one for the harness and the workers), forge 3, services 1,
// other 5, wall 13.
func TestGatewayCollectionStatusTimesEachStep(t *testing.T) {
	state := profileGateway(t)
	old := openclaw.BitbucketPullRequest
	t.Cleanup(func() { openclaw.BitbucketPullRequest = old })
	openclaw.BitbucketPullRequest = func(_, _, _, _ string) (*openclaw.PullRequest, *openclaw.ReadRefusal, *openclaw.ReadFreshness) {
		return nil, &openclaw.ReadRefusal{Cause: "timeout", Message: "timed out"}, nil
	}
	all, err := openclaw.ManagedCollections(state)
	if err != nil {
		t.Fatal(err)
	}
	tick := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		tick = tick.Add(time.Second)
		return tick
	}
	col := gatewayCollectionStatus(profileCollection, all, nil, openclaw.NewStatusProfileAt(clock), nil)
	if col.Profile == nil {
		t.Fatal("no profile")
	}
	want := taba.StatusProfilePhases{FetchMS: 1000, GitMS: 3000, ForgeMS: 3000, ServicesMS: 1000, OtherMS: 5000}
	if col.Profile.Phases != want {
		t.Errorf("phases %+v, want %+v", col.Profile.Phases, want)
	}
	if col.Profile.WallMS != 13000 {
		t.Errorf("wall %d ms", col.Profile.WallMS)
	}
	calls := []taba.StatusProfileCalls{{Kind: "pr", Client: "other", Count: 1, Failed: 1, TotalMS: 1000, MaxMS: 1000}}
	if !slices.Equal(col.Profile.ForgeCalls, calls) {
		t.Errorf("forge calls %+v", col.Profile.ForgeCalls)
	}
}
