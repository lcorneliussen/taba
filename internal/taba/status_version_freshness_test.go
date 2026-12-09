package taba

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"taba.sh/taba/internal/branding"
)

func statusVersionKinds(v *StatusVersion) []string {
	kinds := []string{}
	for _, notice := range v.Notices {
		kinds = append(kinds, notice.Kind)
	}
	return kinds
}

func TestStatusVersionObservationStates(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   statusVersionInputs
		want []string
	}{
		{"current release", statusVersionInputs{running: "0.2.12", collectionPin: "0.2.12", harnessTipRef: "origin/main", harnessTipPin: "0.2.12"}, []string{}},
		{"running dev build is current", statusVersionInputs{running: "0.2.13-dev.2+dev.gabc1234", devBuild: "0.2.13-dev.2+dev.gabc1234", collectionPin: "0.2.12"}, []string{}},
		{"source ahead", statusVersionInputs{running: "0.2.13-dev.2+dev.gabc1234", devBuild: "0.2.13-dev.2+dev.gabc1234", devSourceAhead: 3}, []string{StatusVersionDevSourceAhead}},
		{"replaced binary", statusVersionInputs{running: "0.2.13-dev.2+dev.gabc1234", devBuild: "0.2.13-dev.4+dev.gdef5678"}, []string{StatusVersionDevBuildReplaced}},
		{"newer dev build under release", statusVersionInputs{running: "0.2.12", devBuild: "0.2.13-dev.1+dev.gabc1234", collectionPin: "0.2.12"}, []string{StatusVersionDevBuildReplaced}},
		{"older dev build ignored", statusVersionInputs{running: "0.2.13", devBuild: "0.2.13-dev.4+dev.gabc1234", collectionPin: "0.2.13"}, []string{StatusVersionDevBuildIgnored}},
		{"pin behind fetched tip", statusVersionInputs{running: "0.2.12", collectionPin: "0.2.12", harnessTipRef: "origin/main", harnessTipPin: "0.2.13"}, []string{StatusVersionHarnessTipPin}},
		{"rc pinned at project tip", statusVersionInputs{running: "0.2.12", collectionPin: "0.2.12", harnessTipRef: "origin/main", harnessTipPin: "0.2.13-rc.1"}, []string{StatusVersionHarnessTipPin}},
		{"local pin ahead of tip", statusVersionInputs{running: "0.2.13", collectionPin: "0.2.13", harnessTipRef: "origin/main", harnessTipPin: "0.2.12"}, []string{}},
		{"running behind collection pin", statusVersionInputs{running: "0.2.11", collectionPin: "0.2.12", harnessTipRef: "origin/main", harnessTipPin: "0.2.12"}, []string{StatusVersionRunningBehindPin}},
		{"dev build at or above pin under older release", statusVersionInputs{running: "0.2.11", devBuild: "0.2.13-dev.1+dev.gabc1234", collectionPin: "0.2.12"}, []string{StatusVersionDevBuildReplaced}},
		{"running dev build above pin", statusVersionInputs{running: "0.2.13-dev.1+dev.gabc1234", devBuild: "0.2.13-dev.1+dev.gabc1234", collectionPin: "0.2.13-dev.0"}, []string{}},
		{"dev build below pin", statusVersionInputs{running: "0.2.12-dev.1+dev.gabc1234", devBuild: "0.2.12-dev.1+dev.gabc1234", collectionPin: "0.2.12"}, []string{StatusVersionDevBuildIgnored, StatusVersionRunningBehindPin}},
		{"dev build below pin under older release", statusVersionInputs{running: "0.2.11", devBuild: "0.2.12-dev.1+dev.gabc1234", devSourceAhead: 2, collectionPin: "0.2.12"}, []string{StatusVersionDevBuildIgnored, StatusVersionRunningBehindPin}},
		{"followed build behind pin", statusVersionInputs{running: "0.2.13-dev.2+dev.gabc1234", collectionPin: "0.2.13", devFollowed: true}, []string{}},
		{"unversioned build", statusVersionInputs{running: "dev", devBuild: "0.2.13-dev.1+dev.gabc1234", collectionPin: "0.2.12"}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := statusVersionObservation(tc.in)
			if kinds := statusVersionKinds(got); !reflect.DeepEqual(kinds, tc.want) {
				t.Fatalf("notices = %v, want %v (%+v)", kinds, tc.want, got.Notices)
			}
		})
	}
}

func TestStatusVersionNoticeTexts(t *testing.T) {
	v := statusVersionObservation(statusVersionInputs{running: "0.2.11", devBuild: "0.2.10-dev.1+dev.gabc1234", devSourceAhead: 2,
		collectionPin: "0.2.12", harnessTipRef: "origin/main", harnessTipPin: "0.2.13-rc.1"})
	selected := statusVersionObservation(statusVersionInputs{running: "0.2.12", devBuild: "0.2.13-dev.1+dev.gabc1234", devSourceAhead: 2, collectionPin: "0.2.12"})
	if selected.DevSourceAhead != 2 || v.DevSourceAhead != 0 {
		t.Fatalf("source ahead reported for an ignored build or lost for a selected one: %d, %d", selected.DevSourceAhead, v.DevSourceAhead)
	}
	got := strings.Join(append(StatusSnapshot{Version: v}.VersionNotices(), StatusSnapshot{Version: selected}.VersionNotices()...), "\n")
	if strings.Count(got, "commit(s) ahead") != 1 {
		t.Fatalf("source ahead notice for an ignored build:\n%s", got)
	}
	for _, want := range []string{
		"older dev build 0.2.10-dev.1+dev.gabc1234 ignored; 0.2.12 selected",
		"newer build 0.2.13-dev.1+dev.gabc1234 installed; restart status",
		"dev build source 2 commit(s) ahead; run " + branding.Text("{{command}}") + " dev install",
		"origin/main pins 0.2.13-rc.1, collection 0.2.12; run " + branding.Text("{{command}}") + " catch-up --harness-only",
		"collection selects 0.2.12; restart status",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if (StatusSnapshot{}).VersionNotices() != nil {
		t.Fatal("snapshot without observation has notices")
	}
}

func TestStatusSnapshotObservesHarnessTipPinWithoutFetching(t *testing.T) {
	oldVersion := CLIVersion
	t.Cleanup(func() { CLIVersion = oldVersion })
	CLIVersion = "0.1.8"
	c := newWorkspaceFixture(t)
	source := filepath.Join(filepath.Dir(c.Collection), "source-agent-harness")
	fixtureFile(t, filepath.Join(source, ".wtc-cli-version"), "0.2.0-rc.1\n", 0644) // taba:allow-wtc: the fixture harness uses the legacy pin file
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qam", "pin rc")
	fixtureGit(t, "--git-dir="+filepath.Join(filepath.Dir(c.Collection), ".bare", "agent-harness.git"), "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")

	snapshot, err := c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	v := snapshot.Version
	if v == nil || v.CollectionPin != "0.1.9" || v.HarnessTipPin != "0.2.0-rc.1" || v.HarnessTipRef != "origin/main" {
		t.Fatalf("version observation = %+v", v)
	}
	if kinds := statusVersionKinds(v); !reflect.DeepEqual(kinds, []string{StatusVersionHarnessTipPin, StatusVersionRunningBehindPin}) {
		t.Fatalf("notices = %v", kinds)
	}
	data, err := json.Marshal(snapshot)
	if err != nil || !strings.Contains(string(data), `"harness_tip_pin":"0.2.0-rc.1"`) || !strings.Contains(string(data), `"kind":"harness_tip_pin"`) {
		t.Fatalf("json lost version observation: %s (%v)", data, err)
	}
	if md := snapshot.Markdown(); !strings.Contains(md, "Version: origin/main pins 0.2.0-rc.1, collection 0.1.9; run "+branding.Text("{{command}}")+" catch-up --harness-only") {
		t.Fatalf("markdown lost notice:\n%s", md)
	}
	sweep := *c
	sweep.statusSweep = true
	if part, err := sweep.StatusLocalSnapshot(false); err != nil || part.Version != nil {
		t.Fatalf("swept collection observed its version: %+v (%v)", part.Version, err)
	}
	if all, err := c.StatusLocalSnapshot(true); err != nil || all.Version != nil {
		t.Fatalf("workspace sweep observed one collection's version: %+v (%v)", all.Version, err)
	}
}

func TestStatusHarnessTipPinFollowsRenamedPinFile(t *testing.T) {
	c := newWorkspaceFixture(t)
	source := filepath.Join(filepath.Dir(c.Collection), "source-agent-harness")
	fixtureGit(t, "-C", source, "rm", "-q", ".wtc-cli-version") // taba:allow-wtc: the fixture harness uses the legacy pin file
	fixtureFile(t, filepath.Join(source, ".taba-version"), "0.2.0\n", 0644)
	fixtureGit(t, "-C", source, "add", "-A")
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "rename pin")
	fixtureGit(t, "--git-dir="+filepath.Join(filepath.Dir(c.Collection), ".bare", "agent-harness.git"), "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
	snapshot, err := c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	if v := snapshot.Version; v == nil || v.CollectionPin != "0.1.9" || v.HarnessTipPin != "0.2.0" {
		t.Fatalf("renamed tip pin missed: %+v", v)
	}
}

func TestStatusSnapshotObservesOneShotDevBuild(t *testing.T) {
	oldVersion := CLIVersion
	t.Cleanup(func() { CLIVersion = oldVersion })
	c := newWorkspaceFixture(t)
	source := filepath.Join(t.TempDir(), "cli")
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	commit := func(message string) {
		fixtureFile(t, filepath.Join(source, "change.txt"), message+"\n", 0644)
		fixtureGit(t, "-C", source, "add", "-A")
		fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", message)
	}
	fixtureGit(t, "-C", source, "init", "-q", "-b", "main")
	commit("built")
	built := strings.TrimSpace(fixtureGit(t, "-C", source, "rev-parse", "--short=12", "HEAD"))
	commit("one")
	commit("two")
	devVersion := "0.1.10-dev.1+dev.g" + built
	fixtureFile(t, filepath.Join(c.Collection, ".wtc", "dev", "wtc"), "#!/bin/sh\n", 0755)                   // taba:allow-wtc: the one-shot dev build directory keeps its legacy name
	fixtureFile(t, filepath.Join(c.Collection, ".wtc", "dev", "version"), devVersion+"\n"+source+"\n", 0644) // taba:allow-wtc: the one-shot dev build directory keeps its legacy name
	if ReadDevBuild(c.Collection) == nil {
		t.Fatal("fixture dev build is not readable")
	}

	CLIVersion = devVersion
	snapshot, err := c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	if v := snapshot.Version; v == nil || v.DevBuild != devVersion || v.DevSourceAhead != 2 || !reflect.DeepEqual(statusVersionKinds(v), []string{StatusVersionDevSourceAhead}) {
		t.Fatalf("source ahead observation = %+v", v)
	}

	CLIVersion = "0.1.10-dev.0+dev.g0000000"
	snapshot, err = c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	if kinds := statusVersionKinds(snapshot.Version); !reflect.DeepEqual(kinds, []string{StatusVersionDevBuildReplaced, StatusVersionDevSourceAhead}) {
		t.Fatalf("replaced build notices = %v", kinds)
	}

	CLIVersion = "0.1.10"
	snapshot, err = c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	if v := snapshot.Version; v.DevSourceAhead != 0 || !reflect.DeepEqual(statusVersionKinds(v), []string{StatusVersionDevBuildIgnored}) {
		t.Fatalf("ignored build observation = %+v", v)
	}

	cli := filepath.Join(t.TempDir(), "followed")
	if err := os.Mkdir(cli, 0755); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(cli, "go.mod"), "module taba.sh/taba\n", 0644)
	fixtureGit(t, "-C", cli, "init", "-q", "-b", "main")
	CLIVersion = "0.1.8"
	for policy, want := range map[string][]string{
		`{"mode":"on","source":"` + cli + `","revision":"1"}`: {},
		`{"mode":"off","revision":"1"}`:                       {StatusVersionRunningBehindPin},
	} {
		fixtureFile(t, filepath.Join(c.Collection, devPolicyFile), policy, 0600)
		if follow, err := DevFollowConfiguration(c.Collection); err != nil || follow.Active != strings.Contains(policy, `"on"`) {
			t.Fatalf("fixture dev policy %s = %+v (%v)", policy, follow, err)
		}
		snapshot, err = c.StatusLocalSnapshot(false)
		if err != nil {
			t.Fatal(err)
		}
		if v := snapshot.Version; v.DevBuild != "" || !reflect.DeepEqual(statusVersionKinds(v), want) {
			t.Fatalf("dev policy %s: %+v, want %v", policy, v, want)
		}
	}
	if err := os.Remove(filepath.Join(c.Collection, devPolicyFile)); err != nil {
		t.Fatal(err)
	}

	CLIVersion = "0.1.10"
	t.Setenv(DevBuildDisableEnv, "off")
	snapshot, err = c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	if v := snapshot.Version; v.DevBuild != "" || len(v.Notices) != 0 {
		t.Fatalf("disabled dev build observed: %+v", v)
	}
}
