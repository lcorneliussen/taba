package taba

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/envcompat"
)

func TestGeneratedEnvironmentNamesOnlyTheCollectionsOwnValues(t *testing.T) {
	root := adHocFixture(t)
	c := initAdHoc(t, filepath.Join(root, "task"))
	data, err := os.ReadFile(filepath.Join(c.Collection, ".env.collection"))
	if err != nil {
		t.Fatal(err)
	}
	values := envcompat.Assignments(data)
	if values["TABA_CONFIG_ROOT"] == "" || values["TABA_COLLECTION"] == "" {
		t.Fatalf("generated env lacks the settings this test needs: %s", data)
	}
	for name, value := range values {
		t.Setenv(name, value)
	}
	names, err := c.GeneratedEnvironment()
	if err != nil || !slices.Contains(names, "TABA_CONFIG_ROOT") || !slices.Contains(names, "TABA_COLLECTION") {
		t.Fatalf("the collection's own loaded env was not named: %v %v", names, err)
	}

	// A value set elsewhere is not the collection's, whatever its name.
	t.Setenv("TABA_COLLECTION", "elsewhere")
	t.Setenv("TABA_CONFIG_ROOT", t.TempDir())
	t.Setenv("WTC_CONFIG_ROOT", "") // taba:allow-wtc: clear the legacy root alias
	names, err = c.GeneratedEnvironment()
	if err != nil || slices.Contains(names, "TABA_COLLECTION") || slices.Contains(names, "TABA_CONFIG_ROOT") || slices.Contains(names, "WTC_CONFIG_ROOT") { // taba:allow-wtc: the legacy root alias
		t.Fatalf("a value from elsewhere was named: %v %v", names, err)
	}

	// A root the generated file names but the collection's policy did not
	// select is never the collection's own.
	t.Setenv("TABA_CONFIG_ROOT", values["TABA_CONFIG_ROOT"])
	stale := *c
	stale.ConfigRoot = t.TempDir()
	if names, err := stale.GeneratedEnvironment(); err != nil || slices.Contains(names, "TABA_CONFIG_ROOT") {
		t.Fatalf("a root outside the collection's policy was named: %v %v", names, err)
	}

	elsewhere := filepath.Join(root, "elsewhere.env")
	if err := os.Rename(filepath.Join(c.Collection, ".env.collection"), elsewhere); err != nil {
		t.Fatal(err)
	}
	if names, err := c.GeneratedEnvironment(); err != nil || names != nil {
		t.Fatalf("a collection without generated env named settings: %v %v", names, err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(c.Collection, ".env.collection")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GeneratedEnvironment(); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("a symlinked generated env was read: %v", err)
	}
}
