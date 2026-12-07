package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/envcompat"
)

// settleLegacyOn fixes this test process on the default, so a fixture that
// turns compatibility off cannot change how later tests read the environment.
func settleLegacyOn() (cleanup func() error) {
	envcompat.SettleLegacy(true)
	return func() error { return nil }
}

func TestWTCCompatPrecedence(t *testing.T) {
	t.Setenv(envcompat.SwitchName, "")
	c := fixture(t)
	if on, source := c.WTCCompatSetting(); !on || source != WTCCompatDefault {
		t.Fatalf("default: %v %s", on, source)
	}
	off := false
	c.Config.Compat.Legacy = &off
	if on, source := c.WTCCompatSetting(); on || source != WTCCompatHarness {
		t.Fatalf("harness: %v %s", on, source)
	}
	local := filepath.Join(c.Collection, ".env.collection.local")
	if err := os.WriteFile(local, []byte("export TABA_WTC_COMPAT=on\n"), 0600); err != nil { // taba:allow-wtc: compat switch, goes in 0.3
		t.Fatal(err)
	}
	if on, source := c.WTCCompatSetting(); !on || source != WTCCompatLocal {
		t.Fatalf("collection override: %v %s", on, source)
	}
	t.Setenv(envcompat.SwitchName, "off")
	if on, source := c.WTCCompatSetting(); on || source != WTCCompatProcessEnv {
		t.Fatalf("environment: %v %s", on, source)
	}
	// An unrecognised value is no setting at all.
	t.Setenv(envcompat.SwitchName, "maybe")
	if on, source := c.WTCCompatSetting(); !on || source != WTCCompatLocal {
		t.Fatalf("unrecognised environment value: %v %s", on, source)
	}
}

func TestRenderEnvWithoutWTCCompatWritesTabaNamesOnly(t *testing.T) {
	t.Setenv(envcompat.SwitchName, "")
	c := fixture(t)
	off := false
	c.Config.Compat.Legacy = &off
	got, err := c.RenderEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "TABA_COLLECTION='demo'") {
		t.Fatalf("missing TABA_COLLECTION:\n%s", got)
	}
	for _, line := range strings.Split(string(got), "\n") {
		if strings.HasPrefix(line, "WTC_") { // taba:allow-wtc: compat switch, goes in 0.3
			t.Fatalf("old name rendered with compatibility off: %s", line)
		}
	}
}

func TestRenderSkillsWithoutWTCCompatPrunesShims(t *testing.T) {
	t.Setenv(envcompat.SwitchName, "")
	c := fixture(t)
	if _, err := c.RenderSkills(SkillRenderOptions{}); err != nil {
		t.Fatal(err)
	}
	readRendered(t, c, ".claude", "wtc-pr") // taba:allow-wtc: compat switch, goes in 0.3
	off := false
	c.Config.Compat.Legacy = &off
	if _, err := c.RenderSkills(SkillRenderOptions{}); err != nil {
		t.Fatal(err)
	}
	readRendered(t, c, ".claude", "taba-pr")
	for _, root := range []string{".claude", ".agents"} {
		entries, err := os.ReadDir(filepath.Join(c.Collection, root, "skills"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "wtc-") { // taba:allow-wtc: compat switch, goes in 0.3
				t.Errorf("%s/skills/%s still rendered with compatibility off", root, e.Name())
			}
		}
	}
}

func TestReceivingCommandWithoutWTCCompat(t *testing.T) {
	t.Setenv(envcompat.SwitchName, "")
	c := fixture(t)
	for _, key := range rootAliases {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	off := false
	c.Config.Compat.Legacy = &off
	data, err := c.RenderEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.WriteEnv(data); err != nil {
		t.Fatal(err)
	}
	cmd, err := c.ReceivingCommand("/bin/sh", "-c", `printf '%s|%s' "$TABA_CONFIG_ROOT" "${WTC_CONFIG_ROOT-unset}"`) // taba:allow-wtc: compat switch, goes in 0.3
	if err != nil {
		t.Fatal(err)
	}
	body, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("receiver refused a collection without the old names: %s %v", body, err)
	}
	if string(body) != c.ConfigRoot+"|unset" {
		t.Fatalf("child roots: %q", body)
	}
}

func TestToolchainCacheReadsTabaName(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env.toolchain")
	if err := os.WriteFile(path, []byte("# Config-SHA256=x\nTABA_TOOLCHAIN_PATH=/bin/a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := readToolchainCache(path); got != "/bin/a" {
		t.Fatalf("cache without the old name read as %q", got)
	}
}

func TestRepairKeepsGeneratedShape(t *testing.T) {
	c := fixture(t)
	for _, key := range rootAliases {
		t.Setenv(key, "")
	}
	path := filepath.Join(c.Collection, ".env.collection")
	if err := os.WriteFile(path, []byte("TABA_COLLECTION='demo'\nTABA_CONFIG_ROOT='/stale'\nWTC_CLI_PORT=43101\n"), 0644); err != nil {
		t.Fatal(err)
	}
	result, err := RepairGeneratedEnvironment(c.Collection, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Env, "TABA_CONFIG_ROOT=") || strings.Contains(result.Env, "WTC_CONFIG_ROOT") || !strings.Contains(result.Env, "WTC_CLI_PORT=43101") { // taba:allow-wtc: compat switch, goes in 0.3
		t.Fatalf("repair changed the file's names:\n%s", result.Env)
	}
}
