package taba

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestBackupFileNames755(t *testing.T) {
	for _, name := range []string{legacySettingsFile + ".bak", "init.sh~", ".taba.toml.swp", ".taba.toml.swo", "#taba.toml#", ".#taba.toml", "repos.yml.orig", "hook.rej"} {
		if !backupFile(name) {
			t.Errorf("%s is not taken for a backup", name)
		}
	}
	for _, name := range []string{"taba.toml", "repos.yml", ".taba-version", "init.sh", "#notes", "bak"} {
		if backupFile(name) {
			t.Errorf("%s is taken for a backup", name)
		}
	}
}

// TestPromotedConfigStepsAreRepeatable755: a promotion interrupted after
// moving the configuration completes the rename and leaves the backups with
// the collection, and running the steps again changes nothing.
func TestPromotedConfigStepsAreRepeatable755(t *testing.T) {
	base := t.TempDir()
	config, from := filepath.Join(base, "project"), filepath.Join(base, "collection")
	fixtureFile(t, filepath.Join(config, legacySettingsFile), "[status]\n", 0644)
	fixtureFile(t, filepath.Join(config, "repos.yml"), "repos:\n", 0644)
	fixtureFile(t, filepath.Join(config, "hooks", "init.sh~"), "old\n", 0644)
	fixtureFile(t, filepath.Join(config, legacySettingsFile+".bak"), "old\n", 0644)
	for range 2 {
		if err := leaveBackupsBehind(config, from); err != nil {
			t.Fatal(err)
		}
		if err := adoptTabaConfigName(config); err != nil {
			t.Fatal(err)
		}
	}
	if found, _ := backupFiles(from); !slices.Equal(found, []string{filepath.Join("hooks", "init.sh~"), legacySettingsFile + ".bak"}) || !onlyBackups(from) {
		t.Fatalf("left with the collection: %v", found)
	}
	if found, _ := backupFiles(config); len(found) != 0 || !fileExists(filepath.Join(config, "taba.toml")) || fileExists(filepath.Join(config, legacySettingsFile)) {
		t.Fatalf("project configuration: %v", found)
	}

	fixtureFile(t, filepath.Join(config, legacySettingsFile+".bak"), "newer\n", 0644)
	if err := leaveBackupsBehind(config, from); err == nil {
		t.Fatal("a backup already left with the collection was overwritten")
	}
	if data, _ := os.ReadFile(filepath.Join(from, legacySettingsFile+".bak")); string(data) != "old\n" {
		t.Fatalf("the earlier backup changed: %q", data)
	}

	fixtureFile(t, filepath.Join(config, legacySettingsFile), "[other]\n", 0644)
	if err := adoptTabaConfigName(config); err != nil || !fileExists(filepath.Join(config, legacySettingsFile)) {
		t.Fatalf("both settings files: %v", err)
	}
}

// TestPromotionInterruptedAfterTheConfigurationCompletes755: rerunning a
// promotion that stopped after the configuration moved does not take the
// backups left with the collection for configuration that still has to move.
func TestPromotionInterruptedAfterTheConfigurationCompletes755(t *testing.T) {
	f := newPromoteFixture(t, false)
	own := filepath.Join(f.source, AdHocConfigDir)
	fixtureFile(t, filepath.Join(own, legacySettingsFile+".bak"), "kept\n", 0o644)
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("interrupted")
	promoteCheckpoint = func(at string) error {
		if at == "config" {
			return stop
		}
		return nil
	}
	t.Cleanup(func() { promoteCheckpoint = func(string) error { return nil } })
	if _, err := ApplyInit(plan); !errors.Is(err, stop) {
		t.Fatalf("not interrupted: %v", err)
	}
	promoteCheckpoint = func(string) error { return nil }
	if !onlyBackups(own) {
		t.Fatalf("the collection's configuration folder holds more than its backup")
	}
	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if err != nil || !plan.Resumed {
		t.Fatalf("resumed plan: %v %+v", err, plan)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	config := filepath.Join(f.workspace, ".taba", "config")
	if !fileExists(filepath.Join(config, "taba.toml")) || fileExists(filepath.Join(config, legacySettingsFile+".bak")) {
		t.Fatal("the project configuration is not what promotion makes")
	}
	if data, err := os.ReadFile(filepath.Join(own, legacySettingsFile+".bak")); err != nil || string(data) != "kept\n" {
		t.Fatalf("the backup did not stay with the collection: %v %q", err, data)
	}
}

func TestProjectOwnersClassifiesEachRepository755(t *testing.T) {
	root := t.TempDir()
	bare := filepath.Join(root, ".bare")
	if out, err := exec.Command("git", "init", "-q", "--bare", filepath.Join(bare, "app.git")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", filepath.Join(bare, "old.git")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	fixtureFile(t, filepath.Join(bare, "web.git", "README"), "not an owner\n", 0o644)
	p := &ProjectContext{Root: root}
	owners := p.Owners([]Repo{{Name: "app"}, {Name: "web"}, {Name: "api"}, {Name: "renamed", Aliases: []string{"old"}}})
	if !slices.Equal(owners.Present, []string{"app", "renamed"}) || !slices.Equal(owners.Broken, []string{"web"}) || !slices.Equal(owners.Missing, []string{"api"}) || len(owners.Unlisted) != 0 {
		t.Fatalf("owners: %+v", owners)
	}
	if owners := p.Owners([]Repo{{Name: "app"}}); !slices.Equal(owners.Unlisted, []string{"old", "web"}) {
		t.Fatalf("owners the registry does not list: %+v", owners)
	}
}
