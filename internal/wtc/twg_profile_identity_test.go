package wtc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Synthetic twg profile logins (#610). Every name, account and site here is
// invented; none is a real login.

type syntheticTWGProfile struct {
	id, name, user, site, env, auth, orgID string
	bitbucket                              bool
}

var (
	twgWorkProfile  = syntheticTWGProfile{id: "00000000-0000-4000-8000-000000000001", name: "work", user: "alice@example.com", site: "example-site", bitbucket: true}
	twgOtherProfile = syntheticTWGProfile{id: "00000000-0000-4000-8000-000000000002", name: "other", user: "bob@example.com", site: "example-other", bitbucket: true}
)

func resetTWGProfileCache(t *testing.T) {
	t.Helper()
	reset := func() {
		twgProfileCache.Lock()
		twgProfileCache.entries = map[string]twgProfileCacheEntry{}
		twgProfileCache.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

// twgProfilesReply is a `twg auth profile list --output json` reply.
func twgProfilesReply(defaultID string, profiles ...syntheticTWGProfile) string {
	entries := []map[string]any{}
	for _, p := range profiles {
		env, auth := p.env, p.auth
		if env == "" {
			env = "prod"
		}
		if auth == "" {
			auth = "oauth"
		}
		entry := map[string]any{"id": p.id, "name": p.name, "defaultName": p.name, "user": p.user, "site": p.site, "domain": p.site + ".atlassian.net",
			"cloudId": "11111111-1111-4111-8111-" + p.id[len(p.id)-12:], "userId": "synthetic-user-" + p.name, "environment": env,
			"createdAt": "2026-01-01T00:00:00.000Z", "revision": 1, "bitbucket": p.bitbucket, "authMethod": auth}
		if p.orgID != "" {
			entry["orgId"] = p.orgID
		}
		entries = append(entries, entry)
	}
	defaults := map[string]string{}
	if defaultID != "" {
		defaults["prod"] = defaultID
	}
	raw, _ := json.Marshal(map[string]any{"apiVersion": "v2", "command": "auth.profile.list",
		"data": map[string]any{"version": 1, "revision": 0, "activeEnvironment": "prod", "defaults": defaults, "profiles": entries, "storage": "file"},
		"meta": map[string]any{"resourceClass": "entity", "resourceType": "auth-profile", "sourceMode": "native"}})
	return string(raw)
}

// useTWGProfiles makes the fake twg answer reply to `auth profile list`, as
// if its profiles had just changed.
func useTWGProfiles(t *testing.T, reply string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_TWG_PROFILES", path)
	resetTWGProfileCache(t)
}

func profileProbes(t *testing.T, h noBBHost) int {
	t.Helper()
	raw, _ := os.ReadFile(h.log)
	return strings.Count(string(raw), "profile-list:")
}

func profileReads(t *testing.T, h noBBHost) int {
	t.Helper()
	raw, _ := os.ReadFile(h.log)
	return strings.Count(string(raw), "pull-requests get")
}

func twgProfileScope(t *testing.T) statusAuthContext {
	t.Helper()
	return statusAuthEntry(statusAuthOperation(context.Background()), "pr", "bitbucket.org", "acme/alpha")
}

// TestStatusReadsThroughAnIdentifiedTWGProfile is the #610 repro: a default
// twg OAuth profile with a Bitbucket login and no TWG_BBC_* environment.
// Status reads through it, and another operation (a later refresh, another
// pane) shares what it observed.
func TestStatusReadsThroughAnIdentifiedTWGProfile(t *testing.T) {
	h := newNoBBHost(t)
	useTWGProfiles(t, twgProfilesReply(twgWorkProfile.id, twgWorkProfile))
	ctx := statusAuthOperation(context.Background())
	raw, err := statusFetchPRContext(ctx, PRRecord{Repo: "alpha", Number: "7"}, "acme/alpha", "bitbucket.org")
	if err != nil {
		t.Fatalf("status read through an identified twg profile: %v", err)
	}
	if !strings.Contains(string(raw), "Synthetic") || profileReads(t, h) != 1 {
		t.Fatalf("status did not read the PR through twg: %s", raw)
	}
	entry := statusAuthEntry(ctx, "pr", "bitbucket.org", "acme/alpha")
	if !entry.known || !strings.Contains(entry.scope, ":twg-profile:") {
		t.Fatalf("profile reads are not keyed by the profile identity: %+v", entry)
	}
	if other := twgProfileScope(t); other != entry {
		t.Fatalf("another operation with the same profile is another context: %+v vs %+v", other, entry)
	}

	key := "610-" + time.Now().Format(time.RFC3339Nano)
	if !statusWriteForgeEntryObservedContext(statusAuthOperation(context.Background()), "pr", "bitbucket.org", "acme/alpha", key, []byte(`{"id":7}`), time.Now()) {
		t.Fatal("an identified profile's observation was not written to the shared cache")
	}
	if data, _, ok := statusReadForgeEntryObservedContext(statusAuthOperation(context.Background()), "pr", "bitbucket.org", "acme/alpha", key, time.Hour); !ok || string(data) != `{"id":7}` {
		t.Fatalf("another pane did not share the observation: %q %v", data, ok)
	}
	raw, _ = os.ReadFile(h.log)
	if strings.Contains(string(raw), "alice@example.com") {
		t.Fatal("the account reached a read's argv")
	}
}

// TestTWGProfileContextsIsolateIdentities keeps observations apart when the
// configuration directory, the profile, its account or its site differ.
func TestTWGProfileContextsIsolateIdentities(t *testing.T) {
	newNoBBHost(t)
	both := twgProfilesReply(twgWorkProfile.id, twgWorkProfile, twgOtherProfile)
	useTWGProfiles(t, both)
	base := twgProfileScope(t)
	if !base.known {
		t.Fatalf("base profile not identified: %+v", base)
	}
	if again := twgProfileScope(t); again != base {
		t.Fatal("the same identity must give the same context")
	}
	seen := map[string]string{base.scope: "base"}
	check := func(name string) {
		t.Helper()
		got := twgProfileScope(t)
		if !got.known {
			t.Fatalf("%s: not identified: %+v", name, got)
		}
		if prev, dup := seen[got.scope]; dup {
			t.Fatalf("%s shares a context with %s", name, prev)
		}
		seen[got.scope] = name
	}

	t.Run("config dir", func(t *testing.T) {
		t.Setenv("TWG_CONFIG_DIR", t.TempDir())
		check("another TWG_CONFIG_DIR")
	})
	t.Run("profile", func(t *testing.T) {
		t.Setenv("TWG_PROFILE", "other")
		check("another profile")
	})
	t.Run("account", func(t *testing.T) {
		account := twgWorkProfile
		account.user = "carol@example.com"
		useTWGProfiles(t, twgProfilesReply(account.id, account))
		check("another account")
	})
	t.Run("site", func(t *testing.T) {
		site := twgWorkProfile
		site.site = "example-third"
		useTWGProfiles(t, twgProfilesReply(site.id, site))
		check("another site")
	})
	t.Run("default switched", func(t *testing.T) {
		useTWGProfiles(t, twgProfilesReply(twgOtherProfile.id, twgWorkProfile, twgOtherProfile))
		got := twgProfileScope(t)
		t.Setenv("TWG_PROFILE", "other")
		resetTWGProfileCache(t)
		if named := twgProfileScope(t); named != got {
			t.Fatal("the default profile and the same profile by name must share a context")
		}
	})
}

// TestStatusRefusesATWGProfileItCannotIdentify keeps the refusal, with a
// value-free reason, whenever the profile cannot be established.
func TestStatusRefusesATWGProfileItCannotIdentify(t *testing.T) {
	noBitbucket := twgWorkProfile
	noBitbucket.bitbucket = false
	org := twgWorkProfile
	org.orgID = "synthetic-org"
	for _, tc := range []struct {
		name, reply, reason string
		env                 map[string]string
	}{
		{name: "probe fails", reason: twgProfileProbeFailed},
		{name: "unrecognized reply", reply: `{"ok":true}`, reason: twgProfileUnrecognized},
		{name: "not json", reply: `work yes prod alice@example.com`, reason: twgProfileUnrecognized},
		{name: "another command", reply: strings.Replace(twgProfilesReply(twgWorkProfile.id, twgWorkProfile), "auth.profile.list", "auth.profile.other", 1), reason: twgProfileUnrecognized},
		{name: "no bitbucket field", reply: strings.Replace(twgProfilesReply(twgWorkProfile.id, twgWorkProfile), `"bitbucket":true,`, "", 1), reason: twgProfileUnrecognized},
		{name: "no profiles", reply: twgProfilesReply(""), reason: twgProfileNoDefault},
		{name: "no default", reply: twgProfilesReply("", twgWorkProfile), reason: twgProfileNoDefault},
		{name: "no bitbucket login", reply: twgProfilesReply(noBitbucket.id, noBitbucket), reason: twgProfileNoBitbucket},
		{name: "named profile missing", reply: twgProfilesReply(twgWorkProfile.id, twgWorkProfile), env: map[string]string{"TWG_PROFILE": "absent"}, reason: twgProfileNamedMissing},
		{name: "site unmatched", reply: twgProfilesReply(twgWorkProfile.id, twgWorkProfile), env: map[string]string{"TWG_SITE": "example-unknown"}, reason: twgProfileSiteUnresolved},
		{name: "site with organization", reply: twgProfilesReply(org.id, org), env: map[string]string{"TWG_SITE": "example-site"}, reason: twgProfileSiteUnresolved},
		{name: "outbound auth", reply: twgProfilesReply(twgWorkProfile.id, twgWorkProfile), env: map[string]string{"TWG_OUTBOUND_AUTH": "1"}, reason: twgProfileReplaced},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newNoBBHost(t)
			if tc.reply != "" {
				useTWGProfiles(t, tc.reply)
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			ctx := statusAuthOperation(context.Background())
			_, err := bitbucketReadPR(ctx, "acme/alpha", "7")
			refusal := ClassifyBitbucketRefusal(err, "")
			if err == nil || refusal.Cause != RefusalUnsupported || !strings.Contains(refusal.Message, tc.reason) || !strings.Contains(refusal.Message, "TWG_BBC_TOKEN") {
				t.Fatalf("read = %v (%+v); want an unsupported-credential refusal naming %q", err, refusal, tc.reason)
			}
			if got := statusObservationFailure(err); got.Reason != "bitbucket-unsupported-credential" {
				t.Fatalf("row reason = %+v", got)
			}
			if strings.Contains(err.Error(), "example") || strings.Contains(refusal.Message, "example") {
				t.Fatalf("the refusal echoes a profile value: %v", err)
			}
			if profileReads(t, h) != 0 {
				t.Fatal("status read through a profile it could not identify")
			}
			if entry := statusAuthEntry(ctx, "pr", "bitbucket.org", "acme/alpha"); entry.known {
				t.Fatalf("an unidentified profile got a shared context: %+v", entry)
			}
		})
	}
}

// TestTWGProfileSiteRouting follows twg's local selection by TWG_SITE when
// no profile is named, and TWG_PROFILE over TWG_SITE.
func TestTWGProfileSiteRouting(t *testing.T) {
	newNoBBHost(t)
	useTWGProfiles(t, twgProfilesReply(twgWorkProfile.id, twgWorkProfile, twgOtherProfile))
	t.Setenv("TWG_PROFILE", "other")
	other := twgProfileScope(t)
	t.Setenv("TWG_PROFILE", "work")
	work := twgProfileScope(t)
	if !other.known || !work.known || other == work {
		t.Fatalf("named profiles: %+v %+v", other, work)
	}
	t.Setenv("TWG_PROFILE", "")
	for _, site := range []string{"example-other", "example-other.atlassian.net", "https://example-other.atlassian.net/"} {
		t.Setenv("TWG_SITE", site)
		got := twgProfileScope(t)
		if !got.known || got == work {
			t.Fatalf("TWG_SITE=%s did not select the matching profile: %+v", site, got)
		}
	}
	t.Setenv("TWG_PROFILE", "work")
	if got := twgProfileScope(t); !got.known || got == other {
		t.Fatal("TWG_PROFILE must win over TWG_SITE")
	}
}

// TestTWGProfileEnvironmentTokenTakesPrecedence keeps TWG_BBC_USER and
// TWG_BBC_TOKEN first: no profile probe, the token's own context.
func TestTWGProfileEnvironmentTokenTakesPrecedence(t *testing.T) {
	h := newNoBBHost(t)
	useTWGProfiles(t, twgProfilesReply(twgWorkProfile.id, twgWorkProfile))
	t.Setenv("TWG_BBC_USER", "synthetic-user")
	t.Setenv("TWG_BBC_TOKEN", "synthetic-twg-token")
	ctx := statusAuthOperation(context.Background())
	if _, err := bitbucketReadPR(ctx, "acme/alpha", "7"); err != nil {
		t.Fatal(err)
	}
	if entry := statusAuthEntry(ctx, "pr", "bitbucket.org", "acme/alpha"); !entry.known || !strings.Contains(entry.scope, ":twg-env:") {
		t.Fatalf("environment token context = %+v", entry)
	}
	if n := profileProbes(t, h); n != 0 {
		t.Fatalf("an environment token still probed the profile %d times", n)
	}
}

// TestTWGProfileProbeIsBounded asks twg once per operation, and not again
// in later operations while nothing it depends on changed.
func TestTWGProfileProbeIsBounded(t *testing.T) {
	h := newNoBBHost(t)
	configDir := t.TempDir()
	t.Setenv("TWG_CONFIG_DIR", configDir)
	useTWGProfiles(t, twgProfilesReply(twgWorkProfile.id, twgWorkProfile))
	ctx := statusAuthOperation(context.Background())
	for i := 0; i < 3; i++ {
		if _, err := bitbucketReadPR(ctx, "acme/alpha", "7"); err != nil {
			t.Fatal(err)
		}
		statusAuthEntry(ctx, "pr", "bitbucket.org", "acme/alpha")
	}
	if n := profileProbes(t, h); n != 1 {
		t.Fatalf("one operation probed the profile %d times", n)
	}
	for i := 0; i < 3; i++ {
		twgProfileScope(t)
	}
	if n := profileProbes(t, h); n != 1 {
		t.Fatalf("unchanged later operations probed again: %d probes", n)
	}
	// A profile file twg rewrote is asked again.
	if err := os.WriteFile(filepath.Join(configDir, "auth-profiles.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	twgProfileScope(t)
	if n := profileProbes(t, h); n != 2 {
		t.Fatalf("a changed profile file was not asked again: %d probes", n)
	}
	// So is another selection.
	t.Setenv("TWG_PROFILE", "work")
	twgProfileScope(t)
	if n := profileProbes(t, h); n != 3 {
		t.Fatalf("another TWG_PROFILE was not asked again: %d probes", n)
	}
	// And an answer older than the TTL.
	old := twgProfileCacheTTL
	twgProfileCacheTTL = 0
	t.Cleanup(func() { twgProfileCacheTTL = old })
	twgProfileScope(t)
	if n := profileProbes(t, h); n != 4 {
		t.Fatalf("an expired answer was reused: %d probes", n)
	}
}

// TestTWGProfileProbeTimesOut bounds a probe that hangs.
func TestTWGProfileProbeTimesOut(t *testing.T) {
	h := newNoBBHost(t)
	fixtureFile(t, filepath.Join(h.bin, "twg"), "#!/bin/sh\n[ \"$1\" = --version ] && { echo 1.4.4; exit 0; }\nexec sleep 5\n", 0o755)
	old := twgProfileProbeTimeoutAfter
	twgProfileProbeTimeoutAfter = 100 * time.Millisecond
	t.Cleanup(func() { twgProfileProbeTimeoutAfter = old })
	start := time.Now()
	_, err := bitbucketReadPR(statusAuthOperation(context.Background()), "acme/alpha", "7")
	if !strings.Contains(err.Error(), twgProfileProbeTimeout) || time.Since(start) > 3*time.Second {
		t.Fatalf("hung probe = %v after %s", err, time.Since(start))
	}
}

// TestBitbucketClientReportFlagsAProfileStatusRefuses aligns doctor with
// status: an identifiable profile is ok, one status would refuse is flagged.
func TestBitbucketClientReportFlagsAProfileStatusRefuses(t *testing.T) {
	for _, name := range []string{"TWG_BBC_TOKEN", "TWG_BBC_USER", "TWG_CONFIG_DIR", "TWG_PROFILE", "TWG_SITE", "TWG_OUTBOUND_AUTH", "TWG_AUTH_DISABLED", "TABA_BITBUCKET_READ_CREDENTIAL", "WTC_BITBUCKET_READ_CREDENTIAL"} {
		t.Setenv(name, "")
	}
	noBitbucket := twgWorkProfile
	noBitbucket.bitbucket = false
	for _, tc := range []struct {
		name, reply, token string
		ok                 bool
		want               string
	}{
		{name: "identified profile", reply: twgProfilesReply(twgWorkProfile.id, twgWorkProfile), ok: true, want: "status reads Bitbucket through the twg profile login"},
		{name: "profile without bitbucket", reply: twgProfilesReply(noBitbucket.id, noBitbucket), want: "status will refuse its Bitbucket reads: status cannot identify the twg profile login (" + twgProfileNoBitbucket},
		{name: "no profile", reply: twgProfilesReply(""), want: twgProfileNoDefault},
		{name: "probe fails", want: twgProfileProbeFailed},
		{name: "environment token", token: "synthetic-twg-token", ok: true, want: "with TWG_BBC_USER and TWG_BBC_TOKEN from the environment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearBitbucketClientEnv(t)
			calls := fakeTWG(t, "1.4.8", nil)
			t.Setenv("FAKE_TWG_PROFILES", "")
			if tc.reply != "" {
				path := filepath.Join(t.TempDir(), "profiles.json")
				fixtureFile(t, path, tc.reply, 0o600)
				t.Setenv("FAKE_TWG_PROFILES", path)
			}
			t.Setenv("TWG_BBC_TOKEN", tc.token)
			ok, detail := BitbucketClientReport(t.TempDir())
			if ok != tc.ok || !strings.Contains(detail, tc.want) {
				t.Fatalf("report = %v %q; want %v containing %q", ok, detail, tc.ok, tc.want)
			}
			if !ok && !strings.HasPrefix(detail, "advisory: ") {
				t.Fatalf("failing report is not marked advisory: %q", detail)
			}
			if strings.Contains(detail, "example") || strings.Contains(detail, "work") || strings.Contains(detail, "synthetic") {
				t.Fatalf("report echoes a profile value: %q", detail)
			}
			lines := readCalls(t, calls)
			if tc.token != "" && len(lines) != 1 {
				t.Fatalf("an environment token still probed the profile: %q", lines)
			}
		})
	}
}
