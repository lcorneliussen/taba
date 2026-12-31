package taba

import (
	"context"
	"encoding/json"
	"errors"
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
	bitbucket, orgDefault, orgPending      bool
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
			entry["orgId"], entry["orgDefault"] = p.orgID, p.orgDefault
		}
		if p.orgID != "" || p.orgPending {
			status := "valid"
			if p.orgPending {
				status = "deletion_pending"
			}
			entry["mappingCheck"] = map[string]any{"checkedAt": "2026-01-01T00:00:00.000Z", "status": status}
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
	t.Run("site selector", func(t *testing.T) {
		// Selecting the same profile through TWG_SITE is its own context.
		t.Setenv("TWG_SITE", "example-site")
		check("TWG_SITE")
	})
	t.Run("bitbucket user", func(t *testing.T) {
		// Without a token, TWG_BBC_USER changes the user twg sends with the
		// profile's token.
		t.Setenv("TWG_BBC_USER", "synthetic-other-user")
		check("another TWG_BBC_USER")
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
	org, orgDefault := twgWorkProfile, twgOtherProfile
	org.orgID, orgDefault.orgID, orgDefault.orgDefault = "synthetic-org", "synthetic-org", true
	retired := org
	retired.orgPending = true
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
		{name: "site routed to another profile of its organization", reply: twgProfilesReply(org.id, org, orgDefault), env: map[string]string{"TWG_SITE": "example-site"}, reason: twgProfileSiteUnresolved},
		{name: "retired default", reply: twgProfilesReply(retired.id, retired, orgDefault), reason: twgProfileRetired},
		{name: "retired default by name", reply: twgProfilesReply(retired.id, retired, orgDefault), env: map[string]string{"TWG_PROFILE": "default"}, reason: twgProfileRetired},
		{name: "retired named profile", reply: twgProfilesReply(orgDefault.id, retired, orgDefault), env: map[string]string{"TWG_PROFILE": "work"}, reason: twgProfileRetired},
		{name: "outbound auth", reply: twgProfilesReply(twgWorkProfile.id, twgWorkProfile), env: map[string]string{"TWG_OUTBOUND_AUTH": "1"}, reason: twgProfileReplaced},
		{name: "auth disabled", reply: twgProfilesReply(twgWorkProfile.id, twgWorkProfile), env: map[string]string{"TWG_AUTH_DISABLED": "true"}, reason: twgProfileReplaced},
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
	// TWG_SITE is part of the context, so compare under the same TWG_SITE:
	// routed by site must equal the matching profile named explicitly.
	for _, site := range []string{"example-other", "example-other.atlassian.net", "https://example-other.atlassian.net/"} {
		t.Setenv("TWG_SITE", site)
		t.Setenv("TWG_PROFILE", "other")
		named := twgProfileScope(t)
		t.Setenv("TWG_PROFILE", "work")
		wrong := twgProfileScope(t)
		t.Setenv("TWG_PROFILE", "")
		got := twgProfileScope(t)
		if !got.known || got != named || got == wrong {
			t.Fatalf("TWG_SITE=%s did not select the matching profile", site)
		}
	}
}

func TestStatusReadsThroughASiteMatchedOrganizationProfile(t *testing.T) {
	h := newNoBBHost(t)
	org := twgWorkProfile
	org.orgID, org.orgDefault = "synthetic-org", true
	useTWGProfiles(t, twgProfilesReply(org.id, org))
	t.Setenv("TWG_SITE", "example-site")
	if _, err := bitbucketReadPR(statusAuthOperation(context.Background()), "acme/alpha", "7"); err != nil || profileReads(t, h) != 1 {
		t.Fatalf("read = %v after %d twg reads", err, profileReads(t, h))
	}
	bySite := twgProfileScope(t)
	t.Setenv("TWG_PROFILE", "work")
	if named := twgProfileScope(t); !bySite.known || bySite != named {
		t.Fatalf("by site %+v; by name %+v", bySite, named)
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
	org, orgDefault := twgWorkProfile, twgOtherProfile
	org.orgID, orgDefault.orgID, orgDefault.orgDefault = "synthetic-org", "synthetic-org", true
	retired := org
	retired.orgPending = true
	for _, tc := range []struct {
		name, reply, token, profile, site string
		ok                                bool
		want                              string
	}{
		{name: "site-matched organization profile", reply: twgProfilesReply(org.id, org), site: "example-site", ok: true, want: "status reads Bitbucket through the twg profile login"},
		{name: "site routed to another profile of its organization", reply: twgProfilesReply(org.id, org, orgDefault), site: "example-site", want: twgProfileSiteUnresolved},
		{name: "identified profile", reply: twgProfilesReply(twgWorkProfile.id, twgWorkProfile), ok: true, want: "status reads Bitbucket through the twg profile login"},
		{name: "profile without bitbucket", reply: twgProfilesReply(noBitbucket.id, noBitbucket), want: "status will refuse its Bitbucket reads: status cannot identify the twg profile login (" + twgProfileNoBitbucket},
		{name: "default organization profile", reply: twgProfilesReply(org.id, org), ok: true, want: "status reads Bitbucket through the twg profile login"},
		{name: "default organization profile by name", reply: twgProfilesReply(org.id, org), profile: "default", ok: true, want: "status reads Bitbucket through the twg profile login"},
		{name: "retired default", reply: twgProfilesReply(retired.id, retired, orgDefault), want: "status will refuse its Bitbucket reads: status cannot identify the twg profile login (" + twgProfileRetired},
		{name: "retired default by name", reply: twgProfilesReply(retired.id, retired, orgDefault), profile: "default", want: twgProfileRetired},
		{name: "retired named profile", reply: twgProfilesReply(orgDefault.id, retired, orgDefault), profile: "work", want: twgProfileRetired},
		{name: "named profile beside a retired default", reply: twgProfilesReply(retired.id, retired, orgDefault), profile: "other", ok: true, want: "status reads Bitbucket through the twg profile login"},
		{name: "no profile", reply: twgProfilesReply(""), want: twgProfileNoDefault},
		{name: "probe fails", want: twgProfileProbeFailed},
		{name: "environment token", token: "synthetic-twg-token", ok: true, want: "with TWG_BBC_TOKEN from the environment"},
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
			t.Setenv("TWG_PROFILE", tc.profile)
			t.Setenv("TWG_SITE", tc.site)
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

// TestSelectTWGProfile pins which saved profile is selected, or why none is,
// for each way twg selects one locally.
func TestSelectTWGProfile(t *testing.T) {
	// pat, so only the environment guard (not the OAuth tie-break) refuses.
	stg := syntheticTWGProfile{id: "00000000-0000-4000-8000-000000000003", name: "staging", user: "dana@example.com", site: "example-site", env: "stg", auth: "pat", bitbucket: true}
	basic := syntheticTWGProfile{id: "00000000-0000-4000-8000-000000000004", name: "basic", user: "erin@example.com", site: "example-other", auth: "pat", bitbucket: true}
	twin := syntheticTWGProfile{id: "00000000-0000-4000-8000-000000000005", name: "twin", user: "frank@example.com", site: "example-other", bitbucket: true}
	inOrg := func(p syntheticTWGProfile, orgID string) syntheticTWGProfile {
		p.orgID = orgID
		return p
	}
	orgDefault := func(p syntheticTWGProfile) syntheticTWGProfile {
		p.orgDefault = true
		return p
	}
	pending := func(p syntheticTWGProfile) syntheticTWGProfile {
		p.orgPending = true
		return p
	}
	withoutBitbucket := func(p syntheticTWGProfile) syntheticTWGProfile {
		p.bitbucket = false
		return p
	}
	pat := func(p syntheticTWGProfile) syntheticTWGProfile {
		p.auth = "pat"
		return p
	}
	work, org, stgOrg := inOrg(twgWorkProfile, "synthetic-org"), inOrg(twgOtherProfile, "synthetic-org"), inOrg(stg, "synthetic-org")
	twinOrg, foreign := inOrg(twin, "synthetic-org"), inOrg(twgWorkProfile, "synthetic-org-two")
	catalog := func(defaultID string, profiles ...syntheticTWGProfile) twgProfileCatalog {
		t.Helper()
		var c twgProfileCatalog
		if err := json.Unmarshal([]byte(twgProfilesReply(defaultID, profiles...)), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	withSavedSite := catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile)
	withSavedSite.Data.Profiles[1].Sites = []struct {
		Site    string `json:"site"`
		CloudID string `json:"cloudId"`
	}{{Site: "example-saved.atlassian.net", CloudID: "22222222-2222-4222-8222-222222222222"}}
	for _, tc := range []struct {
		name          string
		catalog       twgProfileCatalog
		profile, site string
		want, reason  string
	}{
		{name: "default", catalog: catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile), want: "work"},
		{name: "named", catalog: catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile), profile: "other", want: "other"},
		{name: "named case-insensitively", catalog: catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile), profile: "OTHER", want: "other"},
		{name: "default by name", catalog: catalog(twgOtherProfile.id, twgWorkProfile, twgOtherProfile), profile: "default", site: "example-site", want: "other"},
		{name: "named over site", catalog: catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile), profile: "work", site: "example-other", want: "work"},
		{name: "site prefix", catalog: catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile), site: "example-other", want: "other"},
		{name: "site host", catalog: catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile), site: "EXAMPLE-OTHER.atlassian.net", want: "other"},
		{name: "site url", catalog: catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile), site: "https://example-other.atlassian.net/", want: "other"},
		{name: "site cloud id", catalog: catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile), site: "11111111-1111-4111-8111-000000000002", want: "other"},
		{name: "saved site", catalog: withSavedSite, site: "example-saved", want: "other"},
		{name: "saved site cloud id", catalog: withSavedSite, site: "22222222-2222-4222-8222-222222222222", want: "other"},
		{name: "default among site matches", catalog: catalog(twin.id, twgOtherProfile, twin), site: "example-other", want: "twin"},
		{name: "only oauth among site matches", catalog: catalog(twgWorkProfile.id, twgWorkProfile, basic, twgOtherProfile), site: "example-other", want: "other"},
		{name: "ambiguous site matches", catalog: catalog(twgWorkProfile.id, twgWorkProfile, twgOtherProfile, twin), site: "example-other", reason: twgProfileSiteUnresolved},
		{name: "site in two environments", catalog: catalog(twgWorkProfile.id, twgWorkProfile, stg), site: "example-site", reason: twgProfileSiteUnresolved},
		{name: "site of the only organization profile", catalog: catalog(org.id, org), site: "example-other", want: "other"},
		{name: "site of an organization profile without a saved default", catalog: catalog("", orgDefault(org)), site: "example-other", want: "other"},
		{name: "site of an organization profile beside an unmapped default", catalog: catalog(twgWorkProfile.id, twgWorkProfile, org), site: "example-other", want: "other"},
		{name: "site of an organization profile beside another organization's default", catalog: catalog(foreign.id, orgDefault(foreign), org), site: "example-other", want: "other"},
		{name: "cloud id of an organization profile", catalog: catalog(foreign.id, orgDefault(foreign), org), site: "11111111-1111-4111-8111-000000000002", want: "other"},
		{name: "site of the organization's default", catalog: catalog(work.id, work, orgDefault(org)), site: "example-other", want: "other"},
		{name: "site of the organization's only oauth profile", catalog: catalog(work.id, pat(work), org), site: "example-other", want: "other"},
		{name: "site beside a retired organization default", catalog: catalog(work.id, pending(orgDefault(work)), org), site: "example-other", want: "other"},
		{name: "site beside the organization's default in another environment", catalog: catalog(org.id, orgDefault(stgOrg), org), site: "example-other", want: "other"},
		{name: "site routed to the organization's default", catalog: catalog(org.id, orgDefault(work), org), site: "example-other", reason: twgProfileSiteUnresolved},
		{name: "site routed to the organization's only oauth profile", catalog: catalog(org.id, work, pat(org)), site: "example-other", reason: twgProfileSiteUnresolved},
		{name: "site in an organization without a default", catalog: catalog(org.id, work, org), site: "example-other", reason: twgProfileSiteUnresolved},
		{name: "site of a retired organization profile", catalog: catalog(org.id, pending(orgDefault(org))), site: "example-other", reason: twgProfileSiteUnresolved},
		{name: "site of a retired organization profile with a sibling", catalog: catalog(org.id, work, pending(orgDefault(org))), site: "example-other", reason: twgProfileSiteUnresolved},
		{name: "site of an organization profile and an unmapped default", catalog: catalog(twin.id, orgDefault(org), twin), site: "example-other", reason: twgProfileSiteUnresolved},
		{name: "site of two profiles in one organization", catalog: catalog(org.id, org, orgDefault(twinOrg)), site: "example-other", reason: twgProfileSiteUnresolved},
		{name: "site of two organizations", catalog: catalog(org.id, orgDefault(org), orgDefault(inOrg(twin, "synthetic-org-two"))), site: "example-other", reason: twgProfileSiteUnresolved},
		{name: "unmatched site beside an organization profile", catalog: catalog(org.id, orgDefault(org)), site: "example-unknown", reason: twgProfileSiteUnresolved},
		{name: "default organization profile", catalog: catalog(org.id, work, org), want: "other"},
		{name: "default organization profile by name", catalog: catalog(org.id, work, org), profile: "default", want: "other"},
		{name: "retired default", catalog: catalog(org.id, pending(orgDefault(org))), reason: twgProfileRetired},
		{name: "retired default by name", catalog: catalog(org.id, pending(orgDefault(org))), profile: "default", reason: twgProfileRetired},
		{name: "retired default by name over site", catalog: catalog(org.id, twgWorkProfile, pending(org)), profile: "default", site: "example-site", reason: twgProfileRetired},
		{name: "retired default beside its organization's default", catalog: catalog(org.id, orgDefault(work), pending(org)), reason: twgProfileRetired},
		{name: "retired default beside an unmapped profile", catalog: catalog(org.id, twgWorkProfile, pending(org)), reason: twgProfileRetired},
		{name: "retired default without an organization", catalog: catalog(twgOtherProfile.id, pending(twgOtherProfile)), reason: twgProfileRetired},
		{name: "retired default without a bitbucket login", catalog: catalog(org.id, withoutBitbucket(pending(org))), reason: twgProfileRetired},
		{name: "retired named profile", catalog: catalog(work.id, orgDefault(work), pending(org)), profile: "other", reason: twgProfileRetired},
		{name: "named beside a retired default", catalog: catalog(org.id, work, pending(orgDefault(org))), profile: "work", want: "work"},
		{name: "site beside a retired default", catalog: catalog(org.id, twgWorkProfile, pending(org)), site: "example-site", want: "work"},
		{name: "site of a retired profile without an organization", catalog: catalog(twgWorkProfile.id, twgWorkProfile, pending(twgOtherProfile)), site: "example-other", reason: twgProfileRetired},
		{name: "only organization profile without a saved default", catalog: catalog("", orgDefault(org)), reason: twgProfileNoDefault},
		{name: "named over the organization's default", catalog: catalog(work.id, orgDefault(work), org), profile: "other", site: "example-other", want: "other"},
		{name: "site unmatched", catalog: catalog(twgWorkProfile.id, twgWorkProfile), site: "example-unknown", reason: twgProfileSiteUnresolved},
		{name: "site ari", catalog: catalog(twgWorkProfile.id, twgWorkProfile), site: "ari:cloud:platform::site/11111111-1111-4111-8111-000000000001", reason: twgProfileSiteUnresolved},
		{name: "site with path", catalog: catalog(twgWorkProfile.id, twgWorkProfile), site: "https://example-site.atlassian.net/wiki", reason: twgProfileSiteUnresolved},
		{name: "named missing", catalog: catalog(twgWorkProfile.id, twgWorkProfile), profile: "absent", reason: twgProfileNamedMissing},
		{name: "duplicate names", catalog: catalog(twgWorkProfile.id, twgWorkProfile, syntheticTWGProfile{id: twgOtherProfile.id, name: "WORK", user: "bob@example.com", site: "example-other", bitbucket: true}), reason: twgProfileUnrecognized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := selectTWGProfile(tc.catalog, tc.profile, tc.site)
			if tc.reason != "" {
				if twgProfileReason(err) != tc.reason {
					t.Fatalf("selected %q (%v); want refusal %q", got.Name, err, tc.reason)
				}
				return
			}
			if err != nil || got.Name != tc.want {
				t.Fatalf("selected %q (%v); want %q", got.Name, err, tc.want)
			}
		})
	}
}

// TestTWGProfileFailedProbeRunsOncePerOperation keeps a failing probe, which
// is not remembered across operations, to one run per operation.
func TestTWGProfileFailedProbeRunsOncePerOperation(t *testing.T) {
	h := newNoBBHost(t) // no profiles: the fake twg's profile list fails
	ctx := statusAuthOperation(context.Background())
	for i := 0; i < 3; i++ {
		if _, err := bitbucketReadPR(ctx, "acme/alpha", "7"); err == nil {
			t.Fatal("a failing probe let a read run")
		}
		statusAuthEntry(ctx, "pr", "bitbucket.org", "acme/alpha")
	}
	if n := profileProbes(t, h); n != 1 {
		t.Fatalf("one operation ran a failing probe %d times", n)
	}
	if _, err := bitbucketReadPR(statusAuthOperation(context.Background()), "acme/alpha", "7"); err == nil || profileProbes(t, h) != 2 {
		t.Fatalf("a later operation did not ask again after a failed probe: %v, %d probes", err, profileProbes(t, h))
	}
}

// TestTWGProfileCancelledProbeIsNotARefusal keeps a caller's cancellation a
// cancellation: not a credential refusal, and not remembered for the rest of
// the operation.
func TestTWGProfileCancelledProbeIsNotARefusal(t *testing.T) {
	h := newNoBBHost(t)
	useTWGProfiles(t, twgProfilesReply(twgWorkProfile.id, twgWorkProfile))
	operation := statusAuthOperation(context.Background())
	cancelled, cancel := context.WithCancel(operation)
	cancel()
	_, err := bitbucketReadPR(cancelled, "acme/alpha", "7")
	if !errors.Is(err, context.Canceled) || ClassifyBitbucketRefusal(err, "").Cause == RefusalUnsupported {
		t.Fatalf("cancelled read = %v; want a cancellation, not a refusal", err)
	}
	if got := statusObservationFailure(err); got.Reason == "bitbucket-unsupported-credential" {
		t.Fatalf("a cancellation became a credential refusal: %+v", got)
	}
	if _, err := bitbucketReadPR(operation, "acme/alpha", "7"); err != nil {
		t.Fatalf("the operation kept the cancellation: %v", err)
	}
	if !statusAuthEntry(operation, "pr", "bitbucket.org", "acme/alpha").known || profileProbes(t, h) != 1 {
		t.Fatalf("after a cancellation the operation did not identify the profile once: %d probes", profileProbes(t, h))
	}
}

// TestTWGProfileProbeEndedMidwayIsNotARefusal ends the caller's context while
// the probe runs: a deadline or cancellation, not a refusal, and the same
// operation asks again afterwards.
func TestTWGProfileProbeEndedMidwayIsNotARefusal(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{name: "deadline", want: context.DeadlineExceeded},
		{name: "cancel", want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newNoBBHost(t)
			useTWGProfiles(t, twgProfilesReply(twgWorkProfile.id, twgWorkProfile))
			t.Setenv("FAKE_TWG_PROFILE_DELAY", "4") // within the 5s probe limit
			operation := statusAuthOperation(context.Background())
			var ended context.Context
			var cancel context.CancelFunc
			if tc.want == context.DeadlineExceeded {
				ended, cancel = context.WithTimeout(operation, 1500*time.Millisecond)
			} else {
				// Cancel once the probe is running, not after a fixed delay.
				ended, cancel = context.WithCancel(operation)
				go func() {
					for profileProbes(t, h) == 0 && ended.Err() == nil {
						time.Sleep(10 * time.Millisecond)
					}
					cancel()
				}()
			}
			defer cancel()
			_, err := bitbucketReadPR(ended, "acme/alpha", "7")
			if !errors.Is(err, tc.want) || ClassifyBitbucketRefusal(err, "").Cause == RefusalUnsupported {
				t.Fatalf("read ended midway = %v; want %v, not a refusal", err, tc.want)
			}
			if profileProbes(t, h) != 1 {
				t.Fatalf("the context did not end while the probe ran: %d probes", profileProbes(t, h))
			}
			t.Setenv("FAKE_TWG_PROFILE_DELAY", "")
			if _, err := bitbucketReadPR(operation, "acme/alpha", "7"); err != nil {
				t.Fatalf("the operation kept the ended probe: %v", err)
			}
			if profileProbes(t, h) != 2 {
				t.Fatalf("the operation did not ask again: %d probes", profileProbes(t, h))
			}
		})
	}
}
