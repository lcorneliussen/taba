package openclaw

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

type profileClock struct{ t time.Time }

func (c *profileClock) now() time.Time          { return c.t }
func (c *profileClock) advance(d time.Duration) { c.t = c.t.Add(d) }
func newProfileClock() (*profileClock, func() time.Time) {
	c := &profileClock{t: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)}
	return c, c.now
}

// A nested phase pauses the one around it, so the phases are exclusive and
// add up to the wall time.
func TestStatusProfileAttributesNestedPhases(t *testing.T) {
	clock, now := newProfileClock()
	p := NewStatusProfileAt(now)
	endFetch := p.Phase(ProfileFetch)
	clock.advance(1 * time.Second)
	endFetch()
	endGit := p.Phase(ProfileGit)
	clock.advance(2 * time.Second)
	endForge := p.Phase(ProfileForge)
	clock.advance(3 * time.Second)
	endForge()
	endForge() // closing twice changes nothing
	clock.advance(1 * time.Second)
	endGit()
	endServices := p.Phase(ProfileServices)
	clock.advance(4 * time.Second)
	endServices()
	clock.advance(500 * time.Millisecond)

	r := p.Report()
	want := map[ProfilePhase]time.Duration{ProfileFetch: time.Second, ProfileGit: 3 * time.Second, ProfileForge: 3 * time.Second,
		ProfileServices: 4 * time.Second}
	for phase, d := range want {
		if got := r.Phase(phase); got != d {
			t.Errorf("phase %d: %v, want %v", phase, got, d)
		}
	}
	if r.Other() != 500*time.Millisecond || r.Wall != 11500*time.Millisecond {
		t.Errorf("other %v, wall %v", r.Other(), r.Wall)
	}
	var sum time.Duration
	for _, d := range r.Phases {
		sum += d
	}
	if sum != r.Wall {
		t.Errorf("phases add up to %v, wall %v", sum, r.Wall)
	}
	// An open phase counts up to the report.
	p.Phase(ProfileGit)
	clock.advance(time.Second)
	if r := p.Report(); r.Phase(ProfileGit) != 4*time.Second || r.Wall != 12500*time.Millisecond {
		t.Errorf("open phase: git %v, wall %v", r.Phase(ProfileGit), r.Wall)
	}
}

// Forge calls are grouped by kind and client, the most expensive first, and
// only listed names survive: a path keeps its executable's name if that is a
// known client, anything else is other.
func TestStatusProfileGroupsForgeCallsWithAllowlistedLabels(t *testing.T) {
	clock, now := newProfileClock()
	p := NewStatusProfileAt(now)
	call := func(kind, client string, d time.Duration, failed bool) {
		done := p.ForgeCall(kind, client)
		clock.advance(d)
		done(failed)
		done(true) // a second end is not a second call
	}
	call(ProfileCallPR, "gh", 1*time.Second, false)
	call(ProfileCallPR, "/opt/private-tools/bin/gh", 3*time.Second, true)
	call(ProfileCallPR, "/home/someone/secret-client", 2*time.Second, false)
	call("list example-org/secret-repo --head feature/token", ProfileClientREST, 500*time.Millisecond, false)

	got := p.Report().Calls
	want := []ProfileCalls{
		{ProfileCallKey: ProfileCallKey{Kind: "pr", Client: "gh"}, Count: 2, Failed: 1, Total: 4 * time.Second, Max: 3 * time.Second},
		{ProfileCallKey: ProfileCallKey{Kind: "pr", Client: "other"}, Count: 1, Total: 2 * time.Second, Max: 2 * time.Second},
		{ProfileCallKey: ProfileCallKey{Kind: "other", Client: "rest"}, Count: 1, Total: 500 * time.Millisecond, Max: 500 * time.Millisecond},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls\n got %+v\nwant %+v", got, want)
	}
}

func TestStatusProfileNilRecordsNothing(t *testing.T) {
	var p *StatusProfile
	p.Phase(ProfileGit)()
	p.ForgeCall(ProfileCallPR, "gh")(true)
	if r := p.Report(); r.Wall != 0 || r.Calls != nil {
		t.Fatalf("nil profile reported %+v", r)
	}
	if got := CheckoutsStatus([]string{t.TempDir()}, false); len(got.Repos) != 1 {
		t.Fatalf("status without a profile: %+v", got)
	}
}

// Reading checkouts is git time; each pull request read is a forge call in
// the forge phase, failed when the read was refused or gh failed.
func TestProfiledCheckoutsStatusRecordsPullRequestReads(t *testing.T) {
	repo := func(origin string) string {
		dir := t.TempDir()
		for _, args := range [][]string{{"init", "-q", "-b", "main", dir}, {"-C", dir, "remote", "add", "origin", origin},
			{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "start"},
			{"-C", dir, "switch", "-qc", "feature-secret-branch"}} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		return dir
	}

	t.Run("bitbucket", func(t *testing.T) {
		dir := repo("https://bitbucket.org/example-ws/widget.git")
		clock, now := newProfileClock()
		p := NewStatusProfileAt(now)
		old := BitbucketPullRequest
		t.Cleanup(func() { BitbucketPullRequest = old })
		BitbucketPullRequest = func(_, _, _, _ string) (*PullRequest, *ReadRefusal, *ReadFreshness) {
			clock.advance(2 * time.Second)
			return nil, &ReadRefusal{Cause: "timeout", Message: "timed out"}, &ReadFreshness{}
		}
		ProfiledCheckoutsStatus([]string{dir}, true, p)
		r := p.Report()
		want := []ProfileCalls{{ProfileCallKey: ProfileCallKey{Kind: "pr", Client: "other"}, Count: 1, Failed: 1, Total: 2 * time.Second, Max: 2 * time.Second}}
		if !reflect.DeepEqual(r.Calls, want) {
			t.Fatalf("calls %+v", r.Calls)
		}
		// The fake clock only moves inside the read: all of it is forge time.
		if r.Phase(ProfileForge) != 2*time.Second || r.Phase(ProfileGit) != 0 || r.Wall != 2*time.Second {
			t.Errorf("forge %v, git %v, wall %v", r.Phase(ProfileForge), r.Phase(ProfileGit), r.Wall)
		}
	})

	t.Run("github", func(t *testing.T) {
		dir := repo("https://github.com/example-org/widget.git")
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		p := NewStatusProfile()
		ProfiledCheckoutsStatus([]string{dir}, true, p)
		r := p.Report()
		if len(r.Calls) != 1 || r.Calls[0].ProfileCallKey != (ProfileCallKey{Kind: "pr", Client: "gh"}) || r.Calls[0].Count != 1 || r.Calls[0].Failed != 1 {
			t.Fatalf("calls %+v", r.Calls)
		}
		if r.Phase(ProfileGit) <= 0 || r.Phase(ProfileForge) <= 0 {
			t.Errorf("git %v, forge %v: both should have run", r.Phase(ProfileGit), r.Phase(ProfileForge))
		}
	})
}
