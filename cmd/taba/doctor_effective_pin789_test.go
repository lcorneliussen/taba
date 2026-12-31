package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func treeContents789(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		tree[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestDoctorAndEnvVersionNameTheEffectivePin789(t *testing.T) {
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
	older := strings.Replace(rootPin, "0.2.13", "0.2.12", 1)
	check := func(file, selected string) {
		t.Helper()
		before := treeContents789(t, root)
		rows, _ := doctorJSON(t, root)
		if row := doctorRow(t, rows, "version"); row["ok"] != true || row["detail"] != file+" selects "+selected+"; the project's collections inherit it" {
			t.Fatalf("root doctor: %+v", row)
		}
		rows, _ = doctorJSON(t, member)
		row := doctorRow(t, rows, "version")
		want := "running 0.2.13, selected by " + file
		if selected != version {
			want = "running 0.2.13; " + file + " selects " + selected
		}
		if row["ok"] != (selected == version) || row["detail"] != want {
			t.Fatalf("member doctor: want %q, got %+v", want, row)
		}
		if s := envVersion(t, member); s.Selected != selected || s.SelectedBy != file || s.Authority.File != file {
			t.Fatalf("env version: %+v", s)
		}
		if !maps.Equal(before, treeContents789(t, root)) {
			t.Fatal("a diagnostic changed the project")
		}
	}
	pin, override := filepath.Join(root, "mise.toml"), filepath.Join(root, "mise", "config.local.toml")
	for _, pins := range [][2]string{{rootPin, older}, {older, rootPin}} {
		selects := func(content string) string {
			if content == older {
				return "0.2.12"
			}
			return "0.2.13"
		}
		writeFile(t, pin, pins[0])
		check(pin, selects(pins[0]))
		writeFile(t, override, pins[1])
		check(override, selects(pins[1]))
		if err := os.Remove(override); err != nil {
			t.Fatal(err)
		}
		check(pin, selects(pins[0]))
	}
}
