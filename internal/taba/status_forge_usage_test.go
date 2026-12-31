package taba

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type usage786Configuration struct {
	name string
	env  map[string]string
}

func usage786Fixture(t *testing.T) (github, bitbucket [2]usage786Configuration, clock *time.Time) {
	t.Helper()
	auth441Fixture(t)
	t.Setenv("TABA_STATUS_FORGE_STRATEGY", StatusForgeStrategyBatch)
	for i, name := range []string{"first", "second"} {
		dir := t.TempDir()
		fixtureFile(t, filepath.Join(dir, "hosts.yml"), "github.com:\n  user: synthetic-user\n", 0600)
		github[i] = usage786Configuration{name, map[string]string{"GH_CONFIG_DIR": dir}}
		bitbucket[i] = usage786Configuration{name, map[string]string{"BB_USERNAME": "synthetic-user", "BB_API_TOKEN": "synthetic-secret-" + name}}
	}
	now := time.Date(2026, 12, 1, 12, 0, 30, 0, time.UTC)
	statusForgeNow = func() time.Time { return now }
	t.Cleanup(func() { statusForgeNow = time.Now })
	return github, bitbucket, &now
}

func (c usage786Configuration) use(t *testing.T) {
	t.Helper()
	for name, value := range c.env {
		t.Setenv(name, value)
	}
}

func usage786Take(t *testing.T, forge string, want error) {
	t.Helper()
	if err := statusTakeForgeTokenAs(context.Background(), forge, statusTokenRoutine); !errors.Is(err, want) {
		t.Fatalf("%s admission: %v, want %v", forge, err, want)
	}
}

func usage786Summary(t *testing.T, forge string) StatusForgeUsageSummary {
	t.Helper()
	for _, summary := range StatusForgeUsages() {
		if summary.Forge == forge {
			return summary
		}
	}
	t.Fatalf("no usage summary for %s", forge)
	return StatusForgeUsageSummary{}
}

func usage786Want(t *testing.T, when, forge string, admitted, refused, limited int, cooling, warns bool) {
	t.Helper()
	got := usage786Summary(t, forge)
	if got.Admitted != admitted || got.Refused != refused || got.RateLimited != limited || got.CoolingUntil.IsZero() == cooling {
		t.Errorf("%s: %s counts %d/%d/%d cooling until %v, want %d/%d/%d cooling %v", when, forge,
			got.Admitted, got.Refused, got.RateLimited, got.CoolingUntil, admitted, refused, limited, cooling)
	}
	if line, warn := StatusForgeUsageLine([]StatusForgeUsageSummary{got}, statusForgeNow()); warn != warns {
		t.Errorf("%s: warning %v, want %v: %s", when, warn, warns, line)
	}
}

func TestStatusForgeUsageCountsAcrossConfigurations(t *testing.T) {
	for _, forge := range []string{"github.com", "bitbucket.org"} {
		t.Run(forge, func(t *testing.T) {
			configurations, other, now := usage786Fixture(t)
			otherForge := "bitbucket.org"
			if forge == otherForge {
				configurations, other, otherForge = other, configurations, "github.com"
			}
			first, second := configurations[0], configurations[1]
			other[0].use(t)

			first.use(t)
			firstScope := statusResolveAuthContext(forge)
			for range 3 {
				usage786Take(t, forge, nil)
			}
			statusForgeCool(forge, time.Minute)
			usage786Take(t, forge, errForgeCooling)
			usage786Want(t, "first during cooldown", forge, 3, 1, 1, true, true)

			second.use(t)
			if scope := statusResolveAuthContext(forge); !scope.known || !firstScope.known || scope == firstScope {
				t.Fatal("the two configurations are not distinct known credential contexts")
			}
			usage786Want(t, "second during cooldown", forge, 3, 1, 1, true, true)
			usage786Take(t, forge, errForgeCooling)
			usage786Want(t, "second refused during cooldown", forge, 3, 2, 1, true, true)

			*now = now.Add(2 * time.Minute)
			usage786Want(t, "second after cooldown", forge, 3, 2, 1, false, true)
			usage786Take(t, forge, nil)
			usage786Want(t, "second read after cooldown", forge, 4, 2, 1, false, true)
			first.use(t)
			usage786Want(t, "first after cooldown", forge, 4, 2, 1, false, true)
			usage786Want(t, "separate forge", otherForge, 0, 0, 0, false, false)

			start := now.Add(-2 * time.Minute).Truncate(time.Minute)
			for _, configuration := range configurations {
				configuration.use(t)
				*now = start.Add(time.Hour + 59*time.Second)
				usage786Want(t, configuration.name+" in the last counted minute", forge, 4, 2, 1, false, true)
				*now = start.Add(time.Hour + time.Minute)
				usage786Want(t, configuration.name+" after the first minute expired", forge, 1, 0, 0, false, false)
				*now = start.Add(time.Hour + 3*time.Minute)
				usage786Want(t, configuration.name+" after the hour rolled over", forge, 0, 0, 0, false, false)
			}
			usage786Take(t, forge, nil)
			first.use(t)
			usage786Want(t, "first in the next hour", forge, 1, 0, 0, false, false)
		})
	}
}

func TestStatusForgeUsageSharesOnlyCountsAcrossConfigurations(t *testing.T) {
	github, bitbucket, _ := usage786Fixture(t)
	number := func(value int) *int { return &value }
	for i := range 2 {
		github[i].use(t)
		bitbucket[i].use(t)
		usage786Take(t, "github.com", nil)
		usage786Take(t, "bitbucket.org", nil)
		for _, forge := range []string{"github.com", "bitbucket.org"} {
			if got := usage786Summary(t, forge); got.Remaining != nil || got.Limit != nil || got.RequestCount != nil || got.QuotaAge != 0 {
				t.Fatalf("%s configuration sees a quota it never read on %s: %+v", github[i].name, forge, got)
			}
		}
		statusForgeUsageQuota("github.com", number(4100+i), number(5000+i), nil)
		statusForgeUsageQuota("bitbucket.org", nil, number(1000+i), number(70+i))
	}
	for i := range 2 {
		github[i].use(t)
		bitbucket[i].use(t)
		if got := usage786Summary(t, "github.com"); got.Admitted != 2 || got.Remaining == nil || *got.Remaining != 4100+i || *got.Limit != 5000+i {
			t.Errorf("%s GitHub quota: %+v", github[i].name, got)
		}
		if got := usage786Summary(t, "bitbucket.org"); got.Admitted != 2 || got.Limit == nil || *got.Limit != 1000+i || *got.RequestCount != 70+i {
			t.Errorf("%s Bitbucket quota: %+v", bitbucket[i].name, got)
		}
	}

	for _, forge := range []string{"github.com", "bitbucket.org"} {
		raw, err := os.ReadFile(statusForgeUsageCountsPath(forge))
		if err != nil {
			t.Fatal(err)
		}
		if want := `{"minutes":{"2026-12-01T12:00:00Z":{"admitted":2}}}`; string(raw) != want {
			t.Errorf("%s shared record %s, want only %s", forge, raw, want)
		}
	}
	entries, err := os.ReadDir(statusForgeCacheDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == ".auth-context-key-v1" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(statusForgeCacheDir(), entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"synthetic", github[0].env["GH_CONFIG_DIR"], github[1].env["GH_CONFIG_DIR"]} {
			if strings.Contains(entry.Name()+string(raw), private) {
				t.Errorf("%s names a configuration or credential", entry.Name())
			}
		}
	}
}

func TestStatusForgeUsageKeepsCountsOfOlderReleases(t *testing.T) {
	github, _, _ := usage786Fixture(t)
	github[0].use(t)
	path := statusForgeUsageQuotaPath("github.com")
	if !statusSecureCacheDir(statusForgeCacheDir()) {
		t.Fatal("cache directory")
	}
	fixtureFile(t, path, `{"minutes":{"2026-12-01T12:00:00Z":{"admitted":5,"refused":2}},"remaining":9,"limit":10,"quota_at":1}`, 0600)
	usage786Take(t, "github.com", nil)
	remaining, limit := 8, 10
	statusForgeUsageQuota("github.com", &remaining, &limit, nil)
	var kept statusForgeUsage
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &kept); err != nil {
		t.Fatal(err)
	}
	if minute := kept.Minutes["2026-12-01T12:00:00Z"]; minute.Admitted != 5 || minute.Refused != 2 || *kept.Remaining != 8 {
		t.Fatalf("record shared with an older release: %s", raw)
	}
	usage786Want(t, "beside an older release", "github.com", 1, 0, 0, false, false)
}

func TestStatusForgeUsageConcurrentConfigurationsLoseNothing(t *testing.T) {
	const forge, processes, rounds = "github.com", 6, 25
	if os.Getenv("TABA_TEST_786_WRITER") != "" {
		at, err := strconv.ParseInt(os.Getenv("TABA_TEST_786_CLOCK"), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		statusForgeNow = func() time.Time { return time.Unix(at, 0) }
		ready := os.NewFile(3, "ready")
		if _, err := ready.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
		ready.Close()
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		for i := range rounds {
			statusForgeUsageNote(forge, statusUsageAdmitted)
			statusForgeUsageNote(forge, statusUsageRefused)
			statusForgeUsageNote(forge, statusUsageRateLimited)
			statusForgeUsageQuota(forge, &i, &i, nil)
		}
		return
	}
	github, _, now := usage786Fixture(t)
	t.Setenv("TABA_TEST_786_WRITER", "1")
	t.Setenv("TABA_TEST_786_CLOCK", strconv.FormatInt(now.Unix(), 10))
	gate, openGate, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	defer openGate.Close()
	ready, signalReady, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Close()
	defer signalReady.Close()
	var children []*exec.Cmd
	var outputs []*strings.Builder
	for i := range processes {
		github[i%2].use(t)
		child := exec.Command(os.Args[0], "-test.run=^TestStatusForgeUsageConcurrentConfigurationsLoseNothing$")
		output := &strings.Builder{}
		child.Stdout, child.Stderr = output, output
		child.Stdin, child.ExtraFiles = gate, []*os.File{signalReady}
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		children, outputs = append(children, child), append(outputs, output)
	}
	signalReady.Close()
	if _, err := io.ReadFull(ready, make([]byte, processes)); err != nil {
		t.Errorf("writers did not all get ready: %v", err)
	}
	openGate.Close()
	for i, child := range children {
		if err := child.Wait(); err != nil {
			t.Errorf("writer %d: %v\n%s", i, err, outputs[i])
		}
	}
	for _, configuration := range github {
		configuration.use(t)
		usage786Want(t, configuration.name+" after concurrent writers", forge, processes*rounds, processes*rounds, processes*rounds, false, true)
	}
}
