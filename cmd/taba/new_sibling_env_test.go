package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/envcompat"
	"taba.sh/taba/internal/taba"
)

// newSiblingFixture is an ad-hoc collection with a collection-local control
// root, inside a workspace that gets the new sibling, and a herdr stub.
func newSiblingFixture(t *testing.T) (source *taba.Context, sibling string) {
	t.Helper()
	_, _, _, _, _ = openTestFixture(t)
	t.Setenv("TABA_DATA_HOME", filepath.Join(t.TempDir(), "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(workspace, "source")
	if _, err := taba.InitAdHoc(dir); err != nil {
		t.Fatal(err)
	}
	source, err = taba.OpenCollection(dir)
	if err != nil {
		t.Fatal(err)
	}
	if source.ConfigRoot != filepath.Join(dir, ".config") {
		t.Fatalf("source control root is not collection-local: %s", source.ConfigRoot)
	}
	return source, filepath.Join(workspace, "sibling")
}

// loadGeneratedEnv sets what mise or direnv sets from a collection's
// generated .env.collection.
func loadGeneratedEnv(t *testing.T, collection string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(collection, ".env.collection"))
	if err != nil {
		t.Fatal(err)
	}
	values := envcompat.Assignments(data)
	if values["TABA_CONFIG_ROOT"] == "" {
		t.Fatalf("generated env has no control root: %s", data)
	}
	for name, value := range values {
		t.Setenv(name, value)
	}
	return values
}

func TestNewFromAdHocCollectionOpensSiblingWithSourceEnvLoaded(t *testing.T) {
	source, sibling := newSiblingFixture(t)
	generated := loadGeneratedEnv(t, source.Collection)
	if err := newFromDirectory(source.Collection, taba.NewOptions{Slug: "sibling"}, true, false, true); err != nil {
		t.Fatalf("new from a collection with its own env loaded: %v", err)
	}
	state, err := os.ReadFile(os.Getenv("OPEN_TEST_STATE"))
	if err != nil || !strings.Contains(string(state), `"label": "sibling"`) {
		t.Fatalf("the sibling was not opened: %s %v", state, err)
	}
	// The source's shell keeps its environment once new has finished.
	for name, value := range generated {
		if os.Getenv(name) != value {
			t.Fatalf("%s was not restored after opening the sibling", name)
		}
	}
	if _, err := os.Stat(sibling); err != nil {
		t.Fatal(err)
	}
}

func TestNewStillRefusesForeignControlRootForSibling(t *testing.T) {
	source, sibling := newSiblingFixture(t)
	if _, err := source.NewCollection(taba.NewOptions{Slug: "sibling"}); err != nil {
		t.Fatal(err)
	}
	loadGeneratedEnv(t, source.Collection)
	foreign := t.TempDir()
	t.Setenv("TABA_CONFIG_ROOT", foreign)
	t.Setenv("WTC_CONFIG_ROOT", foreign) // taba:allow-wtc: the legacy root alias is policed too
	err := openAfterNew(source, sibling, true, false, true)
	if err == nil {
		t.Fatal("a foreign control root was accepted for the sibling")
	}
	for _, want := range []string{
		"TABA_CONFIG_ROOT in inherited environment conflicts with receiving secrets policy; remove stale root assignments or declare the exact root and allow_external in receiving config, then regenerate env",
		"collection " + sibling + " was created but not opened",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal lacks %q: %v", want, err)
		}
	}
	// The cause ends in "; no files changed", which notOpened strips because
	// new did create files.
	if strings.Contains(err.Error(), "no files changed") {
		t.Fatalf("refusal claims nothing changed after creating the collection: %v", err)
	}
	if os.Getenv("TABA_CONFIG_ROOT") != foreign {
		t.Fatal("a foreign control root was removed from the caller's environment")
	}
}

func TestNewReportsCreatedButNotOpenedWithTheCommandToOpenIt(t *testing.T) {
	source, sibling := newSiblingFixture(t)
	loadGeneratedEnv(t, source.Collection)
	t.Setenv("OPEN_TEST_FAIL_PANE_RUN", "1")
	err := newFromDirectory(source.Collection, taba.NewOptions{Slug: "sibling"}, true, false, true)
	if err == nil {
		t.Fatal("a failed open was reported as success")
	}
	msg := err.Error()
	for _, want := range []string{
		"collection " + sibling + " was created but not opened",
		"synthetic pane failure",
		"to open it: cd '" + sibling + "' && " + branding.Name() + " open",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("partial failure lacks %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, "no files changed") {
		t.Fatalf("partial failure claims nothing changed: %s", msg)
	}
	if _, err := os.Stat(filepath.Join(sibling, ".env.collection")); err != nil {
		t.Fatalf("the created collection is gone: %v", err)
	}
}
