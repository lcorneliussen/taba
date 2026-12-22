package main

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

func TestDoctorAndEnvVersionNameAMalformedOverride812(t *testing.T) {
	base := initEnv(t)
	version = "0.2.13"
	root := filepath.Join(base, "project")
	writeFile(t, filepath.Join(root, "mise.toml"), rootPin)
	if _, _, err := initCLI(t, root, "init", "--local", "--yes"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, root, "new", "one", "--json"); err != nil {
		t.Fatal(err)
	}
	member := filepath.Join(root, "one")
	const marker = "synthetic-content-marker"
	const next = " → run `mise ls --current` to see why, then repair or remove that file"
	malformed := "[tools\n# " + marker + "\n"
	unchanged := func(run func()) {
		t.Helper()
		before := treeContents789(t, root)
		run()
		if !maps.Equal(before, treeContents789(t, root)) {
			t.Fatal("a diagnostic changed the project")
		}
	}
	healthy := func(stage, selected, file string) {
		t.Helper()
		unchanged(func() {
			rows, _ := doctorJSON(t, root)
			if row := doctorRow(t, rows, "version"); row["ok"] != true || !strings.HasPrefix(row["detail"].(string), file+" selects "+selected) {
				t.Fatalf("%s: root doctor %+v", stage, row)
			}
			if row := doctorRow(t, rows, "member one"); row["ok"] != true {
				t.Fatalf("%s: member row %+v", stage, row)
			}
			if s := envVersion(t, member); s.Selected != selected || s.SelectedBy != file {
				t.Fatalf("%s: env version %+v", stage, s)
			}
		})
	}
	pin, override := filepath.Join(root, "mise.toml"), filepath.Join(root, "mise.local.toml")

	writeFile(t, override, malformed)
	unchanged(func() {
		text := "mise cannot read " + override + ", so it selects no CLI release"
		rows, _ := doctorJSON(t, root)
		if row := doctorRow(t, rows, "version"); row["ok"] != false || row["detail"] != text+next {
			t.Fatalf("root doctor: %+v", row)
		}
		if row := doctorRow(t, rows, "member one"); row["ok"] != false || !strings.Contains(row["detail"].(string), text) {
			t.Fatalf("member row at the root: %+v", row)
		}
		rows, _ = doctorJSON(t, member)
		if row := doctorRow(t, rows, "version"); row["ok"] != false || row["detail"] != text+next {
			t.Fatalf("member doctor: %+v", row)
		}
		s := envVersion(t, member)
		if s.Selected != "" || s.SelectedBy != "" || s.Authority != (taba.VersionSource{File: override, State: "unreadable"}) {
			t.Fatalf("env version: %+v", s)
		}
		for _, dir := range []string{root, member} {
			for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}, {"env", "version"}, {"env", "version", "--json"}} {
				if dir == root && args[0] == "env" {
					continue
				}
				out, errOut, _ := initCLI(t, dir, args...)
				if !strings.Contains(out, override) || strings.Contains(out+errOut, marker) || strings.Contains(out, pin+" selects") || strings.Contains(out, "selected by") {
					t.Fatalf("%v in %s:\n%s%s", args, dir, out, errOut)
				}
			}
		}
	})

	writeFile(t, override, "[env]\nEXAMPLE = \"yes\"\n")
	healthy("no CLI pin in the override", "0.2.13", pin)
	writeFile(t, override, strings.Replace(rootPin, "0.2.13", "0.2.12", 1))
	healthy("repaired", "0.2.12", override)
	if err := os.Remove(override); err != nil {
		t.Fatal(err)
	}
	healthy("removed", "0.2.13", pin)

	writeFile(t, filepath.Join(member, "mise.local.toml"), malformed)
	unchanged(func() {
		rows, _ := doctorJSON(t, root)
		if row := doctorRow(t, rows, "version"); row["ok"] != true {
			t.Fatalf("a member file failed the root: %+v", row)
		}
		if row := doctorRow(t, rows, "member one"); row["ok"] != false || !strings.Contains(row["detail"].(string), "mise cannot read mise.local.toml") {
			t.Fatalf("member row: %+v", row)
		}
	})
}

func TestRootDoctorChecksTheGlobalMiseFile812(t *testing.T) {
	base := initEnv(t)
	version = "0.2.13"
	root := filepath.Join(base, "project")
	global := filepath.Join(base, "global", "config.toml")
	t.Setenv("MISE_GLOBAL_CONFIG_FILE", global)
	writeFile(t, filepath.Join(root, "mise.toml"), rootPin)
	if _, _, err := initCLI(t, root, "init", "--local", "--yes"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, global, "[tools\n")
	rows, _ := doctorJSON(t, root)
	if row := doctorRow(t, rows, "version"); row["ok"] != false || !strings.HasPrefix(row["detail"].(string), "mise cannot read "+global+", ") {
		t.Fatalf("malformed global file: %+v", row)
	}
	writeFile(t, global, strings.Replace(rootPin, "0.2.13", "0.2.12", 1))
	rows, _ = doctorJSON(t, root)
	if row := doctorRow(t, rows, "version"); row["ok"] != true {
		t.Fatalf("a readable global file: %+v", row)
	}
	if err := os.Remove(filepath.Join(root, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	rows, _ = doctorJSON(t, root)
	row := doctorRow(t, rows, "version")
	selection, _ := row["selection"].(map[string]any)
	if row["ok"] != false || selection == nil || selection["selected"] != nil || selection["global"] != nil {
		t.Fatalf("the root selects from the global file: %+v", row)
	}
}
