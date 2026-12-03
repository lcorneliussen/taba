package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

// TestStatusReadsBitbucketThroughATWGProfile runs status in a synthetic
// collection whose only Bitbucket login is the default twg OAuth profile,
// with no TWG_BBC_* environment (#610). Status reads the PR through twg and
// later refreshes share what it recorded; a profile twg reports without a
// Bitbucket login is still refused (bitbucket-unsupported-credential). Every account and site is synthetic.
func TestStatusReadsBitbucketThroughATWGProfile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	xdg := filepath.Join(t.TempDir(), "config")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	for _, name := range []string{"WTC_CONFIG_ROOT", "TABA_CONFIG_ROOT", "TABA_BITBUCKET_TRANSPORT", "WTC_BITBUCKET_TRANSPORT", "TABA_BITBUCKET_READ_CREDENTIAL", "WTC_BITBUCKET_READ_CREDENTIAL",
		"TWG_BBC_TOKEN", "TWG_BBC_USER", "TWG_CONFIG_DIR", "TWG_PROFILE", "TWG_SITE", "TWG_OUTBOUND_AUTH", "TWG_AUTH_DISABLED",
		"BB_API_USER", "BB_API_PASS", "BB_USERNAME", "BB_API_TOKEN", "ATLASSIAN_ACCOUNT_EMAIL", "ATLASSIAN_API_TOKEN"} {
		t.Setenv(name, "")
	}
	t.Setenv("WTC_FORGE_MIN_INTERVAL", "0")
	root := t.TempDir()
	config := filepath.Join(root, taba.AdHocConfigDir)
	if err := os.MkdirAll(config, 0700); err != nil {
		t.Fatal(err)
	}
	repos := "repos:\n  - name: gadget\n    remote: https://bitbucket.org/example/gadget.git\n    default_ref: origin/main\n"
	if err := os.WriteFile(filepath.Join(config, "repos.yml"), []byte(repos), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := taba.OpenCollection(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.PRFile(), []byte("gadget 4 - https://bitbucket.org/example/gadget/pull-requests/4 synthetic\ngadget 5 - https://bitbucket.org/example/gadget/pull-requests/5 synthetic\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "twg.log")
	// Where twg keeps its profiles, so a change is visible as it would be.
	profiles := filepath.Join(xdg, "twg", "auth-profiles.json")
	if err := os.MkdirAll(filepath.Dir(profiles), 0700); err != nil {
		t.Fatal(err)
	}
	profileList := func(bitbucket string) string {
		return `{"apiVersion":"v2","command":"auth.profile.list","data":{"version":1,"revision":0,"activeEnvironment":"prod","defaults":{"prod":"00000000-0000-4000-8000-000000000001"},` +
			`"profiles":[{"id":"00000000-0000-4000-8000-000000000001","name":"work","defaultName":"work","user":"alice@example.com","site":"example-site","domain":"example-site.atlassian.net",` +
			`"environment":"prod","createdAt":"2026-01-01T00:00:00.000Z","revision":1,"bitbucket":` + bitbucket + `,"authMethod":"oauth"}],"storage":"file"}}`
	}
	if err := os.WriteFile(profiles, []byte(profileList("true")), 0600); err != nil {
		t.Fatal(err)
	}
	twg := `#!/bin/sh
if [ "$1" = "--version" ]; then echo 1.4.8; exit 0; fi
if [ "$1 $2 $3" = "auth profile list" ]; then cat "` + profiles + `"; exit 0; fi
echo "$*" >> "` + log + `"
case "$*" in
*"pull-requests get 4 "*) printf '%s' '{"items":[{"input":"4","ok":true,"data":{"id":4,"state":"DECLINED","title":"synthetic","updated_on":"2020-06-01T00:00:00.000000+00:00","destination":{"branch":{"name":"main"},"repository":{"full_name":"example/gadget"}},"source":{"commit":{"hash":"aaaaaaaaaaaa"}}}}]}';;
*"pull-requests get 5 "*) printf '%s' '{"items":[{"input":"5","ok":true,"data":{"id":5,"state":"OPEN","title":"synthetic","updated_on":"2020-06-01T00:00:00.000000+00:00","destination":{"branch":{"name":"main"},"repository":{"full_name":"example/gadget"}},"source":{"commit":{"hash":"bbbbbbbbbbbb"}}}}]}';;
*"pull-requests activity 4 "*) printf '%s' '{"items":[{"input":"4","ok":true,"data":[{"update":{"state":"OPEN","date":"2020-01-01T00:00:00Z"}},{"update":{"state":"DECLINED","date":"2020-01-15T00:00:00Z"}}]}]}';;
*"pull-requests query"*) echo '{"values":[]}';;
*) echo '{"ok":false,"error":{"code":"UNKNOWN_COMMAND"}}'; exit 2;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "twg"), []byte(twg), 0700); err != nil {
		t.Fatal(err)
	}
	if git, err := exec.LookPath("git"); err == nil {
		if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
			t.Fatal(err)
		}
	}
	// /bin and /usr/bin stay for sh and coreutils; neither holds bb.
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	reads := func(kind string) int {
		raw, _ := os.ReadFile(log)
		return strings.Count(string(raw), "pull-requests "+kind+" 4 ")
	}
	openReads := func() int {
		raw, _ := os.ReadFile(log)
		return strings.Count(string(raw), "pull-requests get 5 ")
	}
	row := func(number string) taba.StatusPRRow {
		t.Helper()
		snapshot, err := c.StatusForegroundSnapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range snapshot.PRs {
			if row.Repo == "gadget" && row.Number == number {
				return row
			}
		}
		t.Fatalf("no gadget row: %+v", snapshot.PRs)
		return taba.StatusPRRow{}
	}

	// A decline is dated from its activity, which only a known identity
	// records and shares: read once, then reused by later refreshes.
	for refresh := 1; refresh <= 2; refresh++ {
		got := row("4")
		if got.State != "DECLINED" || got.ObservationReason != "" || got.ClosedAt == nil || *got.ClosedAt != "2020-01-15T00:00:00Z" {
			t.Fatalf("refresh %d: status did not read through the twg profile login: %+v", refresh, got)
		}
		if reads("get") < refresh || reads("activity") != 1 {
			t.Fatalf("refresh %d: %d PR reads, %d activity reads; want the decline's activity read once", refresh, reads("get"), reads("activity"))
		}
	}

	// The same profile without a Bitbucket login: status refuses it.
	if err := os.WriteFile(profiles, []byte(profileList("false")), 0600); err != nil {
		t.Fatal(err)
	}
	before := openReads()
	if refused := row("5"); refused.ObservationReason != "bitbucket-unsupported-credential" || openReads() != before || before == 0 {
		t.Fatalf("a profile without a Bitbucket login was not refused: %+v (%d reads before)", refused, before)
	}
}
