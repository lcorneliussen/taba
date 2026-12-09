package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinkGatewayCollection(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	work := t.TempDir()
	first, second := filepath.Join(work, "wt-a"), filepath.Join(work, "wt-b")
	for _, d := range []string{first, second} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "wtc-collections", "demo")
	repo := LinkedRepo{Name: "api", Remote: "https://github.com/example-org/api.git", DefaultRef: "origin/main", Path: first}
	c, err := LinkGatewayCollection(dir, []LinkedRepo{repo})
	if err != nil {
		t.Fatal(err)
	}
	if !c.AdHoc || c.Config.Runtime.Backend != "dekit" {
		t.Fatalf("ad-hoc %v, runtime %q", c.AdHoc, c.Config.Runtime.Backend)
	}
	if target, _ := os.Readlink(filepath.Join(dir, "api")); target != first {
		t.Fatalf("link points to %q", target)
	}
	// A worktree that moved is linked again; the registry keeps one entry.
	repo.Path = second
	c, err = LinkGatewayCollection(dir, []LinkedRepo{repo})
	if err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(filepath.Join(dir, "api")); target != second {
		t.Fatalf("link not moved: %q", target)
	}
	if n := len(c.Registry.Repos); n != 1 {
		t.Fatalf("%d registry entries", n)
	}
	// Anything that is not a link stays.
	if err := os.Mkdir(filepath.Join(dir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LinkGatewayCollection(dir, []LinkedRepo{{Name: "web", Remote: "https://github.com/example-org/web.git", DefaultRef: "origin/main", Path: first}}); err == nil {
		t.Fatal("replaced a directory")
	}
}

func TestTabaGatewayConfigRemainsTheRecordedConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(t.TempDir(), "demo")
	if _, err := InitAdHoc(dir); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, AdHocConfigDir, "taba.toml")
	fixtureFile(t, alias, "[runtime]\nbackend = 'dekit'\nbinary = 'chosen-dekit'\n", 0644)
	c, err := LinkGatewayCollection(dir, nil)
	if err != nil || c.Config.Runtime.Binary != "chosen-dekit" {
		t.Fatalf("gateway config changed: %+v %v", c, err)
	}
	if err := RecordGatewayHarness(dir, "platform", "https://example.invalid/harness.git"); err != nil {
		t.Fatal(err)
	}
	if name, _, err := GatewayHarness(dir); err != nil || name != "platform" {
		t.Fatalf("harness not recorded in selected config: %q %v", name, err)
	}
	if data, _ := os.ReadFile(alias); !strings.Contains(string(data), "chosen-dekit") || !strings.Contains(string(data), "platform") {
		t.Fatalf("selected config was replaced: %s", data)
	}
	if _, err := os.Lstat(filepath.Join(dir, AdHocConfigDir, "wtc.toml")); !os.IsNotExist(err) {
		t.Fatal("gateway created a legacy file shadowing the selected alias")
	}
}

// A harness repository called harness is a link like any other: the folder
// stays the gateway's collection and keeps its recorded harness.
func TestGatewayFolderWithAHarnessCalledHarness(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, ".harness-repos.yml"), []byte("repos:\n  - name: api\n    remote: https://github.com/example-org/api.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "wtc-collections", "demo")
	if err := RecordGatewayHarness(dir, "platform", "https://github.com/example-org/harness.git"); err != nil {
		t.Fatal(err)
	}
	c, err := LinkGatewayCollection(dir, []LinkedRepo{{Name: "harness", Remote: "https://github.com/example-org/harness.git", DefaultRef: "origin/main", Path: wt}})
	if err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(filepath.Join(dir, "harness")); target != wt {
		t.Errorf("harness links to %q", target)
	}
	if !c.AdHoc || c.Config.Runtime.Backend != "dekit" {
		t.Errorf("no longer the gateway's folder: ad hoc %v, runtime %q", c.AdHoc, c.Config.Runtime.Backend)
	}
	if name, _, err := GatewayHarness(dir); err != nil || name != "platform" {
		t.Errorf("recorded harness %q %v", name, err)
	}
	if err := RecordGatewayHarness(dir, "ops", "https://github.com/example-org/ops.git"); err == nil {
		t.Error("a second harness was recorded")
	}
}

func TestRecordGatewayHarnessAtBackfillsExistingBinding(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(t.TempDir(), "sample")
	const remote = "https://example.invalid/harness.git"
	if err := RecordGatewayHarness(dir, "platform", remote); err != nil {
		t.Fatal(err)
	}
	c, err := OpenCollection(dir)
	if err != nil {
		t.Fatal(err)
	}
	path, err := configInput(c.Harness)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	original = append(original, "\n[other]\nkey = 'preserve this' # local setting\n"...)
	if err := os.WriteFile(path, original, 0644); err != nil {
		t.Fatal(err)
	}
	if err := RecordGatewayHarnessAt(dir, "platform", "https://example.invalid/another.git", "unrelated"); err != nil {
		t.Fatal(err)
	}
	if err := RecordGatewayHarnessAt(dir, "platform", remote, "develop"); err != nil {
		t.Fatal(err)
	}
	if err := RecordGatewayHarnessAt(dir, "platform", remote, "different"); err != nil {
		t.Fatal(err)
	}
	c, err = OpenCollection(dir)
	if err != nil || c.Config.OpenClaw.HarnessRef != "develop" ||
		c.Config.OpenClaw.Harness != "platform" || c.Config.OpenClaw.HarnessRemote != remote {
		t.Fatalf("updated collection binding: %+v (%v)", c, err)
	}
	updated, err := os.ReadFile(path)
	if err != nil || strings.Replace(string(updated), "harness_ref = \"develop\"\n", "", 1) != string(original) {
		t.Fatalf("unrelated config changed: %s (%v)", updated, err)
	}
}

func TestRecordGatewayHarnessAtPreservesAlternateTOMLBindings(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const remote = "https://example.invalid/harness.git"
	for _, tc := range []struct {
		name, original, insertion string
	}{
		{"dotted keys", "openclaw.harness = 'platform'\nopenclaw.harness_remote = '" + remote + "'\n", "openclaw.harness_ref = \"develop\"\n"},
		{"inline table", "openclaw = { harness = 'platform', harness_remote = '" + remote + "' }\n", " harness_ref = \"develop\","},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "sample")
			c, err := LinkGatewayCollection(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			path, err := configInput(c.Harness)
			if err != nil {
				t.Fatal(err)
			}
			data := tc.original + "\n[other]\nkey = 'preserve this' # local setting\n"
			if err := os.WriteFile(path, []byte(data), 0644); err != nil {
				t.Fatal(err)
			}
			if err := RecordGatewayHarnessAt(dir, "platform", remote, "develop"); err != nil {
				t.Fatal(err)
			}
			c, err = OpenCollection(dir)
			if err != nil || c.Config.OpenClaw.HarnessRef != "develop" {
				t.Fatalf("harness ref not backfilled: %+v (%v)", c, err)
			}
			updated, err := os.ReadFile(path)
			if err != nil || strings.Replace(string(updated), tc.insertion, "", 1) != data {
				t.Fatalf("unrelated config changed: %s (%v)", updated, err)
			}
		})
	}
}
