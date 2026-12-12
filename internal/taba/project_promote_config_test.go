package taba

import (
	"os"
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
// the collection on the rerun, and a third run changes nothing.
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
